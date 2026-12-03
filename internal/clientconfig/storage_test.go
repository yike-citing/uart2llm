package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFingerprintDistinguishesMissingAndEmpty(t *testing.T) {
	missing := digest(nil, false)
	empty := digest(nil, true)
	if missing == empty || !validFingerprint(empty) || !validFingerprint(missing) {
		t.Fatal("missing/empty fingerprint semantics lost")
	}
	if validFingerprint(fingerprint{Exists: true, SHA256: "invalid"}) || validFingerprint(fingerprint{SHA256: "unexpected"}) {
		t.Fatal("malformed fingerprint accepted")
	}
}

func TestReadBoundedRefusesDirectoriesAndOversizedFiles(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := readBounded(dir, 1024); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("directory read: %v", err)
	}
	path := filepath.Join(dir, "synthetic.txt")
	putFixture(t, path, bytes.Repeat([]byte("x"), 1025))
	if _, _, err := readBounded(path, 1024); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized read: %v", err)
	}
	if data, fp, err := readBounded(filepath.Join(dir, "missing"), 1024); err != nil || fp.Exists || len(data) != 0 {
		t.Fatalf("missing read: %v %+v", err, fp)
	}
}

func TestAtomicWritePreservesReadOnlyAndUsesPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "synthetic.txt")
	if err := atomicWrite(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatalf("unexpected private mode: %v", st.Mode())
	}
	if err = os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0600)
	if err = atomicWrite(path, []byte("replacement"), 0600); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("read-only target replaced: %v", err)
	}
	if !bytes.Equal(readFixture(t, path), []byte("original")) {
		t.Fatal("read-only content changed")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatal("temporary replacement leaked")
	}
}

func TestJournalRejectsRootAndOwnedFieldTampering(t *testing.T) {
	for _, kind := range []string{"root", "ownership", "secret", "fingerprint", "operation"} {
		t.Run(kind, func(t *testing.T) {
			f := newManagerFixture(t)
			f.apply(t, "codex")
			path := filepath.Join(f.options.StateDir, "bindings.json")
			var state diskState
			if err := json.Unmarshal(readFixture(t, path), &state); err != nil {
				t.Fatal(err)
			}
			rec := state.Bindings["codex"]
			switch kind {
			case "root":
				rec.Root = filepath.Join(t.TempDir(), "unexpected-root")
			case "ownership":
				for i := range rec.Files {
					if rec.Files[i].Codec == "toml" {
						rec.Files[i].Edits = append(rec.Files[i].Edits, fieldEdit{Path: []string{"permissions", "network"}, After: json.RawMessage(`true`)})
					}
				}
			case "secret":
				for i := range rec.Files {
					for j := range rec.Files[i].Edits {
						if rec.Files[i].Edits[j].Secret {
							rec.Files[i].Edits[j].After = json.RawMessage(`"synthetic-raw-token"`)
						}
					}
				}
			case "fingerprint":
				rec.Files[0].Written.SHA256 = "bad"
			case "operation":
				rec.Operation = "unrecognized-operation"
			}
			bad, _ := json.Marshal(state)
			putFixture(t, path, bad)
			if _, err := Open(f.options); err == nil {
				t.Fatal("tampered journal accepted")
			}
			if !bytes.Equal(readFixture(t, path), bad) {
				t.Fatal("invalid journal silently rewritten")
			}
		})
	}
}

func TestJournalRejectsIncompleteReapplyMetadataAndUnknownFields(t *testing.T) {
	for _, kind := range []string{"missing-applied-from", "missing-previous-edits", "mismatched-previous", "unknown-field"} {
		t.Run(kind, func(t *testing.T) {
			f := newManagerFixture(t)
			f.apply(t, "codex")
			first := f.m.bindings["codex"].Files[1]
			statePath := filepath.Join(f.options.StateDir, "bindings.json")
			var state diskState
			if err := json.Unmarshal(readFixture(t, statePath), &state); err != nil {
				t.Fatal(err)
			}
			file := &state.Bindings["codex"].Files[1]
			switch kind {
			case "missing-applied-from":
				file.PreviousWritten = first.Written
				file.PreviousEdits = append([]fieldEdit{}, first.Edits...)
				file.AppliedFrom = fingerprint{}
			case "missing-previous-edits":
				file.PreviousWritten = first.Written
				file.AppliedFrom = first.AppliedFrom
			case "mismatched-previous":
				file.PreviousWritten = first.Written
				file.AppliedFrom = first.AppliedFrom
				file.PreviousEdits = []fieldEdit{{Path: []string{"model"}, After: json.RawMessage(`"wrong"`)}}
			case "unknown-field":
				var raw map[string]any
				if err := json.Unmarshal(readFixture(t, statePath), &raw); err != nil {
					t.Fatal(err)
				}
				raw["unexpected"] = true
				bad, _ := json.Marshal(raw)
				putFixture(t, statePath, bad)
				if _, err := Open(f.options); err == nil {
					t.Fatal("journal with unknown root field accepted")
				}
				return
			}
			bad, _ := json.Marshal(state)
			putFixture(t, statePath, bad)
			if _, err := Open(f.options); err == nil {
				t.Fatal("incomplete reapply journal accepted")
			}
		})
	}
}

func TestSafeNameRejectsTraversalAndWindowsAlternateStreams(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../outside", "nested/file", "nested\\file", "config.toml:stream"} {
		if safeName(name) {
			t.Fatalf("unsafe filename accepted: %q", name)
		}
	}
	if !safeName("uart2llm-models.json") {
		t.Fatal("owned filename rejected")
	}
}
