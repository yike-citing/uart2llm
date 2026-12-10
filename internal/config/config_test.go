package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTransactionalValidationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	for _, patch := range []string{`{"api_listen":"0.0.0.0:8765"}`, `{"upstream_url":"http://insecure"}`, `{"max_concurrent":33}`, `{"queue_timeout_seconds":121}`, `{"baud":null}`, `{"typo":1}`} {
		var p map[string]json.RawMessage
		json.Unmarshal([]byte(patch), &p)
		if _, e = s.Update(p); e == nil {
			t.Fatalf("accepted %s", patch)
		}
		if s.Get() != Default() {
			t.Fatal("invalid patch altered settings")
		}
	}
	if _, e = s.Update(map[string]json.RawMessage{"baud": json.RawMessage("921600")}); e != nil {
		t.Fatal(e)
	}
	s, e = Open(dir)
	if e != nil || s.Get().Baud != 921600 {
		t.Fatal("config not persisted")
	}
}

func TestLegacyOpenAIMigrationMatrix(t *testing.T) {
	const base = `{"api_listen":"localhost:8765","admin_listen":"localhost:8766","upstream_url":"https://api.openai.com/v1","serial_port":"","baud":115200,"flow_control":false,"connect_timeout_seconds":30,"header_timeout_seconds":120,"idle_timeout_seconds":120,"max_concurrent":4`
	for _, tc := range []struct {
		name, suffix string
		unified      bool
	}{
		{"disabled", `}`, true},
		{"same-shared", `,"responses_enabled":true,"responses_url":"https://api.openai.com/v1","responses_key_source":"shared"}`, true},
		{"different-shared", `,"responses_enabled":true,"responses_url":"https://api.deepseek.com","responses_key_source":"shared"}`, false},
		{"same-dedicated", `,"responses_enabled":true,"responses_url":"https://api.openai.com/v1","responses_key_source":"dedicated"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(base+tc.suffix), 0600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if h := s.Get(); h.OpenAIUnified != tc.unified || h.OpenAIKeySource != OpenAIKeySourceOpenAI {
				t.Fatalf("migration mismatch: %+v", h)
			}
		})
	}
}

func TestOpenAIMigrationKeepsEffectiveLegacyCredential(t *testing.T) {
	for _, tc := range []struct {
		keySource, wantSource, wantSlot string
	}{{"shared", OpenAIKeySourceOpenAI, "upstream-key"}, {"dedicated", OpenAIKeySourceResponses, "responses-key"}} {
		t.Run(tc.keySource, func(t *testing.T) {
			dir := t.TempDir()
			raw := `{"api_listen":"localhost:8765","admin_listen":"localhost:8766","upstream_url":"https://chat.example/v1","responses_enabled":true,"responses_url":"https://responses.example","responses_key_source":"` + tc.keySource + `","serial_port":"","baud":115200,"flow_control":false,"connect_timeout_seconds":30,"header_timeout_seconds":120,"idle_timeout_seconds":120,"max_concurrent":4}`
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			planned, err := s.Get().ResolveOpenAIMigration(OpenAIKeySourceResponses)
			if err != nil || planned.UpstreamURL != "https://responses.example" || planned.OpenAIKeySource != tc.wantSource || planned.OpenAICredentialSlot() != tc.wantSlot {
				t.Fatalf("bad migration plan: %+v err=%v", planned, err)
			}
			migrated, err := s.MigrateOpenAI(OpenAIKeySourceResponses)
			if err != nil || !migrated.OpenAIUnified || migrated.OpenAICredentialSlot() != tc.wantSlot {
				t.Fatalf("migration failed: %+v err=%v", migrated, err)
			}
			reopened, err := Open(dir)
			if err != nil || !reopened.Get().OpenAIUnified || reopened.Get().OpenAICredentialSlot() != tc.wantSlot {
				t.Fatalf("migration did not persist: %+v err=%v", reopened.Get(), err)
			}
			if _, err = reopened.MigrateOpenAI(OpenAIKeySourceOpenAI); err == nil || reopened.Get().OpenAICredentialSlot() != tc.wantSlot {
				t.Fatal("repeated migration changed an already unified credential slot")
			}
		})
	}
}

func TestLegacyOpenAIFieldsRequireMigration(t *testing.T) {
	dir := t.TempDir()
	raw := `{"api_listen":"localhost:8765","admin_listen":"localhost:8766","upstream_url":"https://chat.example/v1","responses_enabled":true,"responses_url":"https://responses.example","responses_key_source":"shared","serial_port":"","baud":115200,"flow_control":false,"connect_timeout_seconds":30,"header_timeout_seconds":120,"idle_timeout_seconds":120,"max_concurrent":4}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, patch := range []map[string]json.RawMessage{
		{"upstream_url": json.RawMessage(`"https://new.example/v1"`)},
		{"responses_url": json.RawMessage(`"https://new.example"`)},
		{"openai_key_source": json.RawMessage(`"responses"`)},
	} {
		if _, err = s.Update(patch); err == nil {
			t.Fatalf("legacy managed field accepted: %#v", patch)
		}
	}
}

func TestNativeProtocolConfigurationRejectsUnsafeValues(t *testing.T) {
	h := Default()
	for _, mutate := range []func(*Host){
		func(h *Host) { h.ResponsesEnabled = true },
		func(h *Host) { h.ResponsesURL = "http://insecure.invalid" },
		func(h *Host) { h.AnthropicURL = "https://user:pass@example.invalid/v1" },
		func(h *Host) { h.ResponsesKeySource = "environment" },
	} {
		candidate := h
		mutate(&candidate)
		if candidate.Validate() == nil {
			t.Fatalf("accepted unsafe native config: %+v", candidate)
		}
	}
}

func TestSchemaHidesLegacyOpenAIFields(t *testing.T) {
	fields := map[string]map[string]any{}
	for _, field := range Schema() {
		fields[field["name"].(string)] = field
	}
	for _, name := range []string{"responses_enabled", "responses_url", "responses_key_source", "openai_unified", "openai_key_source"} {
		if _, ok := fields[name]; ok {
			t.Fatalf("managed migration field exposed: %s", name)
		}
	}
	enum, ok := fields["anthropic_key_source"]["enum"].([]string)
	if !ok || len(enum) != 2 || enum[0] != "shared" || enum[1] != "dedicated" {
		t.Fatalf("anthropic enum mismatch: %#v", fields["anthropic_key_source"]["enum"])
	}
}

func TestProviderMergePreservesAliasesAndDisambiguates(t *testing.T) {
	providers := []Provider{
		{ID: "one", DisplayName: "One", BaseURL: "https://one.example/v1", CredentialRef: "custom-one", Enabled: true, TimeoutSeconds: 30},
		{ID: "other", DisplayName: "Other", BaseURL: "https://other.example/v1", CredentialRef: "custom-other", Enabled: false, TimeoutSeconds: 30},
	}
	mappings := []ModelMapping{
		{SourceProvider: "one", SourceModel: "existing", DownstreamModel: "alias", Enabled: true},
		{SourceProvider: "one", SourceModel: "disabled", DownstreamModel: "disabled-alias", Enabled: false},
		{SourceProvider: "other", SourceModel: "same", DownstreamModel: "same", Enabled: false},
	}
	merged, added, err := MergeProviderModels(providers, mappings, "one", []string{"existing", "fresh", "same"})
	if err != nil || added != 2 || len(merged) != 5 {
		t.Fatalf("merge=%#v added=%d err=%v", merged, added, err)
	}
	if merged[0].DownstreamModel != "alias" || merged[1].Enabled || merged[1].DownstreamModel != "disabled-alias" {
		t.Fatalf("existing aliases changed: %#v", merged)
	}
	if merged[3].DownstreamModel != "fresh" || merged[4].DownstreamModel != "one/same" {
		t.Fatalf("unexpected deterministic names: %#v", merged)
	}
}

func TestStoreSnapshotDeepCopiesProviderSlicesAndCAS(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	providers := []Provider{{ID: "one", DisplayName: "One", BaseURL: "https://one.example/v1", CredentialRef: "custom-one", Enabled: true, TimeoutSeconds: 30, Headers: map[string]string{"X-Test": "one"}}}
	raw, _ := json.Marshal(providers)
	if _, err = s.Update(map[string]json.RawMessage{"providers": raw}); err != nil {
		t.Fatal(err)
	}
	h, revision := s.Snapshot()
	(*h.Providers)[0].Headers["X-Test"] = "mutated"
	if got := (*s.Get().Providers)[0].Headers["X-Test"]; got != "one" {
		t.Fatalf("snapshot mutated store: %q", got)
	}
	if _, err = s.UpdateAtRevision(map[string]json.RawMessage{"upstream_url": json.RawMessage(`"https://new.example/v1"`)}, &revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateAtRevision(map[string]json.RawMessage{"upstream_url": json.RawMessage(`"https://stale.example/v1"`)}, &revision); err == nil {
		t.Fatal("stale CAS update accepted")
	}
}

func TestQueueTimeoutZeroCanBeUpdatedAgain(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(map[string]json.RawMessage{"queue_timeout_seconds": json.RawMessage("0")}); err != nil {
		t.Fatalf("set queue_timeout_seconds=0: %v", err)
	}
	h, err := s.Update(map[string]json.RawMessage{"queue_timeout_seconds": json.RawMessage("30")})
	if err != nil {
		t.Fatalf("restore queue_timeout_seconds=30 after 0 failed: %v", err)
	}
	if h.QueueTimeout != 30 {
		t.Fatalf("expected QueueTimeout 30, got %d", h.QueueTimeout)
	}
}
