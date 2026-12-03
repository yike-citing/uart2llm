package clientconfig

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"uart2llm/internal/catalog"
	"uart2llm/internal/config"
)

// adapterFile describes a file under the Manager's resolved client root. The
// adapter only projects semantic values; Manager owns parsing, IO and recovery.
type adapterFile struct {
	Name     string      `json:"name"`
	Codec    string      `json:"codec"`
	MaxBytes int64       `json:"max_bytes"`
	Edits    []fieldEdit `json:"edits"`
}

// compatibleVersion deliberately recognizes exact synthetic schema fixtures,
// not a minimum CLI release. See testdata/README.md for evidence and limits.
// In particular, a higher release number is not evidence of compatibility.
func compatibleVersion(client, version string) (bool, string) {
	switch client {
	case "codex":
		if version == "0.159.0" {
			return true, "Codex 0.159.0 matches the verified schema fixture; actual CLI compatibility should be checked after restarting."
		}
		if version == "" {
			return true, "Codex CLI version was not detected on PATH; writing user-level config.toml + uart2llm-models.json projection."
		}
		return true, fmt.Sprintf("Codex %s has not been separately verified against the 0.159.0 fixture; inspect the preview if behavior differs.", version)
	case "claude":
		if version == "2.1.243" {
			return true, "Claude Code 2.1.243 matches the verified modelPicker fixture; actual CLI compatibility has not been verified."
		}
		if version == "" {
			return true, "Claude Code CLI version was not detected on PATH; writing user-level settings.json projection."
		}
		return true, fmt.Sprintf("Claude Code %s has not been separately verified against the 2.1.243 fixture; inspect settings.json if needed.", version)
	case "opencode":
		if version == "" {
			return true, "OpenCode CLI version was not detected on PATH; writing user-level opencode.json projection."
		}
		return true, fmt.Sprintf("OpenCode %s configured via local uart2llm provider in opencode.json.", version)
	default:
		return false, "Unsupported client; only Codex, Claude Code and OpenCode bindings are defined."
	}
}

func projectClient(client, root, apiBase, model, token, version string, host config.Host) ([]adapterFile, []string, error) {
	return projectClientWithOptions(client, root, apiBase, model, "", "", false, token, version, host)
}

func inStrictCatalog(host config.Host, client, model string) bool {
	if client != "codex" && client != "claude" {
		return false
	}
	for _, m := range catalog.Models(host, client) {
		if m.PublicModel == model {
			return true
		}
	}
	return false
}

func projectClientWithOptions(client, root, apiBase, model, fastModel, wireAPI string, switchboard bool, token, version string, host config.Host) ([]adapterFile, []string, error) {
	ok, reason := compatibleVersion(client, version)
	if !ok {
		return nil, []string{reason}, fmt.Errorf("%w: client is unsupported", ErrInvalid)
	}
	if !filepath.IsAbs(root) || !utf8.ValidString(root) || strings.IndexFunc(root, unicode.IsControl) >= 0 {
		return nil, nil, fmt.Errorf("%w: client root must be an absolute directory", ErrInvalid)
	}
	if token == "" || len(token) > 512 || !utf8.ValidString(token) || strings.IndexFunc(token, unicode.IsControl) >= 0 {
		return nil, nil, fmt.Errorf("%w: invalid local binding credential", ErrInvalid)
	}
	base, err := localAPI(apiBase)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid local API address", ErrInvalid)
	}
	if !validAdapterModelID(model) {
		return nil, nil, fmt.Errorf("%w: invalid selected public model", ErrInvalid)
	}
	if fastModel != "" && !validAdapterModelID(fastModel) {
		return nil, nil, fmt.Errorf("%w: invalid fast public model", ErrInvalid)
	}
	var models []catalog.Model
	if switchboard || client == "opencode" {
		models = catalog.SwitchboardModels(host, client)
	} else {
		models = catalog.Models(host, client)
	}
	var selectedModel *catalog.Model
	seen := make(map[string]bool, len(models))
	for i := range models {
		candidate := models[i]
		if !validAdapterModelID(candidate.PublicModel) {
			return nil, nil, fmt.Errorf("%w: catalog contains an invalid public model", ErrInvalid)
		}
		if seen[candidate.PublicModel] {
			return nil, nil, fmt.Errorf("%w: ambiguous published public model", ErrInvalid)
		}
		seen[candidate.PublicModel] = true
		if candidate.PublicModel == model {
			selectedModel = &candidate
		}
	}
	if selectedModel == nil {
		return nil, nil, fmt.Errorf("%w: selected public model is not published for this client", ErrInvalid)
	}
	if fastModel != "" && !seen[fastModel] {
		return nil, nil, fmt.Errorf("%w: selected fast public model is not published for this client", ErrInvalid)
	}
	switch client {
	case "claude":
		return projectClaude(base, model, fastModel, token, selectedModel.Bridged, models, reason)
	case "opencode":
		return projectOpenCode(base, model, fastModel, token, *selectedModel, models, reason)
	case "codex":
		effectiveWire := wireAPI
		if effectiveWire == "" {
			effectiveWire = selectedModel.WireAPI
		}
		if effectiveWire == "" {
			effectiveWire = "responses"
		}
		if effectiveWire != "responses" && effectiveWire != "chat" {
			return nil, nil, fmt.Errorf("%w: unsupported Codex wire_api", ErrInvalid)
		}
		var data []byte
		var err error
		if switchboard {
			data, err = catalog.BuildCodexSwitchboard(models)
		} else {
			data, err = catalog.BuildCodex(models)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%w: cannot build native Codex catalog", ErrInvalid)
		}
		// Catalog must be written first: config.toml may only reference a complete
		// native catalog. Both files are journaled independently by Manager.
		files := []adapterFile{
			{Name: "uart2llm-models.json", Codec: "catalog", MaxBytes: catalogLimit, Edits: []fieldEdit{{After: json.RawMessage(data)}}},
			{Name: "config.toml", Codec: "toml", MaxBytes: configLimit, Edits: []fieldEdit{
				adapterEdit([]string{"model"}, model, false),
				adapterEdit([]string{"model_provider"}, "uart2llm", false),
				adapterEdit([]string{"model_catalog_json"}, filepath.Join(root, "uart2llm-models.json"), false),
				adapterEdit([]string{"model_providers", "uart2llm", "name"}, "uart2llm", false),
				adapterEdit([]string{"model_providers", "uart2llm", "base_url"}, base+"/v1", false),
				adapterEdit([]string{"model_providers", "uart2llm", "wire_api"}, effectiveWire, false),
				adapterEdit([]string{"model_providers", "uart2llm", "supports_websockets"}, false, false),
				adapterEdit([]string{"model_providers", "uart2llm", "requires_openai_auth"}, false, false),
				adapterEdit([]string{"model_providers", "uart2llm", "experimental_bearer_token"}, token, true),
			}},
		}
		warnings := []string{
			reason,
			"Codex profiles, per-profile config files, project configuration, managed requirements and command-line overrides can override this user-level provider, model or catalog. Check the effective client configuration after restarting.",
			"The dedicated provider uses a local binding token. Existing auth.command, env_key or authentication headers on this provider must be resolved before binding; other providers and official login are not part of this projection.",
		}
		return files, warnings, nil
	default:
		return nil, nil, fmt.Errorf("%w: unsupported client", ErrInvalid)
	}
}

func projectClaude(base, model, fastModel, token string, bridged bool, models []catalog.Model, reason string) ([]adapterFile, []string, error) {
	if fastModel == "" {
		fastModel = model
	}
	options := make([]map[string]string, 0, len(models))
	for _, candidate := range models {
		label := candidate.PublicModel
		if candidate.Metadata != nil && candidate.Metadata.DisplayName != "" {
			label = candidate.Metadata.DisplayName
		}
		description := candidate.ProviderName
		if description == "" {
			description = candidate.SourceModel
		}
		if candidate.Bridged && description != "" {
			description += " (bridged)"
		}
		// Cached CC Switch controller.rs:233 uses "model", not "value".
		options = append(options, map[string]string{
			"model":       candidate.PublicModel,
			"label":       label,
			"description": description,
		})
	}
	picker := map[string]any{"replaceBuiltInOptions": true, "options": options}
	pickerRaw, err := json.Marshal(picker)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: cannot build Claude model picker", ErrInvalid)
	}
	files := []adapterFile{{Name: "settings.json", Codec: "json", MaxBytes: configLimit, Edits: []fieldEdit{
		adapterEdit([]string{"model"}, model, false),
		fieldEdit{Path: []string{"modelPicker"}, After: pickerRaw},
		adapterEdit([]string{"env", "ANTHROPIC_BASE_URL"}, base+"/anthropic", false),
		adapterEdit([]string{"env", "ANTHROPIC_AUTH_TOKEN"}, token, true),
		adapterEdit([]string{"env", "ANTHROPIC_API_KEY"}, token, true),
		adapterEdit([]string{"env", "ANTHROPIC_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_HAIKU_MODEL"}, fastModel, false),
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_SONNET_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_OPUS_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_SMALL_FAST_MODEL"}, fastModel, false),
	}}}
	warnings := []string{
		reason,
		"Claude project, local, managed and command-line settings can override user-level model and environment values; inspect effective configuration after applying.",
		"Claude model aliases and its small/fast model are directed to the selected published models; inspect effective capabilities when routing across providers.",
		"Inherited environment variables, apiKeyHelper and custom authentication headers may affect authentication; inspect effective client authentication after restarting.",
		"ANTHROPIC_AUTH_TOKEN and ANTHROPIC_API_KEY are emitted with the same local binding token for identity consistency. Official login and unrelated settings remain untouched.",
	}
	if bridged {
		warnings = append(warnings, "Selected model routes through Anthropic-to-OpenAI protocol bridging (/anthropic/v1/messages -> /v1/chat/completions) on the local uart2llm gateway.")
	}
	return files, warnings, nil
}

func projectOpenCode(base, model, fastModel, token string, selected catalog.Model, models []catalog.Model, reason string) ([]adapterFile, []string, error) {
	if fastModel == "" {
		fastModel = model
	}
	npmPackage := "@ai-sdk/openai-compatible"
	baseURL := base + "/v1"
	if selected.Protocol == "anthropic" {
		npmPackage = "@ai-sdk/anthropic"
		baseURL = base + "/anthropic/v1"
	}
	modelDefs := make(map[string]any)
	for _, candidate := range models {
		if candidate.Protocol != selected.Protocol {
			continue
		}
		entry := map[string]any{"name": candidate.PublicModel}
		if candidate.Metadata != nil {
			if candidate.Metadata.DisplayName != "" {
				entry["name"] = candidate.Metadata.DisplayName
			}
			limit := map[string]int{}
			if candidate.Metadata.ContextWindow > 0 {
				limit["context"] = candidate.Metadata.ContextWindow
			}
			if candidate.Metadata.MaxOutputTokens > 0 {
				limit["output"] = candidate.Metadata.MaxOutputTokens
			}
			if len(limit) > 0 {
				entry["limit"] = limit
			}
		}
		modelDefs[candidate.PublicModel] = entry
	}
	modelsRaw, err := json.Marshal(modelDefs)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: cannot build OpenCode model catalog", ErrInvalid)
	}
	files := []adapterFile{{Name: "opencode.json", Codec: "json", MaxBytes: configLimit, Edits: []fieldEdit{
		adapterEdit([]string{"model"}, "uart2llm/"+model, false),
		adapterEdit([]string{"small_model"}, "uart2llm/"+fastModel, false),
		adapterEdit([]string{"provider", "uart2llm", "npm"}, npmPackage, false),
		adapterEdit([]string{"provider", "uart2llm", "name"}, "uart2llm", false),
		adapterEdit([]string{"provider", "uart2llm", "options", "baseURL"}, baseURL, false),
		adapterEdit([]string{"provider", "uart2llm", "options", "apiKey"}, token, true),
		fieldEdit{Path: []string{"provider", "uart2llm", "models"}, After: modelsRaw},
	}}}
	warnings := []string{
		reason,
		"OpenCode workspace-level opencode.json files or environment variables can override user-level provider configuration.",
	}
	return files, warnings, nil
}

func validAdapterModelID(model string) bool {
	return model != "" && strings.TrimSpace(model) == model && len(model) <= 256 && utf8.ValidString(model) && strings.IndexFunc(model, unicode.IsControl) < 0
}

func adapterEdit(path []string, value any, secret bool) fieldEdit {
	// The adapter supplies only primitive strings and booleans, so Marshal
	// cannot fail and never includes unrelated user configuration.
	raw, _ := json.Marshal(value)
	return fieldEdit{Path: path, After: raw, Secret: secret}
}
