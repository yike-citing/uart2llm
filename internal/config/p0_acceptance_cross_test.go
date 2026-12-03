package config

import (
	"encoding/json"
	"testing"
)

func TestP0CrossIdentityLifecycleAcrossProvidersAndAliases(t *testing.T) {
	s := aggregationStore(t)
	initial := []ModelMapping{
		{SourceProvider: "one", SourceModel: "same", DownstreamModel: "one-first", Order: 1, Enabled: true},
		{SourceProvider: "one", SourceModel: "same", DownstreamModel: "one-second", Order: 2, Enabled: true},
		{SourceProvider: "two", SourceModel: "same", DownstreamModel: "two-same", Order: 3, Enabled: true},
	}
	h, err := s.Update(mappingPatch(t, initial))
	if err != nil {
		t.Fatal(err)
	}
	old := append([]ModelMapping(nil), (*h.ModelMappings)...)
	if old[0].ID == "" || old[1].ID == "" || old[2].ID == "" {
		t.Fatalf("store did not assign mapping identities: %+v", old)
	}

	// A normal editor can rename aliases while retaining explicit identities.
	explicit := []ModelMapping{old[2], old[1], old[0]}
	explicit[0].DownstreamModel = "two-renamed"
	explicit[1].DownstreamModel = "one-second-renamed"
	if _, err := s.Update(mappingPatch(t, explicit)); err != nil {
		t.Fatalf("explicit alias edit rejected: %v", err)
	}

	// A legacy editor omits IDs and reorders rows. Exact aliases claim their
	// previous IDs first; the remaining same-source rename must use the only
	// unclaimed identity, without crossing provider boundaries.
	current := *s.Get().ModelMappings
	legacy := []ModelMapping{current[0], current[2], current[1]}
	legacy[0].ID = ""
	legacy[1].ID = ""
	legacy[2].ID = ""
	legacy[0].DownstreamModel = "two-legacy-rename"
	legacy[1].DownstreamModel = "one-first"
	legacy[2].DownstreamModel = "one-second-renamed"
	h, err = s.Update(mappingPatch(t, legacy))
	if err != nil {
		t.Fatalf("legacy reorder/rename rejected: %v", err)
	}
	got := *h.ModelMappings
	if got[0].ID != old[2].ID || got[1].ID != old[0].ID || got[2].ID != old[1].ID {
		t.Fatalf("legacy identity migration crossed aliases/providers: got=%+v old=%+v", got, old)
	}

	// Deletion followed by recreation must create a fresh identity, even when
	// the source provider/model and public alias are reused.
	if _, err := s.Update(mappingPatch(t, []ModelMapping{})); err != nil {
		t.Fatal(err)
	}
	h, err = s.Update(mappingPatch(t, []ModelMapping{{SourceProvider: "one", SourceModel: "same", DownstreamModel: "one-first", Enabled: true}}))
	if err != nil {
		t.Fatal(err)
	}
	if recreated := (*h.ModelMappings)[0].ID; recreated == old[0].ID || recreated == old[1].ID || recreated == old[2].ID || recreated == "" {
		t.Fatalf("deleted mapping identity was reused: %q", recreated)
	}

	// A stale explicit ID cannot silently attach the recreated mapping to the
	// previous route.
	stale := (*h.ModelMappings)[0]
	stale.ID = old[0].ID
	if _, err := s.Update(mappingPatch(t, []ModelMapping{stale})); err == nil {
		t.Fatal("stale deleted mapping identity was accepted")
	}
}

func TestP0CrossSelectivePublicationUsesCASAndPreservesSameSourceRows(t *testing.T) {
	s := aggregationStore(t)
	seed := []ModelMapping{{
		SourceProvider: "one", SourceModel: "same", DownstreamModel: "kept-alias", Enabled: false,
		Metadata: &ModelMetadata{APIs: []string{"chat"}},
	}}
	if _, err := s.Update(mappingPatch(t, seed)); err != nil {
		t.Fatal(err)
	}
	revision := s.Revision()
	h, next, added, err := s.AddProviderModelsAtRevision("two", []string{"same", "selected", "selected"}, revision)
	if err != nil || added != 2 || next != revision+1 {
		t.Fatalf("selective publication: added=%d revision=%d err=%v", added, next, err)
	}
	rows := *h.ModelMappings
	if len(rows) != 3 || rows[0].DownstreamModel != "kept-alias" || rows[0].Enabled || rows[0].Metadata == nil {
		t.Fatalf("existing disabled alias was changed or lost: %+v", rows)
	}
	// The original source is exposed as kept-alias, so the public name same is
	// still available. Provider prefixes are needed only for public-name clashes.
	if rows[1].SourceProvider != "two" || rows[1].SourceModel != "same" || rows[1].DownstreamModel != "same" || rows[2].SourceModel != "selected" {
		t.Fatalf("selected subset did not preserve provider/source identity: %+v", rows)
	}
	if rows[1].ID == "" || rows[2].ID == "" {
		t.Fatal("published mappings have no assigned identities")
	}

	if _, _, _, err := s.AddProviderModelsAtRevision("two", []string{"unselected"}, revision); err == nil {
		t.Fatal("stale publication revision was accepted")
	}
	if len(*s.Get().ModelMappings) != len(rows) {
		t.Fatal("stale publication partially changed the catalog")
	}

	// Ensure this test exercises the JSON boundary used by admin publication.
	encoded, err := json.Marshal(*s.Get().ModelMappings)
	if err != nil || len(encoded) == 0 {
		t.Fatalf("published mapping snapshot was not serializable: %v", err)
	}
}
