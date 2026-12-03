package clientconfig

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	configLimit  int64 = 1 << 20
	catalogLimit int64 = 4 << 20
	stateLimit   int64 = 8 << 20
)

type fingerprint struct {
	Exists bool   `json:"exists"`
	SHA256 string `json:"sha256"`
}

type savedFile struct {
	Name            string      `json:"name"`
	Codec           string      `json:"codec"`
	MaxBytes        int64       `json:"max_bytes"`
	Backup          string      `json:"backup"`
	Original        fingerprint `json:"original"`
	AppliedFrom     fingerprint `json:"applied_from,omitempty"`
	Written         fingerprint `json:"written"`
	PreviousWritten fingerprint `json:"previous_written,omitempty"`
	Edits           []fieldEdit `json:"edits"`
	PreviousEdits   []fieldEdit `json:"previous_edits,omitempty"`
	State           string      `json:"state"`
}

type savedBinding struct {
	Binding       Binding     `json:"binding"`
	Root          string      `json:"root"`
	CredentialRef string      `json:"credential_ref"`
	Version       string      `json:"version"`
	Operation     string      `json:"operation"`
	Files         []savedFile `json:"files"`
}

type diskState struct {
	Schema   int                      `json:"schema"`
	Bindings map[string]*savedBinding `json:"bindings"`
}

// Backups contain original private client bytes. The journal contains only
// credential references, paths and non-secret owned values, never local tokens.
func digest(data []byte, exists bool) fingerprint {
	f := fingerprint{Exists: exists}
	if exists {
		sum := sha256.Sum256(data)
		f.SHA256 = hex.EncodeToString(sum[:])
	}
	return f
}

func randomID() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("%w: random identifier unavailable", ErrUnavailable)
	}
	return hex.EncodeToString(b[:]), nil
}

func safeName(s string) bool {
	return s != "" && s != "." && s != ".." && filepath.Base(s) == s && !strings.ContainsAny(s, `/\:`)
}

// Reject symbolic links and Windows directory junctions at every existing
// component rather than following a client path outside its known root.
func checkPath(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return ErrUnavailable
	}
	for {
		st, e := os.Lstat(path)
		if e == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: linked configuration paths are unsupported", ErrUnavailable)
		}
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return fmt.Errorf("%w: cannot inspect configuration path", ErrUnavailable)
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	return nil
}

func readBounded(path string, limit int64) ([]byte, fingerprint, error) {
	if err := checkPath(path); err != nil {
		return nil, fingerprint{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fingerprint{}, nil
	}
	if err != nil {
		return nil, fingerprint{}, fmt.Errorf("%w: cannot read configuration file", ErrUnavailable)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, fingerprint{}, fmt.Errorf("%w: configuration target is not a regular file", ErrUnavailable)
	}
	if st.Size() > limit {
		return nil, fingerprint{}, fmt.Errorf("%w: configuration file exceeds size limit", ErrInvalid)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fingerprint{}, fmt.Errorf("%w: cannot read configuration file", ErrUnavailable)
	}
	if int64(len(data)) > limit {
		return nil, fingerprint{}, fmt.Errorf("%w: configuration file exceeds size limit", ErrInvalid)
	}
	return data, digest(data, true), nil
}

// Each replacement is individually atomic. The persisted operation journal is
// what makes an interrupted multiple-file operation visible and recoverable.
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := checkPath(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return ErrUnavailable
	}
	if err := checkPath(path); err != nil {
		return err
	}
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || st.Mode().Perm()&0200 == 0 {
			return ErrUnavailable
		}
		// Client files may contain credentials. Never widen existing permissions.
		mode &= st.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrUnavailable
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".uart2llm-*")
	if err != nil {
		return ErrUnavailable
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrUnavailable
	}
	if err = checkPath(path); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return ErrUnavailable
	}
	// Directory Sync is supported on Unix. Windows rejects it; file data was
	// synced before rename, and recovery still uses recorded ownership checks.
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func (m *Manager) saveState() error {
	data, err := json.MarshalIndent(diskState{Schema: 1, Bindings: m.bindings}, "", "  ")
	if err != nil || int64(len(data)) > stateLimit {
		return fmt.Errorf("%w: binding journal exceeds limit", ErrUnavailable)
	}
	if err = m.writeFile(filepath.Join(m.options.StateDir, "bindings.json"), append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("%w: cannot persist binding operation", ErrUnavailable)
	}
	return nil
}

func (m *Manager) loadState() error {
	data, fp, err := readBounded(filepath.Join(m.options.StateDir, "bindings.json"), stateLimit)
	if err != nil {
		return err
	}
	if !fp.Exists {
		return nil
	}
	var state diskState
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	_, strictErr := strictJSON(data)
	if err = decoder.Decode(&state); strictErr != nil || err != nil || state.Schema != 1 || state.Bindings == nil || len(state.Bindings) > 8 {
		return fmt.Errorf("%w: invalid binding journal; original file preserved", ErrInvalid)
	}
	for id, b := range state.Bindings {
		if !validClient(id) || b == nil || b.Binding.ClientID != id || b.Root != m.roots[id] || len(b.Files) > 3 || !strings.HasPrefix(b.CredentialRef, "client-binding-"+id+"-") || !safeName(b.CredentialRef) || len(b.CredentialRef) > 128 || len(b.Binding.Model) > 512 || len(b.Version) > 128 || len(b.Binding.Warnings) > 64 {
			return fmt.Errorf("%w: binding journal does not match known client roots", ErrConflict)
		}
		if len(b.Files) == 0 {
			return fmt.Errorf("%w: incomplete binding journal", ErrInvalid)
		}
		seen := make(map[string]bool)
		for fileIndex := range b.Files {
			f := &b.Files[fileIndex]
			allowed := id == "codex" && ((f.Name == "config.toml" && f.Codec == "toml" && f.MaxBytes == configLimit) || (f.Name == "uart2llm-models.json" && f.Codec == "catalog" && f.MaxBytes == catalogLimit)) ||
				id == "claude" && f.Name == "settings.json" && f.Codec == "json" && f.MaxBytes == configLimit ||
				id == "opencode" && f.Name == "opencode.json" && f.Codec == "json" && f.MaxBytes == configLimit
			if !allowed || seen[f.Name] || !safeName(f.Backup) || len(f.Edits) > 32 || len(f.PreviousEdits) > 32 || !validFingerprint(f.Original) || !validFingerprint(f.AppliedFrom) || !validFingerprint(f.Written) || !validFingerprint(f.PreviousWritten) || !f.Written.Exists {
				return fmt.Errorf("%w: invalid binding journal file", ErrInvalid)
			}
			// Legacy first-apply journals did not record AppliedFrom. Never
			// invent it for a reapply: that would conceal a broken transition.
			if !f.PreviousWritten.Exists && !f.AppliedFrom.Exists && f.Original.Exists {
				f.AppliedFrom = f.Original
			}
			if !f.PreviousWritten.Exists && (len(f.PreviousEdits) != 0 || f.AppliedFrom != f.Original) ||
				f.PreviousWritten.Exists && (!f.AppliedFrom.Exists || f.Codec == "catalog" && f.AppliedFrom != f.PreviousWritten) {
				return fmt.Errorf("%w: inconsistent reapply fingerprints", ErrInvalid)
			}
			seen[f.Name] = true
			if f.State != "pending" && f.State != "applied" && f.State != "restored" {
				return fmt.Errorf("%w: invalid file operation state", ErrInvalid)
			}
			if f.Codec != "catalog" && len(f.Edits) == 0 || f.Codec == "catalog" && (len(f.Edits) > 0 || len(f.PreviousEdits) > 0) {
				return fmt.Errorf("%w: invalid owned field set", ErrInvalid)
			}
			seenFields := make(map[string]bool)
			for editIndex := range f.Edits {
				edit := &f.Edits[editIndex]
				// json.RawMessage decodes a JSON null into the bytes "null".
				// Before is deliberately omitted from journal ownership, and a
				// secret's After is reconstructed from its credential reference.
				if string(edit.Before) == "null" {
					edit.Before = nil
				}
				if edit.Secret && string(edit.After) == "null" {
					edit.After = nil
				}
				key := strings.Join(edit.Path, "\x00")
				if edit.Secret && len(edit.After) > 0 || len(edit.Before) > 0 || !validOwnedField(id, *edit) || seenFields[key] || len(edit.After) > 0 && !json.Valid(edit.After) {
					return fmt.Errorf("%w: invalid binding journal ownership", ErrInvalid)
				}
				seenFields[key] = true
			}
			previousFields := make(map[string]bool)
			for editIndex := range f.PreviousEdits {
				edit := &f.PreviousEdits[editIndex]
				if string(edit.Before) == "null" {
					edit.Before = nil
				}
				if edit.Secret && string(edit.After) == "null" {
					edit.After = nil
				}
				key := strings.Join(edit.Path, "\x00")
				if edit.Secret && len(edit.After) > 0 || len(edit.Before) > 0 || !validOwnedField(id, *edit) || previousFields[key] || len(edit.After) > 0 && !json.Valid(edit.After) {
					return fmt.Errorf("%w: invalid previous binding ownership", ErrInvalid)
				}
				previousFields[key] = true
			}
			if f.Codec != "catalog" {
				if !validJournalEdits(id, f.Edits) || f.PreviousWritten.Exists &&
					(!validJournalEdits(id, f.PreviousEdits) || !sameOwnedFields(f.Edits, f.PreviousEdits)) {
					return fmt.Errorf("%w: incomplete or inconsistent reapply ownership", ErrInvalid)
				}
			}
		}
		if id == "codex" && len(b.Files) != 2 || (id == "claude" || id == "opencode") && len(b.Files) != 1 {
			return fmt.Errorf("%w: incomplete binding file set", ErrInvalid)
		}
		switch b.Binding.State {
		case "active", "drifted", "error", "unconfigured":
		default:
			return fmt.Errorf("%w: invalid binding state", ErrInvalid)
		}
		if b.Operation != "" && b.Operation != "apply" && b.Operation != "restore" && b.Operation != "revoke" {
			return fmt.Errorf("%w: invalid binding operation", ErrInvalid)
		}
		if b.Operation != "" {
			b.Binding.State = "error"
			b.Binding.Warnings = append(b.Binding.Warnings, "An interrupted configuration operation requires restore; individual files may already have changed.")
		}
	}
	m.bindings = state.Bindings
	return nil
}

func validFingerprint(f fingerprint) bool {
	if !f.Exists {
		return f.SHA256 == ""
	}
	decoded, err := hex.DecodeString(f.SHA256)
	return err == nil && len(decoded) == sha256.Size
}

// Accept complete known projections, including the legacy Claude projection
// without role aliases, so it can still be restored after an upgrade. Values
// are typed and strictly parsed in both generations of the recovery journal.
func validJournalEdits(client string, edits []fieldEdit) bool {
	required := []string{"model", "model_provider", "model_catalog_json",
		"model_providers.uart2llm.name", "model_providers.uart2llm.base_url",
		"model_providers.uart2llm.wire_api", "model_providers.uart2llm.supports_websockets",
		"model_providers.uart2llm.requires_openai_auth", "model_providers.uart2llm.experimental_bearer_token"}
	switch client {
	case "claude":
		required = []string{"model", "modelPicker", "env.ANTHROPIC_BASE_URL", "env.ANTHROPIC_AUTH_TOKEN", "env.ANTHROPIC_API_KEY", "env.ANTHROPIC_MODEL"}
		if len(edits) != len(required) {
			required = append(required, "env.ANTHROPIC_DEFAULT_HAIKU_MODEL", "env.ANTHROPIC_DEFAULT_SONNET_MODEL", "env.ANTHROPIC_DEFAULT_OPUS_MODEL", "env.ANTHROPIC_SMALL_FAST_MODEL")
		}
	case "opencode":
		required = []string{"model", "small_model", "provider.uart2llm.npm", "provider.uart2llm.name", "provider.uart2llm.options.baseURL", "provider.uart2llm.options.apiKey", "provider.uart2llm.models"}
	}
	if len(edits) != len(required) {
		return false
	}
	seen := make(map[string]bool)
	for _, edit := range edits {
		key := strings.Join(edit.Path, ".")
		if !validOwnedField(client, edit) || seen[key] || len(edit.Before) != 0 {
			return false
		}
		seen[key] = true
		if edit.Secret {
			if len(edit.After) != 0 {
				return false
			}
			continue
		}
		value, err := strictJSON(edit.After)
		if err != nil {
			return false
		}
		switch key {
		case "model_providers.uart2llm.supports_websockets", "model_providers.uart2llm.requires_openai_auth":
			if _, ok := value.(bool); !ok {
				return false
			}
		case "modelPicker", "provider.uart2llm.models":
			if _, ok := value.(map[string]any); !ok {
				return false
			}
		default:
			if _, ok := value.(string); !ok {
				return false
			}
		}
	}
	for _, key := range required {
		if !seen[key] {
			return false
		}
	}
	return true
}

func validOwnedField(client string, edit fieldEdit) bool {
	path := edit.Path
	switch client {
	case "codex":
		if len(path) == 1 {
			return !edit.Secret && (path[0] == "model" || path[0] == "model_provider" || path[0] == "model_catalog_json")
		}
		if len(path) != 3 || path[0] != "model_providers" || path[1] != "uart2llm" {
			return false
		}
		switch path[2] {
		case "experimental_bearer_token":
			return edit.Secret
		case "name", "base_url", "wire_api", "supports_websockets", "requires_openai_auth":
			return !edit.Secret
		}
	case "claude":
		if len(path) == 1 {
			return !edit.Secret && (path[0] == "model" || path[0] == "modelPicker")
		}
		if len(path) != 2 || path[0] != "env" {
			return false
		}
		switch path[1] {
		case "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY":
			return edit.Secret
		case "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_SMALL_FAST_MODEL":
			return !edit.Secret
		}
	case "opencode":
		if len(path) == 1 {
			return !edit.Secret && (path[0] == "model" || path[0] == "small_model")
		}
		if len(path) == 3 && path[0] == "provider" && path[1] == "uart2llm" {
			return !edit.Secret && (path[2] == "npm" || path[2] == "name" || path[2] == "models")
		}
		if len(path) == 4 && path[0] == "provider" && path[1] == "uart2llm" && path[2] == "options" {
			switch path[3] {
			case "apiKey":
				return edit.Secret
			case "baseURL":
				return !edit.Secret
			}
		}
	}
	return false
}

func (m *Manager) backupBytes(f savedFile) ([]byte, error) {
	data, fp, err := readBounded(filepath.Join(m.options.StateDir, "backups", f.Backup), f.MaxBytes)
	if err != nil || !fp.Exists {
		return nil, fmt.Errorf("%w: original configuration backup unavailable", ErrUnavailable)
	}
	// A missing original has an empty private backup, but remains distinguished
	// from an originally empty file by Original.Exists.
	if !f.Original.Exists && len(data) != 0 || digest(data, f.Original.Exists) != f.Original {
		return nil, fmt.Errorf("%w: original configuration backup changed", ErrConflict)
	}
	return data, nil
}
