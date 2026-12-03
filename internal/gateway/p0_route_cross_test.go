package gateway_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/gateway"
	"uart2llm/internal/usage"
)

// Only the transport boundary is replaced: real TCP/TLS httptest providers stand
// in for device sockets. Routing, authentication, observation and storage run as-is.
type routeCrossDialer struct{ allowed map[string]bool }

func (d routeCrossDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !d.allowed[address] {
		return nil, fmt.Errorf("cross test blocked non-fixture destination")
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

type routeCrossFixture struct {
	g      *gateway.Gateway
	server *httptest.Server
	store  *usage.Store
	cfg    config.Host
	calls  [3]atomic.Int32
}

func routeCrossNew(t *testing.T, handler func(int, http.ResponseWriter, *http.Request)) *routeCrossFixture {
	t.Helper()
	f := &routeCrossFixture{cfg: config.Default()}
	certs := x509.NewCertPool()
	allowed := map[string]bool{}
	providers := []config.Provider{}
	mappings := []config.ModelMapping{}
	secrets := &credentials.Memory{}
	for i := 0; i < 3; i++ {
		i := i
		up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				f.calls[i].Add(1)
			}
			handler(i, w, r)
		}))
		t.Cleanup(up.Close)
		certs.AddCert(up.Certificate())
		u, _ := url.Parse(up.URL)
		allowed[u.Host] = true
		protocol := "openai"
		if i == 2 {
			protocol = "anthropic"
		}
		id := fmt.Sprintf("cross-provider-%d", i)
		providers = append(providers, config.Provider{ID: id, DisplayName: id, BaseURL: up.URL + "/v1", Protocol: protocol, CredentialRef: id, Enabled: true, TimeoutSeconds: 3})
		mappings = append(mappings, config.ModelMapping{ID: fmt.Sprintf("cross-mapping-%d", i), SourceProvider: id, SourceModel: "shared-source", DownstreamModel: fmt.Sprintf("cross-public-%d", i), Enabled: true})
		if err := secrets.Set(id, "synthetic-upstream-"+id); err != nil {
			t.Fatal(err)
		}
	}
	f.cfg.Providers, f.cfg.ModelMappings = &providers, &mappings
	f.cfg.MaxConcurrent = 4
	f.cfg.QueueTimeout = 0
	f.cfg.PoolEnabled = false
	f.cfg.HeaderTimeout, f.cfg.IdleTimeout, f.cfg.ConnectTimeout = 3, 3, 3
	var err error
	f.store, err = usage.Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
	})
	f.g = &gateway.Gateway{ConfigSnapshot: func() (config.Host, uint64) { return f.cfg, 93 }, Dialer: routeCrossDialer{allowed}, ProviderKey: secrets.Get, Token: "synthetic-legacy", UsageLedger: f.store, TLSConfig: &tls.Config{RootCAs: certs, MinVersion: tls.VersionTLS12}}
	f.server = httptest.NewServer(f.g)
	t.Cleanup(f.server.Close)
	return f
}

func routeCrossDo(t *testing.T, f *routeCrossFixture, path, body string, headers http.Header) (int, string) {
	t.Helper()
	r, err := http.NewRequest(http.MethodPost, f.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header = headers.Clone()
	r.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func routeCrossDoMethod(t *testing.T, f *routeCrossFixture, method, path string, headers http.Header) (int, string) {
	t.Helper()
	r, err := http.NewRequest(method, f.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header = headers.Clone()
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func routeCrossWait(t *testing.T, f *routeCrossFixture, count int) usage.Page {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		p := f.store.Records(usage.Query{Limit: 100})
		if p.Total == count {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("ledger count=%d want=%d dropped=%d", p.Total, count, p.Status.Dropped)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestP0RouteCrossTLSProtocolsAndProviderIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, path, kind, wire string
		provider               int
		stream                 bool
		tokens                 usage.Tokens
	}{
		{"chat-json", "/v1/chat/completions", "application/json", `{"object":"chat.completion","model":"declared","choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens_details":{"reasoning_tokens":2}}}`, 0, false, usage.Tokens{Input: 9, FreshInput: 6, CacheRead: 3, Output: 4, Reasoning: 2, Total: 13}},
		{"chat-sse", "/v1/chat/completions", "text/event-stream", "data: {\"model\":\"declared\",\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\r\n\r\ndata: [DONE]\r\n\r\n", 1, true, usage.Tokens{Input: 9, FreshInput: 9, Output: 4, Total: 13}},
		{"responses-json", "/v1/responses", "application/json", `{"object":"response","status":"completed","model":"declared","usage":{"input_tokens":9,"output_tokens":4,"total_tokens":13}}`, 1, false, usage.Tokens{Input: 9, FreshInput: 9, Output: 4, Total: 13}},
		{"responses-sse", "/v1/responses", "text/event-stream", "event: response.completed\r\ndata: {\"response\":{\"status\":\"completed\",\r\ndata: \"model\":\"declared\",\"usage\":{\"input_tokens\":9,\"output_tokens\":4}}}\r\n\r\n", 0, true, usage.Tokens{Input: 9, FreshInput: 9, Output: 4, Total: 13}},
		{"anthropic-json", "/anthropic/v1/messages", "application/json", `{"type":"message","model":"declared","usage":{"input_tokens":5,"cache_read_input_tokens":3,"cache_creation_input_tokens":2,"output_tokens":4}}`, 2, false, usage.Tokens{Input: 10, FreshInput: 5, CacheRead: 3, CacheWrite: 2, Output: 4, Total: 14}},
		{"anthropic-sse-alias", "/v1/messages", "text/event-stream", "event: message_start\ndata: {\"message\":{\"model\":\"declared\",\"usage\":{\"input_tokens\":5,\"cache_read_input_tokens\":3,\"cache_creation_input_tokens\":2}}}\n\nevent: message_delta\ndata: {\"usage\":{\"output_tokens\":4}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", 2, true, usage.Tokens{Input: 10, FreshInput: 5, CacheRead: 3, CacheWrite: 2, Output: 4, Total: 14}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := routeCrossNew(t, func(i int, w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(404)
					return
				}
				if i != tc.provider {
					t.Errorf("upstream=%d want=%d", i, tc.provider)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "shared-source" || body["input"] != "synthetic-private-body" {
					t.Errorf("model rewrite/body lost: %v", err)
				}
				if r.URL.RawQuery != "trace=a%2Fb" {
					t.Error("query changed")
				}
				wantPath := "/v1/responses"
				if strings.Contains(tc.path, "messages") {
					wantPath = "/v1/messages"
				} else if strings.Contains(tc.path, "chat") {
					wantPath = "/v1/chat/completions"
				}
				if r.URL.Path != wantPath {
					t.Errorf("upstream path=%s want=%s", r.URL.Path, wantPath)
				}
				key := "synthetic-upstream-" + fmt.Sprintf("cross-provider-%d", i)
				if i == 2 {
					if r.Header.Get("X-Api-Key") != key || r.Header.Get("Authorization") != "" {
						t.Error("Anthropic upstream auth")
					}
				} else if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Api-Key") != "" {
					t.Error("OpenAI upstream auth")
				}
				if r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
					t.Error("private headers leaked")
				}
				w.Header().Set("Content-Type", tc.kind)
				for _, b := range []byte(tc.wire) {
					_, _ = w.Write([]byte{b})
				}
			})
			public := fmt.Sprintf("cross-public-%d", tc.provider)
			status, body := routeCrossDo(t, f, tc.path+"?trace=a%2Fb", fmt.Sprintf(`{"model":%q,"stream":%t,"input":"synthetic-private-body"}`, public, tc.stream), http.Header{"Authorization": {"Bearer synthetic-legacy"}, "X-Api-Key": {"synthetic-legacy"}, "Cookie": {"synthetic-cookie"}, "Proxy-Authorization": {"synthetic-proxy-secret"}})
			if status != 200 || body != tc.wire {
				t.Fatalf("status=%d response bytes unchanged=%v", status, body == tc.wire)
			}
			p := routeCrossWait(t, f, 1)
			rec := p.Items[0]
			if rec.ProviderID != fmt.Sprintf("cross-provider-%d", tc.provider) || rec.MappingID != fmt.Sprintf("cross-mapping-%d", tc.provider) || rec.PublicModel != public || rec.SourceModel != "shared-source" || rec.ResponseModel != "declared" || rec.ClientID != "legacy" || rec.ConfigRevision != 93 || rec.Outcome != "succeeded" || rec.Streaming != tc.stream || rec.Tokens == nil || *rec.Tokens != tc.tokens {
				t.Fatalf("record=%+v tokens=%+v", rec, rec.Tokens)
			}
			for i := range f.calls {
				want := int32(0)
				if i == tc.provider {
					want = 1
				}
				if f.calls[i].Load() != want {
					t.Errorf("provider %d calls=%d want=%d", i, f.calls[i].Load(), want)
				}
			}
			if err := f.store.Flush(); err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(p)
			for _, secret := range []string{"synthetic-legacy", "synthetic-private-body", "synthetic-cookie", "a%2Fb", "synthetic-upstream-"} {
				if strings.Contains(string(b), secret) {
					t.Error("ledger leaked private material")
				}
			}
		})
	}
}

func TestP0RouteCrossAuthenticationOverHTTP(t *testing.T) {
	f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object":"response","status":"completed"}`)
	})
	for _, tc := range []struct {
		name    string
		headers http.Header
		want    int
	}{
		{"both-match", http.Header{"Authorization": {"Bearer synthetic-legacy"}, "X-Api-Key": {"synthetic-legacy"}}, 200},
		{"bad-bearer", http.Header{"Authorization": {"Bearer wrong"}, "X-Api-Key": {"synthetic-legacy"}}, 401},
		{"bad-key", http.Header{"Authorization": {"Bearer synthetic-legacy"}, "X-Api-Key": {"wrong"}}, 401},
		{"duplicate-bearer", http.Header{"Authorization": {"Bearer synthetic-legacy", "Bearer synthetic-legacy"}}, 401},
		{"duplicate-key", http.Header{"X-Api-Key": {"synthetic-legacy", "synthetic-legacy"}}, 401},
		{"empty-key-with-bearer", http.Header{"Authorization": {"Bearer synthetic-legacy"}, "X-Api-Key": {""}}, 401},
		{"key-only", http.Header{"X-Api-Key": {"synthetic-legacy"}}, 200},
		{"none", http.Header{}, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _ := routeCrossDo(t, f, "/v1/responses", `{"model":"cross-public-0"}`, tc.headers)
			if status != tc.want {
				t.Fatalf("status=%d want=%d", status, tc.want)
			}
		})
	}
	if f.calls[0].Load() != 2 {
		t.Fatalf("auth-rejected request reached upstream: calls=%d", f.calls[0].Load())
	}
	routeCrossWait(t, f, 2)
}

func TestP0RouteCrossAuthenticatedMethodRejectionIsSettled(t *testing.T) {
	f := routeCrossNew(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	status, body := routeCrossDoMethod(t, f, http.MethodGet, "/v1/responses", http.Header{"Authorization": {"Bearer synthetic-legacy"}, "X-Api-Key": {"synthetic-legacy"}})
	if status != http.StatusMethodNotAllowed || !strings.Contains(body, "unsupported_method") {
		t.Fatalf("status=%d body=%s", status, body)
	}
	p := routeCrossWait(t, f, 1)
	rec := p.Items[0]
	if rec.Outcome != "rejected" || rec.ErrorCode != "unsupported_method" || rec.Protocol != "responses" || rec.ClientID != "legacy" {
		t.Fatalf("method rejection was not settled: %+v", rec)
	}
}

func TestP0RouteCrossFourSlotsCancelAndNoReplay(t *testing.T) {
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{}, 4)
	client := &http.Client{Timeout: 5 * time.Second}
	for i := 0; i < 4; i++ {
		r, _ := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/v1/responses", strings.NewReader(`{"model":"cross-public-0","stream":true}`))
		r.Header.Set("Authorization", "Bearer synthetic-legacy")
		go func() {
			defer func() { done <- struct{}{} }()
			res, err := client.Do(r)
			if err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
		}()
	}
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("four requests failed to occupy capacity")
		}
	}
	status, _ := routeCrossDo(t, f, "/v1/responses", `{"model":"cross-public-1"}`, http.Header{"Authorization": {"Bearer synthetic-legacy"}})
	if status != 503 || f.g.Active() != 4 || f.calls[1].Load() != 0 {
		t.Fatalf("fifth status=%d active=%d calls1=%d", status, f.g.Active(), f.calls[1].Load())
	}
	cancel()
	for i := 0; i < 4; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("client cancel did not release")
		}
	}
	p := routeCrossWait(t, f, 5)
	sum := f.store.Summary(usage.Query{})
	if sum.Cancelled != 4 || sum.Rejected != 1 || sum.Total != 5 || f.calls[0].Load() != 4 || f.g.Active() != 0 {
		t.Fatalf("summary=%+v calls=%d active=%d", sum, f.calls[0].Load(), f.g.Active())
	}
	ids := map[string]bool{}
	for _, r := range p.Items {
		if ids[r.ID] || r.Tokens != nil {
			t.Fatal("duplicate settlement or fabricated usage")
		}
		ids[r.ID] = true
		if r.Outcome == "cancelled" && (r.PublicModel != "cross-public-0" || r.ProviderID != "cross-provider-0" || r.ErrorCode != "client_cancelled") {
			t.Fatalf("cancel attribution=%+v", r)
		}
	}
	finish()
}

func TestP0RouteCrossTerminalAndMissingUsage(t *testing.T) {
	for _, tc := range []struct {
		name, path, kind, wire, outcome string
		status, provider                int
	}{
		{"responses-missing-usage", "/v1/responses", "application/json", `{"status":"completed"}`, "succeeded", 200, 0},
		{"responses-no-terminal", "/v1/responses", "text/event-stream", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"synthetic\"}\n\n", "unknown", 200, 0},
		{"responses-failed-event", "/v1/responses", "text/event-stream", "event: response.failed\ndata: {\"response\":{\"status\":\"failed\"}}\n\n", "failed", 200, 0},
		{"responses-incomplete", "/v1/responses", "application/json", `{"status":"incomplete"}`, "failed", 200, 1},
		{"chat-no-terminal", "/v1/chat/completions", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"synthetic\"}}]}\n\n", "unknown", 200, 1},
		{"anthropic-error", "/v1/messages", "text/event-stream", "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}\n\n", "failed", 200, 2},
		{"anthropic-no-stop", "/v1/messages", "text/event-stream", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"declared\"}}\n\n", "unknown", 200, 2},
		{"chat-http429", "/v1/chat/completions", "application/json", `{"error":{"message":"synthetic error"}}`, "failed", 429, 0},
		{"anthropic-http503", "/v1/messages", "application/json", `{"type":"error"}`, "failed", 503, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" {
					w.WriteHeader(404)
					return
				}
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", tc.kind)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.wire)
			})
			status, body := routeCrossDo(t, f, tc.path, fmt.Sprintf(`{"model":"cross-public-%d"}`, tc.provider), http.Header{"Authorization": {"Bearer synthetic-legacy"}})
			if status != tc.status || body != tc.wire {
				t.Fatal("upstream error/stream mutated")
			}
			p := routeCrossWait(t, f, 1)
			r := p.Items[0]
			if r.Outcome != tc.outcome || r.Tokens != nil || r.HTTPStatus != tc.status {
				t.Fatalf("record=%+v", r)
			}
			// POST counters exclude the separate bounded OPTIONS discovery path.
			if f.calls[tc.provider].Load() != 1 {
				t.Fatalf("POST replay=%d", f.calls[tc.provider].Load())
			}
		})
	}
}

func TestP0RouteCrossAmbiguousDisconnectIsNeverReplayed(t *testing.T) {
	f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		io.Copy(io.Discard, r.Body)
		// The upstream consumed the entire generation request, then lost the
		// connection before any headers: replay could duplicate paid work.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	status, _ := routeCrossDo(t, f, "/v1/responses", `{"model":"cross-public-0"}`, http.Header{"Authorization": {"Bearer synthetic-legacy"}})
	if status != 502 {
		t.Fatalf("ambiguous disconnect status=%d", status)
	}
	p := routeCrossWait(t, f, 1)
	if f.calls[0].Load() != 1 || f.calls[1].Load() != 0 || p.Items[0].Outcome != "failed" || p.Items[0].ErrorCode != "upstream_transport_error" || p.Items[0].Tokens != nil {
		t.Fatalf("calls=%d,%d record=%+v", f.calls[0].Load(), f.calls[1].Load(), p.Items[0])
	}
}

func TestP0RouteCrossSnapshotIdentitySurvivesConcurrentConfigChange(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()
	f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		io.Copy(io.Discard, r.Body)
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"completed","model":"old-response"}`)
	})
	type snapshot struct {
		host     config.Host
		revision uint64
	}
	var current atomic.Pointer[snapshot]
	current.Store(&snapshot{f.cfg, 101})
	f.g.ConfigSnapshot = func() (config.Host, uint64) { s := current.Load(); return s.host, s.revision }
	done := make(chan error, 1)
	go func() {
		r, _ := http.NewRequest("POST", f.server.URL+"/v1/responses", strings.NewReader(`{"model":"cross-public-0"}`))
		r.Header.Set("Authorization", "Bearer synthetic-legacy")
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
		if err == nil {
			_, err = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not entered")
	}
	changed := f.cfg
	changed.Providers = &[]config.Provider{}
	changed.ModelMappings = &[]config.ModelMapping{}
	current.Store(&snapshot{changed, 102})
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p := routeCrossWait(t, f, 1)
	r := p.Items[0]
	if r.ConfigRevision != 101 || r.ProviderID != "cross-provider-0" || r.MappingID != "cross-mapping-0" || r.PublicModel != "cross-public-0" || r.SourceModel != "shared-source" || r.ResponseModel != "old-response" {
		t.Fatalf("in-flight request reattributed: %+v", r)
	}
	for _, model := range []string{"cross-public-0", "deleted-model"} {
		status, _ := routeCrossDo(t, f, "/v1/responses", fmt.Sprintf(`{"model":%q}`, model), http.Header{"Authorization": {"Bearer synthetic-legacy"}})
		if status != 404 {
			t.Fatalf("empty authoritative catalog model=%s status=%d", model, status)
		}
	}
	if f.calls[0].Load() != 1 {
		t.Fatal("removed model fell back to upstream")
	}
}

func TestP0RouteCrossCancellationAfterDeliveredTerminalKeepsSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, path, wire string
		provider         int
	}{
		{"chat", "/v1/chat/completions", "data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n", 0},
		{"responses", "/v1/responses", "event: response.completed\ndata: {\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\n", 1},
		{"anthropic", "/v1/messages", "event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			var once sync.Once
			finish := func() { once.Do(func() { close(release) }) }
			defer finish()
			f := routeCrossNew(t, func(_ int, w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" {
					w.WriteHeader(404)
					return
				}
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.wire)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-release:
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, _ := http.NewRequestWithContext(ctx, "POST", f.server.URL+tc.path, strings.NewReader(fmt.Sprintf(`{"model":"cross-public-%d","stream":true}`, tc.provider)))
			r.Header.Set("Authorization", "Bearer synthetic-legacy")
			res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
			if err != nil {
				t.Fatal(err)
			}
			b := make([]byte, len(tc.wire))
			if _, err = io.ReadFull(res.Body, b); err != nil || string(b) != tc.wire {
				t.Fatal("terminal not delivered", err)
			}
			cancel()
			res.Body.Close()
			p := routeCrossWait(t, f, 1)
			rec := p.Items[0]
			if rec.Outcome != "succeeded" || rec.Tokens == nil || rec.Tokens.Total != 3 {
				t.Fatalf("delivered terminal was overwritten by cancel: %+v tokens=%+v", rec, rec.Tokens)
			}
			if f.calls[tc.provider].Load() != 1 {
				t.Fatal("request replayed")
			}
			finish()
		})
	}
}
