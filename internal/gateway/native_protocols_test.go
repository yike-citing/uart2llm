package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
)

func nativeGateway(t *testing.T, handler http.Handler, configure func(*config.Host)) (*Gateway, *httptest.Server) {
	t.Helper()
	up := httptest.NewTLSServer(handler)
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	cfg := config.Default()
	cfg.OpenAIUnified = false
	cfg.ResponsesEnabled, cfg.ResponsesURL, cfg.ResponsesKeySource = true, up.URL+"/v1", "dedicated"
	cfg.AnthropicEnabled, cfg.AnthropicURL, cfg.AnthropicKeySource = true, up.URL+"/anthropic/v1", "dedicated"
	cfg.MaxConcurrent = 4
	cfg.QueueTimeout = 0
	cfg.PoolEnabled = false
	if configure != nil {
		configure(&cfg)
	}
	g := &Gateway{
		Config: func() config.Host { return cfg }, Dialer: &testDial{}, Token: "local-secret",
		Key:          func() (string, error) { return "shared-secret", nil },
		ResponsesKey: func() (string, error) { return "responses-secret", nil },
		AnthropicKey: func() (string, error) { return "anthropic-secret", nil },
		TLSConfig:    &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	proxy := httptest.NewServer(g)
	t.Cleanup(up.Close)
	t.Cleanup(proxy.Close)
	return g, proxy
}

func TestResponsesExactJoinHeadersQueryAndBody(t *testing.T) {
	wantBody := []byte(`{"model":"test","unknown":{"preserve":true}}`)
	_, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/v1/responses" || r.URL.RawQuery != "trace=a%2Fb" {
			t.Errorf("target changed: %s %s?%s", r.Method, r.URL.EscapedPath(), r.URL.RawQuery)
		}
		if !bytes.Equal(body, wantBody) {
			t.Error("request body changed")
		}
		if r.Header.Get("Authorization") != "Bearer responses-secret" || r.Header.Get("x-api-key") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials were not sanitized")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp","object":"response","status":"completed","model":"test","usage":{"input_tokens":9,"output_tokens":4,"total_tokens":13,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}`)
	}), nil)
	r := request(http.MethodPost, proxy.URL+"/v1/responses?trace=a%2Fb", bytes.NewReader(wantBody))
	r.Header.Set("x-api-key", "local-secret")
	r.Header.Set("Cookie", "session=must-not-leak")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Contains(body, []byte(`"status":"completed"`)) {
		t.Fatal("response changed", err)
	}
}

func TestAnthropicAliasDualAuthAndNativeError(t *testing.T) {
	_, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/v1/messages" || r.URL.RawQuery != "beta=yes" {
			t.Error("Anthropic URL changed", r.URL.String())
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "anthropic-secret" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Error("Anthropic headers changed or leaked")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"native"}}`)
	}), nil)
	r := request(http.MethodPost, proxy.URL+"/v1/messages?beta=yes", strings.NewReader(`{"model":"test"}`))
	r.Header.Set("x-api-key", "local-secret")
	r.Header.Set("anthropic-version", "2023-06-01")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusTooManyRequests || !bytes.Contains(body, []byte(`"rate_limit_error"`)) {
		t.Fatalf("native error changed: %d %s", res.StatusCode, body)
	}
}

func TestLegacyAnthropicBaseURLKeepsExactNamespace(t *testing.T) {
	for _, tc := range []struct {
		name, base, prefix string
	}{
		{"root", "", ""},
		{"unversioned-prefix", "/anthropic-api", "/anthropic-api"},
		{"explicit-version", "/v1", "/v1"},
		{"versioned-prefix", "/anthropic/v1", "/anthropic/v1"},
		{"escaped-prefix", "/api%2Fedge", "/api%2Fedge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wantPath string
			_, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.EscapedPath(); got != wantPath {
					t.Errorf("forwarded path = %q, want %q", got, wantPath)
				}
				if r.Header.Get("x-api-key") != "anthropic-secret" {
					t.Error("Anthropic credential missing")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}), func(cfg *config.Host) {
				cfg.AnthropicURL = cfg.AnthropicURL[:strings.Index(cfg.AnthropicURL, "/anthropic/v1")] + tc.base
			})
			for _, endpoint := range []struct{ method, incoming, suffix string }{
				{http.MethodPost, "/v1/messages", "/messages"},
				{http.MethodPost, "/anthropic/v1/messages/count_tokens", "/messages/count_tokens"},
				{http.MethodGet, "/anthropic/v1/models", "/models"},
				{http.MethodGet, "/anthropic/v1/models/model%3Aone", "/models/model%3Aone"},
			} {
				wantPath = tc.prefix + endpoint.suffix
				res, err := http.DefaultClient.Do(request(endpoint.method, proxy.URL+endpoint.incoming, nil))
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK {
					t.Errorf("%s %s returned %d", endpoint.method, endpoint.incoming, res.StatusCode)
				}
			}
		})
	}
}

func TestAnthropicRejectsConflictingLocalCredentials(t *testing.T) {
	var calls atomic.Int32
	_, proxy := nativeGateway(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }), nil)
	r := request(http.MethodPost, proxy.URL+"/anthropic/v1/messages", nil)
	r.Header.Set("x-api-key", "different")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusUnauthorized || calls.Load() != 0 || !bytes.Contains(body, []byte(`"type":"authentication_error"`)) {
		t.Fatalf("conflicting auth accepted: %d %s", res.StatusCode, body)
	}
}

func TestNativeMethodPathAllowlistAndEscapedID(t *testing.T) {
	var calls atomic.Int32
	_, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.EscapedPath() != "/v1/responses/resp%3Aorg" {
			t.Error("escaped response ID changed", r.URL.EscapedPath())
		}
		io.WriteString(w, `{}`)
	}), nil)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/v1/responses", 405},
		{http.MethodPost, "/v1/responses/id/input_items", 405},
		{http.MethodGet, "/v1/responses/id/unknown", 404},
		{http.MethodGet, "/v1/messages", 405},
		{http.MethodPost, "/anthropic/v1/models", 405},
		{http.MethodGet, "/anthropic/v1/files/id/content/extra", 404},
	} {
		res, err := http.DefaultClient.Do(request(tc.method, proxy.URL+tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Errorf("%s %s: got %d", tc.method, tc.path, res.StatusCode)
		}
	}
	res, err := http.DefaultClient.Do(request(http.MethodGet, proxy.URL+"/v1/responses/resp%3Aorg", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("escaped ID not forwarded once: status=%d calls=%d", res.StatusCode, calls.Load())
	}
}

func TestNativeProtocolsDefaultDisabled(t *testing.T) {
	var calls atomic.Int32
	_, proxy := nativeGateway(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }), func(cfg *config.Host) {
		cfg.ResponsesEnabled = false
		cfg.AnthropicEnabled = false
	})
	for _, path := range []string{"/v1/responses", "/anthropic/v1/messages"} {
		res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("disabled %s returned %d", path, res.StatusCode)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("disabled protocol reached upstream")
	}
}

func TestResponsesHTTPErrorDoesNotRequireTerminalMetadata(t *testing.T) {
	g, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"native"}}`)
	}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{}`)).WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	cancel()
	res.Body.Close()
	deadline := time.Now().Add(time.Second)
	for g.Statistics().Protocols["responses"].Completed == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	p := g.Statistics().Protocols["responses"]
	if res.StatusCode != http.StatusUnauthorized || p.Failed != 1 || p.OutcomeUnknown != 0 || p.TerminalUnobserved != 0 {
		t.Fatalf("HTTP error misclassified: status=%d stats=%+v", res.StatusCode, p)
	}
}

func TestResponsesClientCloseAfterDeliveredTerminalIsSuccessful(t *testing.T) {
	terminal := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":1,\"total_tokens\":3}}}\n\n"
	g, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, terminal)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{}`)).WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(terminal))
	if _, err = io.ReadFull(res.Body, got); err != nil || string(got) != terminal {
		t.Fatalf("terminal delivery failed: %v", err)
	}
	cancel()
	res.Body.Close()
	waitProtocolCompleted(t, g, ProtocolResponses)
	p := g.Statistics().Protocols["responses"]
	if p.Succeeded != 1 || p.Cancelled != 0 || p.Failed != 0 || p.OutcomeUnknown != 0 {
		t.Fatalf("post-terminal client close misclassified: %+v", p)
	}
}

func TestResponsesClientCloseBeforeTerminalIsCancelled(t *testing.T) {
	partial := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\"}}\n\n"
	g, proxy := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, partial)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{}`)).WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(partial))
	if _, err = io.ReadFull(res.Body, got); err != nil {
		t.Fatal(err)
	}
	cancel()
	res.Body.Close()
	waitProtocolCompleted(t, g, ProtocolResponses)
	p := g.Statistics().Protocols["responses"]
	if p.Succeeded != 0 || p.Cancelled != 1 || p.Failed != 1 || p.OutcomeUnknown != 0 {
		t.Fatalf("pre-terminal client close misclassified: %+v", p)
	}
}

func waitProtocolCompleted(t *testing.T, g *Gateway, protocol Protocol) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for g.Statistics().Protocols[string(protocol)].Completed == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if g.Statistics().Protocols[string(protocol)].Completed == 0 {
		t.Fatal("gateway did not finish observation")
	}
}

func TestLocalGenerationRejectionsDoNotReportUsageMissing(t *testing.T) {
	for _, tc := range []struct {
		name         string
		setup        func(*Gateway)
		wantRejected uint64
	}{
		{"paused", func(g *Gateway) { g.SetUserPaused(true) }, 1},
		{"missing-key", func(g *Gateway) { g.ResponsesKey = func() (string, error) { return "", nil } }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g, proxy := nativeGateway(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }), nil)
			tc.setup(g)
			res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{}`)))
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			waitProtocolCompleted(t, g, ProtocolResponses)
			p := g.Statistics().Protocols["responses"]
			if calls.Load() != 0 || p.Requests != 1 || p.Completed != 1 || p.Generations != 0 || p.UsageReported != 0 || p.UsageMissing != 0 || p.Rejected != tc.wantRejected {
				t.Fatalf("local rejection inflated generation usage: %+v calls=%d", p, calls.Load())
			}
		})
	}
}
