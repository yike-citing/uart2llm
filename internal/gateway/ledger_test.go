package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
	usageledger "uart2llm/internal/usage"
)

func ledgerAllQuery() usageledger.Query {
	return usageledger.Query{End: time.Now().Add(time.Second)}
}

func ledgerStore(t *testing.T, g *Gateway) *usageledger.Store {
	t.Helper()
	s, err := usageledger.Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	g.UsageLedger = s
	return s
}

func bindingResolver(token string) (string, bool) {
	switch token {
	case "codex-local-secret", "codex-other-secret":
		return "codex", true
	case "claude-local-secret":
		return "claude", true
	}
	return "", false
}

func TestClientAuthenticationRequiresConsistentCredentials(t *testing.T) {
	for _, protocol := range []Protocol{ProtocolChat, ProtocolResponses, ProtocolAnthropic} {
		for _, tc := range []struct {
			name, bearer, key, client string
		}{
			{"legacy-bearer", "Bearer local-secret", "", "legacy"},
			{"legacy-key", "", "local-secret", "legacy"},
			{"legacy-both", "Bearer local-secret", "local-secret", "legacy"},
			{"codex-bearer", "Bearer codex-local-secret", "", "codex"},
			{"claude-key", "", "claude-local-secret", "claude"},
			{"binding-both", "Bearer codex-local-secret", "codex-local-secret", "codex"},
			{"invalid-key", "Bearer codex-local-secret", "invalid", ""},
			{"invalid-bearer", "Bearer invalid", "claude-local-secret", ""},
			{"mixed-clients", "Bearer codex-local-secret", "claude-local-secret", ""},
			{"same-client-different-token", "Bearer codex-local-secret", "codex-other-secret", ""},
			{"legacy-and-binding", "Bearer local-secret", "codex-local-secret", ""},
			{"malformed-bearer", "Basic local-secret", "local-secret", ""},
			{"empty-bearer", "Bearer ", "local-secret", ""},
			{"no-credentials", "", "", ""},
		} {
			t.Run(string(protocol)+"/"+tc.name, func(t *testing.T) {
				g := &Gateway{Token: "local-secret", ResolveClientToken: bindingResolver}
				r := httptest.NewRequest("GET", "/v1/models", nil)
				if tc.bearer != "" {
					r.Header.Set("Authorization", tc.bearer)
				}
				if tc.key != "" {
					r.Header.Set("x-api-key", tc.key)
				}
				id, ok := g.resolveLocalClient(r, protocol)
				if id != tc.client || ok != (tc.client != "") {
					t.Fatalf("client=%q authorized=%v", id, ok)
				}
			})
		}
	}
	g := &Gateway{Token: "local-secret", ResolveClientToken: bindingResolver}
	for _, name := range []string{"Authorization", "x-api-key"} {
		r := httptest.NewRequest("GET", "/v1/models", nil)
		value := "local-secret"
		if name == "Authorization" {
			value = "Bearer " + value
		}
		r.Header.Add(name, value)
		r.Header.Add(name, value)
		if g.localAuthorized(r, ProtocolChat) {
			t.Fatal("duplicate authentication header accepted")
		}
		r.Header[name] = []string{""}
		if g.localAuthorized(r, ProtocolChat) {
			t.Fatal("empty authentication header accepted")
		}
	}
	g.ResolveClientToken = nil
	r := httptest.NewRequest("GET", "/v1/models", nil)
	r.Header.Set("Authorization", "Bearer codex-local-secret")
	if g.localAuthorized(r, ProtocolChat) {
		t.Fatal("revoked or unconfigured binding accepted")
	}
}

func TestBindingAuthenticationIncludesCatalogAndManagementEntrypoints(t *testing.T) {
	cfg := providerFixtureConfig()
	g := &Gateway{Config: func() config.Host { return cfg }, Token: "local-secret", ResolveClientToken: bindingResolver}
	for _, path := range []string{"/v1/models", "/v1/models/public-model", "/anthropic/v1/models", "/unsupported", "/v1/models/../hidden"} {
		for _, valid := range []bool{true, false} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Authorization", "Bearer codex-local-secret")
			if !valid {
				r.Header.Set("x-api-key", "invalid")
			}
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			if valid && w.Code == 401 || !valid && w.Code != 401 {
				t.Fatalf("path=%s valid=%v status=%d", path, valid, w.Code)
			}
		}
	}
	for _, protocol := range []Protocol{ProtocolChat, ProtocolResponses, ProtocolAnthropic} {
		for _, mapped := range []bool{true, false} {
			if mapped {
				cfg = providerFixtureConfig()
			} else {
				cfg = config.Default()
				g.SetUserPaused(true)
			}
			for _, valid := range []bool{true, false} {
				r := httptest.NewRequest("GET", "/admin/v1/check", nil)
				r.Header.Set("x-api-key", "claude-local-secret")
				if !valid {
					r.Header.Set("Authorization", "Bearer invalid")
				}
				w := httptest.NewRecorder()
				g.ServeModels(w, r, protocol)
				if valid && w.Code == 401 || !valid && w.Code != 401 {
					t.Fatalf("management protocol=%s mapped=%v valid=%v status=%d", protocol, mapped, valid, w.Code)
				}
			}
		}
	}
}

func mappedLedgerGateway(t *testing.T, handler http.HandlerFunc) *Gateway {
	t.Helper()
	g, _ := nativeGateway(t, handler, func(cfg *config.Host) {
		providers := []config.Provider{
			{ID: "oa-one", DisplayName: "OpenAI One", BaseURL: cfg.ResponsesURL, Protocol: "openai", Enabled: true, CredentialRef: "oa-one-key"},
			{ID: "oa-two", DisplayName: "OpenAI Two", BaseURL: cfg.ResponsesURL, Protocol: "openai", Enabled: true, CredentialRef: "oa-two-key"},
			{ID: "anth", DisplayName: "Anthropic", BaseURL: cfg.AnthropicURL, Protocol: "anthropic", Enabled: true, CredentialRef: "anth-key"},
		}
		mappings := []config.ModelMapping{
			{ID: "mapping-one", SourceProvider: "oa-one", SourceModel: "same-source", DownstreamModel: "public-one", Enabled: true},
			{ID: "mapping-two", SourceProvider: "oa-two", SourceModel: "same-source", DownstreamModel: "public-two", Enabled: true},
			{ID: "mapping-anth", SourceProvider: "anth", SourceModel: "same-source", DownstreamModel: "public-anth", Enabled: true},
		}
		cfg.Providers, cfg.ModelMappings = &providers, &mappings
	})
	g.ProviderKey = func(ref string) (string, error) { return "upstream-" + ref, nil }
	g.ResolveClientToken = bindingResolver
	g.ConfigRevision = func() uint64 { return 71 }
	ledgerStore(t, g)
	return g
}

func TestLedgerNativeProtocolsCaptureActualUsageAndImmutableRouting(t *testing.T) {
	for _, tc := range []struct {
		name, path, public, provider, mapping, token, contentType, wire string
		input, fresh, cacheRead, cacheWrite, output, reasoning, total   uint64
	}{
		{"chat-json", "/v1/chat/completions", "public-one", "oa-one", "mapping-one", "codex-local-secret", "application/json", `{"object":"chat.completion","choices":[],"model":"announced-model","usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens_details":{"reasoning_tokens":2}}}`, 9, 6, 3, 0, 4, 2, 13},
		{"chat-reported-zero", "/v1/chat/completions", "public-one", "oa-one", "mapping-one", "codex-local-secret", "application/json", `{"object":"chat.completion","choices":[],"model":"announced-model","usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`, 0, 0, 0, 0, 0, 0, 0},
		{"chat-sse", "/v1/chat/completions", "public-two", "oa-two", "mapping-two", "codex-local-secret", "text/event-stream", "data: {\"model\":\"announced-model\",\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4,\"total_tokens\":13}}\n\ndata: [DONE]\n\n", 9, 9, 0, 0, 4, 0, 13},
		{"responses-json", "/v1/responses", "public-one", "oa-one", "mapping-one", "codex-local-secret", "application/json", `{"object":"response","status":"completed","model":"announced-model","usage":{"input_tokens":9,"output_tokens":4,"total_tokens":13,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}`, 9, 6, 3, 0, 4, 2, 13},
		{"responses-sse", "/v1/responses", "public-two", "oa-two", "mapping-two", "codex-local-secret", "text/event-stream", "event: response.completed\ndata: {\"response\":{\"status\":\"completed\",\"model\":\"announced-model\",\"usage\":{\"input_tokens\":9,\"output_tokens\":4}}}\n\n", 9, 9, 0, 0, 4, 0, 13},
		{"anthropic-json", "/anthropic/v1/messages", "public-anth", "anth", "mapping-anth", "claude-local-secret", "application/json", `{"type":"message","model":"announced-model","usage":{"input_tokens":5,"cache_read_input_tokens":3,"cache_creation_input_tokens":2,"output_tokens":4}}`, 10, 5, 3, 2, 4, 0, 14},
		{"anthropic-sse-alias", "/v1/messages", "public-anth", "anth", "mapping-anth", "claude-local-secret", "text/event-stream", "event: message_start\ndata: {\"message\":{\"model\":\"announced-model\",\"usage\":{\"input_tokens\":5,\"cache_read_input_tokens\":3,\"cache_creation_input_tokens\":2}}}\n\nevent: message_delta\ndata: {\"usage\":{\"output_tokens\":4}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", 10, 5, 3, 2, 4, 0, 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), `"model":"same-source"`) || strings.Contains(string(body), tc.public) {
					t.Error("public model was not rewritten to the selected source")
				}
				if r.Header.Get("x-api-key") == tc.token || r.Header.Get("Authorization") == "Bearer "+tc.token || r.Header.Get("Cookie") != "" {
					t.Error("local credentials leaked upstream")
				}
				key := "upstream-" + tc.provider + "-key"
				if tc.provider == "anth" {
					if r.Header.Get("x-api-key") != key || r.Header.Get("Authorization") != "" {
						t.Error("wrong Anthropic provider selected")
					}
				} else if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("x-api-key") != "" {
					t.Error("wrong OpenAI provider selected")
				}
				w.Header().Set("Content-Type", tc.contentType)
				io.WriteString(w, tc.wire)
			})
			r := httptest.NewRequest("POST", tc.path+"?private=query-secret", strings.NewReader(`{"model":"`+tc.public+`","stream":true,"messages":[{"content":"body-secret"}]}`))
			r.Header.Set("Authorization", "Bearer "+tc.token)
			r.Header.Set("x-api-key", tc.token)
			r.Header.Set("Cookie", "header-secret")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			page := g.UsageLedger.Records(ledgerAllQuery())
			if w.Code != 200 || w.Body.String() != tc.wire || calls.Load() != 1 || page.Total != 1 || page.Status.Dropped != 0 {
				t.Fatalf("status=%d calls=%d records=%+v", w.Code, calls.Load(), page)
			}
			record := page.Items[0]
			client := "codex"
			if tc.provider == "anth" {
				client = "claude"
			}
			if record.ProviderID != tc.provider || record.ProviderName == "" || record.MappingID != tc.mapping || record.PublicModel != tc.public || record.SourceModel != "same-source" || record.ResponseModel != "announced-model" || record.ConfigRevision != 71 || record.ClientID != client || record.Outcome != "succeeded" || !record.Streaming || record.FirstByteMS == nil || record.FinishedAt.Before(record.StartedAt) {
				t.Fatalf("identity/settlement=%+v", record)
			}
			want := usageledger.Tokens{Input: tc.input, FreshInput: tc.fresh, CacheRead: tc.cacheRead, CacheWrite: tc.cacheWrite, Output: tc.output, Reasoning: tc.reasoning, Total: tc.total}
			if record.Tokens == nil || *record.Tokens != want {
				t.Fatalf("tokens=%+v want=%+v", record.Tokens, want)
			}
			encoded, _ := json.Marshal(record)
			for _, secret := range []string{tc.token, "upstream-", "query-secret", "body-secret", "header-secret", "Authorization"} {
				if strings.Contains(string(encoded), secret) {
					t.Fatalf("ledger retained forbidden request data %q", secret)
				}
			}
			if sum := g.UsageLedger.Summary(ledgerAllQuery()); sum.Total != 1 || sum.Succeeded != 1 || sum.UsageReported != 1 || sum.Tokens != want {
				t.Fatalf("summary=%+v", sum)
			}
		})
	}
}

func TestLedgerMissingUsageAndOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, path, model, kind, wire, outcome string
		status                                 int
	}{
		{"chat-no-usage", "/v1/chat/completions", "public-one", "application/json", `{"object":"chat.completion","choices":[]}`, "succeeded", 200},
		{"chat-partial-usage", "/v1/chat/completions", "public-one", "application/json", `{"usage":{"completion_tokens":4,"total_tokens":4}}`, "succeeded", 200},
		{"chat-estimate-only", "/v1/chat/completions", "public-one", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"estimated-output-secret\"}}]}\n\ndata: [DONE]\n\n", "succeeded", 200},
		{"responses-no-usage", "/v1/responses", "public-one", "application/json", `{"status":"completed"}`, "succeeded", 200},
		{"responses-unknown", "/v1/responses", "public-one", "text/event-stream", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"estimated-output-secret\"}\n\n", "unknown", 200},
		{"responses-failed", "/v1/responses", "public-one", "application/json", `{"status":"failed","error":{"message":"upstream-error-secret"}}`, "failed", 200},
		{"responses-incomplete", "/v1/responses", "public-one", "application/json", `{"status":"incomplete"}`, "failed", 200},
		{"anthropic-no-usage", "/v1/messages", "public-anth", "application/json", `{"type":"message"}`, "succeeded", 200},
		{"anthropic-unknown", "/anthropic/v1/messages", "public-anth", "text/event-stream", "event: message_start\ndata: {}\n\n", "unknown", 200},
		{"anthropic-failed", "/anthropic/v1/messages", "public-anth", "text/event-stream", "event: error\ndata: {\"error\":{\"message\":\"upstream-error-secret\"}}\n\n", "failed", 200},
		{"upstream-http-error", "/v1/chat/completions", "public-one", "application/json", `{"error":"upstream-error-secret"}`, "failed", 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(404)
					return
				}
				calls.Add(1)
				w.Header().Set("Content-Type", tc.kind)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.wire)
			})
			r := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"`+tc.model+`"}`))
			r.Header.Set("Authorization", "Bearer local-secret")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			page := g.UsageLedger.Records(ledgerAllQuery())
			if page.Total != 1 || calls.Load() != 1 {
				t.Fatalf("records=%+v calls=%d", page, calls.Load())
			}
			record := page.Items[0]
			if record.Outcome != tc.outcome || record.Tokens != nil || record.ClientID != "legacy" || record.HTTPStatus != tc.status || strings.Contains(record.ErrorCode, "secret") {
				t.Fatalf("record=%+v", record)
			}
		})
	}
}

type ledgerFailDialer struct{ calls atomic.Int32 }

func (d *ledgerFailDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	d.calls.Add(1)
	return nil, errors.New("synthetic-transport-secret")
}

func TestLedgerLocalRejectionTransportFailureAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name, body, outcome, code string
		status                    int
	}{
		{"paused", `{"model":"public-model"}`, "rejected", "proxy_paused", 503},
		{"maintenance", `{"model":"public-model"}`, "rejected", "maintenance", 503},
		{"unknown-model", `{"model":"deleted-model"}`, "rejected", "model_not_found", 404},
		{"invalid-request", `{`, "rejected", "invalid_request", 400},
		{"transport", `{"model":"public-model"}`, "failed", "upstream_transport_error", 502},
		{"key", `{"model":"public-model"}`, "failed", "upstream_key_missing", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := providerFixtureConfig()
			dial := &ledgerFailDialer{}
			g := &Gateway{Config: func() config.Host { return cfg }, Token: "local-secret", Dialer: dial, Key: func() (string, error) { return "synthetic-upstream", nil }}
			s := ledgerStore(t, g)
			switch tc.name {
			case "paused":
				g.SetUserPaused(true)
			case "maintenance":
				g.Pause()
			case "key":
				g.Key = func() (string, error) { return "", errors.New("synthetic-key-error-secret") }
			}
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer local-secret")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			page := s.Records(ledgerAllQuery())
			if page.Total != 1 || w.Code != tc.status {
				t.Fatalf("status=%d page=%+v", w.Code, page)
			}
			record := page.Items[0]
			if record.Outcome != tc.outcome || record.ErrorCode != tc.code || record.Tokens != nil {
				t.Fatalf("record=%+v", record)
			}
			wantCalls := int32(0)
			if tc.name == "transport" {
				wantCalls = 1
			}
			if dial.calls.Load() != wantCalls {
				t.Fatalf("dial attempts=%d want=%d", dial.calls.Load(), wantCalls)
			}
			if tc.name == "unknown-model" && (record.ProviderID != "" || record.SourceModel != "" || record.PublicModel != "deleted-model") {
				t.Fatalf("unknown model acquired a fallback route: %+v", record)
			}
		})
	}
}

func TestLedgerCapacityCancellationSettlesEachRequestOnce(t *testing.T) {
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	g, _ := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}), func(cfg *config.Host) { cfg.UpstreamURL = cfg.ResponsesURL })
	s := ledgerStore(t, g)
	g.ResolveClientToken = bindingResolver
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{}, 4)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/anthropic/v1/messages"} {
		r := httptest.NewRequest("POST", path, strings.NewReader(`{"model":"legacy-model","stream":true}`)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer codex-local-secret")
		go func() { defer func() { done <- struct{}{} }(); g.ServeHTTP(httptest.NewRecorder(), r) }()
	}
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("four requests did not acquire slots")
		}
	}
	r := httptest.NewRequest("GET", "/v1/models", nil)
	r.Header.Set("Authorization", "Bearer local-secret")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 503 || calls.Load() != 4 || g.Active() != 4 {
		t.Fatalf("status=%d calls=%d active=%d", w.Code, calls.Load(), g.Active())
	}
	cancel()
	for i := 0; i < 4; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled request did not settle")
		}
	}
	page := s.Records(ledgerAllQuery())
	sum := s.Summary(ledgerAllQuery())
	if page.Total != 5 || sum.Cancelled != 4 || sum.Rejected != 1 || sum.Total != 5 || sum.UsageReported != 0 || calls.Load() != 4 || g.Active() != 0 {
		t.Fatalf("records=%+v summary=%+v calls=%d active=%d", page, sum, calls.Load(), g.Active())
	}
	seen := map[string]bool{}
	for _, record := range page.Items {
		if seen[record.ID] {
			t.Fatal("duplicate request ID")
		}
		seen[record.ID] = true
		if record.Outcome == "cancelled" && (record.ClientID != "codex" || record.PublicModel != "legacy-model" || record.SourceModel != "legacy-model" || !record.Streaming || record.ErrorCode != "client_cancelled") {
			t.Fatalf("cancelled record=%+v", record)
		}
	}
}

func TestLedgerObservationDoesNotLimitLegacyRequestBodies(t *testing.T) {
	body := `{"model":"legacy-model","content":"` + strings.Repeat("x", 2<<20) + `"}`
	g, _ := nativeGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := io.ReadAll(r.Body)
		if err != nil || string(got) != body {
			t.Error("legacy body was limited or changed")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"completed"}`)
	}), nil)
	s := ledgerStore(t, g)
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer local-secret")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	page := s.Records(ledgerAllQuery())
	if w.Code != 200 || page.Total != 1 || page.Items[0].Outcome != "succeeded" || page.Items[0].Tokens != nil || page.Items[0].PublicModel != "" {
		t.Fatalf("status=%d records=%+v", w.Code, page)
	}
}

func TestLedgerSettlementIsIdempotentAndDoesNotEstimateUsage(t *testing.T) {
	g := &Gateway{}
	s := ledgerStore(t, g)
	selected, _, _ := routeRequest("POST", "/v1/responses")
	r := httptest.NewRequest("POST", "/v1/responses?token=query-secret", nil)
	l := g.beginLedger(r, selected, 9, "codex")
	o := g.metrics.begin(ProtocolResponses, true)
	g.metrics.attempt(o)
	o.status, o.terminalSeen, o.terminalOffset, o.responseBytes = 200, true, 20, 20
	g.metrics.observeEstimated(o, 500)
	g.finishLedger(l, o, o.cancelled(http.ErrAbortHandler, context.Canceled))
	g.finishLedger(l, o, true)
	page := s.Records(ledgerAllQuery())
	if page.Total != 1 || page.Items[0].Outcome != "succeeded" || page.Items[0].Tokens != nil || page.Items[0].Endpoint != "/responses" || page.Items[0].FirstByteMS == nil || *page.Items[0].FirstByteMS != 0 {
		t.Fatalf("records=%+v", page)
	}
	for _, path := range []string{"/responses/response-secret/cancel", "/v1/files/file-secret/content", "/v1/models/model-secret", "/v1/chat/completions/arbitrary-secret"} {
		if strings.Contains(ledgerEndpoint(route{upstream: path}), "secret") {
			t.Fatalf("endpoint retained resource ID %q", path)
		}
	}
}

func TestLedgerRetainsSnapshotIdentityAcrossConfigurationChange(t *testing.T) {
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"completed","model":"announced-model"}`)
	})
	type snapshot struct {
		host     config.Host
		revision uint64
	}
	var current atomic.Pointer[snapshot]
	current.Store(&snapshot{g.Config(), 101})
	g.ConfigSnapshot = func() (config.Host, uint64) { s := current.Load(); return s.host, s.revision }
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"public-one"}`))
	r.Header.Set("Authorization", "Bearer codex-local-secret")
	w := httptest.NewRecorder()
	go func() { defer close(done); g.ServeHTTP(w, r) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream not reached")
	}
	changed := g.Config()
	changed.Providers = &[]config.Provider{}
	changed.ModelMappings = &[]config.ModelMapping{}
	current.Store(&snapshot{changed, 102})
	finish()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not settle")
	}
	page := g.UsageLedger.Records(ledgerAllQuery())
	if page.Total != 1 {
		t.Fatalf("records=%+v", page)
	}
	record := page.Items[0]
	if record.ConfigRevision != 101 || record.ProviderID != "oa-one" || record.ProviderName != "OpenAI One" || record.MappingID != "mapping-one" || record.PublicModel != "public-one" || record.SourceModel != "same-source" || record.ResponseModel != "announced-model" {
		t.Fatalf("configuration change relabelled an in-flight request: %+v", record)
	}
}

func TestLedgerDisabledAndDeletedMappingsNeverFallBack(t *testing.T) {
	for _, state := range []string{"empty", "disabled-model", "disabled-provider"} {
		t.Run(state, func(t *testing.T) {
			cfg := providerFixtureConfig()
			switch state {
			case "empty":
				cfg.ModelMappings = &[]config.ModelMapping{}
			case "disabled-model":
				(*cfg.ModelMappings)[0].Enabled = false
			case "disabled-provider":
				(*cfg.Providers)[0].Enabled = false
			}
			dial := &ledgerFailDialer{}
			g := &Gateway{Config: func() config.Host { return cfg }, Token: "local-secret", Dialer: dial}
			s := ledgerStore(t, g)
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"public-model"}`))
			r.Header.Set("Authorization", "Bearer local-secret")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			page := s.Records(ledgerAllQuery())
			if w.Code != 404 || dial.calls.Load() != 0 || page.Total != 1 || page.Items[0].ProviderID != "" || page.Items[0].SourceModel != "" || page.Items[0].Outcome != "rejected" {
				t.Fatalf("status=%d calls=%d records=%+v", w.Code, dial.calls.Load(), page)
			}
		})
	}
}

func TestLedgerNativeCountEndpointsDoNotInventGenerationUsage(t *testing.T) {
	for _, tc := range []struct{ path, model string }{
		{"/v1/responses/input_tokens", "public-one"},
		{"/anthropic/v1/messages/count_tokens", "public-anth"},
	} {
		for _, status := range []int{200, 429} {
			g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				io.WriteString(w, `{"input_tokens":12,"usage":{"input_tokens":12}}`)
			})
			r := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"`+tc.model+`"}`))
			r.Header.Set("Authorization", "Bearer codex-local-secret")
			g.ServeHTTP(httptest.NewRecorder(), r)
			page := g.UsageLedger.Records(ledgerAllQuery())
			if page.Total != 1 {
				t.Fatalf("records=%+v", page)
			}
			want := "succeeded"
			if status == 429 {
				want = "failed"
			}
			if record := page.Items[0]; record.Tokens != nil || record.Outcome != want || record.PublicModel != tc.model || record.SourceModel != "same-source" {
				t.Fatalf("record=%+v", record)
			}
		}
	}
}

func TestLedgerInterruptedStreamPreservesOnlyReportedUsageWithoutReplay(t *testing.T) {
	var posts atomic.Int32
	wire := "event: response.created\ndata: {\"response\":{\"status\":\"in_progress\",\"model\":\"reported-model\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}}\n\n"
	g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		posts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, wire)
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	r := request("POST", proxy.URL+"/v1/responses", strings.NewReader(`{"model":"public-one","stream":true}`))
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err == nil || string(body) != wire {
		t.Fatalf("truncated wire changed: body=%q error=%v", body, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		page := g.UsageLedger.Records(ledgerAllQuery())
		if page.Total == 1 {
			record := page.Items[0]
			if record.Outcome != "failed" || record.ErrorCode != "upstream_stream_error" || record.Tokens == nil || record.Tokens.Input != 2 || record.Tokens.Output != 3 || record.Tokens.Total != 5 || posts.Load() != 1 {
				t.Fatalf("posts=%d record=%+v", posts.Load(), record)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("request did not settle: %+v", page)
		}
		time.Sleep(time.Millisecond)
	}
}
