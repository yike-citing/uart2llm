// Package pricing estimates token cost in micro-units (1e-6 of currency) from
// built-in model rate tables and user-configured overrides.
package pricing

import (
	"math"
	"strings"

	"uart2llm/internal/config"
	"uart2llm/internal/usage"
)

type RateEntry struct {
	ModelPattern  string  `json:"model_pattern"`
	Currency      string  `json:"currency"`
	InputPerM     float64 `json:"input_per_m"`
	OutputPerM    float64 `json:"output_per_m"`
	CacheReadPerM float64 `json:"cache_read_per_m,omitempty"`
	CacheWritePerM float64 `json:"cache_write_per_m,omitempty"`
	BuiltIn       bool    `json:"built_in"`
}

// BuiltInRates lists conservative per-1M-token reference pricing in USD or CNY.
// Longer / more specific patterns take precedence.
func BuiltInRates() []config.ModelPrice {
	return []config.ModelPrice{
		// Anthropic Claude
		{ModelPattern: "claude-opus-4*", Currency: "USD", InputPerM: 15.0, OutputPerM: 75.0, CacheReadPerM: 1.5, CacheWritePerM: 18.75},
		{ModelPattern: "claude-sonnet-4*", Currency: "USD", InputPerM: 3.0, OutputPerM: 15.0, CacheReadPerM: 0.3, CacheWritePerM: 3.75},
		{ModelPattern: "claude-haiku-4*", Currency: "USD", InputPerM: 0.8, OutputPerM: 4.0, CacheReadPerM: 0.08, CacheWritePerM: 1.0},
		{ModelPattern: "claude-3-7-sonnet*", Currency: "USD", InputPerM: 3.0, OutputPerM: 15.0, CacheReadPerM: 0.3, CacheWritePerM: 3.75},
		{ModelPattern: "claude-3-5-sonnet*", Currency: "USD", InputPerM: 3.0, OutputPerM: 15.0, CacheReadPerM: 0.3, CacheWritePerM: 3.75},
		{ModelPattern: "claude-3-5-haiku*", Currency: "USD", InputPerM: 0.8, OutputPerM: 4.0, CacheReadPerM: 0.08, CacheWritePerM: 1.0},
		// OpenAI GPT / o-series
		{ModelPattern: "gpt-5*", Currency: "USD", InputPerM: 1.25, OutputPerM: 10.0, CacheReadPerM: 0.125},
		{ModelPattern: "gpt-4.1-mini*", Currency: "USD", InputPerM: 0.4, OutputPerM: 1.6, CacheReadPerM: 0.1},
		{ModelPattern: "gpt-4.1-nano*", Currency: "USD", InputPerM: 0.1, OutputPerM: 0.4, CacheReadPerM: 0.025},
		{ModelPattern: "gpt-4.1*", Currency: "USD", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.5},
		{ModelPattern: "gpt-4o-mini*", Currency: "USD", InputPerM: 0.15, OutputPerM: 0.6, CacheReadPerM: 0.075},
		{ModelPattern: "gpt-4o*", Currency: "USD", InputPerM: 2.5, OutputPerM: 10.0, CacheReadPerM: 1.25},
		{ModelPattern: "o4-mini*", Currency: "USD", InputPerM: 1.1, OutputPerM: 4.4, CacheReadPerM: 0.275},
		{ModelPattern: "o3*", Currency: "USD", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.5},
		// DeepSeek & China vendors (CNY reference list prices)
		{ModelPattern: "deepseek-reasoner*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 1.0},
		{ModelPattern: "deepseek-r1*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 1.0},
		{ModelPattern: "deepseek-chat*", Currency: "CNY", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.2},
		{ModelPattern: "deepseek-v3*", Currency: "CNY", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.2},
		{ModelPattern: "glm-4.5*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 0.8},
		{ModelPattern: "glm-4.6*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 0.8},
		{ModelPattern: "glm-4.7*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 0.8},
		{ModelPattern: "glm-4-plus*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 0.8},
		{ModelPattern: "qwen3-coder*", Currency: "CNY", InputPerM: 2.4, OutputPerM: 9.6, CacheReadPerM: 0.48},
		{ModelPattern: "qwen-max*", Currency: "CNY", InputPerM: 2.4, OutputPerM: 9.6, CacheReadPerM: 0.48},
		{ModelPattern: "qwen-plus*", Currency: "CNY", InputPerM: 0.8, OutputPerM: 2.0, CacheReadPerM: 0.16},
		{ModelPattern: "kimi-k2*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 1.0},
		{ModelPattern: "moonshot-v1*", Currency: "CNY", InputPerM: 4.0, OutputPerM: 16.0, CacheReadPerM: 1.0},
		{ModelPattern: "minimax-m*", Currency: "CNY", InputPerM: 2.1, OutputPerM: 8.4, CacheReadPerM: 0.21},
	}
}

// EffectiveCatalog returns user overrides followed by built-in rates for UI display.
func EffectiveCatalog(overrides []config.ModelPrice) []RateEntry {
	out := make([]RateEntry, 0, len(overrides)+len(BuiltInRates()))
	for _, r := range overrides {
		out = append(out, RateEntry{
			ModelPattern:   r.ModelPattern,
			Currency:       r.Currency,
			InputPerM:      r.InputPerM,
			OutputPerM:     r.OutputPerM,
			CacheReadPerM:  r.CacheReadPerM,
			CacheWritePerM: r.CacheWritePerM,
			BuiltIn:        false,
		})
	}
	for _, r := range BuiltInRates() {
		out = append(out, RateEntry{
			ModelPattern:   r.ModelPattern,
			Currency:       r.Currency,
			InputPerM:      r.InputPerM,
			OutputPerM:     r.OutputPerM,
			CacheReadPerM:  r.CacheReadPerM,
			CacheWritePerM: r.CacheWritePerM,
			BuiltIn:        true,
		})
	}
	return out
}

func normalizeModelName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}

func matchScore(pattern, candidate string) int {
	p := normalizeModelName(pattern)
	c := normalizeModelName(candidate)
	if p == "" || c == "" {
		return -1
	}
	if p == c {
		return 10000 + len(p)
	}
	if strings.HasSuffix(p, "*") {
		prefix := strings.TrimSuffix(p, "*")
		if strings.HasPrefix(c, prefix) {
			return 1000 + len(prefix)
		}
	}
	return -1
}

// Lookup finds the best-matching rate across overrides first, then built-in rates.
func Lookup(model, sourceModel string, overrides []config.ModelPrice) (config.ModelPrice, bool) {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(sourceModel) != "" {
		candidates = append(candidates, sourceModel)
	}
	if strings.TrimSpace(model) != "" && model != sourceModel {
		candidates = append(candidates, model)
	}
	bestScore := -1
	var best config.ModelPrice
	found := false

	scan := func(rules []config.ModelPrice, bonus int) {
		for _, rule := range rules {
			for i, cand := range candidates {
				score := matchScore(rule.ModelPattern, cand)
				if score >= 0 {
					// Slight preference to sourceModel match and override bonus.
					total := score + bonus + (len(candidates) - i)
					if !found || total > bestScore {
						bestScore = total
						best = rule
						found = true
					}
				}
			}
		}
	}
	scan(overrides, 100000)
	scan(BuiltInRates(), 0)
	return best, found
}

// Calculate computes token cost in currency micro-units (1 unit = 1e-6 currency).
// Since rates are priced per 1,000,000 tokens, tokens * ratePerM yields micros directly.
func Calculate(model, sourceModel string, tokens *usage.Tokens, overrides []config.ModelPrice) (*int64, string) {
	if tokens == nil {
		return nil, ""
	}
	rate, ok := Lookup(model, sourceModel, overrides)
	if !ok {
		return nil, ""
	}
	fresh := tokens.FreshInput
	if fresh == 0 && tokens.Input > 0 && tokens.CacheRead == 0 && tokens.CacheWrite == 0 {
		fresh = tokens.Input
	}
	microsF := float64(fresh)*rate.InputPerM +
		float64(tokens.CacheRead)*rate.CacheReadPerM +
		float64(tokens.CacheWrite)*rate.CacheWritePerM +
		float64(tokens.Output)*rate.OutputPerM
	if math.IsNaN(microsF) || math.IsInf(microsF, 0) || microsF < 0 {
		return nil, ""
	}
	cost := int64(math.Round(microsF))
	return &cost, rate.Currency
}
