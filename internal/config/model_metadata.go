package config

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Validate permits incomplete metadata, but rejects malformed declarations.
// A client catalog separately requires the fields needed by that client.
func (m *ModelMetadata) Validate() error {
	if m == nil {
		return nil
	}
	if len(m.DisplayName) > 256 || !utf8.ValidString(m.DisplayName) || strings.IndexFunc(m.DisplayName, unicode.IsControl) >= 0 {
		return errors.New("model metadata display_name is invalid")
	}
	if m.ContextWindow < 0 || m.MaxOutputTokens < 0 || (m.ContextWindow > 0 && m.MaxOutputTokens > m.ContextWindow) {
		return errors.New("model metadata token limits must be non-negative and max_output_tokens cannot exceed context_window")
	}
	if m.Source != "" && m.Source != "manual" && m.Source != "provider" && m.Source != "inferred" {
		return errors.New("model metadata source must be manual, provider or inferred")
	}
	for _, field := range []struct {
		name    string
		values  []string
		allowed []string
	}{
		{"apis", m.APIs, []string{"chat", "responses", "anthropic"}},
		{"input_modalities", m.InputModalities, []string{"text", "image"}},
		{"reasoning_efforts", m.ReasoningEfforts, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}},
	} {
		if len(field.values) > len(field.allowed) {
			return fmt.Errorf("model metadata %s has too many values", field.name)
		}
		seen := make(map[string]bool, len(field.values))
		for _, value := range field.values {
			valid := false
			for _, allowed := range field.allowed {
				if allowed == value {
					valid = true
					break
				}
			}
			if !valid || seen[value] {
				return fmt.Errorf("model metadata %s contains an invalid or duplicate value", field.name)
			}
			seen[value] = true
		}
	}
	return nil
}

func cloneMetadata(m *ModelMetadata) *ModelMetadata {
	if m == nil {
		return nil
	}
	c := *m
	c.APIs = append([]string(nil), m.APIs...)
	c.InputModalities = append([]string(nil), m.InputModalities...)
	c.ReasoningEfforts = append([]string(nil), m.ReasoningEfforts...)
	if m.SupportsTools != nil {
		v := *m.SupportsTools
		c.SupportsTools = &v
	}
	return &c
}

func cloneMappings(mappings []ModelMapping) []ModelMapping {
	if mappings == nil {
		return nil
	}
	out := make([]ModelMapping, len(mappings))
	copy(out, mappings)
	for i := range out {
		out[i].Capabilities = append([]string(nil), mappings[i].Capabilities...)
		out[i].Metadata = cloneMetadata(mappings[i].Metadata)
	}
	return out
}
