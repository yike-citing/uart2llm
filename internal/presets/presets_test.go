package presets

import "testing"

func TestPresetsCoverMajorProvidersAndValidURLs(t *testing.T) {
	list := List()
	if len(list) < 10 {
		t.Fatalf("expected >= 10 presets, got %d", len(list))
	}
	seen := map[string]bool{}
	for _, p := range list {
		if p.ID == "" || seen[p.ID] {
			t.Fatalf("duplicate or empty preset ID %q", p.ID)
		}
		seen[p.ID] = true
		if p.Protocol != "openai" && p.Protocol != "anthropic" {
			t.Fatalf("preset %s invalid protocol %q", p.ID, p.Protocol)
		}
		for _, m := range p.Models {
			if err := m.Metadata.Validate(); err != nil {
				t.Fatalf("preset %s model %s invalid metadata: %v", p.ID, m.ID, err)
			}
		}
	}
}

func TestInferModelMetadataRecognizesFamiliesAndFallsBackSafely(t *testing.T) {
	meta, ok := InferModelMetadata("openai", "gpt-5")
	if !ok || meta.ContextWindow != 400000 || meta.Source != "inferred" || len(meta.APIs) != 2 {
		t.Fatalf("unexpected gpt-5 inference: %+v ok=%v", meta, ok)
	}
	meta, ok = InferModelMetadata("openai", "deepseek-chat")
	if !ok || meta.APIs[0] != "chat" || meta.ContextWindow != 128000 {
		t.Fatalf("unexpected deepseek inference: %+v ok=%v", meta, ok)
	}
	meta, ok = InferModelMetadata("anthropic", "claude-sonnet-4-5")
	if !ok || meta.APIs[0] != "anthropic" || meta.ContextWindow != 200000 {
		t.Fatalf("unexpected claude inference: %+v ok=%v", meta, ok)
	}
	meta, ok = InferModelMetadata("openai", "custom-unknown-finetune")
	if ok || meta.ContextWindow != 128000 || meta.MaxOutputTokens != 16384 || meta.Source != "inferred" {
		t.Fatalf("unexpected fallback inference: %+v ok=%v", meta, ok)
	}
}
