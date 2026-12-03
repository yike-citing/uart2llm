package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
)

type managerFixture struct {
	m        *Manager
	options  Options
	secrets  *credentials.Memory
	revision atomic.Uint64
	host     config.Host
}

func newManagerFixture(t *testing.T) *managerFixture {
	t.Helper()
	base := t.TempDir()
	providers := []config.Provider{{ID: "open", DisplayName: "Synthetic Responses", Protocol: "openai", Enabled: true}, {ID: "anth", DisplayName: "Synthetic Messages", Protocol: "anthropic", Enabled: true}}
	mappings := []config.ModelMapping{
		{ID: "fixture-open", SourceProvider: "open", SourceModel: "source-open", DownstreamModel: "public-open", Enabled: true, Metadata: &config.ModelMetadata{APIs: []string{"responses"}, ContextWindow: 128000, MaxOutputTokens: 16000, InputModalities: []string{"text"}, Source: "manual"}},
		{ID: "fixture-anth", SourceProvider: "anth", SourceModel: "source-anth", DownstreamModel: "public-anth", Enabled: true},
	}
	f := &managerFixture{secrets: &credentials.Memory{}, host: config.Host{Providers: &providers, ModelMappings: &mappings}}
	f.revision.Store(7)
	f.options = Options{StateDir: filepath.Join(base, "private state"), Secrets: f.secrets, Snapshot: func() (config.Host, uint64) { return f.host, f.revision.Load() }, APIBaseURL: func() string { return "http://127.0.0.1:18765" }, Roots: map[string]string{"codex": filepath.Join(base, "中文 Codex"), "claude": filepath.Join(base, "中文 Claude")}}
	var err error
	f.m, err = Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Manager behavior is independent of the adapter's evidence-backed fixture
// allowlist. Adapter tests separately assert exact accepted/rejected versions.
func fixtureVersion(t *testing.T, client string) string {
	t.Helper()
	versions := []string{"0.159.0", "0.160.0", "0.134.0", "0.163.0", "2.1.243", "2.1.111", "2.1.0", "2.0.0", "2.1.120"}
	for _, version := range versions {
		if ok, _ := compatibleVersion(client, version); ok {
			return version
		}
	}
	t.Fatalf("adapter has no supported fixture version for %s", client)
	return ""
}

func (f *managerFixture) plan(t *testing.T, client string) Plan {
	t.Helper()
	model := "public-open"
	if client == "claude" {
		model = "public-anth"
	}
	plan, err := f.m.Plan(client, PlanRequest{Model: model, Version: fixtureVersion(t, client), Revision: f.revision.Load()})
	if err != nil || !plan.CanApply {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	return plan
}
func (f *managerFixture) apply(t *testing.T, client string) Binding {
	t.Helper()
	plan := f.plan(t, client)
	binding, err := f.m.Apply(client, ApplyRequest{PlanID: plan.PlanID})
	if err != nil || binding.State != "active" {
		t.Fatalf("apply: %+v %v", binding, err)
	}
	return binding
}
func putFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func bindingSecret(t *testing.T, f *managerFixture, client string) string {
	t.Helper()
	rec := f.m.bindings[client]
	if rec == nil {
		t.Fatal("binding missing")
	}
	if !strings.HasPrefix(rec.CredentialRef, "client-binding-"+client+"-") {
		t.Fatal("credential namespace mismatch")
	}
	token, err := f.secrets.Get(rec.CredentialRef)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestCodexPlanApplyRestorePrivateBackup(t *testing.T) {
	f := newManagerFixture(t)
	root := f.options.Roots["codex"]
	path := filepath.Join(root, "config.toml")
	original := []byte("# synthetic fixture, keep this comment\r\nmodel = \"previous-model\" # model comment\r\nmodel_provider = \"previous-provider\"\r\n\r\n[permissions]\r\nnetwork = false\r\n\r\n[mcp_servers.fixture]\r\ncommand = \"synthetic-mcp\"\r\n\r\n[model_providers.previous-provider]\r\nbase_url = \"https://synthetic.invalid/v1\"\r\nexperimental_bearer_token = \"synthetic-upstream-secret\"\r\n")
	putFixture(t, path, original)
	authPath := filepath.Join(root, "auth.json")
	auth := []byte(`{"synthetic_official_login":"must-stay-identical"}`)
	putFixture(t, authPath, auth)
	plan := f.plan(t, "codex")
	preview, _ := json.Marshal(plan)
	if bytes.Contains(preview, []byte("synthetic-upstream-secret")) || bytes.Contains(preview, original) {
		t.Fatal("preview exposed original content")
	}
	if len(f.secrets.Values) != 0 {
		t.Fatal("preview generated a credential")
	}
	binding, err := f.m.Apply("codex", ApplyRequest{PlanID: plan.PlanID})
	if err != nil || binding.State != "active" {
		t.Fatalf("%+v %v", binding, err)
	}
	token := bindingSecret(t, f, "codex")
	applied := readFixture(t, path)
	if !bytes.Contains(applied, []byte(token)) || !bytes.Contains(applied, []byte("# synthetic fixture, keep this comment")) || !bytes.Contains(applied, []byte("[mcp_servers.fixture]")) {
		t.Fatal("owned values or unrelated TOML lost")
	}
	if !bytes.Equal(readFixture(t, authPath), auth) {
		t.Fatal("auth.json changed")
	}
	if id, ok := f.m.ResolveToken(token); !ok || id != "codex" {
		t.Fatal("active token rejected")
	}
	if _, ok := f.m.ResolveToken("synthetic-invalid-token"); ok {
		t.Fatal("foreign token accepted")
	}
	journal := readFixture(t, filepath.Join(f.options.StateDir, "bindings.json"))
	if bytes.Contains(journal, []byte(token)) || bytes.Contains(journal, []byte("synthetic-upstream-secret")) {
		t.Fatal("journal contains a secret instead of references")
	}
	listed, err := f.m.List()
	if err != nil || listed[0].State != "active" {
		t.Fatalf("list: %+v %v", listed, err)
	}
	restored, err := f.m.Restore("codex")
	if err != nil || restored.State != "unconfigured" {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	if !bytes.Equal(readFixture(t, path), original) {
		t.Fatal("unchanged original did not restore byte-for-byte")
	}
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("restored token still authorized")
	}
	if len(f.secrets.Values) != 0 {
		t.Fatal("restored credential retained")
	}
}

func TestClaudeRestorePreservesLaterUnrelatedEdits(t *testing.T) {
	f := newManagerFixture(t)
	path := filepath.Join(f.options.Roots["claude"], "settings.json")
	putFixture(t, path, []byte(`{"env":{"ANTHROPIC_API_KEY":"synthetic-original-api-key","USER_VALUE":"keep"},"permissions":{"allow":["Read"]},"hooks":{"fixture":[]}}`))
	f.apply(t, "claude")
	var settings map[string]any
	if err := json.Unmarshal(readFixture(t, path), &settings); err != nil {
		t.Fatal(err)
	}
	settings["user_later"] = map[string]any{"nested": true}
	settings["env"].(map[string]any)["USER_LATER"] = "retain"
	data, _ := json.Marshal(settings)
	putFixture(t, path, data)
	result, err := f.m.Restore("claude")
	if err != nil || result.State != "unconfigured" {
		t.Fatalf("%+v %v", result, err)
	}
	if err = json.Unmarshal(readFixture(t, path), &settings); err != nil {
		t.Fatal(err)
	}
	env := settings["env"].(map[string]any)
	if env["USER_LATER"] != "retain" || env["USER_VALUE"] != "keep" || env["ANTHROPIC_API_KEY"] != "synthetic-original-api-key" || settings["user_later"] == nil || settings["permissions"] == nil || settings["hooks"] == nil {
		t.Fatal("unrelated or original fields lost")
	}
}

func TestMissingOriginalFilesRemovedOnRestore(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := newManagerFixture(t)
			f.apply(t, client)
			files := append([]savedFile{}, f.m.bindings[client].Files...)
			if _, err := f.m.Restore(client); err != nil {
				t.Fatal(err)
			}
			for _, file := range files {
				if _, err := os.Stat(filepath.Join(f.options.Roots[client], file.Name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("created file still exists: %s %v", file.Name, err)
				}
			}
		})
	}
}

func TestMissingOriginalPreservesNewUnrelatedContent(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "codex")
	path := filepath.Join(f.options.Roots["codex"], "config.toml")
	applied := readFixture(t, path)
	applied = append(applied, []byte("\n[mcp_servers.later]\ncommand = \"synthetic-added\"\n")...)
	putFixture(t, path, applied)
	if _, err := f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
	data := readFixture(t, path)
	if !bytes.Contains(data, []byte("synthetic-added")) || bytes.Contains(data, []byte("experimental_bearer_token")) {
		t.Fatalf("incorrect preserved document: %s", data)
	}
}

func TestApplyRejectsChangedFileRevisionAndEndpoint(t *testing.T) {
	for _, kind := range []string{"file", "revision", "endpoint"} {
		t.Run(kind, func(t *testing.T) {
			f := newManagerFixture(t)
			plan := f.plan(t, "codex")
			path := filepath.Join(f.options.Roots["codex"], "config.toml")
			switch kind {
			case "file":
				putFixture(t, path, []byte("# external write\n"))
			case "revision":
				f.revision.Add(1)
			case "endpoint":
				f.m.options.APIBaseURL = func() string { return "http://127.0.0.1:18766" }
			}
			if _, err := f.m.Apply("codex", ApplyRequest{PlanID: plan.PlanID}); !errors.Is(err, ErrConflict) {
				t.Fatalf("expected conflict, got %v", err)
			}
			if len(f.secrets.Values) != 0 {
				t.Fatal("conflict created credential")
			}
			if kind == "file" && !bytes.Equal(readFixture(t, path), []byte("# external write\n")) {
				t.Fatal("external content overwritten")
			}
		})
	}
}

func TestPlanExpiresAndHasBoundedCapacity(t *testing.T) {
	f := newManagerFixture(t)
	now := time.Date(2026, 10, 23, 1, 0, 0, 0, time.UTC)
	f.m.now = func() time.Time { return now }
	first := f.plan(t, "codex")
	for i := 1; i < 16; i++ {
		f.plan(t, "codex")
	}
	_, err := f.m.Plan("codex", PlanRequest{Model: "public-open", Version: fixtureVersion(t, "codex"), Revision: 7})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("preview cap not enforced: %v", err)
	}
	now = now.Add(5 * time.Minute)
	if _, err = f.m.Apply("codex", ApplyRequest{PlanID: first.PlanID}); !errors.Is(err, ErrConflict) {
		t.Fatal("expired preview accepted")
	}
	f.plan(t, "codex")
	if len(f.m.plans) != 1 {
		t.Fatal("expired previews not removed")
	}
}

func TestAnyVersionPreviewsAndAppliesWithAdvisoryWarning(t *testing.T) {
	f := newManagerFixture(t)
	for _, version := range []string{"", "99.99.99", "unparseable"} {
		p, err := f.m.Plan("codex", PlanRequest{Model: "public-open", Version: version, Revision: 7})
		if err != nil || !p.CanApply || len(p.Warnings) == 0 {
			t.Fatalf("unexpected version plan: %+v %v", p, err)
		}
		b, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID})
		if err != nil || b.State != "active" {
			t.Fatalf("apply with version %q failed: %+v %v", version, b, err)
		}
	}
}

func TestSwitchAutoCreatesRootAndSupportsOpenCodeAndBridge(t *testing.T) {
	base := t.TempDir()
	providers := []config.Provider{{ID: "open", DisplayName: "DeepSeek", BaseURL: "https://api.deepseek.com", Protocol: "openai", Enabled: true}}
	mappings := []config.ModelMapping{{ID: "m1", SourceProvider: "open", SourceModel: "deepseek-chat", DownstreamModel: "deepseek-chat", Enabled: true}}
	host := config.Host{Providers: &providers, ModelMappings: &mappings}
	secrets := &credentials.Memory{}
	m, err := Open(Options{
		StateDir:   filepath.Join(base, "state"),
		Secrets:    secrets,
		Snapshot:   func() (config.Host, uint64) { return host, 1 },
		APIBaseURL: func() string { return "http://127.0.0.1:18765" },
		Roots: map[string]string{
			"codex":    filepath.Join(base, "missing-codex"),
			"claude":   filepath.Join(base, "missing-claude"),
			"opencode": filepath.Join(base, "missing-opencode"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "claude", "opencode"} {
		b, err := m.Switch(id, SwitchRequest{Model: "deepseek-chat", FastModel: "deepseek-chat"})
		if err != nil || b.State != "active" {
			t.Fatalf("switch %s failed: %+v %v", id, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "missing-opencode", "opencode.json")); err != nil {
		t.Fatalf("opencode.json missing: %v", err)
	}
}

func TestMultipleFileFailureSurvivesRestartAndRestores(t *testing.T) {
	f := newManagerFixture(t)
	p := f.plan(t, "codex")
	configPath := filepath.Join(f.options.Roots["codex"], "config.toml")
	f.m.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if path == configPath {
			return errors.New("synthetic write failure")
		}
		return atomicWrite(path, data, mode)
	}
	b, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID})
	if !errors.Is(err, ErrUnavailable) || b.State != "error" {
		t.Fatalf("partial apply: %+v %v", b, err)
	}
	if _, err = os.Stat(filepath.Join(f.options.Roots["codex"], "uart2llm-models.json")); err != nil {
		t.Fatal("expected first file to have been written")
	}
	token := bindingSecret(t, f, "codex")
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("uninstalled token authorized")
	}
	restarted, err := Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	f.m = restarted
	clients, err := f.m.List()
	if err != nil || clients[0].State != "error" {
		t.Fatalf("interruption invisible: %+v %v", clients, err)
	}
	if _, err = f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
	if len(f.secrets.Values) != 0 {
		t.Fatal("partial apply credential not revoked")
	}
	if _, err = os.Stat(filepath.Join(f.options.Roots["codex"], "uart2llm-models.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial catalog not restored")
	}
}

func TestRestoreConflictRetainsCredentialAndUserContent(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "codex")
	token := bindingSecret(t, f, "codex")
	path := filepath.Join(f.options.Roots["codex"], "config.toml")
	originalApplied := readFixture(t, path)
	changed := bytes.Replace(originalApplied, []byte(`"public-open"`), []byte(`"external-model"`), 1)
	if bytes.Equal(changed, originalApplied) {
		t.Fatal("model fixture replacement failed")
	}
	putFixture(t, path, changed)
	b, err := f.m.Restore("codex")
	if !errors.Is(err, ErrConflict) || b.State != "drifted" {
		t.Fatalf("conflict invisible: %+v %v", b, err)
	}
	if len(f.secrets.Values) != 1 {
		t.Fatal("conflict revoked credential")
	}
	if !bytes.Contains(readFixture(t, path), []byte("external-model")) {
		t.Fatal("external owned-field edit overwritten")
	}
	// Reinstating the last owned file lets Restore finish; a drifted binding
	// remains unauthorized until that explicit recovery succeeds.
	putFixture(t, path, originalApplied)
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("drifted credential remained authorized")
	}
	if _, err = f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("credential survived successful retry")
	}
}

func TestRepeatedApplyKeepsOriginalRestorePoint(t *testing.T) {
	f := newManagerFixture(t)
	path := filepath.Join(f.options.Roots["codex"], "config.toml")
	original := []byte("# original\nmodel = \"before-binding\"\n")
	putFixture(t, path, original)
	f.apply(t, "codex")
	first := readFixture(t, path)
	firstToken := bindingSecret(t, f, "codex")
	f.apply(t, "codex")
	if !bytes.Equal(first, readFixture(t, path)) {
		t.Fatal("repeated apply duplicated or reformatted entries")
	}
	if token := bindingSecret(t, f, "codex"); token != firstToken || len(f.secrets.Values) != 1 {
		t.Fatal("repeated apply leaked/rotated token")
	}
	if _, err := f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFixture(t, path), original) {
		t.Fatal("repeated apply replaced original restore point")
	}
}

func TestCorruptStateAndBackupsAreNotOverwritten(t *testing.T) {
	t.Run("journal", func(t *testing.T) {
		f := newManagerFixture(t)
		path := filepath.Join(f.options.StateDir, "bindings.json")
		bad := []byte("{broken synthetic journal")
		putFixture(t, path, bad)
		if _, err := Open(f.options); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid state accepted: %v", err)
		}
		if !bytes.Equal(readFixture(t, path), bad) {
			t.Fatal("corrupt state overwritten")
		}
	})
	t.Run("backup", func(t *testing.T) {
		f := newManagerFixture(t)
		f.apply(t, "codex")
		rec := f.m.bindings["codex"]
		putFixture(t, filepath.Join(f.options.StateDir, "backups", rec.Files[0].Backup), []byte("corrupt backup"))
		path := filepath.Join(rec.Root, "config.toml")
		before := readFixture(t, path)
		if _, err := f.m.Restore("codex"); !errors.Is(err, ErrConflict) {
			t.Fatalf("changed backup accepted: %v", err)
		}
		if !bytes.Equal(before, readFixture(t, path)) || len(f.secrets.Values) != 1 {
			t.Fatal("backup failure changed client or revoked token")
		}
	})
}

func TestBoundedFilesAndMalformedDocuments(t *testing.T) {
	for _, fixture := range []struct {
		name string
		data []byte
		want error
	}{{"large", bytes.Repeat([]byte("x"), int(configLimit)+1), ErrInvalid}, {"malformed", []byte("model = [unterminated"), ErrInvalid}} {
		t.Run(fixture.name, func(t *testing.T) {
			f := newManagerFixture(t)
			path := filepath.Join(f.options.Roots["codex"], "config.toml")
			putFixture(t, path, fixture.data)
			_, err := f.m.Plan("codex", PlanRequest{Model: "public-open", Version: fixtureVersion(t, "codex"), Revision: 7})
			if !errors.Is(err, fixture.want) {
				t.Fatalf("expected bounded rejection: %v", err)
			}
			if !bytes.Equal(readFixture(t, path), fixture.data) {
				t.Fatal("rejected file overwritten")
			}
		})
	}
}

func TestConcurrentResolveAndList(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "claude")
	token := bindingSecret(t, f, "claude")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 10; n++ {
				if id, ok := f.m.ResolveToken(token); !ok || id != "claude" {
					t.Error("resolve failed")
				}
				if _, err := f.m.List(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestPlanResponseCannotMutateStoredPreview(t *testing.T) {
	f := newManagerFixture(t)
	p := f.plan(t, "codex")
	p.Warnings[0] = "external change"
	p.Files[0].Path = "external path"
	if len(p.Files[0].Changes) > 0 {
		p.Files[0].Changes[0].After = "external value"
	}
	stored := f.m.plans[p.PlanID]
	if stored.plan.Warnings[0] == "external change" || stored.plan.Files[0].Path == "external path" {
		t.Fatal("public response aliases stored preview")
	}
	if _, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID}); err != nil {
		t.Fatal(err)
	}
}

type failingSecrets struct {
	store      *credentials.Memory
	failSet    bool
	failDelete bool
}

func (s *failingSecrets) Get(key string) (string, error) { return s.store.Get(key) }
func (s *failingSecrets) Set(key, value string) error {
	if s.failSet {
		return errors.New("synthetic-secret-that-must-not-leak")
	}
	return s.store.Set(key, value)
}
func (s *failingSecrets) Delete(key string) error {
	if s.failDelete {
		return errors.New("synthetic-secret-that-must-not-leak")
	}
	return s.store.Delete(key)
}

func TestCredentialAndInitialJournalFailuresChangeNoClientFiles(t *testing.T) {
	for _, kind := range []string{"secret", "journal"} {
		t.Run(kind, func(t *testing.T) {
			f := newManagerFixture(t)
			if kind == "secret" {
				f.m.options.Secrets = &failingSecrets{store: f.secrets, failSet: true}
			} else {
				f.m.writeFile = func(path string, data []byte, mode os.FileMode) error {
					if filepath.Base(path) == "bindings.json" {
						return errors.New("synthetic-secret-that-must-not-leak")
					}
					return atomicWrite(path, data, mode)
				}
			}
			p := f.plan(t, "codex")
			_, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID})
			if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "must-not-leak") {
				t.Fatalf("unsafe/unexpected error: %v", err)
			}
			if _, err = os.Stat(filepath.Join(f.options.Roots["codex"], "config.toml")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("client changed before durable operation")
			}
			if _, err = os.Stat(filepath.Join(f.options.Roots["codex"], "uart2llm-models.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("catalog changed before durable operation")
			}
			if len(f.secrets.Values) != 0 || len(f.m.bindings) != 0 {
				t.Fatal("failed prepare retained a binding")
			}
			entries, err := os.ReadDir(filepath.Join(f.options.StateDir, "backups"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatal("failed prepare leaked private backups")
			}
		})
	}
}

func TestFailureAfterWritingTokenLeavesRecoverableAuthenticatedBinding(t *testing.T) {
	f := newManagerFixture(t)
	p := f.plan(t, "codex")
	configPath := filepath.Join(f.options.Roots["codex"], "config.toml")
	f.m.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if err := atomicWrite(path, data, mode); err != nil {
			return err
		}
		if path == configPath {
			return errors.New("synthetic crash after replacement")
		}
		return nil
	}
	if _, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	token := bindingSecret(t, f, "codex")
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("error-state credential remained authorized")
	}
	restarted, err := Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	f.m = restarted
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("error-state credential remained authorized after restart")
	}
	if _, err = f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("completed restore left token active")
	}
}

func TestRestoreWriteFailureRetainsStillUsedToken(t *testing.T) {
	f := newManagerFixture(t)
	path := filepath.Join(f.options.Roots["codex"], "config.toml")
	putFixture(t, path, []byte("model = \"synthetic-original\"\n"))
	f.apply(t, "codex")
	token := bindingSecret(t, f, "codex")
	f.m.writeFile = func(target string, data []byte, mode os.FileMode) error {
		if target == path {
			return errors.New("synthetic restore write failure")
		}
		return atomicWrite(target, data, mode)
	}
	b, err := f.m.Restore("codex")
	if !errors.Is(err, ErrUnavailable) || b.State != "error" {
		t.Fatalf("restore failure invisible: %+v %v", b, err)
	}
	if _, ok := f.m.ResolveToken(token); ok {
		t.Fatal("error-state credential remained authorized after restore failure")
	}
	f.m.writeFile = atomicWrite
	if _, err = f.m.Restore("codex"); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialRevocationCanBeRetried(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "claude")
	store := &failingSecrets{store: f.secrets, failDelete: true}
	f.m.options.Secrets = store
	b, err := f.m.Restore("claude")
	if !errors.Is(err, ErrUnavailable) || b.State != "error" || strings.Contains(err.Error(), "must-not-leak") {
		t.Fatalf("revocation failure: %+v %v", b, err)
	}
	if len(f.secrets.Values) != 1 {
		t.Fatal("failure silently discarded credential")
	}
	store.failDelete = false
	if b, err = f.m.Restore("claude"); err != nil || b.State != "unconfigured" {
		t.Fatalf("retry: %+v %v", b, err)
	}
}

func TestRestartAfterRevocationBeforeFinalJournalSave(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "codex")
	failed := false
	f.m.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "bindings.json" && !failed {
			var state diskState
			if json.Unmarshal(data, &state) == nil && len(state.Bindings) == 0 {
				failed = true
				return errors.New("synthetic final journal failure")
			}
		}
		return atomicWrite(path, data, mode)
	}
	if _, err := f.m.Restore("codex"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected final persistence failure: %v", err)
	}
	if len(f.secrets.Values) != 0 {
		t.Fatal("credential should already be revoked")
	}
	restarted, err := Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	f.m = restarted
	if b, err := f.m.Restore("codex"); err != nil || b.State != "unconfigured" {
		t.Fatalf("crash recovery: %+v %v", b, err)
	}
}

func TestConflictingAuthHelpersAndProfilesArePreserved(t *testing.T) {
	cases := []struct{ name, client, document string }{
		{"env-key", "codex", "[model_providers.uart2llm]\nenv_key = \"SYNTHETIC_KEY_VARIABLE\"\n"},
		{"auth-command", "codex", "[model_providers.uart2llm.auth]\ncommand = \"synthetic-auth-command\"\n"},
		{"profile", "codex", "profile = \"chosen\"\n[profiles.chosen]\nmodel = \"profile-owned-model\"\n"},
		{"provider-header", "codex", "[model_providers.uart2llm.http_headers]\nAuthorization = \"synthetic-private-header\"\n"},
		{"claude-backend", "claude", `{"env":{"CLAUDE_CODE_USE_BEDROCK":"1"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newManagerFixture(t)
			path := filepath.Join(f.options.Roots[tc.client], configName(tc.client))
			original := []byte(tc.document)
			putFixture(t, path, original)
			model := "public-open"
			if tc.client == "claude" {
				model = "public-anth"
			}
			_, err := f.m.Plan(tc.client, PlanRequest{Model: model, Version: fixtureVersion(t, tc.client), Revision: 7})
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("conflicting scope accepted: %v", err)
			}
			if !bytes.Equal(original, readFixture(t, path)) {
				t.Fatal("conflicting auth/policy was modified")
			}
		})
	}
}

func TestUnavailableModelAndUnsafeAPIAddress(t *testing.T) {
	t.Run("model", func(t *testing.T) {
		f := newManagerFixture(t)
		_, err := f.m.Plan("codex", PlanRequest{Model: "not-published", Version: fixtureVersion(t, "codex"), Revision: 7})
		if !errors.Is(err, ErrInvalid) {
			t.Fatal("unpublished model accepted")
		}
	})
	for _, base := range []string{"https://127.0.0.1:18765", "http://synthetic.invalid:18765", "http://127.0.0.1:18765/v1", "http://user:synthetic-secret@127.0.0.1:18765", "http://127.0.0.1:0", "http://127.0.0.1:18765?synthetic-secret"} {
		t.Run(base, func(t *testing.T) {
			f := newManagerFixture(t)
			f.m.options.APIBaseURL = func() string { return base }
			_, err := f.m.Plan("codex", PlanRequest{Model: "public-open", Version: fixtureVersion(t, "codex"), Revision: 7})
			if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatalf("unsafe API address error: %v", err)
			}
		})
	}
}

func TestMissingOriginalPreservesUnrelatedEmptyJSONObject(t *testing.T) {
	f := newManagerFixture(t)
	f.apply(t, "claude")
	path := filepath.Join(f.options.Roots["claude"], "settings.json")
	var doc map[string]any
	if err := json.Unmarshal(readFixture(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	doc["later_empty_user_field"] = map[string]any{}
	data, _ := json.Marshal(doc)
	putFixture(t, path, data)
	if _, err := f.m.Restore("claude"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(readFixture(t, path), []byte("later_empty_user_field")) {
		t.Fatal("new unrelated empty object was discarded")
	}
}

func TestLinkedClientTargetIsRejected(t *testing.T) {
	f := newManagerFixture(t)
	target := filepath.Join(t.TempDir(), "synthetic-target.toml")
	original := []byte("# linked file must remain untouched\n")
	putFixture(t, target, original)
	root := f.options.Roots["codex"]
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "config.toml")); err != nil {
		t.Skip("test environment does not permit creating symbolic links")
	}
	_, err := f.m.Plan("codex", PlanRequest{Model: "public-open", Version: fixtureVersion(t, "codex"), Revision: 7})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("linked client config accepted: %v", err)
	}
	if !bytes.Equal(original, readFixture(t, target)) {
		t.Fatal("linked target changed")
	}
}
