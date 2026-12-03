package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"uart2llm/internal/config"
)

func providerFixtureConfig() config.Host {
	h := config.Default()
	providers := []config.Provider{{ID: "fast", DisplayName: "Fast", BaseURL: "https://fast.example/v1", CredentialRef: "upstream-key", Enabled: true, TimeoutSeconds: 30}}
	mappings := []config.ModelMapping{{SourceProvider: "fast", SourceModel: "source-model", DownstreamModel: "public-model", Enabled: true, Order: 1}}
	h.Providers, h.ModelMappings = &providers, &mappings
	return h
}

func TestProviderRouteRewritesModelWithoutReplay(t *testing.T) {
	h := providerFixtureConfig()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"public-model","messages":[]}`))
	g := &Gateway{}
	p, source, ok, _ := g.providerRoute(h, route{protocol: ProtocolChat, generation: true}, r)
	if !ok || p.ID != "fast" || source != "source-model" {
		t.Fatalf("route = %#v %q %v", p, source, ok)
	}
	if err := rewriteModelBody(r, source); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(b), `"model":"source-model"`) {
		t.Fatalf("rewritten body %s", b)
	}
}

func TestProviderRouteMissingModel(t *testing.T) {
	h := providerFixtureConfig()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"unknown","messages":[]}`))
	_, _, ok, _ := (&Gateway{}).providerRoute(h, route{protocol: ProtocolChat, generation: true}, r)
	if !ok {
		t.Fatal("configured mappings must enforce model matching")
	}
}

func TestRewriteModelBodyPreservesUnknownFieldsAndLargeNumbers(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"public","seed":9007199254740993,"extra":{"keep":true}}`))
	if err := rewriteModelBody(r, "source"); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(b), `"seed":9007199254740993`) || !strings.Contains(string(b), `"extra":{"keep":true}`) || !strings.Contains(string(b), `"model":"source"`) {
		t.Fatalf("rewrite lost JSON fidelity: %s", b)
	}
}

func TestRequestModelRejectsOversizedBody(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(strings.Repeat("x", 2<<20+1)))
	_, err := requestModel(r)
	if !errors.Is(err, errRequestBodyTooLarge) {
		t.Fatalf("oversized body error=%v", err)
	}
}

func TestNamedProviderIgnoresLegacyDiscoveryAlternate(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("named provider inherited legacy alternate path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	cfg := providerFixtureConfig()
	providers := *cfg.Providers
	providers[0].BaseURL = upstream.URL + "/v1"
	cfg.Providers = &providers
	g := &Gateway{Config: func() config.Host { return cfg }, Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "provider-key", nil }, Token: "local", TLSConfig: &tls.Config{RootCAs: roots}}
	// Seed a legacy alternate route for the global OpenAI identity. Named
	// provider requests must never consult or mutate this cache.
	g.discovery.identity = discoveryIdentity(cfg, "provider-key", 0)
	g.discovery.alternate = map[Protocol]bool{ProtocolChat: true}
	g.discovery.expires = time.Now().Add(time.Hour)
	beforeIdentity, beforeAlternate := g.discovery.identity, g.discovery.alternate[ProtocolChat]
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	req, _ := http.NewRequest("POST", proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"public-model"}`))
	req.Header.Set("Authorization", "Bearer local")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	if g.discovery.identity != beforeIdentity || g.discovery.alternate[ProtocolChat] != beforeAlternate {
		t.Fatal("named provider request contaminated legacy discovery cache")
	}
}

func TestProviderProtocolFiltersNativeRoutesAndExplicitEmptyCatalog(t *testing.T) {
	providers := []config.Provider{
		{ID: "oa", DisplayName: "OpenAI", BaseURL: "https://oa.example/v1", CredentialRef: "oa-key", Enabled: true, Protocol: "openai"},
		{ID: "anth", DisplayName: "Anthropic", BaseURL: "https://anth.example/v1", CredentialRef: "anth-key", Enabled: true, Protocol: "anthropic"},
	}
	mappings := []config.ModelMapping{{SourceProvider: "oa", SourceModel: "same", DownstreamModel: "oa/same", Enabled: true}, {SourceProvider: "anth", SourceModel: "same", DownstreamModel: "anth/same", Enabled: true}}
	if p, _, ok := config.FindModelMappingForProtocol(providers, mappings, "anth/same", "openai"); ok || p.ID != "" {
		t.Fatalf("anthropic mapping crossed into OpenAI route: %#v %v", p, ok)
	}
	if p, _, ok := config.FindModelMappingForProtocol(providers, mappings, "anth/same", "anthropic"); !ok || p.ID != "anth" {
		t.Fatalf("native Anthropic mapping not selected: %#v %v", p, ok)
	}
	h := config.Default()
	h.Providers, h.ModelMappings = &providers, &[]config.ModelMapping{}
	if mappedModelsAvailable(h, ProtocolChat, "/v1/models") != true {
		t.Fatal("explicit empty catalog must remain authoritative")
	}
	if _, _, mapped, _ := (&Gateway{}).providerRoute(h, route{protocol: ProtocolChat, generation: true}, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"same"}`))); !mapped {
		t.Fatal("explicit empty catalog must reject unmapped generation")
	}
}

func TestAnthropicCatalogUsesNativeHeadersAndPagination(t *testing.T) {
	var calls int
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("x-api-key") != "anth-secret" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("Authorization") != "" {
			t.Errorf("invalid Anthropic headers: %#v", r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			if r.URL.Query().Get("after_id") != "" {
				t.Errorf("first page had cursor %q", r.URL.Query().Get("after_id"))
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-a"}],"has_more":true,"last_id":"cursor-a"}`))
			return
		}
		if r.URL.Query().Get("after_id") != "cursor-a" {
			t.Errorf("second page cursor %q", r.URL.Query().Get("after_id"))
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-b"}],"has_more":false,"last_id":"cursor-b"}`))
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	g := &Gateway{Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "anth-secret", nil }, TLSConfig: &tls.Config{RootCAs: roots}}
	provider := config.Provider{ID: "anth", DisplayName: "Anthropic", BaseURL: upstream.URL, CredentialRef: "anth-key", Enabled: true, Protocol: "anthropic", TimeoutSeconds: 30}
	cfg := config.Default()
	models, path, err := g.FetchProviderModels(context.Background(), cfg, provider)
	if err != nil || path != "/v1/models" || strings.Join(models, ",") != "claude-a,claude-b" || calls != 2 {
		t.Fatalf("Anthropic catalog models=%v path=%q calls=%d err=%v", models, path, calls, err)
	}
}

func TestAnthropicCatalogUsesSameVersionedBaseAsForwarding(t *testing.T) {
	for _, tc := range []struct{ name, base, prefix string }{
		{"root", "", "/v1"},
		{"prefix", "/anthropic", "/anthropic/v1"},
		{"explicit-version", "/v1", "/v1"},
		{"escaped-prefix", "/api%2Fedge", "/api%2Fedge/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.EscapedPath() != tc.prefix+"/models" || r.URL.Query().Get("limit") != "100" {
					t.Errorf("catalog request = %s", r.URL.String())
				}
				if calls == 1 {
					if r.URL.Query().Get("after_id") != "" {
						t.Errorf("first page cursor = %q", r.URL.Query().Get("after_id"))
					}
					_, _ = io.WriteString(w, `{"data":[{"id":"claude-one"}],"has_more":true,"last_id":"claude-one"}`)
				} else {
					if r.URL.Query().Get("after_id") != "claude-one" {
						t.Errorf("next page cursor = %q", r.URL.Query().Get("after_id"))
					}
					_, _ = io.WriteString(w, `{"data":[{"id":"claude-two"}],"has_more":false}`)
				}
			}))
			defer upstream.Close()
			roots := x509.NewCertPool()
			roots.AddCert(upstream.Certificate())
			g := &Gateway{Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "secret", nil }, TLSConfig: &tls.Config{RootCAs: roots}}
			provider := config.Provider{ID: "anth", BaseURL: upstream.URL + tc.base, CredentialRef: "key", Protocol: "anthropic", TimeoutSeconds: 30}
			models, path, err := g.FetchProviderModels(context.Background(), config.Default(), provider)
			if err != nil || path != strings.ReplaceAll(tc.prefix, "%2F", "/")+"/models" || strings.Join(models, ",") != "claude-one,claude-two" || calls != 2 {
				t.Fatalf("catalog models=%v path=%q calls=%d err=%v", models, path, calls, err)
			}
		})
	}
}

func TestNamedAnthropicProviderForwardsVersionedRoutes(t *testing.T) {
	for _, tc := range []struct{ name, base, prefix string }{
		{"root", "", "/v1"},
		{"prefix", "/anthropic", "/anthropic/v1"},
		{"explicit-version", "/v1", "/v1"},
		{"versioned-prefix", "/anthropic/v1", "/anthropic/v1"},
		{"escaped-prefix", "/api%2Fedge", "/api%2Fedge/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wantPath string
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != wantPath {
					t.Errorf("forwarded path = %q, want %q", r.URL.EscapedPath(), wantPath)
				}
				if r.Header.Get("x-api-key") != "provider-secret" || r.Header.Get("Authorization") != "" {
					t.Error("named provider credentials incorrect")
				}
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), `"model":"source"`) {
					t.Errorf("upstream model not selected: %s", body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}))
			defer upstream.Close()
			roots := x509.NewCertPool()
			roots.AddCert(upstream.Certificate())
			providers := []config.Provider{{ID: "anth", BaseURL: upstream.URL + tc.base, CredentialRef: "anth-key", Protocol: "anthropic", Enabled: true}}
			mappings := []config.ModelMapping{{SourceProvider: "anth", SourceModel: "source", DownstreamModel: "public", Enabled: true}}
			cfg := config.Default()
			cfg.Providers, cfg.ModelMappings = &providers, &mappings
			g := &Gateway{Config: func() config.Host { return cfg }, Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "provider-secret", nil }, Token: "local", TLSConfig: &tls.Config{RootCAs: roots}}
			proxy := httptest.NewServer(g)
			defer proxy.Close()
			for _, endpoint := range []struct{ incoming, suffix string }{
				{"/v1/messages", "/messages"},
				{"/anthropic/v1/messages/count_tokens", "/messages/count_tokens"},
			} {
				wantPath = tc.prefix + endpoint.suffix
				req, _ := http.NewRequest(http.MethodPost, proxy.URL+endpoint.incoming, strings.NewReader(`{"model":"public"}`))
				req.Header.Set("Authorization", "Bearer local")
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK {
					t.Errorf("%s returned %d", endpoint.incoming, res.StatusCode)
				}
			}
		})
	}
}

func TestNamedProviderDiscoveryKeepsResponsesSuffix(t *testing.T) {
	selected := route{protocol: ProtocolResponses, upstream: "/responses/compact"}
	got, raw := providerDiscoveredPath("/proxy/v1/responses", httptest.NewRequest("POST", "/v1/responses/compact", nil).URL, selected)
	if got != "/proxy/v1/responses/compact" || raw != "" {
		t.Fatalf("discovered path = %q raw=%q", got, raw)
	}
	selected.upstream = "/responses/input_tokens"
	got, _ = providerDiscoveredPath("/proxy/v1/responses", nil, selected)
	if got != "/proxy/v1/responses/input_tokens" {
		t.Fatalf("input_tokens path = %q", got)
	}
}

func TestProviderDiscoveryIdentityIncludesHeadersAndRevision(t *testing.T) {
	p := config.Provider{ID: "p", BaseURL: "https://example.test/v1", Headers: map[string]string{"X-Router": "a"}}
	first := providerDiscoveryIdentity(p, "secret", 1)
	p.Headers["X-Router"] = "b"
	if providerDiscoveryIdentity(p, "secret", 1) == first {
		t.Fatal("header changes must invalidate named discovery")
	}
	if providerDiscoveryIdentity(p, "secret", 2) == providerDiscoveryIdentity(p, "secret", 1) {
		t.Fatal("revision changes must invalidate named discovery")
	}
}

func TestProviderDiscoveryPreemptionCoalescesCloseBarrier(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	g := &Gateway{}
	g.providerDiscovery.entries = map[[32]byte]*providerDiscoveryEntry{{1}: {
		identity: [32]byte{1}, probing: true, cancel: cancel, done: done,
	}}
	first := g.preemptProviderDiscovery()
	second := g.preemptProviderDiscovery()
	if first == nil || first != second {
		t.Fatal("concurrent preemption must share one close barrier")
	}
	close(done)
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("preemption barrier did not close")
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("probe context was not canceled")
	}
}

func TestNamedProvidersUseIsolatedTLSCredentialsAndCachedPaths(t *testing.T) {
	var gotOne, gotTwo bool
	one := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer one-secret" {
			t.Errorf("provider one route/auth: %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		gotOne = true
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"one","choices":[]}`)
	}))
	defer one.Close()
	two := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer two-secret" {
			t.Errorf("provider two route/auth: %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		gotTwo = true
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"two","choices":[]}`)
	}))
	defer two.Close()
	roots := x509.NewCertPool()
	roots.AddCert(one.Certificate())
	roots.AddCert(two.Certificate())
	providers := []config.Provider{
		{ID: "one", DisplayName: "One", BaseURL: one.URL + "/v1", CredentialRef: "one-key", Enabled: true},
		{ID: "two", DisplayName: "Two", BaseURL: two.URL, CredentialRef: "two-key", Enabled: true},
	}
	mappings := []config.ModelMapping{{SourceProvider: "one", SourceModel: "same", DownstreamModel: "one-public", Enabled: true}, {SourceProvider: "two", SourceModel: "same", DownstreamModel: "two-public", Enabled: true}}
	cfg := config.Default()
	cfg.Providers, cfg.ModelMappings = &providers, &mappings
	keys := map[string]string{"one-key": "one-secret", "two-key": "two-secret"}
	g := &Gateway{Config: func() config.Host { return cfg }, Dialer: &testDial{}, ProviderKey: func(ref string) (string, error) { return keys[ref], nil }, Token: "local", TLSConfig: &tls.Config{RootCAs: roots}}
	g.providerDiscovery.entries = map[[32]byte]*providerDiscoveryEntry{}
	for _, item := range providers {
		key := keys[item.CredentialRef]
		path := "/v1/chat/completions"
		if item.ID == "two" {
			path = "/chat/completions"
		}
		id := providerDiscoveryIdentity(item, key, 0)
		g.providerDiscovery.entries[id] = &providerDiscoveryEntry{identity: id, provider: item.ID, expires: time.Now().Add(time.Hour), paths: map[Protocol]string{ProtocolChat: path}}
	}
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	for _, model := range []string{"one-public", "two-public"} {
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"`+model+`"}`))
		req.Header.Set("Authorization", "Bearer local")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("model %s status=%d", model, res.StatusCode)
		}
	}
	if !gotOne || !gotTwo {
		t.Fatalf("isolated providers were not both reached: one=%v two=%v", gotOne, gotTwo)
	}
}

func TestNamedProviderFailureDoesNotReplayGeneration(t *testing.T) {
	var posts int
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	providers := []config.Provider{{ID: "one", DisplayName: "One", BaseURL: upstream.URL + "/v1", CredentialRef: "one-key", Enabled: true}}
	mappings := []config.ModelMapping{{SourceProvider: "one", SourceModel: "same", DownstreamModel: "public", Enabled: true}}
	cfg := config.Default()
	cfg.Providers, cfg.ModelMappings = &providers, &mappings
	g := &Gateway{Config: func() config.Host { return cfg }, Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "secret", nil }, Token: "local", TLSConfig: &tls.Config{RootCAs: roots}}
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"public"}`))
	req.Header.Set("Authorization", "Bearer local")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if posts != 1 {
		t.Fatalf("generation was replayed: posts=%d", posts)
	}
}

func TestMappedEmptyAndDisabledModelsRejectHTTP(t *testing.T) {
	for _, mappings := range [][]config.ModelMapping{{}, {{SourceProvider: "p", SourceModel: "same", DownstreamModel: "public", Enabled: false}}} {
		providers := []config.Provider{{ID: "p", DisplayName: "Provider", BaseURL: "https://example.test/v1", CredentialRef: "key", Enabled: true}}
		cfg := config.Default()
		cfg.Providers, cfg.ModelMappings = &providers, &mappings
		g := &Gateway{Config: func() config.Host { return cfg }, Token: "local", ProviderKey: func(string) (string, error) { return "secret", nil }}
		proxy := httptest.NewServer(g)
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"public"}`))
		req.Header.Set("Authorization", "Bearer local")
		res, err := http.DefaultClient.Do(req)
		proxy.Close()
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("mappings=%v status=%d", mappings, res.StatusCode)
		}
	}
}

func TestNamedProviderSSEBytesRemainUnchanged(t *testing.T) {
	const wire = "event: weird\ndata: {\"unknown\":true}\n\nevent: done\ndata: [DONE]\n\n"
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, wire)
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	providers := []config.Provider{{ID: "p", DisplayName: "Provider", BaseURL: upstream.URL + "/v1", CredentialRef: "key", Enabled: true}}
	mappings := []config.ModelMapping{{SourceProvider: "p", SourceModel: "same", DownstreamModel: "public", Enabled: true}}
	cfg := config.Default()
	cfg.Providers, cfg.ModelMappings = &providers, &mappings
	g := &Gateway{Config: func() config.Host { return cfg }, Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "secret", nil }, Token: "local", TLSConfig: &tls.Config{RootCAs: roots}}
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"public","stream":true}`))
	req.Header.Set("Authorization", "Bearer local")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(res.Body)
	res.Body.Close()
	if readErr != nil || string(body) != wire {
		t.Fatalf("SSE bytes changed: err=%v body=%q", readErr, body)
	}
}

func TestAnthropicCatalogFailureAndCursorLoopDiscardPartial(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{name: "failure", h: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("after_id") == "" {
				io.WriteString(w, `{"data":[{"id":"partial"}],"has_more":true,"last_id":"cursor"}`)
				return
			}
			w.WriteHeader(http.StatusBadGateway)
		}},
		{name: "cursor-loop", h: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"partial"}],"has_more":true,"last_id":"same"}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewTLSServer(tc.h)
			defer upstream.Close()
			roots := x509.NewCertPool()
			roots.AddCert(upstream.Certificate())
			g := &Gateway{Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "secret", nil }, TLSConfig: &tls.Config{RootCAs: roots}}
			provider := config.Provider{ID: "anth", DisplayName: "Anthropic", BaseURL: upstream.URL, CredentialRef: "key", Enabled: true, Protocol: "anthropic"}
			models, _, err := g.FetchProviderModels(context.Background(), config.Default(), provider)
			if err == nil || models != nil {
				t.Fatalf("partial catalog committed: models=%v err=%v", models, err)
			}
		})
	}
}

func TestProviderDiscoveryReplacesRemovedProvidersWithinBound(t *testing.T) {
	newProvider := config.Provider{ID: "new", DisplayName: "New", BaseURL: "https://new.example/v1", CredentialRef: "new-key", Enabled: true}
	providers := []config.Provider{newProvider}
	cfg := config.Default()
	cfg.Providers = &providers
	g := &Gateway{Config: func() config.Host { return cfg }, ProviderKey: func(string) (string, error) { return "secret", nil }, discoveryRoundWait: 10 * time.Millisecond}
	g.providerDiscovery.entries = map[[32]byte]*providerDiscoveryEntry{}
	for i := 0; i < 8; i++ {
		id := [32]byte{byte(i + 1)}
		g.providerDiscovery.entries[id] = &providerDiscoveryEntry{identity: id, provider: "removed", expires: time.Now().Add(time.Hour), paths: map[Protocol]string{}}
	}
	g.scheduleProviderDiscovery(context.Background(), cfg, newProvider, "secret", 1)
	g.providerDiscovery.mu.Lock()
	defer g.providerDiscovery.mu.Unlock()
	if len(g.providerDiscovery.entries) != 1 {
		t.Fatalf("stale provider entries were retained: %d", len(g.providerDiscovery.entries))
	}
	if g.providerDiscovery.byProvider["new"] == ([32]byte{}) {
		t.Fatal("new provider discovery task was not installed")
	}
}

func TestOpenAICatalogRootURLFallsBackFromHTMLToV1Models(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<!doctype html><html><body>SPA</body></html>")
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-4.1"},{"id":"deepseek-chat"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	g := &Gateway{Dialer: &testDial{}, ProviderKey: func(string) (string, error) { return "secret", nil }, TLSConfig: &tls.Config{RootCAs: roots}}
	provider := config.Provider{ID: "newapi", DisplayName: "NewAPI", BaseURL: upstream.URL, CredentialRef: "key", Enabled: true, Protocol: "openai", TimeoutSeconds: 30}
	models, selectedPath, err := g.FetchProviderModels(context.Background(), config.Default(), provider)
	if err != nil || selectedPath != "/v1/models" || strings.Join(models, ",") != "deepseek-chat,gpt-4.1" {
		t.Fatalf("catalog fallback models=%v path=%q err=%v", models, selectedPath, err)
	}
}
