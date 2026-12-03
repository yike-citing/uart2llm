package gateway

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
)

type epochTestDialer struct {
	dials atomic.Int32
	epoch atomic.Uint64
}

func (d *epochTestDialer) SessionEpoch() uint64 { return d.epoch.Load() }

func (d *epochTestDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.dials.Add(1)
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func TestPoolReusesConnectionsAndResetsOnEpochOrPause(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_1","usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`)
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	dialer := &epochTestDialer{}
	dialer.epoch.Store(1)
	cfg := config.Default()
	cfg.UpstreamURL = up.URL + "/v1"
	g := &Gateway{
		Config:    func() config.Host { return cfg },
		Dialer:    dialer,
		Key:       func() (string, error) { return "upstream-secret", nil },
		Token:     "local-secret",
		TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	proxy := httptest.NewServer(g)
	defer proxy.Close()

	for i := 0; i < 3; i++ {
		res, err := http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("unexpected status %d", res.StatusCode)
		}
	}
	if dials := dialer.dials.Load(); dials != 1 {
		t.Fatalf("expected 1 pooled dial across 3 requests, got %d", dials)
	}

	dialer.epoch.Store(2)
	res, err := http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if dials := dialer.dials.Load(); dials != 2 {
		t.Fatalf("expected pool reset on epoch change, got %d dials", dials)
	}

	if !g.Pause() {
		t.Fatal("Pause failed when idle")
	}
	g.Resume()
	res, err = http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if dials := dialer.dials.Load(); dials != 3 {
		t.Fatalf("expected pool reset after Pause, got %d dials", dials)
	}
}

func TestPoolNegotiatesGzipAndParsesUsage(t *testing.T) {
	var sawGzip atomic.Bool
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			sawGzip.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, `{"id":"chat_1","model":"gpt-4o","usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
		_ = gz.Close()
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	cfg := config.Default()
	cfg.UpstreamURL = up.URL + "/v1"
	g := &Gateway{
		Config:    func() config.Host { return cfg },
		Dialer:    &epochTestDialer{},
		Key:       func() (string, error) { return "upstream-secret", nil },
		Token:     "local-secret",
		TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	proxy := httptest.NewServer(g)
	defer proxy.Close()

	res, err := http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`)))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || !sawGzip.Load() || !strings.Contains(string(body), `"total_tokens":15`) {
		t.Fatalf("gzip negotiation/decompression failed: sawGzip=%v err=%v body=%s", sawGzip.Load(), err, body)
	}
	if stats := g.Statistics(); stats.TotalTokens != 15 {
		t.Fatalf("expected 15 parsed tokens from gunzipped response, got %+v", stats)
	}
}

func TestBurstQueueWaitsAndCompletesWithout503(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"ok"}`)
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	cfg := config.Default()
	cfg.UpstreamURL = up.URL + "/v1"
	cfg.MaxConcurrent = 2
	cfg.QueueTimeout = 3
	g := &Gateway{
		Config:    func() config.Host { return cfg },
		Dialer:    &epochTestDialer{},
		Key:       func() (string, error) { return "upstream-secret", nil },
		Token:     "local-secret",
		TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	proxy := httptest.NewServer(g)
	defer proxy.Close()

	var wg sync.WaitGroup
	statuses := make(chan int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{}`)))
			if err != nil {
				statuses <- 0
				return
			}
			_, _ = io.ReadAll(res.Body)
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	for i := 0; i < 2; i++ {
		<-entered
	}
	time.Sleep(150 * time.Millisecond)
	close(release)
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("expected all queued requests to succeed, got status %d", status)
		}
	}
}
