package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
)

// Independent Manager/storage fixtures: no detected executables, real roots,
// environment credentials, or platform credential-store constructors.
type edgeCrossFixture struct {
	m       *Manager
	options Options
	secrets *credentials.Memory
	host    config.Host
	rev     uint64
}

func edgeCrossNew(t *testing.T) *edgeCrossFixture {
	t.Helper()
	base := t.TempDir()
	providers := []config.Provider{
		{ID: "edge-open", Protocol: "openai", Enabled: true},
		{ID: "edge-anth", Protocol: "anthropic", Enabled: true},
	}
	mappings := []config.ModelMapping{}
	for _, suffix := range []string{"one", "two"} {
		mappings = append(mappings,
			config.ModelMapping{ID: "edge-open-" + suffix, SourceProvider: "edge-open", SourceModel: "source-" + suffix, DownstreamModel: "open-" + suffix, Enabled: true, Metadata: &config.ModelMetadata{APIs: []string{"responses"}, ContextWindow: 64000, MaxOutputTokens: 8000, InputModalities: []string{"text"}, Source: "manual"}},
			config.ModelMapping{ID: "edge-anth-" + suffix, SourceProvider: "edge-anth", SourceModel: "source-" + suffix, DownstreamModel: "anth-" + suffix, Enabled: true},
		)
	}
	f := &edgeCrossFixture{secrets: &credentials.Memory{}, host: config.Host{Providers: &providers, ModelMappings: &mappings}, rev: 41}
	f.options = Options{
		StateDir: filepath.Join(base, "state"), Secrets: f.secrets,
		Snapshot:   func() (config.Host, uint64) { return f.host, f.rev },
		APIBaseURL: func() string { return "http://127.0.0.1:19876" },
		Roots:      map[string]string{"codex": filepath.Join(base, "codex"), "claude": filepath.Join(base, "claude")},
	}
	var err error
	f.m, err = Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func edgeCrossVersion(t *testing.T, client string) string {
	t.Helper()
	// These tests exercise Manager transitions rather than adapter version policy.
	for _, version := range []string{"0.159.0", "0.160.0", "0.134.0", "0.163.0", "2.1.243", "2.1.111", "2.1.0", "2.0.0", "2.1.120"} {
		if ok, _ := compatibleVersion(client, version); ok {
			return version
		}
	}
	t.Fatalf("no supported synthetic %s version", client)
	return ""
}

func edgeCrossModel(client, suffix string) string {
	if client == "codex" {
		return "open-" + suffix
	}
	return "anth-" + suffix
}

func edgeCrossPut(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func edgeCrossRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *edgeCrossFixture) plan(t *testing.T, client, suffix string) Plan {
	t.Helper()
	p, err := f.m.Plan(client, PlanRequest{Model: edgeCrossModel(client, suffix), Version: edgeCrossVersion(t, client), Revision: f.rev})
	if err != nil || !p.CanApply {
		t.Fatalf("plan failed: can_apply=%v err=%v", p.CanApply, err)
	}
	return p
}

func (f *edgeCrossFixture) apply(t *testing.T, client, suffix string) {
	t.Helper()
	p := f.plan(t, client, suffix)
	if _, err := f.m.Apply(client, ApplyRequest{PlanID: p.PlanID}); err != nil {
		t.Fatal(err)
	}
}

func (f *edgeCrossFixture) restart(t *testing.T) {
	t.Helper()
	m, err := Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	f.m = m
}

func edgeCrossCodec(client string) string {
	if client == "codex" {
		return "toml"
	}
	return "json"
}

func (f *edgeCrossFixture) token(t *testing.T, client string) string {
	t.Helper()
	b := f.m.bindings[client]
	if b == nil {
		t.Fatal("missing binding")
	}
	token, err := f.secrets.Get(b.CredentialRef)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestEdgeCrossReapplyPreservesInterveningUnownedEdit(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		for _, existed := range []bool{false, true} {
			name := client + "/missing-original"
			if existed {
				name = client + "/existing-original"
			}
			t.Run(name, func(t *testing.T) {
				f := edgeCrossNew(t)
				path := filepath.Join(f.options.Roots[client], configName(client))
				codec := edgeCrossCodec(client)
				if existed {
					original := []byte("unowned = \"before\"\n")
					if client == "claude" {
						original = []byte(`{"unowned":"before"}`)
					}
					edgeCrossPut(t, path, original)
				}
				f.apply(t, client, "one")
				changed, err := patchFields(codec, edgeCrossRead(t, path), []fieldEdit{{Path: []string{"unowned"}, After: json.RawMessage(`"user-edit-between-applies"`)}})
				if err != nil {
					t.Fatal(err)
				}
				edgeCrossPut(t, path, changed)
				f.apply(t, client, "two")
				f.restart(t)
				if _, err := f.m.Restore(client); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("restore deleted a file containing a user edit made between applies: %v", err)
				}
				raw, err := inspectField(codec, data, []string{"unowned"})
				if err != nil || !sameValue(raw, json.RawMessage(`"user-edit-between-applies"`)) {
					t.Fatalf("restore discarded the intervening unowned edit: value=%s err=%v", raw, err)
				}
			})
		}
	}
}

func TestEdgeCrossInterruptedReapplyRestoresPreviousOwnedValues(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := edgeCrossNew(t)
			f.apply(t, client, "one")
			token := f.token(t, client)
			p := f.plan(t, client, "two")
			path := filepath.Join(f.options.Roots[client], configName(client))
			injected := false
			f.m.writeFile = func(target string, data []byte, mode os.FileMode) error {
				if target == path {
					injected = true
					return errors.New("synthetic crash before reapply config replacement")
				}
				return atomicWrite(target, data, mode)
			}
			if _, err := f.m.Apply(client, ApplyRequest{PlanID: p.PlanID}); !errors.Is(err, ErrUnavailable) || !injected {
				t.Fatalf("fault not exercised: injected=%v err=%v", injected, err)
			}
			f.restart(t)
			if _, ok := f.m.ResolveToken(token); ok {
				t.Error("interrupted reapply left an error-state token authorized")
			}
			b, err := f.m.Restore(client)
			if err != nil || b.State != "unconfigured" {
				t.Fatalf("previous owned model became an unrecoverable ownership conflict: state=%s err=%v", b.State, err)
			}
			if _, ok := f.m.ResolveToken(token); ok || len(f.secrets.Values) != 0 {
				t.Fatal("successful restore retained token")
			}
		})
	}
}

func TestEdgeCrossFourAppliesPreserveAllInterveningUnownedEdits(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := edgeCrossNew(t)
			path := filepath.Join(f.options.Roots[client], configName(client))
			codec := edgeCrossCodec(client)
			if client == "codex" {
				edgeCrossPut(t, path, []byte("unowned = \"original\"\n"))
			} else {
				edgeCrossPut(t, path, []byte(`{"env":{"UNOWNED":"original"}}`))
			}
			for i, suffix := range []string{"one", "two", "one", "two"} {
				f.apply(t, client, suffix)
				value := fmt.Sprintf("user-edit-%d", i)
				editPath := []string{"unowned"}
				if client == "claude" {
					editPath = []string{"env", "UNOWNED"}
				}
				changed, err := patchFields(codec, edgeCrossRead(t, path), []fieldEdit{{Path: editPath, After: json.RawMessage(fmt.Sprintf("%q", value))}})
				if err != nil {
					t.Fatal(err)
				}
				edgeCrossPut(t, path, changed)
			}
			if _, err := f.m.Restore(client); err != nil {
				t.Fatal(err)
			}
			data := edgeCrossRead(t, path)
			editPath := []string{"unowned"}
			if client == "claude" {
				editPath = []string{"env", "UNOWNED"}
			}
			raw, err := inspectField(codec, data, editPath)
			if err != nil || !sameValue(raw, json.RawMessage(`"user-edit-3"`)) {
				t.Fatalf("latest user-owned field was lost after repeated apply: %s %v", raw, err)
			}
		})
	}
}

func TestEdgeCrossInterruptedReapplyRetainsUnownedChangeDuringRecovery(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := edgeCrossNew(t)
			f.apply(t, client, "one")
			p := f.plan(t, client, "two")
			path := filepath.Join(f.options.Roots[client], configName(client))
			codec := edgeCrossCodec(client)
			unowned := []string{"unowned"}
			if client == "claude" {
				unowned = []string{"env", "UNOWNED"}
			}
			f.m.writeFile = func(target string, data []byte, mode os.FileMode) error {
				if target == path {
					return errors.New("synthetic interrupted reapply")
				}
				return atomicWrite(target, data, mode)
			}
			if _, err := f.m.Apply(client, ApplyRequest{PlanID: p.PlanID}); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("expected interrupted reapply, got %v", err)
			}
			changed, err := patchFields(codec, edgeCrossRead(t, path), []fieldEdit{{Path: unowned, After: json.RawMessage(`"changed-during-reapply"`)}})
			if err != nil {
				t.Fatal(err)
			}
			edgeCrossPut(t, path, changed)
			f.restart(t)
			if _, err := f.m.Restore(client); err != nil {
				t.Fatal(err)
			}
			raw, err := inspectField(codec, edgeCrossRead(t, path), unowned)
			if err != nil || !sameValue(raw, json.RawMessage(`"changed-during-reapply"`)) {
				t.Fatalf("recovery lost unowned change: %s %v", raw, err)
			}
		})
	}
}

func TestEdgeCrossPlanDeadlineAndCapacity(t *testing.T) {
	f := edgeCrossNew(t)
	now := time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)
	f.m.now = func() time.Time { return now }
	p := f.plan(t, "codex", "one")
	for i := 1; i < 16; i++ {
		f.plan(t, "codex", "one")
	}
	_, err := f.m.Plan("codex", PlanRequest{Model: "open-one", Version: edgeCrossVersion(t, "codex"), Revision: f.rev})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("seventeenth plan was not bounded: %v", err)
	}
	now = p.ExpiresAt
	if _, err := f.m.Apply("codex", ApplyRequest{PlanID: p.PlanID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("plan applies at exact expiry: %v", err)
	}
	if len(f.secrets.Values) != 0 || len(f.m.bindings) != 0 {
		t.Fatal("expired preview changed binding or secret store")
	}
	f.plan(t, "codex", "one")
	if len(f.m.plans) != 1 {
		t.Fatalf("expired plans retain capacity: %d", len(f.m.plans))
	}
}

func TestEdgeCrossSecretPreviewJournalAndSuccessfulRevocation(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := edgeCrossNew(t)
			path := filepath.Join(f.options.Roots[client], configName(client))
			original := []byte("unrelated_secret = \"edge-synthetic-original-secret\"\n[model_providers.uart2llm]\nexperimental_bearer_token = \"edge-synthetic-old-auth\"\nbase_url = \"https://user:edge-synthetic-url-secret@example.invalid/v1?key=edge-synthetic-query\"\n")
			if client == "claude" {
				original = []byte(`{"unrelated_secret":"edge-synthetic-original-secret","env":{"ANTHROPIC_AUTH_TOKEN":"edge-synthetic-old-auth","ANTHROPIC_BASE_URL":"https://user:edge-synthetic-url-secret@example.invalid?key=edge-synthetic-query"}}`)
			}
			edgeCrossPut(t, path, original)
			p := f.plan(t, client, "one")
			preview, _ := json.Marshal(p)
			for _, secret := range []string{"edge-synthetic-original-secret", "edge-synthetic-old-auth", "edge-synthetic-url-secret", "edge-synthetic-query"} {
				if bytes.Contains(preview, []byte(secret)) {
					t.Errorf("preview disclosed synthetic secret category %s", secret)
				}
			}
			if _, err := f.m.Apply(client, ApplyRequest{PlanID: p.PlanID}); err != nil {
				t.Fatal(err)
			}
			token := f.token(t, client)
			journal := edgeCrossRead(t, filepath.Join(f.options.StateDir, "bindings.json"))
			if bytes.Contains(journal, []byte(token)) || bytes.Contains(journal, []byte("edge-synthetic-old-auth")) || bytes.Contains(journal, []byte("edge-synthetic-original-secret")) {
				t.Fatal("journal disclosed token or original private content")
			}
			f.restart(t)
			if _, ok := f.m.ResolveToken(token); !ok {
				t.Fatal("active token lost across restart")
			}
			if _, err := f.m.Restore(client); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(edgeCrossRead(t, path), original) {
				t.Error("original private fields did not restore")
			}
			if _, ok := f.m.ResolveToken(token); ok || len(f.secrets.Values) != 0 {
				t.Error("successful restore failed to revoke token")
			}
		})
	}
}

func TestEdgeCrossBackupFailurePreventsAnyRestoreMutation(t *testing.T) {
	for _, fault := range []string{"missing", "modified"} {
		t.Run(fault, func(t *testing.T) {
			f := edgeCrossNew(t)
			f.apply(t, "codex", "one")
			token := f.token(t, "codex")
			rec := f.m.bindings["codex"]
			originals := map[string][]byte{}
			for _, file := range rec.Files {
				originals[file.Name] = edgeCrossRead(t, filepath.Join(rec.Root, file.Name))
			}
			backup := filepath.Join(f.options.StateDir, "backups", rec.Files[len(rec.Files)-1].Backup)
			if fault == "missing" {
				if err := os.Remove(backup); err != nil {
					t.Fatal(err)
				}
			} else {
				edgeCrossPut(t, backup, []byte("synthetic damaged backup"))
			}
			f.restart(t)
			if _, err := f.m.Restore("codex"); err == nil {
				t.Fatal("restore accepted unavailable backup")
			}
			for name, original := range originals {
				if !bytes.Equal(original, edgeCrossRead(t, filepath.Join(rec.Root, name))) {
					t.Errorf("backup preflight failure mutated %s", name)
				}
			}
			if _, ok := f.m.ResolveToken(token); !ok {
				t.Error("backup failure revoked still-needed token")
			}
		})
	}
}

func TestEdgeCrossChangedOwnedFieldRetainedAcrossRestoreConflict(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			f := edgeCrossNew(t)
			f.apply(t, client, "one")
			token := f.token(t, client)
			path := filepath.Join(f.options.Roots[client], configName(client))
			codec := edgeCrossCodec(client)
			changed, err := patchFields(codec, edgeCrossRead(t, path), []fieldEdit{{Path: []string{"model"}, After: json.RawMessage(`"external-model"`)}})
			if err != nil {
				t.Fatal(err)
			}
			edgeCrossPut(t, path, changed)
			if _, ok := f.m.ResolveToken(token); !ok {
				t.Fatal("unrelated owned model drift revoked still-used token")
			}
			b, err := f.m.Restore(client)
			if !errors.Is(err, ErrConflict) || b.State != "drifted" {
				t.Fatalf("ownership conflict invisible: state=%s err=%v", b.State, err)
			}
			data := edgeCrossRead(t, path)
			if !strings.Contains(string(data), "external-model") || len(f.secrets.Values) != 1 {
				t.Fatal("restore overwrote external model or deleted retained credential")
			}
		})
	}
}
