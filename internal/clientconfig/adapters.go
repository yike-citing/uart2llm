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
			return true, "Codex 0.159.0 is accepted only as a synthetic schema fixture; actual CLI compatibility has not been verified."
		}
		return false, "Unsupported or unknown Codex version; the only schema fixture is 0.159.0. Actual CLI compatibility has not been verified."
	case "claude":
		if version == "2.1.243" {
			return true, "Claude Code 2.1.243 is accepted only as a synthetic modelPicker schema fixture; actual CLI compatibility has not been verified."
		}
		return false, "Unsupported or unknown Claude Code version; the only schema fixture is 2.1.243. Actual CLI compatibility has not been verified."
	default:
		return false, "Unsupported client; only Codex and Claude Code bindings are defined."
	}
}

func projectClient(client, root, apiBase, model, token, version string, host config.Host) ([]adapterFile, []string, error) {
	ok, reason := compatibleVersion(client, version)
	if !ok {
		return nil, []string{reason}, fmt.Errorf("%w: client schema is unsupported", ErrInvalid)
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
	if model == "" || strings.TrimSpace(model) != model || len(model) > 256 || !utf8.ValidString(model) || strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return nil, nil, fmt.Errorf("%w: invalid selected public model", ErrInvalid)
	}
	models := catalog.Models(host, client)
	selected := false
	seen := make(map[string]bool, len(models))
	for _, candidate := range models {
		if !validAdapterModelID(candidate.PublicModel) {
			return nil, nil, fmt.Errorf("%w: catalog contains an invalid public model", ErrInvalid)
		}
		if seen[candidate.PublicModel] {
			return nil, nil, fmt.Errorf("%w: ambiguous published public model", ErrInvalid)
		}
		seen[candidate.PublicModel] = true
		selected = selected || candidate.PublicModel == model
	}
	if !selected {
		return nil, nil, fmt.Errorf("%w: selected public model is not published for this client", ErrInvalid)
	}
	if client == "claude" {
		return projectClaude(base, model, token, models, reason)
	}
	data, err := catalog.BuildCodex(models)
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
			adapterEdit([]string{"model_providers", "uart2llm", "wire_api"}, "responses", false),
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
}

func projectClaude(base, model, token string, models []catalog.Model, reason string) ([]adapterFile, []string, error) {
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
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_HAIKU_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_SONNET_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_DEFAULT_OPUS_MODEL"}, model, false),
		adapterEdit([]string{"env", "ANTHROPIC_SMALL_FAST_MODEL"}, model, false),
	}}}
	warnings := []string{
		reason,
		"Claude project, local, managed and command-line settings can override user-level model and environment values; inspect effective configuration after applying.",
		"Claude model aliases and its small/fast model are directed to the selected published model; this routing does not assert that model has any particular Claude capability or context window.",
		"Inherited environment variables, apiKeyHelper and custom authentication headers may affect authentication; inspect effective client authentication after restarting.",
		"ANTHROPIC_AUTH_TOKEN and ANTHROPIC_API_KEY are emitted with the same local binding token for identity consistency. Official login and unrelated settings remain untouched.",
		"The modelPicker shape is based on the cached CC Switch projection fixture; Claude Code 2.1.243 was not run or verified in this environment.",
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
