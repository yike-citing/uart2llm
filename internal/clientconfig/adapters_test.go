package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"uart2llm/internal/catalog"
	"uart2llm/internal/config"
)

func adapterTestHost() config.Host {
	providers := []config.Provider{
		{ID: "open", DisplayName: "Synthetic Responses", Protocol: "openai", Enabled: true},
		{ID: "anth", DisplayName: "Synthetic Anthropic", Protocol: "anthropic", Enabled: true},
	}
	mappings := []config.ModelMapping{
		{ID: "codex-model", SourceProvider: "open", SourceModel: "source-open", DownstreamModel: "public-open", Enabled: true, Metadata: &config.ModelMetadata{DisplayName: "Open Fixture", APIs: []string{"responses"}, ContextWindow: 128000, MaxOutputTokens: 16000, Source: "manual"}},
		{ID: "claude-model", SourceProvider: "anth", SourceModel: "source-anth", DownstreamModel: "public-anth", Enabled: true, Metadata: &config.ModelMetadata{DisplayName: "Claude Fixture", APIs: []string{"anthropic"}, ContextWindow: 200000, MaxOutputTokens: 16000, Source: "manual"}},
	}
	return config.Host{Providers: &providers, ModelMappings: &mappings}
}

func TestCompatibleVersionAcceptsKnownClientsAndRejectsUnsupportedClient(t *testing.T) {
	cases := []struct {
		client, version string
		want            bool
	}{
		{"codex", "0.159.0", true}, {"codex", "0.160.0", true}, {"codex", "", true},
		{"claude", "2.1.243", true}, {"claude", "2.1.244", true}, {"claude", "", true},
		{"opencode", "0.2.0", true}, {"opencode", "", true},
		{"other", "2.1.243", false}, {"other", "", false},
	}
	for _, tc := range cases {
		got, reason := compatibleVersion(tc.client, tc.version)
		if got != tc.want || reason == "" {
			t.Fatalf("compatibleVersion(%q,%q) = %v,%q", tc.client, tc.version, got, reason)
		}
	}
}

func TestProjectCodexExactOwnedFieldsAndCatalogFirst(t *testing.T) {
	root := filepath.Join(t.TempDir(), "codex")
	files, warnings, err := projectClient("codex", root, "http://127.0.0.1:18765", "public-open", "synthetic-codex-token", "0.159.0", adapterTestHost())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != "uart2llm-models.json" || files[1].Name != "config.toml" {
		t.Fatalf("unexpected file projection: %+v", files)
	}
	if len(warnings) < 2 || !strings.Contains(strings.Join(warnings, " "), "profiles") {
		t.Fatalf("missing override warning: %v", warnings)
	}
	if got := files[1].Edits[len(files[1].Edits)-1]; !got.Secret || strings.Join(got.Path, ".") != "model_providers.uart2llm.experimental_bearer_token" {
		t.Fatalf("token field is not secret: %+v", got)
	}
	for _, file := range files[1:] {
		for _, edit := range file.Edits {
			if !validOwnedField("codex", edit) {
				t.Fatalf("field outside storage allowlist: %+v", edit)
			}
		}
	}
	var catalogDoc map[string]any
	if err := json.Unmarshal(files[0].Edits[0].After, &catalogDoc); err != nil || len(catalogDoc["models"].([]any)) != 1 {
		t.Fatalf("invalid native catalog: %s", files[0].Edits[0].After)
	}
}

func TestProjectClaudeUsesConservativeModelPickerFixture(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claude")
	files, warnings, err := projectClient("claude", root, "http://127.0.0.1:18765", "public-anth", "synthetic-claude-token", "2.1.243", adapterTestHost())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "settings.json" || len(warnings) < 3 {
		t.Fatalf("unexpected Claude projection: files=%+v warnings=%v", files, warnings)
	}
	seen := map[string]bool{}
	for _, edit := range files[0].Edits {
		seen[strings.Join(edit.Path, ".")] = true
		if !validOwnedField("claude", edit) {
			t.Fatalf("field outside Claude allowlist: %+v", edit)
		}
	}
	for _, path := range []string{"model", "modelPicker", "env.ANTHROPIC_BASE_URL", "env.ANTHROPIC_AUTH_TOKEN", "env.ANTHROPIC_API_KEY", "env.ANTHROPIC_MODEL"} {
		if !seen[path] {
			t.Fatalf("missing owned field %s", path)
		}
	}
	var picker map[string]any
	for _, edit := range files[0].Edits {
		if strings.Join(edit.Path, ".") == "modelPicker" {
			if err := json.Unmarshal(edit.After, &picker); err != nil {
				t.Fatal(err)
			}
		}
	}
	if picker["replaceBuiltInOptions"] != true {
		t.Fatalf("picker does not replace built-ins: %v", picker)
	}
	options, ok := picker["options"].([]any)
	if !ok || len(options) != 1 {
		t.Fatalf("picker options: %v", picker["options"])
	}
	option := options[0].(map[string]any)
	for _, key := range []string{"model", "label", "description"} {
		if text, ok := option[key].(string); !ok || text == "" {
			t.Fatalf("picker option missing %s: %v", key, option)
		}
	}
	if len(option) != 3 || option["model"] != "public-anth" || len(picker) != 2 {
		t.Fatalf("picker row diverges from cached model/label/description schema: %v", picker)
	}
	fixture, err := os.ReadFile(filepath.Join("testdata", "claude-model-picker-2.1.243.json"))
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(picker)
	if err != nil || !sameValue(actual, fixture) {
		t.Fatalf("picker differs from versioned schema fixture: %s", actual)
	}
	if !strings.Contains(strings.Join(warnings, " "), "Claude Code 2.1.243") {
		t.Fatalf("missing fixture warning: %v", warnings)
	}
}

func TestAdapterProjectionPatchesSyntheticDocumentsAndPreservesUnrelatedValues(t *testing.T) {
	cases := []struct {
		client, version, model, fixture string
	}{
		{"codex", "0.159.0", "public-open", "codex-config.toml"},
		{"claude", "2.1.243", "public-anth", "claude-settings.json"},
	}
	for _, tc := range cases {
		t.Run(tc.client, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "中文 client root")
			files, _, err := projectClient(tc.client, root, "http://[::1]:18765", tc.model, "synthetic-quoted-\"token", tc.version, adapterTestHost())
			if err != nil {
				t.Fatal(err)
			}
			file := files[len(files)-1]
			original, err := os.ReadFile(filepath.Join("testdata", tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := patchFields(file.Codec, original, file.Edits)
			if err != nil {
				t.Fatal(err)
			}
			for _, edit := range file.Edits {
				got, err := inspectField(file.Codec, raw, edit.Path)
				if err != nil || !sameValue(got, edit.After) {
					t.Fatalf("projected %v: %s %v", edit.Path, got, err)
				}
			}
			if tc.client == "codex" {
				if !bytes.Contains(raw, []byte("# synthetic fixture;")) || !bytes.Contains(raw, []byte("[mcp_servers.fixture]")) {
					t.Fatal("unrelated TOML content lost")
				}
			} else {
				for _, path := range [][]string{{"env", "KEEP_ME"}, {"permissions"}} {
					before, _ := inspectField(file.Codec, original, path)
					after, err := inspectField(file.Codec, raw, path)
					if err != nil || !sameValue(before, after) {
						t.Fatalf("unrelated Claude field %v changed", path)
					}
				}
				for _, key := range []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY"} {
					got, _ := inspectField(file.Codec, raw, []string{"env", key})
					want, _ := json.Marshal("synthetic-quoted-\"token")
					if !sameValue(got, want) {
						t.Fatal("Claude credentials differ")
					}
				}
			}
			second, err := patchFields(file.Codec, raw, file.Edits)
			if err != nil || !bytes.Equal(raw, second) {
				t.Fatal("repeated projection is not idempotent")
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("adapter unexpectedly created client directory")
			}
		})
	}
}

func TestAdapterRejectsUnpublishedDisabledWrongProtocolAndAmbiguousModels(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		for _, kind := range []string{"unpublished", "disabled", "wrong-protocol", "ambiguous", "invalid-catalog-row"} {
			t.Run(client+"/"+kind, func(t *testing.T) {
				host := adapterTestHost()
				index, model, version := 0, "public-open", "0.159.0"
				if client == "claude" {
					index, model, version = 1, "public-anth", "2.1.243"
				}
				switch kind {
				case "unpublished":
					model = "synthetic-private-not-published"
				case "disabled":
					(*host.ModelMappings)[index].Enabled = false
				case "wrong-protocol":
					(*host.Providers)[index].Protocol = "other"
				case "ambiguous":
					*host.ModelMappings = append(*host.ModelMappings, (*host.ModelMappings)[index])
				case "invalid-catalog-row":
					bad := (*host.ModelMappings)[index]
					bad.DownstreamModel = "synthetic\x00invalid"
					*host.ModelMappings = append(*host.ModelMappings, bad)
					// Codex excludes invalid metadata/IDs before projection, which
					// makes a selection of that excluded model invalid as well.
					if client == "codex" {
						model = bad.DownstreamModel
					}
				}
				files, _, err := projectClient(client, t.TempDir(), "http://127.0.0.1:18765", model, "synthetic-local-token", version, host)
				if !errors.Is(err, ErrInvalid) || len(files) != 0 {
					t.Fatalf("invalid model accepted: %v %v", files, err)
				}
				if strings.Contains(err.Error(), "synthetic-private-not-published") {
					t.Fatal("error echoed user model")
				}
			})
		}
	}
}

func TestProjectClientRejectsUnknownClientBeforeReadingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "does-not-exist")
	if _, _, err := projectClient("other", root, "http://127.0.0.1:18765", "public-anth", "synthetic", "1.0.0", adapterTestHost()); err == nil {
		t.Fatal("unknown client accepted")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("adapter touched client root: %v", err)
	}
}

func TestProjectOpenCodeAndFastModelAndWireAPI(t *testing.T) {
	root := filepath.Join(t.TempDir(), "opencode")
	files, _, err := projectClientWithOptions("opencode", root, "http://127.0.0.1:18765", "public-open", "public-open", "", true, "synthetic-opencode-token", "", adapterTestHost())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "opencode.json" {
		t.Fatalf("unexpected opencode files: %+v", files)
	}
	for _, edit := range files[0].Edits {
		if !validOwnedField("opencode", edit) {
			t.Fatalf("invalid owned field for opencode: %+v", edit)
		}
	}
	codexFiles, _, err := projectClientWithOptions("codex", filepath.Join(t.TempDir(), "codex"), "http://127.0.0.1:18765", "public-open", "", "chat", true, "synthetic-codex-token", "", adapterTestHost())
	if err != nil {
		t.Fatal(err)
	}
	var gotWire string
	for _, edit := range codexFiles[1].Edits {
		if strings.Join(edit.Path, ".") == "model_providers.uart2llm.wire_api" {
			_ = json.Unmarshal(edit.After, &gotWire)
		}
	}
	if gotWire != "chat" {
		t.Fatalf("codex wire_api = %q, want chat", gotWire)
	}
}

func TestClaudeCatalogFiltersNativeAnthropicModels(t *testing.T) {
	models := catalog.Models(adapterTestHost(), "claude")
	if len(models) != 1 || models[0].PublicModel != "public-anth" || models[0].Protocol != "anthropic" {
		t.Fatalf("unexpected Claude catalog: %+v", models)
	}
}
