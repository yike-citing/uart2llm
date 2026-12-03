// Package catalog projects published mappings into client-native model catalogs.
package catalog

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"uart2llm/internal/config"
)

type Model struct {
	ID           string                `json:"id"`
	ProviderID   string                `json:"provider_id"`
	ProviderName string                `json:"provider_name"`
	SourceModel  string                `json:"source_model"`
	PublicModel  string                `json:"public_model"`
	Protocol     string                `json:"protocol"`
	Metadata     *config.ModelMetadata `json:"metadata,omitempty"`
}

// Models preserves configured mapping order and only publishes enabled routes.
func Models(h config.Host, client string) []Model {
	out := make([]Model, 0)
	if h.Providers == nil || h.ModelMappings == nil {
		return out
	}
	providers := make(map[string]config.Provider, len(*h.Providers))
	for _, p := range *h.Providers {
		providers[p.ID] = p
	}
	for _, m := range config.SortMappings(*h.ModelMappings) {
		p, ok := providers[m.SourceProvider]
		if !ok || !p.Enabled || !m.Enabled {
			continue
		}
		model := Model{ID: m.ID, ProviderID: p.ID, ProviderName: p.DisplayName, SourceModel: m.SourceModel, PublicModel: m.DownstreamModel, Protocol: p.NativeProtocol(), Metadata: cloneMetadata(m.Metadata)}
		switch client {
		case "":
		case "codex":
			if !codexCompatible(model) {
				continue
			}
		case "claude":
			if model.Protocol != "anthropic" {
				continue
			}
		default:
			continue
		}
		out = append(out, model)
	}
	return out
}

func cloneMetadata(m *config.ModelMetadata) *config.ModelMetadata {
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

func codexCompatible(m Model) bool {
	if m.Protocol != "openai" || strings.TrimSpace(m.PublicModel) == "" || len(m.PublicModel) > 256 || !utf8.ValidString(m.PublicModel) || strings.IndexFunc(m.PublicModel, unicode.IsControl) >= 0 || m.Metadata == nil {
		return false
	}
	meta := m.Metadata
	if meta.Validate() != nil || meta.ContextWindow <= 0 || meta.MaxOutputTokens <= 0 || meta.MaxOutputTokens > meta.ContextWindow {
		return false
	}
	for _, api := range meta.APIs {
		if api == "responses" {
			return true
		}
	}
	return false
}

// BuildCodex emits the native models envelope consumed by model_catalog_json.
// Fields follow the locally captured Codex/CC Switch native catalog schema.
func BuildCodex(models []Model) ([]byte, error) {
	if len(models) == 0 {
		return nil, errors.New("no compatible Codex models")
	}
	if len(models) > config.MaxModelMappings {
		return nil, errors.New("too many models in Codex catalog")
	}
	rows := make([]map[string]any, 0, len(models))
	seen := make(map[string]bool, len(models))
	for i, m := range models {
		if !codexCompatible(m) {
			return nil, errors.New("model lacks valid Codex Responses catalog metadata")
		}
		if seen[m.PublicModel] {
			return nil, errors.New("duplicate public model in Codex catalog")
		}
		seen[m.PublicModel] = true
		meta := m.Metadata
		name := meta.DisplayName
		if name == "" {
			name = m.PublicModel
		}
		efforts := make([]map[string]string, 0, len(meta.ReasoningEfforts))
		for _, effort := range meta.ReasoningEfforts {
			efforts = append(efforts, map[string]string{"effort": effort, "description": effort})
		}
		row := map[string]any{
			"slug": m.PublicModel, "display_name": name, "description": name,
			"visibility": "list", "supported_in_api": true, "priority": i,
			"context_window": meta.ContextWindow, "max_context_window": meta.ContextWindow,
			"max_output_tokens":          meta.MaxOutputTokens,
			"supported_reasoning_levels": efforts, "supports_reasoning_summaries": false,
			"supports_parallel_tool_calls": false, "support_verbosity": false,
			"base_instructions": "", "shell_type": "shell_command",
			"default_reasoning_summary":        "none",
			"truncation_policy":                map[string]any{"mode": "bytes", "limit": 10000},
			"effective_context_window_percent": 95,
			"experimental_supported_tools":     []string{},
			"input_modalities":                 []string{},
			"supports_image_detail_original":   false,
			"supports_search_tool":             false,
		}
		if len(meta.InputModalities) > 0 {
			row["input_modalities"] = append([]string(nil), meta.InputModalities...)
		}
		if len(meta.ReasoningEfforts) > 0 {
			row["default_reasoning_level"] = meta.ReasoningEfforts[0]
		}
		rows = append(rows, row)
	}
	b, err := json.MarshalIndent(map[string]any{"models": rows}, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(b) > config.MaxModelMappingsBytes {
		return nil, errors.New("Codex model catalog exceeds the 4 MiB limit")
	}
	return b, nil
}
