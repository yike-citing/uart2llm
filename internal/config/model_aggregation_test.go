package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func aggregationProviders() []Provider {
	return []Provider{
		{ID: "one", DisplayName: "One", BaseURL: "https://one.example/v1", CredentialRef: "provider-one", Enabled: true},
		{ID: "two", DisplayName: "Two", BaseURL: "https://two.example/v1", CredentialRef: "provider-two", Enabled: true},
	}
}

func mappingPatch(t *testing.T, mappings []ModelMapping) map[string]json.RawMessage {
	t.Helper()
	b, err := json.Marshal(mappings)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]json.RawMessage{"model_mappings": b}
}

func aggregationStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, _ := json.Marshal(aggregationProviders())
	if _, err := s.Update(map[string]json.RawMessage{"providers": p}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLegacyMappingIDsPersistBeforeFirstEdit(t *testing.T) {
	dir := t.TempDir()
	providers := aggregationProviders()
	mappings := []ModelMapping{
		{SourceProvider: "one", SourceModel: "same", DownstreamModel: "legacy-alias", Enabled: true},
		{SourceProvider: "two", SourceModel: "same", DownstreamModel: "other-alias", Enabled: false},
	}
	h := Default()
	h.Providers = &providers
	h.ModelMappings = &mappings
	b, _ := json.Marshal(h)
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(b, &raw)
	raw["future_setting"] = json.RawMessage(`{"keep":true}`)
	b, _ = json.Marshal(raw)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := *s.Get().ModelMappings
	if first[0].ID == "" || first[1].ID == "" || first[0].ID == first[1].ID {
		t.Fatalf("unstable migration: %+v", first)
	}
	persisted, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(persisted, &raw)
	if !bytes.Contains(raw["future_setting"], []byte("true")) || !bytes.Contains(raw["model_mappings"], []byte(first[0].ID)) {
		t.Fatal("migration lost existing data or failed to save IDs")
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, *reopened.Get().ModelMappings) {
		t.Fatal("reopen regenerated IDs")
	}
	if first[0].DownstreamModel != "legacy-alias" || first[1].Enabled {
		t.Fatal("legacy routing changed")
	}
}

func TestMappingIdentityRenameReorderAndLegacyWrites(t *testing.T) {
	s := aggregationStore(t)
	initial := []ModelMapping{
		{SourceProvider: "one", SourceModel: "same", DownstreamModel: "first", Enabled: true},
		{SourceProvider: "one", SourceModel: "same", DownstreamModel: "second", Enabled: true},
	}
	h, err := s.Update(mappingPatch(t, initial))
	if err != nil {
		t.Fatal(err)
	}
	old := *h.ModelMappings
	rows := []ModelMapping{old[1], old[0]}
	rows[0].DownstreamModel = "renamed"
	h, err = s.Update(mappingPatch(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	if (*h.ModelMappings)[0].ID != old[1].ID {
		t.Fatal("explicit alias rename changed ID")
	}
	// A legacy client omits IDs and reorders aliases for the same source.
	rows = []ModelMapping{(*h.ModelMappings)[1], (*h.ModelMappings)[0]}
	for i := range rows {
		rows[i].ID = ""
	}
	h, err = s.Update(mappingPatch(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	if (*h.ModelMappings)[0].ID != old[0].ID || (*h.ModelMappings)[1].ID != old[1].ID {
		t.Fatal("legacy reordering swapped IDs")
	}
	rows = cloneMappings(*h.ModelMappings)
	rows[1].ID = ""
	rows[1].DownstreamModel = "renamed-again"
	h, err = s.Update(mappingPatch(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	if (*h.ModelMappings)[1].ID != old[1].ID {
		t.Fatal("unambiguous legacy alias rename changed ID")
	}
}

func TestMappingIdentityRejectsRebindingDuplicateAndStaleIDs(t *testing.T) {
	s := aggregationStore(t)
	h, err := s.Update(mappingPatch(t, []ModelMapping{{SourceProvider: "one", SourceModel: "source", DownstreamModel: "alias", Enabled: true}}))
	if err != nil {
		t.Fatal(err)
	}
	old := (*h.ModelMappings)[0]
	before, _ := os.ReadFile(s.path)
	revision := s.Revision()
	for _, mutate := range []func(*ModelMapping){
		func(m *ModelMapping) { m.SourceProvider = "two" },
		func(m *ModelMapping) { m.SourceModel = "different" },
		func(m *ModelMapping) { m.ID = "client-supplied" },
	} {
		m := old
		mutate(&m)
		if _, err := s.Update(mappingPatch(t, []ModelMapping{m})); err == nil {
			t.Fatal("accepted identity rebinding")
		}
		if s.Revision() != revision {
			t.Fatal("rejected update changed revision")
		}
	}
	duplicate := old
	duplicate.DownstreamModel = "another"
	duplicate.Enabled = false
	if _, err := s.Update(mappingPatch(t, []ModelMapping{old, duplicate})); err == nil {
		t.Fatal("duplicate ID accepted for disabled mapping")
	}
	after, _ := os.ReadFile(s.path)
	if !bytes.Equal(before, after) {
		t.Fatal("rejected patch changed disk")
	}
	if _, err := s.Update(mappingPatch(t, []ModelMapping{})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(mappingPatch(t, []ModelMapping{old})); err == nil {
		t.Fatal("stale deleted identity reused")
	}
	old.ID = ""
	h, err = s.Update(mappingPatch(t, []ModelMapping{old}))
	if err != nil {
		t.Fatal(err)
	}
	if (*h.ModelMappings)[0].ID == "" || (*h.ModelMappings)[0].ID == (*sGetFromBytes(t, before).ModelMappings)[0].ID {
		t.Fatal("recreated route reused identity")
	}
}

func sGetFromBytes(t *testing.T, b []byte) Host {
	t.Helper()
	var h Host
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMetadataDeepCopiesEverySnapshotAndMerge(t *testing.T) {
	s := aggregationStore(t)
	yes := true
	rows := []ModelMapping{{SourceProvider: "one", SourceModel: "source", DownstreamModel: "alias", Enabled: true, Capabilities: []string{"legacy"}, Metadata: &ModelMetadata{DisplayName: "Display", APIs: []string{"responses"}, InputModalities: []string{"text", "image"}, ReasoningEfforts: []string{"high"}, ContextWindow: 100000, MaxOutputTokens: 4000, SupportsTools: &yes, Source: "manual"}}}
	h, err := s.Update(mappingPatch(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	assertIsolated := func(host Host) {
		m := &(*host.ModelMappings)[0]
		m.Capabilities[0] = "changed"
		m.Metadata.APIs[0] = "chat"
		m.Metadata.InputModalities[0] = "image"
		m.Metadata.ReasoningEfforts[0] = "low"
		*m.Metadata.SupportsTools = false
		m.Metadata.DisplayName = "changed"
		stored := (*s.Get().ModelMappings)[0]
		if !reflect.DeepEqual(stored.Metadata, rows[0].Metadata) || stored.Capabilities[0] != "legacy" {
			t.Fatal("snapshot mutation leaked to store")
		}
	}
	assertIsolated(h)
	assertIsolated(s.Get())
	snapshot, _ := s.Snapshot()
	assertIsolated(snapshot)
	for _, sorted := range [][]ModelMapping{SortMappings(*s.Get().ModelMappings)} {
		sorted[0].Metadata.APIs[0] = "chat"
	}
	merged, _, err := MergeProviderModels(aggregationProviders(), *s.Get().ModelMappings, "one", []string{"new"})
	if err != nil {
		t.Fatal(err)
	}
	merged[0].Metadata.APIs[0] = "chat"
	if (*s.Get().ModelMappings)[0].Metadata.APIs[0] != "responses" {
		t.Fatal("merge/sort shared metadata")
	}
}

func TestSelectedPublishPreservesAliasDisabledMetadataAndCAS(t *testing.T) {
	s := aggregationStore(t)
	rows := []ModelMapping{{SourceProvider: "one", SourceModel: "old", DownstreamModel: "custom", Enabled: false, Metadata: &ModelMetadata{APIs: []string{"chat"}}}}
	h, err := s.Update(mappingPatch(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	old := (*h.ModelMappings)[0]
	revision := s.Revision()
	h, newRevision, added, err := s.AddProviderModelsAtRevision("one", []string{"old", "selected", "selected"}, revision)
	if err != nil || added != 1 || newRevision != revision+1 {
		t.Fatalf("publish: added=%d revision=%d err=%v", added, newRevision, err)
	}
	if !reflect.DeepEqual((*h.ModelMappings)[0], old) {
		t.Fatal("publish modified disabled alias or metadata")
	}
	newRow := (*h.ModelMappings)[1]
	if newRow.ID == "" || newRow.Metadata != nil || len(newRow.Capabilities) != 0 || newRow.SourceModel != "selected" {
		t.Fatalf("new mapping invented capabilities: %+v", newRow)
	}
	if _, _, _, err := s.AddProviderModelsAtRevision("one", []string{"stale"}, revision); err == nil {
		t.Fatal("stale publish accepted")
	}
	h, _, added, err = s.AddProviderModelsAtRevision("one", []string{"selected"}, newRevision)
	if err != nil || added != 0 || (*h.ModelMappings)[1].ID != newRow.ID {
		t.Fatal("repeated publication changed identity")
	}
}

func TestMetadataValidationAndReservedClientCredentials(t *testing.T) {
	for _, meta := range []*ModelMetadata{
		{APIs: []string{"openai"}}, {APIs: []string{"responses", "responses"}},
		{InputModalities: []string{"video"}}, {ReasoningEfforts: []string{"maximum"}},
		{ContextWindow: -1}, {MaxOutputTokens: -1}, {ContextWindow: 10, MaxOutputTokens: 11},
		{DisplayName: "bad\nname"}, {DisplayName: strings.Repeat("x", 257)}, {Source: "guessed"},
	} {
		if meta.Validate() == nil {
			t.Fatalf("invalid metadata accepted: %+v", meta)
		}
	}
	for _, meta := range []*ModelMetadata{nil, {}, {APIs: []string{"responses"}}, {MaxOutputTokens: 4000}, {ContextWindow: 100000}, {Source: "manual"}} {
		if err := meta.Validate(); err != nil {
			t.Fatalf("partial declaration rejected: %v", err)
		}
	}
	for _, ref := range []string{"client-binding-codex", "CLIENT-BINDING-claude", " client-binding-other "} {
		p := aggregationProviders()[0]
		p.CredentialRef = ref
		if p.Validate() == nil || ValidateProviderCredentialRefs([]Provider{p}) == nil {
			t.Fatalf("binding credential accepted: %q", ref)
		}
	}
}

func TestInvalidLegacyMappingDoesNotRewriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := []byte(`{"model_mappings":[{"source_provider":"missing","source_model":"x","downstream_model":"y","enabled":true}]}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("invalid legacy config accepted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(raw, after) {
		t.Fatal("invalid legacy config was overwritten")
	}
}

func TestStoreRejectsNullCatalogFields(t *testing.T) {
	s := aggregationStore(t)
	for _, field := range []string{"providers", "model_mappings"} {
		if _, err := s.Update(map[string]json.RawMessage{field: json.RawMessage(" null ")}); err == nil {
			t.Fatalf("accepted null %s", field)
		}
	}
}
