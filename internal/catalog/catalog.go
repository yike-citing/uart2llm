// Package catalog projects published mappings into client-native model catalogs.
package catalog

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"uart2llm/internal/config"
	"uart2llm/internal/presets"
)

type Model struct {
	ID           string                `json:"id"`
	ProviderID   string                `json:"provider_id"`
	ProviderName string                `json:"provider_name"`
	SourceModel  string                `json:"source_model"`
	PublicModel  string                `json:"public_model"`
	Protocol     string                `json:"protocol"`
	Bridged      bool                  `json:"bridged,omitempty"`
	WireAPI      string                `json:"wire_api,omitempty"`
	Metadata     *config.ModelMetadata `json:"metadata,omitempty"`
}

// Models preserves configured mapping order and only publishes enabled native routes.
func Models(h config.Host, client string) []Model {
	return modelsFiltered(h, client, false)
}

// SwitchboardModels returns all models usable by client, including bridged
// OpenAI models for Claude Code, chat-mode OpenAI models for Codex, and all
// OpenAI/Anthropic models for OpenCode.
func SwitchboardModels(h config.Host, client string) []Model {
	return modelsFiltered(h, client, true)
}

func modelsFiltered(h config.Host, client string, switchboard bool) []Model {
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
		meta := cloneMetadata(m.Metadata)
		inferred, recognized := presets.InferModelMetadata(p.NativeProtocol(), m.SourceModel)
		if meta == nil && (recognized || switchboard) {
			meta = cloneMetadata(&inferred)
		}
		model := Model{ID: m.ID, ProviderID: p.ID, ProviderName: p.DisplayName, SourceModel: m.SourceModel, PublicModel: m.DownstreamModel, Protocol: p.NativeProtocol(), Metadata: meta}
		switch client {
		case "":
		case "codex":
			if switchboard {
				if model.Protocol != "openai" || !validPublicModel(model.PublicModel) {
					continue
				}
				if hasAPI(model.Metadata, "responses") && !chatOnlyVendor(p.BaseURL, m.SourceModel) {
					model.WireAPI = "responses"
				} else {
					model.WireAPI = "chat"
				}
			} else if !codexCompatible(model) {
				continue
			}
		case "claude":
			if model.Protocol == "anthropic" {
				model.Bridged = false
			} else if switchboard && model.Protocol == "openai" {
				model.Bridged = true
			} else {
				continue
			}
		case "opencode":
			if !switchboard || (model.Protocol != "openai" && model.Protocol != "anthropic") {
				continue
			}
		default:
			continue
		}
		out = append(out, model)
	}
	return out
}

func validPublicModel(public string) bool {
	return strings.TrimSpace(public) != "" && len(public) <= 256 && utf8.ValidString(public) && strings.IndexFunc(public, unicode.IsControl) < 0
}

func hasAPI(meta *config.ModelMetadata, api string) bool {
	if meta == nil {
		return false
	}
	for _, candidate := range meta.APIs {
		if candidate == api {
			return true
		}
	}
	return false
}

func chatOnlyVendor(baseURL, sourceModel string) bool {
	u := strings.ToLower(baseURL + " " + sourceModel)
	return strings.Contains(u, "deepseek") || strings.Contains(u, "siliconflow") ||
		strings.Contains(u, "dashscope") || strings.Contains(u, "bigmodel") ||
		strings.Contains(u, "moonshot") || strings.Contains(u, "volces") ||
		strings.Contains(u, "openrouter")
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
	return buildCodexCatalog(models, true)
}

// BuildCodexSwitchboard emits a Codex model_catalog_json envelope for all
// OpenAI-compatible switchboard models, synthesizing safe context/output defaults
// when metadata is absent or only declares chat.
func BuildCodexSwitchboard(models []Model) ([]byte, error) {
	return buildCodexCatalog(models, false)
}

func buildCodexCatalog(models []Model, strict bool) ([]byte, error) {
	if len(models) == 0 {
		return nil, errors.New("no compatible Codex models")
	}
	if len(models) > config.MaxModelMappings {
		return nil, errors.New("too many models in Codex catalog")
	}
	rows := make([]map[string]any, 0, len(models))
	seen := make(map[string]bool, len(models))
	for i, m := range models {
		var meta *config.ModelMetadata
		if strict {
			if !codexCompatible(m) {
				return nil, errors.New("model lacks valid Codex Responses catalog metadata")
			}
			meta = m.Metadata
		} else {
			if m.Protocol != "openai" || !validPublicModel(m.PublicModel) {
				continue
			}
			meta = switchboardCodexMetadata(m)
		}
		if seen[m.PublicModel] {
			return nil, errors.New("duplicate public model in Codex catalog")
		}
		seen[m.PublicModel] = true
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
	if len(rows) == 0 {
		return nil, errors.New("no compatible Codex models")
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

func switchboardCodexMetadata(m Model) *config.ModelMetadata {
	meta := &config.ModelMetadata{
		DisplayName:     m.PublicModel,
		ContextWindow:   128000,
		MaxOutputTokens: 16384,
	}
	if m.Metadata != nil {
		cloned := cloneMetadata(m.Metadata)
		if cloned.ContextWindow > 0 {
			meta.ContextWindow = cloned.ContextWindow
		}
		if cloned.MaxOutputTokens > 0 && cloned.MaxOutputTokens <= meta.ContextWindow {
			meta.MaxOutputTokens = cloned.MaxOutputTokens
		}
		if cloned.DisplayName != "" {
			meta.DisplayName = cloned.DisplayName
		}
		meta.InputModalities = cloned.InputModalities
		meta.ReasoningEfforts = cloned.ReasoningEfforts
	}
	return meta
}
