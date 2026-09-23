package admin

import (
	"encoding/json"
	"strings"
	"testing"

	"uart2llm/internal/config"
)

func TestProviderCredentialEndpointStoresByReferenceWithoutEchoingKey(t *testing.T) {
	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "Provider 1", BaseURL: "https://provider.example/v1", CredentialRef: "provider-p1", Enabled: true, TimeoutSeconds: 30}}
	raw, _ := json.Marshal(providers)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": raw}); err != nil {
		t.Fatal(err)
	}
	w := callAdmin(s, "POST", "/provider-credentials", `{"provider_id":"p1","key":"secret-value"}`, "admin-secret", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-value") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got, err := s.Secrets.Get("provider-p1")
	if err != nil || got != "secret-value" {
		t.Fatalf("stored credential=%q err=%v", got, err)
	}
	if w = callAdmin(s, "POST", "/provider-credentials", `{"provider_id":"missing","key":"x"}`, "admin-secret", ""); w.Code != 400 {
		t.Fatalf("missing provider status=%d", w.Code)
	}
}

func TestProviderPutRevisionConflict(t *testing.T) {
	s := testAdmin(t)
	body := `{"providers":[],"revision":99}`
	if w := callAdmin(s, "PUT", "/providers", body, "admin-secret", ""); w.Code != 409 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestProviderPutAcceptsCatalogOver64KiBAndRejectsBeyondConfiguredLimit(t *testing.T) {
	s := testAdmin(t)
	providers := []config.Provider{{ID: "p1", DisplayName: "Provider 1", BaseURL: "https://provider.example/v1", CredentialRef: "provider-p1", Enabled: true, TimeoutSeconds: 30}}
	large := make([]config.ModelMapping, 900)
	for i := range large {
		large[i] = config.ModelMapping{SourceProvider: "p1", SourceModel: strings.Repeat("s", 70) + itoa(uint64(i)), DownstreamModel: strings.Repeat("d", 70) + itoa(uint64(i)), Order: i}
	}
	body, err := json.Marshal(map[string]any{"providers": providers, "model_mappings": large})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= 64*1024 {
		t.Fatalf("test payload unexpectedly small: %d", len(body))
	}
	if w := callAdmin(s, "PUT", "/providers", string(body), "admin-secret", ""); w.Code != 200 {
		t.Fatalf("large provider payload status=%d body=%s", w.Code, w.Body.String())
	}
	over := make([]config.ModelMapping, config.MaxModelMappings+1)
	for i := range over {
		over[i] = config.ModelMapping{SourceProvider: "p1", SourceModel: "s", DownstreamModel: "d" + itoa(uint64(i)), Order: i}
	}
	overBody, err := json.Marshal(map[string]any{"providers": providers, "model_mappings": over})
	if err != nil {
		t.Fatal(err)
	}
	if w := callAdmin(s, "PUT", "/providers", string(overBody), "admin-secret", ""); w.Code != 400 {
		t.Fatalf("over-limit provider payload status=%d body=%s", w.Code, w.Body.String())
	}
}
