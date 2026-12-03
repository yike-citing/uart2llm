package catalog

import (
	"bytes"
	"encoding/json"
	"testing"

	"uart2llm/internal/config"
)

func TestP0CrossCatalogSeparatesSameSourceProvidersAndClientProtocols(t *testing.T) {
	yes := true
	providers := []config.Provider{
		{ID: "one", DisplayName: "One", BaseURL: "https://one.invalid/v1", CredentialRef: "provider-one", Enabled: true},
		{ID: "two", DisplayName: "Two", BaseURL: "https://two.invalid/v1", CredentialRef: "provider-two", Enabled: true},
		{ID: "claude", DisplayName: "Claude", BaseURL: "https://claude.invalid", Protocol: "anthropic", CredentialRef: "provider-claude", Enabled: true},
		{ID: "disabled", DisplayName: "Disabled", BaseURL: "https://disabled.invalid/v1", CredentialRef: "provider-disabled", Enabled: false},
	}
	responseMeta := func(name string) *config.ModelMetadata {
		return &config.ModelMetadata{DisplayName: name, APIs: []string{"responses"}, ContextWindow: 100000, MaxOutputTokens: 8000, SupportsTools: &yes, Source: "manual"}
	}
	mappings := []config.ModelMapping{
		{ID: "one-id", SourceProvider: "one", SourceModel: "same-source", DownstreamModel: "one-public", Order: 2, Enabled: true, Metadata: responseMeta("One response")},
		{ID: "two-id", SourceProvider: "two", SourceModel: "same-source", DownstreamModel: "two-public", Order: 1, Enabled: true, Metadata: responseMeta("Two response")},
		{ID: "chat-id", SourceProvider: "one", SourceModel: "chat-source", DownstreamModel: "chat-public", Order: 3, Enabled: true, Metadata: &config.ModelMetadata{APIs: []string{"chat"}, ContextWindow: 10000, MaxOutputTokens: 1000}},
		{ID: "claude-id", SourceProvider: "claude", SourceModel: "claude-source", DownstreamModel: "claude-public", Order: 4, Enabled: true},
		{ID: "disabled-id", SourceProvider: "disabled", SourceModel: "disabled-source", DownstreamModel: "disabled-public", Order: 5, Enabled: true},
		{ID: "unknown-id", SourceProvider: "one", SourceModel: "unknown-source", DownstreamModel: "unknown-public", Order: 6, Enabled: true},
	}
	h := config.Default()
	h.Providers = &providers
	h.ModelMappings = &mappings

	all := Models(h, "")
	if len(all) != 5 || all[0].ProviderID != "two" || all[1].ProviderID != "one" || all[2].SourceModel != "chat-source" || all[3].Protocol != "anthropic" {
		t.Fatalf("all enabled native mappings changed ownership/order: %+v", all)
	}
	codex := Models(h, "codex")
	if len(codex) != 2 || codex[0].ProviderID != "two" || codex[1].ProviderID != "one" || codex[0].SourceModel != "same-source" || codex[1].SourceModel != "same-source" {
		t.Fatalf("Codex catalog merged same-source providers or admitted unknown capability: %+v", codex)
	}
	claude := Models(h, "claude")
	if len(claude) != 1 || claude[0].ProviderID != "claude" || claude[0].Protocol != "anthropic" || claude[0].SourceModel != "claude-source" {
		t.Fatalf("Claude catalog was not native-only: %+v", claude)
	}

	before, _ := json.Marshal(h)
	*codex[0].Metadata.SupportsTools = false
	codex[0].Metadata.APIs[0] = "chat"
	after, _ := json.Marshal(h)
	if !bytes.Equal(before, after) {
		t.Fatal("catalog metadata mutation leaked into configuration snapshot")
	}
}

func TestP0CrossCodexCatalogDoesNotInventUnknownCapabilities(t *testing.T) {
	m := Model{
		ID: "id", ProviderID: "provider", ProviderName: "Synthetic", SourceModel: "private-source",
		PublicModel: "public-model", Protocol: "openai",
		Metadata: &config.ModelMetadata{APIs: []string{"responses"}, ContextWindow: 16000, MaxOutputTokens: 2000},
	}
	b, err := BuildCodex([]Model{m})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("private-source")) || bytes.Contains(b, []byte("provider")) {
		t.Fatalf("native Codex catalog exposed routing identity: %s", b)
	}
	var root struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(b, &root); err != nil || len(root.Models) != 1 {
		t.Fatalf("invalid native catalog output: err=%v body=%s", err, b)
	}
	row := root.Models[0]
	for _, field := range []string{"input_modalities", "supported_reasoning_levels", "experimental_supported_tools"} {
		if string(row[field]) != "[]" {
			t.Fatalf("unknown capability %s was not represented as empty: %s", field, row[field])
		}
	}
	for _, field := range []string{"supports_reasoning_summaries", "supports_parallel_tool_calls", "supports_image_detail_original", "supports_search_tool"} {
		if string(row[field]) != "false" {
			t.Fatalf("unknown capability %s was advertised: %s", field, row[field])
		}
	}
	if _, ok := row["default_reasoning_level"]; ok {
		t.Fatal("missing reasoning capability was invented")
	}
}
