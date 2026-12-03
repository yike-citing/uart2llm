package admin_test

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
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"uart2llm/internal/admin"
	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/gateway"
	"uart2llm/internal/usage"
)

type routeAPICrossDialer struct{ address string }

func (d routeAPICrossDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if address != d.address {
		return nil, fmt.Errorf("cross test blocked non-fixture destination")
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func routeAPICrossCall(t *testing.T, client *http.Client, method, endpoint, body, token string, want int) []byte {
	t.Helper()
	r, err := http.NewRequest(method, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s: status=%d want=%d response=%s", method, endpoint, res.StatusCode, want, b)
	}
	return b
}

func TestP0RouteCrossGeneratedBindingsGatewayAdminLedgerAndRestore(t *testing.T) {
	root := t.TempDir()
	secrets := &credentials.Memory{}
	var upstreamCalls atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		upstreamCalls.Add(1)
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "shared-source" {
			t.Errorf("source route model=%q err=%v", body.Model, err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/responses":
			if r.Header.Get("Authorization") != "Bearer synthetic-open-key" || r.Header.Get("X-Api-Key") != "" {
				t.Error("wrong Responses upstream credential")
			}
			io.WriteString(w, `{"object":"response","status":"completed","model":"declared-open","usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}`)
		case "/v1/messages":
			if r.Header.Get("X-Api-Key") != "synthetic-anth-key" || r.Header.Get("Authorization") != "" {
				t.Error("wrong Messages upstream credential")
			}
			io.WriteString(w, `{"type":"message","model":"declared-anth","usage":{"input_tokens":5,"cache_read_input_tokens":2,"cache_creation_input_tokens":1,"output_tokens":4}}`)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	certs := x509.NewCertPool()
	certs.AddCert(up.Certificate())
	c, err := config.Open(filepath.Join(root, "config"))
	if err != nil {
		t.Fatal(err)
	}
	providers := []config.Provider{
		{ID: "cross-open", DisplayName: "Cross Open", BaseURL: up.URL + "/v1", Protocol: "openai", CredentialRef: "cross-open-key", Enabled: true, TimeoutSeconds: 3},
		{ID: "cross-anth", DisplayName: "Cross Anth", BaseURL: up.URL + "/v1", Protocol: "anthropic", CredentialRef: "cross-anth-key", Enabled: true, TimeoutSeconds: 3},
	}
	mappings := []config.ModelMapping{
		{SourceProvider: "cross-open", SourceModel: "shared-source", DownstreamModel: "cross-open-public", Enabled: true, Metadata: &config.ModelMetadata{APIs: []string{"responses"}, ContextWindow: 128000, MaxOutputTokens: 16000, InputModalities: []string{"text"}, Source: "manual"}},
		{SourceProvider: "cross-anth", SourceModel: "shared-source", DownstreamModel: "cross-anth-public", Enabled: true},
	}
	p, _ := json.Marshal(providers)
	m, _ := json.Marshal(mappings)
	if _, err = c.Update(map[string]json.RawMessage{"providers": p, "model_mappings": m}); err != nil {
		t.Fatal(err)
	}
	host, _ := c.Snapshot()
	mappingIDs := map[string]string{}
	for _, mapping := range *host.ModelMappings {
		mappingIDs[mapping.SourceProvider] = mapping.ID
	}
	if err = secrets.Set("cross-open-key", "synthetic-open-key"); err != nil {
		t.Fatal(err)
	}
	if err = secrets.Set("cross-anth-key", "synthetic-anth-key"); err != nil {
		t.Fatal(err)
	}
	ledger, err := usage.Open(filepath.Join(root, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ledger.Close(); err != nil {
			t.Error(err)
		}
	})
	g := &gateway.Gateway{Config: c.Get, ConfigSnapshot: c.Snapshot, Dialer: routeAPICrossDialer{u.Host}, ProviderKey: secrets.Get, Token: "synthetic-legacy-api", UsageLedger: ledger, TLSConfig: &tls.Config{RootCAs: certs, MinVersion: tls.VersionTLS12}}
	// No device methods are involved in these routes. The real Admin/Gateway
	// handlers share a local listener, as in production; no handler is stubbed.
	a := admin.New(c, secrets, nil, g, "synthetic-admin")
	a.Usage = ledger
	mux := http.NewServeMux()
	mux.Handle("/admin/v1/", a)
	mux.Handle("/", g)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	listener, _ := url.Parse(server.URL)
	a.ActualAdmin = listener.Host
	a.ActualAPI = listener.Host
	roots := map[string]string{"codex": filepath.Join(root, "Codex 临时"), "claude": filepath.Join(root, "Claude 临时")}
	for _, dir := range roots {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	codexOriginal := "# cross test preserved comment\nmodel = \"prior-model\"\n[features]\nunrelated = true\n"
	claudeOriginal := `{"theme":"cross-original","env":{"UNRELATED_SYNTHETIC":"private-unrelated"}}`
	if err = os.WriteFile(filepath.Join(roots["codex"], "config.toml"), []byte(codexOriginal), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(roots["claude"], "settings.json"), []byte(claudeOriginal), 0600); err != nil {
		t.Fatal(err)
	}
	opts := clientconfig.Options{StateDir: filepath.Join(root, "bindings"), Secrets: secrets, Snapshot: c.Snapshot, APIBaseURL: func() string { return server.URL }, Roots: roots}
	manager, err := clientconfig.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	a.Clients = manager
	g.ResolveClientToken = manager.ResolveToken
	client := &http.Client{Timeout: 5 * time.Second}
	base := server.URL + "/admin/v1"
	tokens := map[string]string{}
	apiURLs := map[string]string{}
	models := map[string]string{"codex": "cross-open-public", "claude": "cross-anth-public"}
	for _, id := range []string{"codex", "claude"} {
		version := "0.159.0"
		if id == "claude" {
			version = "2.1.243"
		}
		preview := routeAPICrossCall(t, client, "POST", base+"/clients/"+id+"/plan", fmt.Sprintf(`{"model":%q,"version":%q,"revision":%d}`, models[id], version, c.Revision()), "synthetic-admin", 200)
		var plan clientconfig.Plan
		if err = json.Unmarshal(preview, &plan); err != nil || !plan.CanApply {
			t.Fatalf("plan %s can_apply=%v warnings=%v err=%v", id, plan.CanApply, plan.Warnings, err)
		}
		applied := routeAPICrossCall(t, client, "POST", base+"/clients/"+id+"/apply", fmt.Sprintf(`{"plan_id":%q}`, plan.PlanID), "synthetic-admin", 200)
		var binding clientconfig.Binding
		if err = json.Unmarshal(applied, &binding); err != nil || binding.State != "active" {
			t.Fatalf("apply binding=%+v err=%v", binding, err)
		}
		if id == "codex" {
			data, err := os.ReadFile(filepath.Join(roots[id], "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Model         string `toml:"model"`
				ModelProvider string `toml:"model_provider"`
				Catalog       string `toml:"model_catalog_json"`
				Providers     map[string]struct {
					Base       string `toml:"base_url"`
					Token      string `toml:"experimental_bearer_token"`
					Wire       string `toml:"wire_api"`
					Websockets bool   `toml:"supports_websockets"`
				} `toml:"model_providers"`
			}
			if err = toml.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			provider := doc.Providers[doc.ModelProvider]
			if doc.Model != models[id] || doc.ModelProvider != "uart2llm" || provider.Wire != "responses" || provider.Websockets {
				t.Fatalf("generated Codex projection does not select Responses")
			}
			tokens[id] = provider.Token
			apiURLs[id] = strings.TrimRight(provider.Base, "/") + "/responses"
			catalogPath := doc.Catalog
			if !filepath.IsAbs(catalogPath) {
				catalogPath = filepath.Join(roots[id], catalogPath)
			}
			catalog, err := os.ReadFile(catalogPath)
			if err != nil {
				t.Fatal(err)
			}
			var rows struct {
				Models []struct {
					Slug string `json:"slug"`
				} `json:"models"`
			}
			if err = json.Unmarshal(catalog, &rows); err != nil || len(rows.Models) != 1 || rows.Models[0].Slug != models[id] {
				t.Fatalf("generated catalog wrong: %v", err)
			}
		} else {
			data, err := os.ReadFile(filepath.Join(roots[id], "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Env         map[string]string `json:"env"`
				ModelPicker struct {
					ReplaceBuiltInOptions bool                `json:"replaceBuiltInOptions"`
					Options               []map[string]string `json:"options"`
				} `json:"modelPicker"`
			}
			if err = json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			tokens[id] = doc.Env["ANTHROPIC_AUTH_TOKEN"]
			if tokens[id] == "" {
				tokens[id] = doc.Env["ANTHROPIC_API_KEY"]
			}
			apiURLs[id] = strings.TrimRight(doc.Env["ANTHROPIC_BASE_URL"], "/") + "/v1/messages"
			if doc.Env["ANTHROPIC_MODEL"] != models[id] {
				t.Fatal("generated Claude default model wrong")
			}
			if !doc.ModelPicker.ReplaceBuiltInOptions || len(doc.ModelPicker.Options) != 1 || doc.ModelPicker.Options[0]["model"] != models[id] || doc.ModelPicker.Options[0]["value"] != "" {
				t.Fatal("generated Claude picker does not use the reference model schema")
			}
			for _, key := range []string{"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_SMALL_FAST_MODEL"} {
				if doc.Env[key] != models[id] {
					t.Fatalf("generated Claude alias %s is not a published model", key)
				}
			}
		}
		if tokens[id] == "" {
			t.Fatalf("generated %s configuration missing token", id)
		}
		if apiURLs[id] != server.URL+map[string]string{"codex": "/v1/responses", "claude": "/anthropic/v1/messages"}[id] {
			t.Fatal("generated endpoint does not match actual listener")
		}
		for _, response := range [][]byte{preview, applied} {
			if strings.Contains(string(response), tokens[id]) || strings.Contains(string(response), "synthetic-open-key") || strings.Contains(string(response), "private-unrelated") {
				t.Fatal("management response disclosed synthetic secret")
			}
		}
	}
	// Exercise persisted binding state, not a hand-written resolver or token fixture.
	manager, err = clientconfig.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	a.Clients = manager
	g.ResolveClientToken = manager.ResolveToken
	for _, id := range []string{"codex", "claude"} {
		if got, ok := manager.ResolveToken(tokens[id]); !ok || got != id {
			t.Fatalf("reopened real manager did not resolve %s", id)
		}
		r, _ := http.NewRequest("POST", apiURLs[id], strings.NewReader(fmt.Sprintf(`{"model":%q,"input":"synthetic-body"}`, models[id])))
		if id == "claude" {
			r.Header.Set("X-Api-Key", tokens[id])
			r.Header.Set("Anthropic-Version", "2023-06-01")
		} else {
			r.Header.Set("Authorization", "Bearer "+tokens[id])
		}
		r.Header.Set("Content-Type", "application/json")
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("generated binding %s Gateway status=%d", id, res.StatusCode)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for ledger.Records(usage.Query{}).Total != 2 {
		if time.Now().After(deadline) {
			t.Fatal("requests did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	pageBytes := routeAPICrossCall(t, client, "GET", base+"/usage/requests?limit=100", "", "synthetic-admin", 200)
	var page usage.Page
	if err = json.Unmarshal(pageBytes, &page); err != nil || page.Total != 2 || page.Status.Dropped != 0 {
		t.Fatalf("admin ledger total=%d err=%v", page.Total, err)
	}
	seen := map[string]bool{}
	for _, rec := range page.Items {
		id := rec.ClientID
		seen[id] = true
		provider, mapping, protocol, response := "cross-open", mappingIDs["cross-open"], "responses", "declared-open"
		want := usage.Tokens{Input: 7, FreshInput: 7, Output: 3, Total: 10}
		if id == "claude" {
			provider, mapping, protocol, response = "cross-anth", mappingIDs["cross-anth"], "anthropic", "declared-anth"
			want = usage.Tokens{Input: 8, FreshInput: 5, CacheRead: 2, CacheWrite: 1, Output: 4, Total: 12}
		}
		if rec.ProviderID != provider || rec.MappingID != mapping || rec.Protocol != protocol || rec.ResponseModel != response || rec.ConfigRevision != c.Revision() || rec.PublicModel != models[id] || rec.SourceModel != "shared-source" || rec.Outcome != "succeeded" || rec.Tokens == nil || *rec.Tokens != want {
			t.Fatalf("closed-loop record=%+v tokens=%+v", rec, rec.Tokens)
		}
	}
	if !seen["codex"] || !seen["claude"] {
		t.Fatal("client attribution merged")
	}
	for _, groupBy := range []string{"provider", "client", "protocol", "model"} {
		b := routeAPICrossCall(t, client, "GET", base+"/usage/summary?group_by="+groupBy, "", "synthetic-admin", 200)
		var summary usage.Summary
		if err = json.Unmarshal(b, &summary); err != nil || summary.Total != 2 || summary.Succeeded != 2 || summary.UsageReported != 2 || summary.UsageMissing != 0 || summary.Tokens.Total != 22 || len(summary.Groups) != 2 {
			t.Fatalf("admin summary group=%s value=%+v err=%v", groupBy, summary, err)
		}
	}
	for _, id := range []string{"codex", "claude"} {
		filtered := routeAPICrossCall(t, client, "GET", base+"/usage/requests?client_id="+id, "", "synthetic-admin", 200)
		var p usage.Page
		if err = json.Unmarshal(filtered, &p); err != nil || p.Total != 1 || p.Items[0].ClientID != id {
			t.Fatalf("client filter %s broken", id)
		}
		for _, path := range []string{"/v1/models", "/anthropic/v1/models"} {
			routeAPICrossCall(t, client, "GET", server.URL+path, "", tokens[id], 200)
		}
		// Conflicting valid binding credentials must never select either client.
		r, _ := http.NewRequest("POST", apiURLs[id], strings.NewReader(fmt.Sprintf(`{"model":%q}`, models[id])))
		r.Header.Set("Authorization", "Bearer "+tokens["codex"])
		r.Header.Set("X-Api-Key", tokens["claude"])
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal("conflicting bindings accepted")
		}
		routeAPICrossCall(t, client, "POST", base+"/clients/"+id+"/restore", `{}`, "synthetic-admin", 200)
		routeAPICrossCall(t, client, "POST", apiURLs[id], fmt.Sprintf(`{"model":%q}`, models[id]), tokens[id], 401)
		for _, path := range []string{"/v1/models", "/anthropic/v1/models"} {
			routeAPICrossCall(t, client, "GET", server.URL+path, "", tokens[id], 401)
		}
	}
	if upstreamCalls.Load() != 2 || ledger.Records(usage.Query{}).Total != 2 {
		t.Fatal("rejected/revoked binding reached upstream or created authenticated record")
	}
	if err = ledger.Flush(); err != nil {
		t.Fatal(err)
	}
	ledgerBytes, err := os.ReadFile(filepath.Join(root, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{tokens["codex"], tokens["claude"], "synthetic-open-key", "synthetic-anth-key", "synthetic-body", "private-unrelated"} {
		if strings.Contains(string(ledgerBytes), secret) || strings.Contains(string(pageBytes), secret) {
			t.Fatal("ledger disclosed synthetic private data")
		}
	}
	codexRestored, err := os.ReadFile(filepath.Join(roots["codex"], "config.toml"))
	if err != nil || !strings.Contains(string(codexRestored), "# cross test preserved comment") || !strings.Contains(string(codexRestored), "unrelated = true") || !strings.Contains(string(codexRestored), `model = "prior-model"`) {
		t.Fatal("restore lost unrelated Codex content or original model")
	}
	claudeRestored, err := os.ReadFile(filepath.Join(roots["claude"], "settings.json"))
	if err != nil || !strings.Contains(string(claudeRestored), "private-unrelated") || !strings.Contains(string(claudeRestored), "cross-original") {
		t.Fatal("restore lost unrelated Claude content")
	}
}
