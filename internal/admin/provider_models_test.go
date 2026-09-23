package admin

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"uart2llm/internal/config"
	"uart2llm/internal/gateway"
)

func TestProviderModelsFetchMergesDefaultsAtomically(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer provider-secret" {
			t.Errorf("unexpected auth %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"alpha"},{"id":"beta"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"model":"beta"`) {
				t.Errorf("source model was not forwarded: %s", body)
			}
			_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
			return
		}
		t.Errorf("unexpected catalog/generation path %s", r.URL.Path)
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "P1", BaseURL: upstream.URL + "/v1", CredentialRef: "provider-p1", Enabled: true, TimeoutSeconds: 30}}
	raw, _ := json.Marshal(providers)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": raw, "model_mappings": json.RawMessage(`[{"source_provider":"p1","source_model":"alpha","downstream_model":"beta","enabled":true}]`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Secrets.Set("provider-p1", "provider-secret"); err != nil {
		t.Fatal(err)
	}
	s.Gateway = &gateway.Gateway{Config: s.Config.Get, ConfigSnapshot: s.Config.Snapshot, Dialer: &netDialer{}, ProviderKey: s.Secrets.Get, Token: "api-test", TLSConfig: &tls.Config{RootCAs: roots}}
	before := s.Config.Revision()
	w := callAdmin(s, "POST", "/provider-models", `{"provider_id":"p1","revision":`+itoa(before)+`}`, "admin-secret", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var result struct {
		Added            int                   `json:"added"`
		DiscoveredModels []string              `json:"discovered_models"`
		Mappings         []config.ModelMapping `json:"model_mappings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Added != 1 || strings.Join(result.DiscoveredModels, ",") != "alpha,beta" || len(result.Mappings) != 2 {
		t.Fatalf("unexpected merge result: %+v", result)
	}
	if result.Mappings[1].DownstreamModel != "p1/beta" {
		t.Fatalf("collision alias not deterministic: %+v", result.Mappings)
	}
	proxy := httptest.NewServer(s.Gateway)
	defer proxy.Close()
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"p1/beta","messages":[]}`))
	req.Header.Set("Authorization", "Bearer api-test")
	response, err := http.DefaultClient.Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		if response != nil {
			response.Body.Close()
		}
		t.Fatalf("mapped generation failed status=%v err=%v", response, err)
	}
	response.Body.Close()
}

func TestProviderModelsFailureLeavesConfigAndStaleRevisionConflicts(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "P1", BaseURL: upstream.URL + "/v1", CredentialRef: "provider-p1", Enabled: true, TimeoutSeconds: 30}}
	raw, _ := json.Marshal(providers)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": raw, "model_mappings": json.RawMessage(`[{"source_provider":"p1","source_model":"keep","downstream_model":"alias","enabled":false}]`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Secrets.Set("provider-p1", "provider-secret"); err != nil {
		t.Fatal(err)
	}
	s.Gateway = &gateway.Gateway{Config: s.Config.Get, ConfigSnapshot: s.Config.Snapshot, Dialer: &netDialer{}, ProviderKey: s.Secrets.Get, Token: "api-test", TLSConfig: &tls.Config{RootCAs: roots}}
	beforeHost, beforeRevision := s.Config.Snapshot()
	w := callAdmin(s, "POST", "/provider-models", `{"provider_id":"p1","revision":`+itoa(beforeRevision)+`}`, "admin-secret", "")
	if w.Code != http.StatusBadGateway || s.Config.Revision() != beforeRevision {
		t.Fatalf("failed catalog changed config: status=%d revision=%d before=%d body=%s", w.Code, s.Config.Revision(), beforeRevision, w.Body.String())
	}
	afterHost, _ := s.Config.Snapshot()
	if jsonValue(afterHost.ModelMappings) != jsonValue(beforeHost.ModelMappings) {
		t.Fatalf("failed catalog changed mappings: before=%s after=%s", jsonValue(beforeHost.ModelMappings), jsonValue(afterHost.ModelMappings))
	}
	s.Config.Touch()
	w = callAdmin(s, "POST", "/provider-models", `{"provider_id":"p1","revision":`+itoa(beforeRevision)+`}`, "admin-secret", "")
	if w.Code != http.StatusConflict {
		t.Fatalf("stale revision status=%d body=%s", w.Code, w.Body.String())
	}
}

func jsonValue(value any) string {
	b, _ := json.Marshal(value)
	return string(b)
}

type netDialer struct{}

func (*netDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func itoa(value uint64) string { return strconv.FormatUint(value, 10) }
