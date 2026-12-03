package pricing

import (
	"testing"

	"uart2llm/internal/config"
	"uart2llm/internal/usage"
)

func TestLookupAndLongestPrefixMatch(t *testing.T) {
	rate, ok := Lookup("gpt-4o-mini-2024-07-18", "", nil)
	if !ok || rate.ModelPattern != "gpt-4o-mini*" || rate.Currency != "USD" || rate.InputPerM != 0.15 {
		t.Fatalf("unexpected gpt-4o-mini match: %+v ok=%v", rate, ok)
	}

	rate, ok = Lookup("my-alias", "deepseek-ai/DeepSeek-Reasoner", nil)
	if !ok || rate.Currency != "CNY" || rate.OutputPerM != 16.0 {
		t.Fatalf("unexpected normalized source match: %+v ok=%v", rate, ok)
	}

	overrides := []config.ModelPrice{
		{ModelPattern: "my-alias", Currency: "USD", InputPerM: 1.0, OutputPerM: 2.0},
	}
	rate, ok = Lookup("my-alias", "deepseek-chat", overrides)
	if !ok || rate.ModelPattern != "my-alias" || rate.Currency != "USD" || rate.InputPerM != 1.0 {
		t.Fatalf("override did not take precedence: %+v ok=%v", rate, ok)
	}
}

func TestCalculateMicros(t *testing.T) {
	tokens := &usage.Tokens{
		Input:      1500,
		FreshInput: 1000,
		CacheRead:  400,
		CacheWrite: 100,
		Output:     200,
		Total:      1700,
	}
	cost, currency := Calculate("claude-sonnet-4-20250514", "", tokens, nil)
	if cost == nil || currency != "USD" {
		t.Fatalf("missing cost: cost=%v currency=%q", cost, currency)
	}
	// 1000*3.0 + 400*0.3 + 100*3.75 + 200*15.0 = 3000 + 120 + 375 + 3000 = 6495
	if *cost != 6495 {
		t.Fatalf("cost=%d, want 6495", *cost)
	}

	if costNil, curNil := Calculate("claude-sonnet-4", "", nil, nil); costNil != nil || curNil != "" {
		t.Fatalf("expected nil cost for nil tokens: %v %q", costNil, curNil)
	}
	if costUnk, curUnk := Calculate("unknown-model", "", tokens, nil); costUnk != nil || curUnk != "" {
		t.Fatalf("expected nil cost for unknown model: %v %q", costUnk, curUnk)
	}
}
