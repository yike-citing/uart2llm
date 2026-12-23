package clientconfig

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"uart2llm/internal/credentials"
)

const planTTL = 5 * time.Minute
const previewToken = "uart2llm-preview-token-not-a-credential"

type plannedFile struct {
	adapterFile
	data        []byte
	fingerprint fingerprint
}
type pendingPlan struct {
	plan        Plan
	version     string
	fastModel   string
	wireAPI     string
	switchboard bool
	apiBase     string
	files       []plannedFile
}

type Manager struct {
	mu       sync.Mutex
	options  Options
	roots    map[string]string
	versions map[string]string
	plans    map[string]*pendingPlan
	bindings map[string]*savedBinding
	now      func() time.Time
	// Private hook allows deterministic multiple-file/disk failure tests without
	// touching real clients or system credentials.
	writeFile func(string, []byte, os.FileMode) error
}

func validClient(id string) bool { return id == "codex" || id == "claude" || id == "opencode" }

func Open(options Options) (*Manager, error) {
	if options.StateDir == "" || options.Secrets == nil || options.Snapshot == nil || options.APIBaseURL == nil {
		return nil, fmt.Errorf("%w: state directory, secret store, snapshot and local API URL are required", ErrInvalid)
	}
	abs, err := filepath.Abs(options.StateDir)
	if err != nil {
		return nil, ErrInvalid
	}
	options.StateDir = filepath.Clean(abs)
	if err = checkPath(options.StateDir); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(options.StateDir, 0700); err != nil {
		return nil, fmt.Errorf("%w: cannot create private binding state directory", ErrUnavailable)
	}
	m := &Manager{options: options, roots: map[string]string{}, versions: map[string]string{}, plans: map[string]*pendingPlan{}, bindings: map[string]*savedBinding{}, now: time.Now, writeFile: atomicWrite}
	for _, id := range []string{"codex", "claude", "opencode"} {
		root := ""
		if options.Roots != nil {
			root = options.Roots[id]
		} else {
			env, leaf := "CODEX_HOME", ".codex"
			switch id {
			case "claude":
				env, leaf = "CLAUDE_CONFIG_DIR", ".claude"
			case "opencode":
				env, leaf = "OPENCODE_CONFIG_DIR", filepath.Join(".config", "opencode")
			}
			root = os.Getenv(env)
			if root == "" {
				if home, e := os.UserHomeDir(); e == nil {
					root = filepath.Join(home, leaf)
				}
			}
			m.versions[id] = detectVersion(id)
		}
		if root != "" {
			root, err = filepath.Abs(root)
			if err != nil {
				return nil, ErrInvalid
			}
			m.roots[id] = filepath.Clean(root)
		}
	}
	if err = m.loadState(); err != nil {
		return nil, err
	}
	return m, nil
}

var versionRE = regexp.MustCompile(`(?:^|\s|v)([0-9]+\.[0-9]+\.[0-9]+)(?:\s|$)`)

type versionOutput struct{ data []byte }

func (v *versionOutput) Write(data []byte) (int, error) {
	if len(v.data)+len(data) > 4096 {
		return 0, ErrUnavailable
	}
	v.data = append(v.data, data...)
	return len(data), nil
}

// Detection never reads client auth files. Tests with Roots overrides skip all
// executable discovery and require explicit fixture versions.
func detectVersion(id string) string {
	executable, err := exec.LookPath(id)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "--version")
	output := &versionOutput{}
	cmd.Stdout = output
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return ""
	}
	found := versionRE.FindSubmatch(output.data)
	if len(found) != 2 {
		return ""
	}
	return string(found[1])
}

func configName(client string) string {
	switch client {
	case "codex":
		return "config.toml"
	case "opencode":
		return "opencode.json"
	default:
		return "settings.json"
	}
}

func clientDisplayName(client string) string {
	switch client {
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	default:
		return "Claude Code"
	}
}

func copyBinding(b Binding) Binding {
	b.Warnings = append([]string{}, b.Warnings...)
	return b
}

func (m *Manager) List() ([]Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]Client, 0, 3)
	for _, id := range []string{"codex", "claude", "opencode"} {
		root := m.roots[id]
		if m.options.Roots != nil && root == "" && id == "opencode" {
			continue
		}
		c := Client{ID: id, Name: clientDisplayName(id), Version: m.versions[id], State: "unconfigured", Message: "Ready to bind to local uart2llm gateway."}
		if root != "" {
			c.ConfigPath = filepath.Join(root, configName(id))
			st, err := os.Stat(root)
			c.Available = err == nil && st.IsDir()
			data, _, err := readBounded(c.ConfigPath, configLimit)
			if err == nil {
				codec := "json"
				if id == "codex" {
					codec = "toml"
				}
				_, err = inspectField(codec, data, []string{"model"})
			}
			if err != nil {
				c.State = "error"
				c.Message = "Client configuration cannot be read safely."
			}
		} else {
			c.Message = "Known user configuration directory is unavailable."
		}
		if rec := m.bindings[id]; rec != nil {
			b := copyBinding(rec.Binding)
			if b.State == "active" {
				match, err := m.ownedMatches(rec)
				if err != nil {
					b.State = "error"
					b.Warnings = append(b.Warnings, "Client files or binding credential are unavailable.")
				} else if !match {
					b.State = "drifted"
					b.Warnings = append(b.Warnings, "Owned configuration fields changed externally; restore will report ownership conflicts.")
				}
			}
			c.Binding = &b
			c.State = b.State
			c.Message = strings.Join(b.Warnings, " ")
		}
		result = append(result, c)
	}
	return result, nil
}

func localAPI(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" || u.Port() == "" {
		return "", fmt.Errorf("%w: local API must be an HTTP loopback URL with a port and no path", ErrInvalid)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("%w: local API address must be loopback", ErrInvalid)
	}
	if port, portErr := net.LookupPort("tcp", u.Port()); portErr != nil || port == 0 {
		return "", fmt.Errorf("%w: invalid local API port", ErrInvalid)
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func clonePlan(p Plan) Plan {
	p.Warnings = append([]string{}, p.Warnings...)
	files := make([]FilePreview, len(p.Files))
	for i, f := range p.Files {
		files[i] = f
		files[i].Changes = append([]Change{}, f.Changes...)
	}
	p.Files = files
	return p
}

func (m *Manager) expirePlans() {
	for key, p := range m.plans {
		if !m.now().Before(p.plan.ExpiresAt) {
			delete(m.plans, key)
		}
	}
}

func (m *Manager) Plan(client string, request PlanRequest) (Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.planLocked(client, request)
}

func (m *Manager) Switch(client string, request SwitchRequest) (Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validClient(client) || m.roots[client] == "" {
		return Binding{}, fmt.Errorf("%w: unknown client or missing root", ErrInvalid)
	}
	_, revision := m.options.Snapshot()
	plan, err := m.planLocked(client, PlanRequest{
		Model:       request.Model,
		FastModel:   request.FastModel,
		WireAPI:     request.WireAPI,
		Switchboard: true,
		Version:     request.Version,
		Revision:    revision,
	})
	if err != nil {
		return Binding{}, err
	}
	return m.applyLocked(client, ApplyRequest{PlanID: plan.PlanID})
}

func (m *Manager) planLocked(client string, request PlanRequest) (Plan, error) {
	if !validClient(client) || m.roots[client] == "" || request.Model == "" || len(request.Model) > 512 || strings.ContainsAny(request.Model, "\r\n\x00") || len(request.FastModel) > 512 || strings.ContainsAny(request.FastModel, "\r\n\x00") || (request.WireAPI != "" && request.WireAPI != "responses" && request.WireAPI != "chat") || len(request.Version) > 128 {
		return Plan{}, fmt.Errorf("%w: unknown client, missing root, model or invalid version", ErrInvalid)
	}
	if err := checkPath(m.roots[client]); err != nil {
		return Plan{}, err
	}
	host, revision := m.options.Snapshot()
	if revision != request.Revision {
		return Plan{}, fmt.Errorf("%w: configuration revision changed", ErrConflict)
	}
	m.expirePlans()
	if len(m.plans) >= 16 {
		return Plan{}, fmt.Errorf("%w: preview limit reached; wait for an existing preview to expire", ErrUnavailable)
	}
	version := strings.TrimSpace(request.Version)
	if version == "" {
		version = m.versions[client]
	}
	id, err := randomID()
	if err != nil {
		return Plan{}, err
	}
	useSwitchboard := request.Switchboard || request.FastModel != "" || request.WireAPI != "" || client == "opencode" || !inStrictCatalog(host, client, request.Model)
	p := &pendingPlan{
		plan:        Plan{PlanID: id, ClientID: client, Model: request.Model, FastModel: request.FastModel, WireAPI: request.WireAPI, Revision: revision, ExpiresAt: m.now().Add(planTTL), RestartRequired: true, Warnings: []string{}, Files: []FilePreview{}},
		version:     version,
		fastModel:   request.FastModel,
		wireAPI:     request.WireAPI,
		switchboard: useSwitchboard,
	}
	compatible, reason := compatibleVersion(client, version)
	if reason != "" {
		p.plan.Warnings = append(p.plan.Warnings, reason)
	}
	if !compatible {
		m.plans[id] = p
		return clonePlan(p.plan), nil
	}
	if existing := m.bindings[client]; existing != nil {
		if existing.Operation != "" || existing.Binding.State != "active" {
			return Plan{}, fmt.Errorf("%w: restore the incomplete or conflicting binding first", ErrConflict)
		}
		matches, e := m.ownedMatches(existing)
		if e != nil {
			return Plan{}, e
		}
		if !matches {
			return Plan{}, fmt.Errorf("%w: owned client fields changed; restore before reapplying", ErrConflict)
		}
	}
	p.apiBase, err = localAPI(m.options.APIBaseURL())
	if err != nil {
		return Plan{}, err
	}
	files, warnings, err := projectClientWithOptions(client, m.roots[client], p.apiBase, request.Model, request.FastModel, request.WireAPI, p.switchboard, previewToken, version, host)
	if err != nil {
		return Plan{}, fmt.Errorf("%w: client projection rejected the model or configuration", ErrInvalid)
	}
	p.plan.Warnings = append(p.plan.Warnings, warnings...)
	p.plan.Warnings = append(p.plan.Warnings, "Restart the client and its background app-server to load the changed configuration. Multiple files are updated individually; interrupted operations require restore.")
	for _, f := range files {
		if !safeName(f.Name) || f.MaxBytes <= 0 || f.MaxBytes > catalogLimit {
			return Plan{}, ErrInvalid
		}
		path := filepath.Join(m.roots[client], f.Name)
		data, fp, e := readBounded(path, f.MaxBytes)
		if e != nil {
			return Plan{}, e
		}
		if e = validateClientDocument(client, f.Codec, data); e != nil {
			return Plan{}, e
		}
		preview := FilePreview{Path: path, Action: "update", Changes: []Change{}}
		if !fp.Exists {
			preview.Action = "create"
		}
		for i := range f.Edits {
			before, e := inspectField(f.Codec, data, f.Edits[i].Path)
			if e != nil {
				return Plan{}, fmt.Errorf("%w: cannot parse client configuration", ErrInvalid)
			}
			f.Edits[i].Before = before
			beforeText, afterText := previewValue(before), previewValue(f.Edits[i].After)
			if f.Edits[i].Secret {
				if len(before) > 0 && beforeText != "[absent]" {
					beforeText = "[redacted]"
				}
				afterText = "[redacted]"
			}
			if f.Codec == "catalog" {
				beforeText = "[native model catalog]"
				afterText = "[native model catalog]"
			}
			preview.Changes = append(preview.Changes, Change{Field: strings.Join(f.Edits[i].Path, "."), Before: beforeText, After: afterText})
		}
		projected, e := patchFields(f.Codec, data, f.Edits)
		if e != nil {
			return Plan{}, fmt.Errorf("%w: cannot safely patch client configuration", ErrInvalid)
		}
		if int64(len(projected)) > f.MaxBytes {
			return Plan{}, fmt.Errorf("%w: projected client file exceeds size limit", ErrInvalid)
		}
		p.files = append(p.files, plannedFile{adapterFile: f, data: data, fingerprint: fp})
		p.plan.Files = append(p.plan.Files, preview)
	}
	if len(files) == 0 || len(files) > 3 {
		return Plan{}, fmt.Errorf("%w: no supported client configuration files", ErrInvalid)
	}
	p.plan.CanApply = true
	m.plans[id] = p
	return clonePlan(p.plan), nil
}

func previewValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "[absent]"
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		// Existing endpoint URLs may contain credentials. Never echo those parts.
		if u, e := url.Parse(str); e == nil && u.Scheme != "" && u.Host != "" {
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			str = u.String()
		}
	} else {
		str = string(raw)
	}
	if len(str) > 1024 {
		return "[value omitted: large field]"
	}
	return str
}

// Existing provider authentication commands and alternate Claude backends can
// override a local binding. Reject their conflicting scope rather than erase
// user-owned helpers, backend settings, or authentication policy.
func validateClientDocument(client, codec string, data []byte) error {
	if client == "codex" && codec == "toml" {
		for _, path := range [][]string{{"model_providers", "uart2llm", "env_key"}, {"model_providers", "uart2llm", "auth"}} {
			raw, err := inspectField(codec, data, path)
			if err != nil {
				return fmt.Errorf("%w: cannot parse Codex authentication configuration", ErrInvalid)
			}
			if len(raw) > 0 && string(raw) != "null" {
				return fmt.Errorf("%w: dedicated Codex provider has an existing auth helper or environment credential; resolve it before binding", ErrConflict)
			}
		}
		for _, key := range []string{"http_headers", "env_http_headers"} {
			raw, err := inspectField(codec, data, []string{"model_providers", "uart2llm", key})
			if err != nil {
				return fmt.Errorf("%w: cannot parse Codex provider headers", ErrInvalid)
			}
			var headers map[string]any
			if len(raw) > 0 && json.Unmarshal(raw, &headers) == nil {
				for name := range headers {
					if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "x-api-key") {
						return fmt.Errorf("%w: dedicated Codex provider has conflicting authentication headers", ErrConflict)
					}
				}
			}
		}
		raw, err := inspectField(codec, data, []string{"profile"})
		if err != nil {
			return fmt.Errorf("%w: cannot parse Codex profile", ErrInvalid)
		}
		var profile string
		if json.Unmarshal(raw, &profile) == nil && profile != "" {
			for _, field := range []string{"model", "model_provider", "model_catalog_json"} {
				raw, err = inspectField(codec, data, []string{"profiles", profile, field})
				if err != nil {
					return fmt.Errorf("%w: cannot inspect Codex profile", ErrInvalid)
				}
				if len(raw) > 0 {
					return fmt.Errorf("%w: selected Codex profile overrides user-level binding fields", ErrConflict)
				}
			}
		}
	}
	if client == "claude" && codec == "json" {
		for _, key := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
			raw, err := inspectField(codec, data, []string{"env", key})
			if err != nil {
				return fmt.Errorf("%w: cannot parse Claude backend settings", ErrInvalid)
			}
			var flag string
			if json.Unmarshal(raw, &flag) == nil && (flag == "1" || strings.EqualFold(flag, "true")) || string(raw) == "true" || string(raw) == "1" {
				return fmt.Errorf("%w: Claude alternate backend overrides the local Anthropic endpoint", ErrConflict)
			}
		}
	}
	return nil
}

func (m *Manager) Apply(client string, request ApplyRequest) (Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyLocked(client, request)
}

func (m *Manager) applyLocked(client string, request ApplyRequest) (Binding, error) {
	if !validClient(client) || request.PlanID == "" {
		return Binding{}, ErrInvalid
	}
	if err := checkPath(m.roots[client]); err != nil {
		return Binding{}, err
	}
	p := m.plans[request.PlanID]
	if p == nil || p.plan.ClientID != client || !m.now().Before(p.plan.ExpiresAt) {
		delete(m.plans, request.PlanID)
		return Binding{}, fmt.Errorf("%w: preview is missing or expired", ErrConflict)
	}
	if !p.plan.CanApply {
		return Binding{}, fmt.Errorf("%w: client version or model is unsupported", ErrInvalid)
	}
	_, revision := m.options.Snapshot()
	api, e := localAPI(m.options.APIBaseURL())
	if e != nil || api != p.apiBase || revision != p.plan.Revision {
		return Binding{}, fmt.Errorf("%w: configuration revision or local API address changed", ErrConflict)
	}
	for _, f := range p.files {
		_, fp, err := readBounded(filepath.Join(m.roots[client], f.Name), f.MaxBytes)
		if err != nil {
			return Binding{}, err
		}
		if fp != f.fingerprint {
			return Binding{}, fmt.Errorf("%w: client file changed after preview", ErrConflict)
		}
	}
	// A successful Apply consumes its preview, as does an operation that may
	// partially write files. A fresh preview is required for subsequent changes.
	delete(m.plans, request.PlanID)
	previous := m.bindings[client]
	if previous != nil && (previous.Operation != "" || previous.Binding.State != "active") {
		return Binding{}, ErrConflict
	}
	opid, err := randomID()
	if err != nil {
		return Binding{}, err
	}
	ref := "client-binding-" + client + "-" + opid
	token := ""
	if previous != nil {
		ref = previous.CredentialRef
		token, err = m.options.Secrets.Get(ref)
	} else {
		token, err = randomID()
	}
	if err != nil || token == "" || len(token) > 512 {
		return Binding{}, fmt.Errorf("%w: binding credential unavailable", ErrUnavailable)
	}
	host, currentRevision := m.options.Snapshot()
	if currentRevision != p.plan.Revision {
		return Binding{}, ErrConflict
	}
	projected, _, err := projectClientWithOptions(client, m.roots[client], p.apiBase, p.plan.Model, p.fastModel, p.wireAPI, p.switchboard, token, p.version, host)
	if err != nil || len(projected) != len(p.files) {
		return Binding{}, fmt.Errorf("%w: client projection changed", ErrConflict)
	}
	if err := os.MkdirAll(m.roots[client], 0700); err != nil {
		return Binding{}, fmt.Errorf("%w: cannot create client configuration directory", ErrUnavailable)
	}
	rec := &savedBinding{Binding: Binding{ClientID: client, Model: p.plan.Model, FastModel: p.fastModel, WireAPI: p.wireAPI, State: "error", UpdatedAt: m.now(), RestartRequired: true, Warnings: append([]string{}, p.plan.Warnings...)}, Root: m.roots[client], CredentialRef: ref, Version: p.version, Operation: "apply", Files: []savedFile{}}
	outputs := make([][]byte, len(projected))
	createdBackups := []string{}
	keepBackups := false
	defer func() {
		if !keepBackups {
			for _, path := range createdBackups {
				_ = os.Remove(path)
			}
		}
	}()
	for i, f := range projected {
		source := p.files[i]
		if f.Name != source.Name || f.Codec != source.Codec || f.MaxBytes != source.MaxBytes {
			return Binding{}, ErrConflict
		}
		outputs[i], err = patchFields(f.Codec, source.data, f.Edits)
		if err != nil || int64(len(outputs[i])) > f.MaxBytes {
			return Binding{}, fmt.Errorf("%w: cannot prepare client configuration", ErrInvalid)
		}
		saved := savedFile{Name: f.Name, Codec: f.Codec, MaxBytes: f.MaxBytes, Backup: fmt.Sprintf("%s-%d.bin", opid, i), Original: source.fingerprint, AppliedFrom: source.fingerprint, Written: digest(outputs[i], true), Edits: append([]fieldEdit{}, f.Edits...), State: "pending"}
		reused := false
		if previous != nil {
			for _, old := range previous.Files {
				if old.Name == f.Name {
					// A schema change must start a new binding so newly owned fields
					// get their own original values, rather than an older backup's.
					if f.Codec != "catalog" && !sameOwnedFields(old.Edits, f.Edits) {
						return Binding{}, fmt.Errorf("%w: owned field set changed; restore before reapplying", ErrConflict)
					}
					saved.Backup = old.Backup
					saved.Original = old.Original
					saved.PreviousWritten = old.Written
					saved.PreviousEdits = append([]fieldEdit{}, old.Edits...)
					reused = true
					break
				}
			}
		}
		if reused {
			if _, err = m.backupBytes(saved); err != nil {
				return Binding{}, err
			}
		} else if err = m.writeFile(filepath.Join(m.options.StateDir, "backups", saved.Backup), source.data, 0600); err != nil {
			return Binding{}, fmt.Errorf("%w: cannot save original configuration backup", ErrUnavailable)
		} else {
			createdBackups = append(createdBackups, filepath.Join(m.options.StateDir, "backups", saved.Backup))
		}
		for j := range saved.Edits {
			saved.Edits[j].Before = nil
			if saved.Edits[j].Secret {
				saved.Edits[j].After = nil
			}
		}
		// The catalog is an owned whole-file JSON artifact. Its fingerprint is
		// sufficient for restore ownership; do not duplicate it in the journal.
		if saved.Codec == "catalog" {
			saved.Edits = []fieldEdit{}
		}
		rec.Files = append(rec.Files, saved)
	}
	if previous == nil {
		if err = m.options.Secrets.Set(ref, token); err != nil {
			return Binding{}, fmt.Errorf("%w: cannot store binding credential", ErrUnavailable)
		}
	}
	m.bindings[client] = rec
	if err = m.saveState(); err != nil {
		if previous == nil {
			delete(m.bindings, client)
			_ = m.options.Secrets.Delete(ref)
		} else {
			m.bindings[client] = previous
		}
		return Binding{}, err
	}
	keepBackups = true
	fail := func(cause error) (Binding, error) {
		rec.Binding.State = "error"
		rec.Binding.UpdatedAt = m.now()
		rec.Binding.Warnings = append(rec.Binding.Warnings, "Configuration apply did not complete; restore is required and the binding credential is retained for files still using it.")
		_ = m.saveState()
		return copyBinding(rec.Binding), cause
	}
	for i, f := range p.files {
		_, rev := m.options.Snapshot()
		if rev != p.plan.Revision {
			return fail(fmt.Errorf("%w: configuration revision changed during apply", ErrConflict))
		}
		_, fp, e := readBounded(filepath.Join(rec.Root, f.Name), f.MaxBytes)
		if e != nil {
			return fail(e)
		}
		if fp != f.fingerprint {
			return fail(fmt.Errorf("%w: client file changed during apply", ErrConflict))
		}
		if err = m.writeFile(filepath.Join(rec.Root, f.Name), outputs[i], 0600); err != nil {
			return fail(fmt.Errorf("%w: client file replacement failed; restore is required", ErrUnavailable))
		}
		_, verified, e := readBounded(filepath.Join(rec.Root, f.Name), f.MaxBytes)
		if e != nil || verified != rec.Files[i].Written {
			return fail(fmt.Errorf("%w: client file verification failed", ErrConflict))
		}
		rec.Files[i].State = "applied"
		if err = m.saveState(); err != nil {
			return fail(err)
		}
	}
	rec.Operation = ""
	rec.Binding.State = "active"
	rec.Binding.UpdatedAt = m.now()
	if err = m.saveState(); err != nil {
		rec.Operation = "apply"
		return fail(err)
	}
	return copyBinding(rec.Binding), nil
}

func (m *Manager) tokenFor(rec *savedBinding) (string, error) {
	token, err := m.options.Secrets.Get(rec.CredentialRef)
	if err != nil || token == "" || len(token) > 512 {
		return "", fmt.Errorf("%w: binding credential unavailable", ErrUnavailable)
	}
	return token, nil
}

func expectedEdits(file savedFile, token string) []fieldEdit {
	out := append([]fieldEdit{}, file.Edits...)
	for i := range out {
		if out[i].Secret {
			out[i].After, _ = json.Marshal(token)
		}
	}
	return out
}

func sameOwnedFields(a, b []fieldEdit) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]bool, len(a))
	for _, edit := range a {
		seen[ownedFieldKey(edit)] = true
	}
	for _, edit := range b {
		key := ownedFieldKey(edit)
		if seen[key] {
			delete(seen, key)
		} else {
			return false
		}
	}
	return len(seen) == 0
}

func ownedFieldKey(edit fieldEdit) string {
	return strconv.FormatBool(edit.Secret) + "\x00" + strings.Join(edit.Path, "\x00")
}

// A replacement is atomic per file, so a pending reapply can contain either
// the complete old ownership set or the new one. Whole-file fingerprints are
// unsuitable here: edits to unrelated fields do not invalidate ownership.
// Original values also count as restored, making interrupted restores resumable.
func matchesRestorableFields(file savedFile, data, original []byte, token string) bool {
	for _, edit := range expectedEdits(file, token) {
		current, e1 := inspectField(file.Codec, data, edit.Path)
		before, e2 := inspectField(file.Codec, original, edit.Path)
		if e1 != nil || e2 != nil || !sameValue(current, edit.After) && !sameValue(current, before) {
			return false
		}
	}
	return true
}

func (m *Manager) ownedMatches(rec *savedBinding) (bool, error) {
	token, err := m.tokenFor(rec)
	if err != nil {
		return false, err
	}
	for _, f := range rec.Files {
		data, fp, e := readBounded(filepath.Join(rec.Root, f.Name), f.MaxBytes)
		if e != nil {
			return false, e
		}
		if f.Codec == "catalog" {
			if fp != f.Written {
				return false, nil
			}
			continue
		}
		for _, edit := range expectedEdits(f, token) {
			value, e := inspectField(f.Codec, data, edit.Path)
			if e != nil {
				return false, fmt.Errorf("%w: cannot parse owned configuration fields", ErrInvalid)
			}
			if !sameValue(value, edit.After) {
				return false, nil
			}
		}
	}
	return true, nil
}

// tokenInUse checks that an active binding still owns the credential fields in
// the client files before the gateway accepts its token.
func (m *Manager) tokenInUse(rec *savedBinding, token string) bool {
	for _, f := range rec.Files {
		if f.Codec == "catalog" {
			continue
		}
		data, _, err := readBounded(filepath.Join(rec.Root, f.Name), f.MaxBytes)
		if err != nil {
			continue
		}
		for _, edit := range f.Edits {
			if !edit.Secret {
				continue
			}
			raw, e := inspectField(f.Codec, data, edit.Path)
			if e != nil {
				continue
			}
			var current string
			if json.Unmarshal(raw, &current) == nil {
				a, b := sha256.Sum256([]byte(current)), sha256.Sum256([]byte(token))
				if subtle.ConstantTimeCompare(a[:], b[:]) == 1 {
					return true
				}
			}
		}
	}
	return false
}

func (m *Manager) ResolveToken(token string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(token) == 0 || len(token) > 512 {
		return "", false
	}
	candidate := sha256.Sum256([]byte(token))
	found := ""
	// Fixed client order, hash-sized constant-time credential comparisons.
	for _, client := range []string{"codex", "claude", "opencode"} {
		rec := m.bindings[client]
		if rec == nil || rec.Binding.State != "active" {
			continue
		}
		secret, err := m.options.Secrets.Get(rec.CredentialRef)
		stored := sha256.Sum256([]byte(secret))
		equal := subtle.ConstantTimeCompare(candidate[:], stored[:])
		if err == nil && secret != "" && equal == 1 && m.tokenInUse(rec, secret) {
			found = client
		}
	}
	return found, found != ""
}

func (m *Manager) Restore(client string) (Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validClient(client) {
		return Binding{}, ErrInvalid
	}
	rec := m.bindings[client]
	if rec == nil {
		return Binding{ClientID: client, State: "unconfigured", UpdatedAt: m.now(), RestartRequired: false, Warnings: []string{}}, nil
	}
	token, err := m.tokenFor(rec)
	if err != nil {
		// A crash may occur after revocation but before removing the completed
		// journal entry. Original field comparisons below safely finish it.
		if _, getErr := m.options.Secrets.Get(rec.CredentialRef); rec.Operation != "revoke" || !errors.Is(getErr, credentials.ErrNotFound) {
			return copyBinding(rec.Binding), err
		}
		token = ""
	}
	// Validate every private backup before modifying any client file.
	originals := make([][]byte, len(rec.Files))
	for i, f := range rec.Files {
		originals[i], err = m.backupBytes(f)
		if err != nil {
			return copyBinding(rec.Binding), err
		}
	}
	rec.Operation = "restore"
	rec.Binding.State = "error"
	rec.Binding.UpdatedAt = m.now()
	if err = m.saveState(); err != nil {
		return copyBinding(rec.Binding), err
	}
	conflicts := []string{}
	restoreUnavailable := false
	for i := len(rec.Files) - 1; i >= 0; i-- {
		f := &rec.Files[i]
		path := filepath.Join(rec.Root, f.Name)
		data, fp, e := readBounded(path, f.MaxBytes)
		if e != nil {
			conflicts = append(conflicts, f.Name+": unavailable")
			restoreUnavailable = true
			continue
		}
		var restored []byte
		remove := false
		if f.Codec == "catalog" {
			if fp == f.Original {
				f.State = "restored"
				continue
			}
			if fp != f.Written && !(f.State == "pending" && f.PreviousWritten.Exists && fp == f.PreviousWritten) {
				conflicts = append(conflicts, f.Name+": ownership conflict")
				continue
			}
			restored = originals[i]
			remove = !f.Original.Exists
		} else {
			edits := []fieldEdit{}
			fileConflict := false
			ownedFile := *f
			// Old values are only eligible before a replacement is durably
			// recorded. Once applied, an external rollback remains a conflict.
			if f.State == "pending" && f.PreviousWritten.Exists {
				previousFile := *f
				previousFile.Edits = f.PreviousEdits
				if matchesRestorableFields(previousFile, data, originals[i], token) {
					ownedFile = previousFile
				}
			}
			for _, edit := range expectedEdits(ownedFile, token) {
				current, e1 := inspectField(f.Codec, data, edit.Path)
				before, e2 := inspectField(f.Codec, originals[i], edit.Path)
				if e1 != nil || e2 != nil {
					fileConflict = true
					continue
				}
				if sameValue(current, before) {
					continue
				}
				if !sameValue(current, edit.After) {
					fileConflict = true
					continue
				}
				edit.Before = current
				edit.After = before
				edits = append(edits, edit)
			}
			if fileConflict {
				conflicts = append(conflicts, f.Name+": ownership conflict")
			}
			if len(edits) == 0 {
				if !fileConflict {
					f.State = "restored"
				}
				continue
			}
			restored, e = patchFields(f.Codec, data, edits)
			if e != nil {
				conflicts = append(conflicts, f.Name+": cannot restore fields")
				continue
			}
			// Prove the entire current file can be reproduced solely from the
			// original backup and our owned edits before restoring original bytes.
			// Comparing only the latest two writes loses earlier unrelated edits
			// after three or more applies. This proof covers the whole history.
			wholeRestore := fp == f.Written && !fileConflict
			if wholeRestore {
				ownedOnly, proofErr := patchFields(f.Codec, originals[i], expectedEdits(*f, token))
				wholeRestore = proofErr == nil && digest(ownedOnly, true) == fp
			}
			if wholeRestore {
				restored = originals[i]
				remove = !f.Original.Exists
			}
			if !f.Original.Exists && !fileConflict && emptyDocument(f.Codec, restored) {
				remove = true
			}
		}
		// Re-read before replacing; external modifications are never overwritten.
		_, fresh, e := readBounded(path, f.MaxBytes)
		if e != nil || fresh != fp {
			conflicts = append(conflicts, f.Name+": changed during restore")
			continue
		}
		if remove {
			if e = checkPath(path); e == nil {
				e = os.Remove(path)
				if errors.Is(e, os.ErrNotExist) {
					e = nil
				}
			}
		} else {
			e = m.writeFile(path, restored, 0600)
		}
		if e != nil {
			conflicts = append(conflicts, f.Name+": restore replacement failed")
			restoreUnavailable = true
			continue
		}
		if len(conflicts) == 0 {
			f.State = "restored"
		}
		if err = m.saveState(); err != nil {
			return copyBinding(rec.Binding), err
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		rec.Binding.State = "drifted"
		if restoreUnavailable {
			rec.Binding.State = "error"
		}
		rec.Binding.UpdatedAt = m.now()
		rec.Binding.Warnings = append([]string{"Restore is incomplete. Binding credential retained until all ownership conflicts are resolved."}, conflicts...)
		if err = m.saveState(); err != nil {
			return copyBinding(rec.Binding), err
		}
		if restoreUnavailable {
			return copyBinding(rec.Binding), fmt.Errorf("%w: restore is incomplete; a client file is unavailable", ErrUnavailable)
		}
		return copyBinding(rec.Binding), fmt.Errorf("%w: restore is incomplete; owned fields changed", ErrConflict)
	}
	// Persist completed restoration before credential deletion. If deletion or
	// final journal save fails, another Restore can safely finish it after restart.
	rec.Operation = "revoke"
	rec.Binding.State = "error"
	if err = m.saveState(); err != nil {
		return copyBinding(rec.Binding), err
	}
	if err = m.options.Secrets.Delete(rec.CredentialRef); err != nil && !errors.Is(err, credentials.ErrNotFound) {
		rec.Binding.Warnings = []string{"Client fields restored; binding credential revocation failed. Retry restore."}
		_ = m.saveState()
		return copyBinding(rec.Binding), fmt.Errorf("%w: binding credential revocation failed", ErrUnavailable)
	}
	result := Binding{ClientID: client, Model: rec.Binding.Model, State: "unconfigured", UpdatedAt: m.now(), RestartRequired: true, Warnings: []string{"Original owned fields restored. Restart the client."}}
	delete(m.bindings, client)
	if err = m.saveState(); err != nil {
		m.bindings[client] = rec
		return copyBinding(rec.Binding), err
	}
	for _, f := range rec.Files {
		_ = os.Remove(filepath.Join(m.options.StateDir, "backups", f.Backup))
	}
	return result, nil
}

func emptyDocument(codec string, data []byte) bool {
	if codec == "json" {
		var value map[string]any
		if json.Unmarshal(data, &value) != nil {
			return false
		}
		for key, v := range value {
			// Only an empty parent we created is disposable. An unrelated
			// later user key, including an empty object, must survive restore.
			if obj, ok := v.(map[string]any); key != "env" || !ok || len(obj) > 0 {
				return false
			}
		}
		return true
	}
	// TOML source may include external comments and empty tables. Preserve them.
	return strings.TrimSpace(string(data)) == ""
}
