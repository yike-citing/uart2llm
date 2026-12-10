package admin

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/gateway"
	"uart2llm/internal/inspector"
	"uart2llm/internal/usage"
)

func TestAggregationEndpointsShareAuthOriginAndSession(t *testing.T) {
	s := testAdmin(t)
	routes := []struct{ method, path, body string }{
		{"GET", "/catalog", ""}, {"POST", "/catalog/discover", `{}`},
		{"POST", "/catalog/publish", `{}`}, {"GET", "/usage/requests", ""},
		{"GET", "/usage/summary", ""}, {"GET", "/clients", ""},
		{"POST", "/clients/codex/plan", `{}`}, {"POST", "/clients/codex/apply", `{}`},
		{"POST", "/clients/claude/restore", `{}`},
	}
	for _, route := range routes {
		t.Run(route.method+route.path, func(t *testing.T) {
			for _, check := range []struct {
				token, origin string
				code          int
			}{
				{"", "", 401}, {"admin-secret", "http://evil.invalid", 403},
			} {
				w := callAdmin(s, route.method, route.path, route.body, check.token, check.origin)
				if w.Code != check.code || !strings.Contains(w.Body.String(), `"error"`) {
					t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
				}
			}
			r := httptest.NewRequest(route.method, "http://localhost:8766/admin/v1"+route.path, strings.NewReader(route.body))
			r.Header.Set("Authorization", "Bearer admin-secret")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != 403 {
				t.Fatalf("cross-site status=%d", w.Code)
			}
		})
	}
	session := callAdmin(s, "POST", "/session", `{}`, "", "")
	r := httptest.NewRequest("GET", "http://localhost:8766/admin/v1/catalog", nil)
	r.AddCookie(session.Result().Cookies()[0])
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"models":[]`) {
		t.Fatalf("session catalog status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAggregationOptionalModulesAndWriteGuards(t *testing.T) {
	s := testAdmin(t)
	for _, path := range []string{"/usage/requests", "/usage/summary", "/clients"} {
		w := callAdmin(s, "GET", path, "", "admin-secret", "")
		if w.Code != 503 || !strings.Contains(w.Body.String(), `"error"`) {
			t.Fatalf("nil module %s status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
	for _, operation := range []string{"plan", "apply", "restore"} {
		w := callAdmin(s, "POST", "/clients/codex/"+operation, `{}`, "admin-secret", "")
		if w.Code != 503 {
			t.Fatalf("nil client operation %s status=%d", operation, w.Code)
		}
	}
	for _, mode := range []string{"write-lock", "firmware", "configuration"} {
		t.Run(mode, func(t *testing.T) {
			switch mode {
			case "write-lock":
				s.changes.Lock()
				defer s.changes.Unlock()
			case "firmware":
				s.upload.Store(true)
				defer s.upload.Store(false)
			case "configuration":
				s.configTimer = time.NewTimer(time.Hour)
				defer func() { s.configTimer.Stop(); s.configTimer = nil }()
			}
			for _, path := range []string{"/catalog/discover", "/catalog/publish", "/clients/claude/plan", "/clients/claude/apply", "/clients/claude/restore"} {
				w := callAdmin(s, "POST", path, `{}`, "admin-secret", "")
				if w.Code != 409 {
					t.Fatalf("%s %s status=%d body=%s", mode, path, w.Code, w.Body.String())
				}
			}
			if w := callAdmin(s, "GET", "/catalog", "", "admin-secret", ""); w.Code != 200 {
				t.Fatalf("read blocked by %s: %d", mode, w.Code)
			}
		})
	}
}

func aggregationProvider(t *testing.T, handler http.HandlerFunc) *Server {
	t.Helper()
	upstream := httptest.NewTLSServer(handler)
	t.Cleanup(upstream.Close)
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "P1", BaseURL: upstream.URL + "/v1", CredentialRef: "provider-p1", Enabled: true, TimeoutSeconds: 30}}
	raw, _ := json.Marshal(providers)
	if _, err := s.Config.Update(map[string]json.RawMessage{
		"providers":      raw,
		"model_mappings": json.RawMessage(`[{"source_provider":"p1","source_model":"alpha","downstream_model":"keep-alias","enabled":false}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Secrets.Set("provider-p1", "synthetic-provider-secret"); err != nil {
		t.Fatal(err)
	}
	s.Gateway = &gateway.Gateway{Config: s.Config.Get, ConfigSnapshot: s.Config.Snapshot, ProviderKey: s.Secrets.Get,
		Dialer: &netDialer{}, Token: "synthetic-api-token", TLSConfig: &tls.Config{RootCAs: roots}}
	return s
}

func TestCatalogDiscoveryAndSelectivePublication(t *testing.T) {
	var calls atomic.Int32
	s := aggregationProvider(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-provider-secret" {
			t.Errorf("unexpected request path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"alpha"},{"id":"beta"},{"id":"gamma"}]}`))
	})
	before, revision := s.Config.Snapshot()
	w := callAdmin(s, "POST", "/catalog/discover", fmt.Sprintf(`{"provider_id":"p1","revision":%d}`, revision), "admin-secret", "")
	var discovered struct {
		Models   []string `json:"models"`
		Revision uint64   `json:"revision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &discovered); err != nil || w.Code != 200 || strings.Join(discovered.Models, ",") != "alpha,beta,gamma" || discovered.Revision != revision {
		t.Fatalf("discovery status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	after, afterRevision := s.Config.Snapshot()
	if jsonValue(before) != jsonValue(after) || revision != afterRevision {
		t.Fatal("discovery modified configuration")
	}
	w = callAdmin(s, "POST", "/catalog/publish", fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":["beta"]}`, revision), "admin-secret", "")
	if w.Code != 200 {
		t.Fatalf("publish status=%d body=%s", w.Code, w.Body.String())
	}
	h, publishedRevision := s.Config.Snapshot()
	if len(*h.ModelMappings) != 2 || (*h.ModelMappings)[0].Enabled || (*h.ModelMappings)[0].DownstreamModel != "keep-alias" || (*h.ModelMappings)[1].SourceModel != "beta" || calls.Load() != 1 {
		t.Fatalf("selection changed unexpected mappings or fetched again: %s calls=%d", jsonValue(h.ModelMappings), calls.Load())
	}
	if w.Body.String() != callAdmin(s, "GET", "/providers", "", "admin-secret", "").Body.String() {
		t.Fatal("publish did not return the full providers snapshot")
	}
	w = callAdmin(s, "GET", "/catalog", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"public_model":"beta"`) || strings.Contains(w.Body.String(), "gamma") {
		t.Fatalf("published catalog status=%d body=%s", w.Code, w.Body.String())
	}
	w = callAdmin(s, "POST", "/catalog/publish", fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":["gamma"]}`, revision), "admin-secret", "")
	if w.Code != 409 || s.Config.Revision() != publishedRevision {
		t.Fatalf("stale CAS status=%d body=%s", w.Code, w.Body.String())
	}
	w = callAdmin(s, "GET", "/catalog?client=codex", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"models":[]`) {
		t.Fatalf("unknown capabilities advertised as Codex models: %s", w.Body.String())
	}
}

func TestCatalogConcurrentPublishAndDiscoveryRevisionChange(t *testing.T) {
	s := aggregationProvider(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) })
	revision := s.Config.Revision()
	start := make(chan struct{})
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for _, model := range []string{"one", "two"} {
		wg.Add(1)
		go func(model string) {
			defer wg.Done()
			<-start
			codes <- callAdmin(s, "POST", "/catalog/publish", fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":[%q]}`, revision, model), "admin-secret", "").Code
		}(model)
	}
	close(start)
	wg.Wait()
	first, second := <-codes, <-codes
	if (first != 200 || second != 409) && (first != 409 || second != 200) {
		t.Fatalf("concurrent CAS statuses=%d,%d", first, second)
	}
	var concurrent *Server
	concurrent = aggregationProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		concurrent.Config.Touch()
		_, _ = w.Write([]byte(`{"data":[{"id":"stale"}]}`))
	})
	w := callAdmin(concurrent, "POST", "/catalog/discover", fmt.Sprintf(`{"provider_id":"p1","revision":%d}`, concurrent.Config.Revision()), "admin-secret", "")
	if w.Code != 409 || len(*concurrent.Config.Get().ModelMappings) != 1 {
		t.Fatalf("concurrent discovery status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestCatalogValidationAndSafeUpstreamErrors(t *testing.T) {
	s := aggregationProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("synthetic-upstream-body-secret"))
	})
	revision := s.Config.Revision()
	for _, body := range []string{`{}`, `null`, `[]`, `{"provider_id":"p1"}`, `{"provider_id":"p1","revision":null}`, `{"provider_id":"p1","revision":0,"path":"synthetic-secret"}`, fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":[""]}`, revision), fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":["\n"]}`, revision)} {
		w := callAdmin(s, "POST", "/catalog/publish", body, "admin-secret", "")
		if w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-secret") {
			t.Fatalf("invalid publish body=%s status=%d response=%s", body, w.Code, w.Body.String())
		}
	}
	for _, query := range []string{"?client=other", "?client=", "?client=%ZZ", "?client=codex&client=claude", "?path=synthetic-secret"} {
		if w := callAdmin(s, "GET", "/catalog"+query, "", "admin-secret", ""); w.Code != 400 {
			t.Fatalf("invalid catalog query status=%d", w.Code)
		}
	}
	if w := callAdmin(s, "POST", "/catalog/discover", fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":null}`, revision), "admin-secret", ""); w.Code != 400 {
		t.Fatalf("discovery accepted publish fields: %d %s", w.Code, w.Body.String())
	}
	w := callAdmin(s, "POST", "/catalog/discover", fmt.Sprintf(`{"provider_id":"p1","revision":%d}`, revision), "admin-secret", "")
	if w.Code != 502 || strings.Contains(w.Body.String(), "synthetic-upstream-body-secret") || s.Config.Revision() != revision {
		t.Fatalf("upstream failure status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestLedgerHTTPQueriesAndSummary(t *testing.T) {
	s := testAdmin(t)
	ledger, err := usage.Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ledger.Close(); err != nil {
			t.Error(err)
		}
	})
	s.Usage = ledger
	now := time.Now().UTC().Add(-time.Minute)
	for i, outcome := range []string{"succeeded", "unknown", "failed"} {
		record := usage.Record{ID: fmt.Sprintf("request-%d", i), StartedAt: now.Add(-time.Second), FinishedAt: now,
			ProviderID: "p1", ProviderName: "P1", PublicModel: "alias", SourceModel: "source", ClientID: "codex", Protocol: "responses", Endpoint: "/v1/responses", Outcome: outcome, HTTPStatus: 200, DurationMS: 1000}
		if i == 0 {
			record.Tokens = &usage.Tokens{Input: 3, FreshInput: 3, Output: 2, Total: 5}
		}
		if !ledger.Append(record) {
			t.Fatalf("append %d rejected", i)
		}
	}
	query := "?provider_id=p1&model=alias&client_id=codex&protocol=responses&group_by=client&offset=1&limit=1"
	w := callAdmin(s, "GET", "/usage/requests"+query, "", "admin-secret", "")
	var page usage.Page
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 || page.Total != 3 || page.Limit != 1 || page.Offset != 1 || len(page.Items) != 1 {
		t.Fatalf("page status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	w = callAdmin(s, "GET", "/usage/summary"+query, "", "admin-secret", "")
	var summary usage.Summary
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || w.Code != 200 || summary.Total != 3 || summary.Unknown != 1 || summary.Succeeded != 1 || summary.Failed != 1 || summary.UsageMissing != 2 || summary.Tokens.Total != 5 || len(summary.Groups) != 1 || summary.Groups[0].Key != "codex" {
		t.Fatalf("summary status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	w = callAdmin(s, "GET", "/usage/requests?outcome=unknown", "", "admin-secret", "")
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Total != 1 || page.Items[0].Tokens != nil {
		t.Fatalf("unknown usage lost null tokens: %s", w.Body.String())
	}
}

func TestPublishedGatewayRequestIsVisibleInManagementLedger(t *testing.T) {
	var generations atomic.Int32
	s := aggregationProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		generations.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"synthetic-response","object":"chat.completion","model":"response-model","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":4,"total_tokens":15}}`))
	})
	revision := s.Config.Revision()
	w := callAdmin(s, "POST", "/catalog/publish", fmt.Sprintf(`{"provider_id":"p1","revision":%d,"models":["beta"]}`, revision), "admin-secret", "")
	if w.Code != 200 {
		t.Fatalf("publish status=%d body=%s", w.Code, w.Body.String())
	}
	ledger, err := usage.Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	s.Usage, s.Gateway.UsageLedger = ledger, ledger
	s.Gateway.ResolveClientToken = func(token string) (string, bool) { return "codex", token == "synthetic-bound-token" }
	request := httptest.NewRequest(http.MethodPost, "http://localhost:8765/v1/chat/completions?synthetic-secret-query=never-record", strings.NewReader(`{"model":"beta","messages":[{"role":"user","content":"synthetic-private-prompt"}]}`))
	request.Header.Set("Authorization", "Bearer synthetic-bound-token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	s.Gateway.ServeHTTP(response, request)
	if response.Code != 200 || generations.Load() != 1 {
		t.Fatalf("generation status=%d body=%s calls=%d", response.Code, response.Body.String(), generations.Load())
	}
	// Use an explicit end strictly after completion: consecutive clock reads can
	// share a tick on Windows, and ledger intervals intentionally exclude End.
	queryEnd := url.QueryEscape(time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano))
	w = callAdmin(s, "GET", "/usage/requests?client_id=codex&end="+queryEnd, "", "admin-secret", "")
	var page usage.Page
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 || page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("ledger page status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	record := page.Items[0]
	if record.ProviderID != "p1" || record.PublicModel != "beta" || record.SourceModel != "beta" || record.ResponseModel != "response-model" || record.MappingID == "" || record.ConfigRevision != s.Config.Revision() || record.Outcome != "succeeded" || record.Tokens == nil || record.Tokens.Total != 15 {
		t.Fatalf("incorrect request attribution: %+v", record)
	}
	for _, secret := range []string{"synthetic-bound-token", "synthetic-provider-secret", "synthetic-private-prompt", "synthetic-secret-query"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("ledger exposed synthetic secret %s", secret)
		}
	}
	w = callAdmin(s, "GET", "/usage/summary?client_id=codex&group_by=provider&end="+queryEnd, "", "admin-secret", "")
	var summary usage.Summary
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || w.Code != 200 || summary.Total != 1 || summary.Succeeded != 1 || summary.Tokens.Total != 15 {
		t.Fatalf("summary does not match gateway request: status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
}

func TestLedgerHTTPQueryValidation(t *testing.T) {
	queries := []string{"limit=101", "limit=0", "limit=-1", "limit=1.5", "limit=999999999999999999999999", "offset=-1", "offset=bad", "limit=", "outcome=success", "protocol=openai", "group_by=day", "start=bad", "start=0001-01-01T00:00:00Z", "start=2026-10-21T00:00:00%2B08:00", "start=2026-08-01T00:00:00Z", "start=2026-10-23T06:00:00Z", "start=2026-10-24T00:00:00Z", "limit=1&limit=2", "file=synthetic-secret", "model=%0A", "provider_id=" + strings.Repeat("x", 65)}
	s := testAdmin(t)
	for _, query := range queries {
		t.Run(query, func(t *testing.T) {
			w := callAdmin(s, "GET", "/usage/requests?"+query+"&end=2026-10-23T06:00:00Z", "", "admin-secret", "")
			if w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-secret") {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func TestLedgerHTTPPreservesMissingAndLiteralUnknownGroups(t *testing.T) {
	s := testAdmin(t)
	ledger, err := usage.Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	s.Usage = ledger
	now := time.Now().UTC().Add(-time.Minute)
	for i, identity := range []string{"", "unknown"} {
		if !ledger.Append(usage.Record{ID: fmt.Sprintf("unknown-identity-%d", i), StartedAt: now.Add(-time.Second), FinishedAt: now,
			ProviderID: identity, PublicModel: identity, ClientID: "legacy", Protocol: "chat", Endpoint: "/v1/chat/completions", Outcome: "rejected", HTTPStatus: 400, DurationMS: 1000}) {
			t.Fatal("append rejected")
		}
	}
	for _, groupBy := range []string{"provider", "model"} {
		w := callAdmin(s, "GET", "/usage/summary?group_by="+groupBy, "", "admin-secret", "")
		var summary usage.Summary
		if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || w.Code != 200 || len(summary.Groups) != 2 ||
			summary.Groups[0].Key != "" || summary.Groups[1].Key != "unknown" || summary.Groups[0].Total != 1 || summary.Groups[1].Total != 1 {
			t.Fatalf("group_by=%s status=%d body=%s err=%v", groupBy, w.Code, w.Body.String(), err)
		}
	}
}

func TestClientsRejectArbitraryPathsAndNonObjectBodies(t *testing.T) {
	s := testAdmin(t)
	manager, err := clientconfig.Open(clientconfig.Options{StateDir: filepath.Join(t.TempDir(), "state"), Secrets: s.Secrets,
		Snapshot: s.Config.Snapshot, APIBaseURL: func() string { return "http://127.0.0.1:9876" },
		Roots: map[string]string{"codex": t.TempDir(), "claude": t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	s.Clients = manager
	if w := callAdmin(s, "GET", "/clients", "", "admin-secret", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"clients"`) {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	for _, operation := range []string{"plan", "apply", "restore"} {
		for _, body := range []string{`null`, `[]`, `{"path":"synthetic-private-file"}`, `{} {}`} {
			w := callAdmin(s, "POST", "/clients/codex/"+operation, body, "admin-secret", "")
			if w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-private-file") {
				t.Fatalf("operation=%s body=%s status=%d response=%s", operation, body, w.Code, w.Body.String())
			}
		}
	}
	if w := callAdmin(s, "POST", "/clients/other/restore", `{}`, "admin-secret", ""); w.Code != 404 {
		t.Fatalf("unknown client status=%d", w.Code)
	}
	for _, path := range []string{"/clients?path=synthetic-private-file", "/usage/requests?limit=%ZZ", "/usage/summary?limit=1;offset=2"} {
		if w := callAdmin(s, "GET", path, "", "admin-secret", ""); w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-private-file") {
			t.Fatalf("invalid query status=%d body=%s", w.Code, w.Body.String())
		}
	}
}

func TestClientHTTPPlanApplyConflictAndRestore(t *testing.T) {
	s := testAdmin(t)
	providers := json.RawMessage(`[{"id":"anthropic-test","display_name":"Anthropic test","base_url":"https://synthetic.invalid","credential_ref":"provider-anthropic-test","protocol":"anthropic","enabled":true,"timeout_seconds":30}]`)
	mappings := json.RawMessage(`[{"source_provider":"anthropic-test","source_model":"claude-source","downstream_model":"claude-public","enabled":true}]`)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": providers, "model_mappings": mappings}); err != nil {
		t.Fatal(err)
	}
	claudeRoot := t.TempDir()
	settingsPath := filepath.Join(claudeRoot, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"theme":"synthetic-original-theme","env":{"ANTHROPIC_AUTH_TOKEN":"synthetic-prior-client-token","UNRELATED_SECRET":"synthetic-unrelated-secret"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager, err := clientconfig.Open(clientconfig.Options{StateDir: filepath.Join(t.TempDir(), "state"), Secrets: s.Secrets,
		Snapshot: s.Config.Snapshot, APIBaseURL: func() string { return "http://127.0.0.1:9876" },
		Roots: map[string]string{"codex": t.TempDir(), "claude": claudeRoot}})
	if err != nil {
		t.Fatal(err)
	}
	s.Clients = manager
	makePlan := func() clientconfig.Plan {
		t.Helper()
		w := callAdmin(s, "POST", "/clients/claude/plan", fmt.Sprintf(`{"model":"claude-public","version":"2.1.243","revision":%d}`, s.Config.Revision()), "admin-secret", "")
		var plan clientconfig.Plan
		if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil || w.Code != 200 || !plan.CanApply || plan.PlanID == "" {
			t.Fatalf("client preview status=%d body=%s err=%v", w.Code, w.Body.String(), err)
		}
		if strings.Contains(w.Body.String(), "synthetic-prior-client-token") || strings.Contains(w.Body.String(), "synthetic-unrelated-secret") {
			t.Fatalf("client preview exposed pre-existing secrets: %s", w.Body.String())
		}
		return plan
	}
	plan := makePlan()
	s.Config.Touch()
	w := callAdmin(s, "POST", "/clients/claude/apply", fmt.Sprintf(`{"plan_id":%q}`, plan.PlanID), "admin-secret", "")
	if w.Code != 409 {
		t.Fatalf("stale client plan status=%d body=%s", w.Code, w.Body.String())
	}
	plan = makePlan()
	w = callAdmin(s, "POST", "/clients/claude/apply", fmt.Sprintf(`{"plan_id":%q}`, plan.PlanID), "admin-secret", "")
	var binding clientconfig.Binding
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil || w.Code != 200 || binding.State != "active" || binding.ClientID != "claude" {
		t.Fatalf("client apply status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	var settings struct {
		Theme string            `json:"theme"`
		Env   map[string]string `json:"env"`
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil || json.Unmarshal(data, &settings) != nil || settings.Theme != "synthetic-original-theme" || settings.Env["UNRELATED_SECRET"] != "synthetic-unrelated-secret" || settings.Env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:9876/anthropic" {
		t.Fatalf("applied configuration lost unrelated fields or used wrong listener: %v", err)
	}
	var localToken string
	for _, value := range settings.Env {
		if id, ok := manager.ResolveToken(value); ok && id == "claude" {
			localToken = value
		}
	}
	if localToken == "" || strings.Contains(w.Body.String(), localToken) {
		t.Fatal("apply did not create a private resolvable client binding")
	}
	w = callAdmin(s, "POST", "/clients/claude/restore", `{}`, "admin-secret", "")
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil || w.Code != 200 || (binding.State != "restored" && binding.State != "unconfigured") {
		t.Fatalf("restore status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	if _, ok := manager.ResolveToken(localToken); ok {
		t.Fatal("restore left client token active")
	}
	data, err = os.ReadFile(settingsPath)
	if err != nil || json.Unmarshal(data, &settings) != nil || settings.Theme != "synthetic-original-theme" || settings.Env["ANTHROPIC_AUTH_TOKEN"] != "synthetic-prior-client-token" || settings.Env["UNRELATED_SECRET"] != "synthetic-unrelated-secret" {
		t.Fatalf("restore lost original fields: %v", err)
	}
}

func TestM2PresetsSwitchboardOpenCodeAndLegacyImport(t *testing.T) {
	s := testAdmin(t)
	// Presets catalog endpoint
	w := callAdmin(s, "GET", "/presets", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "deepseek-openai") {
		t.Fatalf("GET /presets failed: %d %s", w.Code, w.Body.String())
	}

	// Import legacy endpoints
	if err := s.Secrets.Set("upstream-key", "synthetic-legacy-open-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config.Update(map[string]json.RawMessage{
		"upstream_url": json.RawMessage(`"https://api.deepseek.com/v1"`),
	}); err != nil {
		t.Fatal(err)
	}
	rev := s.Config.Revision()
	w = callAdmin(s, "POST", "/providers/import-legacy", fmt.Sprintf(`{"revision":%d}`, rev), "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "legacy-openai") || !strings.Contains(w.Body.String(), `"imported":1`) {
		t.Fatalf("import-legacy failed: %d %s", w.Code, w.Body.String())
	}

	// Setup OpenAI DeepSeek provider + mapping -> visible via switchboard catalog on claude + opencode
	providers := json.RawMessage(`[{"id":"ds","display_name":"DeepSeek","base_url":"https://api.deepseek.com","credential_ref":"provider-ds","protocol":"openai","enabled":true,"timeout_seconds":30}]`)
	mappings := json.RawMessage(`[{"source_provider":"ds","source_model":"deepseek-chat","downstream_model":"deepseek-chat","enabled":true}]`)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": providers, "model_mappings": mappings}); err != nil {
		t.Fatal(err)
	}
	w = callAdmin(s, "GET", "/catalog?client=claude&switchboard=1", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"bridged":true`) {
		t.Fatalf("switchboard claude catalog failed: %d %s", w.Code, w.Body.String())
	}
	w = callAdmin(s, "GET", "/catalog?client=opencode", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"deepseek-chat"`) {
		t.Fatalf("opencode catalog failed: %d %s", w.Code, w.Body.String())
	}

	// One-click switch for opencode & claude (bridged)
	base := t.TempDir()
	manager, err := clientconfig.Open(clientconfig.Options{
		StateDir: filepath.Join(base, "state"), Secrets: s.Secrets,
		Snapshot: s.Config.Snapshot, APIBaseURL: func() string { return "http://127.0.0.1:9876" },
		Roots: map[string]string{
			"codex":    filepath.Join(base, "codex"),
			"claude":   filepath.Join(base, "claude"),
			"opencode": filepath.Join(base, "opencode"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Clients = manager
	for _, client := range []string{"claude", "opencode", "codex"} {
		w = callAdmin(s, "POST", "/clients/"+client+"/switch", `{"model":"deepseek-chat"}`, "admin-secret", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"active"`) {
			t.Fatalf("switch %s failed: %d %s", client, w.Code, w.Body.String())
		}
	}
}

func TestM3PricingAnalyticsSessionsAndInspector(t *testing.T) {
	s := testAdmin(t)
	s.Usage, _ = usage.Open(filepath.Join(t.TempDir(), "usage.json"))
	defer s.Usage.Close()

	// Pricing GET + PUT
	w := callAdmin(s, "GET", "/pricing", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "deepseek-chat") {
		t.Fatalf("GET /pricing failed: %d %s", w.Code, w.Body.String())
	}
	rev := s.Config.Revision()
	w = callAdmin(s, "PUT", "/pricing", fmt.Sprintf(`{"revision":%d,"pricing":[{"model_pattern":"custom-*","currency":"USD","input_per_m":1.5,"output_per_m":3.0}]}`, rev), "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "custom-*") {
		t.Fatalf("PUT /pricing failed: %d %s", w.Code, w.Body.String())
	}

	// Usage facets, series, sessions
	now := time.Now().UTC()
	cost := int64(500)
	s.Usage.Append(usage.Record{
		ID: "req-1", StartedAt: now.Add(-2 * time.Second), FinishedAt: now,
		ProviderID: "ds", ProviderName: "DeepSeek", ClientID: "claude", Protocol: "anthropic",
		Endpoint: "/anthropic/v1/messages", PublicModel: "deepseek-chat", SourceModel: "deepseek-chat",
		Outcome: "succeeded", HTTPStatus: 200, DurationMS: 1000, SessionID: "sess-ui-1",
		CostMicros: &cost, Currency: "CNY",
		Tokens: &usage.Tokens{Input: 100, FreshInput: 100, Output: 50, Total: 150},
	})
	for _, path := range []string{"/usage/facets", "/usage/series?bucket=hour", "/usage/sessions", "/usage/sessions/sess-ui-1"} {
		if w := callAdmin(s, "GET", path, "", "admin-secret", ""); w.Code != 200 {
			t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
	if w := callAdmin(s, "GET", "/usage/sessions/missing", "", "admin-secret", ""); w.Code != 404 {
		t.Fatalf("missing session status=%d", w.Code)
	}

	// Local sessions empty/read-only safe
	w = callAdmin(s, "GET", "/local-sessions?limit=10", "", "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items"`) {
		t.Fatalf("GET /local-sessions failed: %d %s", w.Code, w.Body.String())
	}

	// Inspector toggle/clear without nil Inspector -> 503 then wired -> 200
	if w := callAdmin(s, "POST", "/inspector/toggle", `{"enabled":true}`, "admin-secret", ""); w.Code != 503 {
		t.Fatalf("unwired inspector status=%d", w.Code)
	}
	s.Inspector = inspector.New()
	if w := callAdmin(s, "POST", "/inspector/toggle", `{"enabled":true,"ttl_minutes":5}`, "admin-secret", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("inspector toggle failed: %d %s", w.Code, w.Body.String())
	}
	if w := callAdmin(s, "GET", "/inspector", "", "admin-secret", ""); w.Code != 200 {
		t.Fatalf("inspector list failed: %d", w.Code)
	}
	if w := callAdmin(s, "POST", "/inspector/clear", `{}`, "admin-secret", ""); w.Code != 200 {
		t.Fatalf("inspector clear failed: %d", w.Code)
	}
}

func TestPlaygroundChatEndpointRoutesThroughGateway(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"HELLO_PG\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())

	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "P1", Protocol: "openai", BaseURL: upstream.URL + "/v1", CredentialRef: "provider-p1", Enabled: true}}
	mappings := []config.ModelMapping{{SourceProvider: "p1", SourceModel: "gpt-test", DownstreamModel: "gpt-test", Enabled: true}}
	pb, _ := json.Marshal(providers)
	mb, _ := json.Marshal(mappings)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": pb, "model_mappings": mb}); err != nil {
		t.Fatal(err)
	}
	if err := s.Secrets.Set("provider-p1", "synthetic-provider-secret"); err != nil {
		t.Fatal(err)
	}
	s.Gateway = &gateway.Gateway{
		Config:         s.Config.Get,
		ConfigRevision: s.Config.Revision,
		ConfigSnapshot: s.Config.Snapshot,
		Dialer:         &netDialer{},
		ProviderKey:    s.Secrets.Get,
		Token:          "local-gw-token",
		TLSConfig:      &tls.Config{RootCAs: roots},
	}

	if w := callAdmin(s, "POST", "/playground/chat", `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`, "", ""); w.Code != 401 {
		t.Fatalf("unauthenticated playground chat status=%d", w.Code)
	}
	w := callAdmin(s, "POST", "/playground/chat", `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`, "admin-secret", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "HELLO_PG") || !strings.Contains(w.Body.String(), "message_stop") {
		t.Fatalf("playground chat status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestChatSessionsEndpointsCRUDAndAuth(t *testing.T) {
	s := testAdmin(t)
	if w := callAdmin(s, "GET", "/chat-sessions", "", "", ""); w.Code != 401 {
		t.Fatalf("expected 401 for unauthenticated chat-sessions, got %d", w.Code)
	}
	wPut := callAdmin(s, "PUT", "/chat-sessions/thread-abc", `{"title":"周报草稿","model":"gpt-test","messages":[{"role":"user","content":"写一段总结"},{"role":"assistant","content":"好的。"}]}`, "admin-secret", "http://localhost:8766")
	if wPut.Code != 200 {
		t.Fatalf("PUT chat-sessions status=%d body=%s", wPut.Code, wPut.Body.String())
	}
	wList := callAdmin(s, "GET", "/chat-sessions", "", "admin-secret", "http://localhost:8766")
	if wList.Code != 200 || !strings.Contains(wList.Body.String(), "周报草稿") {
		t.Fatalf("GET chat-sessions status=%d body=%s", wList.Code, wList.Body.String())
	}
	wDel := callAdmin(s, "DELETE", "/chat-sessions/thread-abc", "", "admin-secret", "http://localhost:8766")
	if wDel.Code != 200 || !strings.Contains(wDel.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE chat-sessions status=%d body=%s", wDel.Code, wDel.Body.String())
	}
	wDelMissing := callAdmin(s, "DELETE", "/chat-sessions/thread-abc", "", "admin-secret", "http://localhost:8766")
	if wDelMissing.Code != 404 {
		t.Fatalf("expected 404 deleting absent thread, got %d", wDelMissing.Code)
	}
}
