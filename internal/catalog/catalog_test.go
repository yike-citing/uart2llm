package catalog

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"uart2llm/internal/config"
)

func syntheticMetadata() *config.ModelMetadata {
	yes := true
	return &config.ModelMetadata{DisplayName: "Synthetic model", APIs: []string{"responses"}, ContextWindow: 128000, MaxOutputTokens: 8192, InputModalities: []string{"text", "image"}, ReasoningEfforts: []string{"low", "high"}, SupportsTools: &yes, Source: "manual"}
}

func syntheticHost() config.Host {
	providers := []config.Provider{
		{ID: "one", DisplayName: "Provider One", BaseURL: "https://one.invalid/v1", Enabled: true, CredentialRef: "provider-one"},
		{ID: "two", DisplayName: "Provider Two", BaseURL: "https://two.invalid/v1", Enabled: true, CredentialRef: "provider-two"},
		{ID: "anthropic", DisplayName: "Anthropic Native", BaseURL: "https://anthropic.invalid", Protocol: "anthropic", Enabled: true, CredentialRef: "provider-anthropic"},
		{ID: "disabled", DisplayName: "Disabled", BaseURL: "https://disabled.invalid/v1", Enabled: false, CredentialRef: "provider-disabled"},
	}
	mappings := []config.ModelMapping{
		{ID: "mapping-one", SourceProvider: "one", SourceModel: "same", DownstreamModel: "public-one", Order: 2, Enabled: true, Metadata: syntheticMetadata()},
		{ID: "mapping-two", SourceProvider: "two", SourceModel: "same", DownstreamModel: "public-two", Order: 1, Enabled: true, Metadata: syntheticMetadata()},
		{ID: "mapping-chat", SourceProvider: "one", SourceModel: "chat", DownstreamModel: "chat-only", Order: 3, Enabled: true, Metadata: &config.ModelMetadata{APIs: []string{"chat"}, ContextWindow: 10000, MaxOutputTokens: 1000}},
		{ID: "mapping-unknown", SourceProvider: "one", SourceModel: "unknown", DownstreamModel: "unknown", Order: 4, Enabled: true, Capabilities: []string{"responses"}},
		{ID: "mapping-claude", SourceProvider: "anthropic", SourceModel: "native", DownstreamModel: "claude-public", Order: 5, Enabled: true},
		{ID: "mapping-disabled", SourceProvider: "one", SourceModel: "disabled", DownstreamModel: "disabled", Enabled: false},
		{ID: "mapping-provider-disabled", SourceProvider: "disabled", SourceModel: "disabled-provider", DownstreamModel: "disabled-provider", Enabled: true, Metadata: syntheticMetadata()},
	}
	h := config.Default()
	h.Providers = &providers
	h.ModelMappings = &mappings
	return h
}

func TestModelsFiltersNativeProtocolsDeclaredCapabilitiesAndEnabledState(t *testing.T) {
	h := syntheticHost()
	all := Models(h, "")
	if len(all) != 5 || all[0].PublicModel != "public-two" || all[1].PublicModel != "public-one" {
		t.Fatalf("published models/order: %+v", all)
	}
	codex := Models(h, "codex")
	if len(codex) != 2 || codex[0].ProviderID != "two" || codex[1].ProviderID != "one" || codex[0].SourceModel != "same" || codex[0].ID != "mapping-two" {
		t.Fatalf("duplicate sources changed ownership: %+v", codex)
	}
	claude := Models(h, "claude")
	if len(claude) != 1 || claude[0].PublicModel != "claude-public" || claude[0].Protocol != "anthropic" {
		t.Fatalf("Claude catalog is not native: %+v", claude)
	}
	for _, models := range [][]Model{Models(config.Default(), ""), Models(h, "unsupported")} {
		b, _ := json.Marshal(models)
		if string(b) != "[]" {
			t.Fatalf("empty catalog is not []: %s", b)
		}
	}
}

func TestModelsMetadataIsolation(t *testing.T) {
	h := syntheticHost()
	before, _ := json.Marshal(h)
	models := Models(h, "")
	m := models[0].Metadata
	m.APIs[0] = "chat"
	m.InputModalities[0] = "image"
	m.ReasoningEfforts[0] = "none"
	*m.SupportsTools = false
	m.DisplayName = "changed"
	after, _ := json.Marshal(h)
	if !bytes.Equal(before, after) {
		t.Fatal("catalog metadata mutation changed config")
	}
}

// This fixture contains synthetic values in the native model_catalog_json shape
// documented by the captured CC Switch codex_native_responses_template.json,
// rather than the unrelated OpenAI /v1/models {object,data} shape.
func TestBuildCodexSyntheticNativeCompatibilityFixture(t *testing.T) {
	fixture, err := os.ReadFile("testdata/codex-native.fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(fixture, &want); err != nil {
		t.Fatal(err)
	}
	m := Model{ID: "mapping-one", ProviderID: "one", ProviderName: "Provider One", SourceModel: "private-source", PublicModel: "public-one", Protocol: "openai", Metadata: syntheticMetadata()}
	encoded, err := BuildCodex([]Model{m})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("native catalog mismatch:\ngot: %s\nwant: %s", encoded, fixture)
	}
	if bytes.Contains(encoded, []byte("private-source")) || bytes.Contains(encoded, []byte("provider-one")) {
		t.Fatal("native catalog exposed private routing data")
	}
	if _, ok := got["data"]; ok {
		t.Fatal("generated standard API model list instead of native catalog")
	}
}

func TestBuildCodexRejectsEmptyInvalidAndDuplicateCatalogs(t *testing.T) {
	good := Models(syntheticHost(), "codex")[0]
	if _, err := BuildCodex(nil); err == nil {
		t.Fatal("empty catalog accepted")
	}
	if _, err := BuildCodex([]Model{good, good}); err == nil {
		t.Fatal("duplicate public model accepted")
	}
	for _, mutate := range []func(*Model){
		func(m *Model) { m.Protocol = "anthropic" },
		func(m *Model) { m.PublicModel = "" },
		func(m *Model) { m.PublicModel = "bad\nslug" },
		func(m *Model) { m.Metadata = nil },
		func(m *Model) { m.Metadata.APIs = []string{"chat"} },
		func(m *Model) { m.Metadata.ContextWindow = 0 },
		func(m *Model) { m.Metadata.MaxOutputTokens = 0 },
		func(m *Model) { m.Metadata.MaxOutputTokens = m.Metadata.ContextWindow + 1 },
		func(m *Model) { m.Metadata.InputModalities = []string{"video"} },
		func(m *Model) { m.Metadata.ReasoningEfforts = []string{"typo"} },
	} {
		bad := good
		bad.Metadata = cloneMetadata(good.Metadata)
		mutate(&bad)
		if _, err := BuildCodex([]Model{bad}); err == nil {
			t.Fatalf("invalid catalog model accepted: %+v", bad)
		}
		h := syntheticHost()
		(*h.ModelMappings)[0].Metadata = bad.Metadata
		if bad.Metadata != nil && (bad.Metadata.Validate() != nil || bad.Metadata.ContextWindow <= 0 || bad.Metadata.MaxOutputTokens <= 0 || bad.Metadata.APIs[0] != "responses") {
			if got := Models(h, "codex"); len(got) != 1 {
				t.Fatalf("invalid metadata remained eligible: %+v", got)
			}
		}
	}
	if _, err := BuildCodex(make([]Model, config.MaxModelMappings+1)); err == nil {
		t.Fatal("unbounded catalog accepted")
	}
}

func TestBuildCodexDoesNotInventOptionalCapabilities(t *testing.T) {
	m := Model{PublicModel: "text-model", Protocol: "openai", Metadata: &config.ModelMetadata{APIs: []string{"responses"}, ContextWindow: 8000, MaxOutputTokens: 1000}}
	b, err := BuildCodex([]Model{m})
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatal(err)
	}
	row := root.Models[0]
	for _, name := range []string{"input_modalities", "supported_reasoning_levels", "experimental_supported_tools"} {
		if string(row[name]) != "[]" {
			t.Fatalf("unknown capability %s advertised as %s", name, row[name])
		}
	}
	for _, name := range []string{"supports_reasoning_summaries", "supports_parallel_tool_calls", "supports_image_detail_original", "supports_search_tool"} {
		if string(row[name]) != "false" {
			t.Fatalf("unknown capability %s advertised", name)
		}
	}
	if _, ok := row["default_reasoning_level"]; ok {
		t.Fatal("reasoning effort invented")
	}
	if !strings.Contains(string(row["display_name"]), "text-model") {
		t.Fatal("missing public-name display fallback")
	}
}
