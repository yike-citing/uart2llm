package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type ModelPrice struct {
	ModelPattern   string  `json:"model_pattern"`
	Currency       string  `json:"currency"`
	InputPerM      float64 `json:"input_per_m"`
	OutputPerM     float64 `json:"output_per_m"`
	CacheReadPerM  float64 `json:"cache_read_per_m,omitempty"`
	CacheWritePerM float64 `json:"cache_write_per_m,omitempty"`
}

type Host struct {
	APIListen       string `json:"api_listen"`
	AdminListen     string `json:"admin_listen"`
	UpstreamURL     string `json:"upstream_url"`
	OpenAIUnified   bool   `json:"openai_unified"`
	OpenAIKeySource string `json:"openai_key_source"`
	// Deprecated Responses fields are retained only to keep a conflicting
	// pre-unification installation working until its owner explicitly migrates.
	ResponsesEnabled   bool            `json:"responses_enabled,omitempty"`
	ResponsesURL       string          `json:"responses_url,omitempty"`
	ResponsesKeySource string          `json:"responses_key_source,omitempty"`
	AnthropicEnabled   bool            `json:"anthropic_enabled"`
	AnthropicURL       string          `json:"anthropic_url"`
	AnthropicKeySource string          `json:"anthropic_key_source"`
	SerialPort         string          `json:"serial_port"`
	Baud               int             `json:"baud"`
	FlowControl        bool            `json:"flow_control"`
	ConnectTimeout     int             `json:"connect_timeout_seconds"`
	HeaderTimeout      int             `json:"header_timeout_seconds"`
	IdleTimeout        int             `json:"idle_timeout_seconds"`
	MaxConcurrent      int             `json:"max_concurrent"`
	QueueTimeout       int             `json:"queue_timeout_seconds"`
	PoolEnabled        bool            `json:"pool_enabled"`
	Providers          *[]Provider     `json:"providers,omitempty"`
	ModelMappings      *[]ModelMapping `json:"model_mappings,omitempty"`
	Pricing            *[]ModelPrice   `json:"pricing,omitempty"`
}

const (
	OpenAIKeySourceOpenAI    = "openai"
	OpenAIKeySourceResponses = "responses"
)

func Default() Host {
	return Host{
		APIListen: "localhost:8765", AdminListen: "localhost:8766", UpstreamURL: "https://api.openai.com/v1",
		OpenAIUnified: true, OpenAIKeySource: OpenAIKeySourceOpenAI,
		AnthropicKeySource: "shared", SerialPort: "", Baud: 115200,
		FlowControl: false, ConnectTimeout: 30, HeaderTimeout: 120, IdleTimeout: 120, MaxConcurrent: 8, QueueTimeout: 15, PoolEnabled: true,
	}
}
func (h Host) Validate() error {
	var providers []Provider
	var mappings []ModelMapping
	if h.Providers != nil {
		providers = *h.Providers
	}
	if h.ModelMappings != nil {
		mappings = *h.ModelMappings
	}
	if err := ValidateProvidersAndMappings(providers, mappings); err != nil {
		return err
	}
	for _, a := range []string{h.APIListen, h.AdminListen} {
		host, port, err := net.SplitHostPort(a)
		if err != nil || port == "0" || port == "" {
			return fmt.Errorf("invalid listen address %q", a)
		}
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return fmt.Errorf("listen port must be numeric 1..65535: %q", a)
		}
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("listeners must bind loopback")
		}
	}
	if h.APIListen == h.AdminListen {
		return errors.New("API and admin listeners must differ")
	}
	if err := validateURL("upstream_url", h.UpstreamURL, true); err != nil {
		return err
	}
	if h.OpenAIKeySource != OpenAIKeySourceOpenAI && h.OpenAIKeySource != OpenAIKeySourceResponses {
		return errors.New("openai_key_source must be openai or responses")
	}
	if !h.OpenAIUnified && (!h.ResponsesEnabled || h.ResponsesURL == "") {
		return errors.New("legacy OpenAI mode requires an enabled Responses configuration")
	}
	protocols := []struct {
		name, raw, keySource string
		enabled              bool
	}{{"anthropic_url", h.AnthropicURL, h.AnthropicKeySource, h.AnthropicEnabled}}
	if !h.OpenAIUnified || h.ResponsesEnabled || h.ResponsesURL != "" || h.ResponsesKeySource != "" {
		protocols = append(protocols, struct {
			name, raw, keySource string
			enabled              bool
		}{"responses_url", h.ResponsesURL, h.ResponsesKeySource, h.ResponsesEnabled})
	}
	for _, p := range protocols {
		if p.keySource != "shared" && p.keySource != "dedicated" {
			return fmt.Errorf("%s_key_source must be shared or dedicated", strings.TrimSuffix(p.name, "_url"))
		}
		if err := validateURL(p.name, p.raw, p.enabled); err != nil {
			return err
		}
	}
	if h.Baud < 9600 || h.Baud > 3000000 {
		return errors.New("baud must be 9600..3000000")
	}
	if h.ConnectTimeout < 1 || h.ConnectTimeout > 600 || h.HeaderTimeout < 1 || h.HeaderTimeout > 3600 || h.IdleTimeout < 1 || h.IdleTimeout > 86400 {
		return errors.New("invalid timeout")
	}
	if h.MaxConcurrent < 1 || h.MaxConcurrent > 32 {
		return errors.New("max_concurrent must be 1..32")
	}
	if h.QueueTimeout < 0 || h.QueueTimeout > 120 {
		return errors.New("queue_timeout_seconds must be 0..120")
	}
	if h.Pricing != nil {
		if len(*h.Pricing) > 256 {
			return errors.New("pricing overrides cannot exceed 256 entries")
		}
		for _, p := range *h.Pricing {
			if strings.TrimSpace(p.ModelPattern) == "" || len(p.ModelPattern) > 128 || !utf8.ValidString(p.ModelPattern) || strings.IndexFunc(p.ModelPattern, unicode.IsControl) >= 0 {
				return errors.New("pricing model_pattern must be non-empty valid text up to 128 bytes")
			}
			if p.Currency != "USD" && p.Currency != "CNY" {
				return errors.New("pricing currency must be USD or CNY")
			}
			for _, rate := range []float64{p.InputPerM, p.OutputPerM, p.CacheReadPerM, p.CacheWritePerM} {
				if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate >= 1e6 {
					return errors.New("pricing rates must be finite values in [0, 1000000)")
				}
			}
		}
	}
	return nil
}

func validateURL(name, raw string, required bool) error {
	if raw == "" && !required {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be HTTPS without credentials, query or fragment", name)
	}
	if strings.Contains(u.Path, "..") {
		return fmt.Errorf("%s path cannot contain dot segments", name)
	}
	return nil
}

type Store struct {
	mu       sync.RWMutex
	path     string
	value    Host
	revision uint64
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "config.json"), value: Default()}
	b, err := os.ReadFile(s.path)
	var raw map[string]json.RawMessage
	if err == nil {
		if err = json.Unmarshal(b, &s.value); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &raw); err != nil {
			return nil, err
		}
		if _, explicit := raw["openai_unified"]; !explicit {
			// Old installations with a real split retain it. Disabled Responses,
			// or the exact same base using the shared key, are unambiguous.
			conflict := s.value.ResponsesEnabled && (s.value.ResponsesURL != s.value.UpstreamURL || s.value.ResponsesKeySource != "shared")
			s.value.OpenAIUnified = !conflict
			s.value.OpenAIKeySource = OpenAIKeySourceOpenAI
			if s.value.OpenAIUnified {
				s.value.ResponsesEnabled = false
				s.value.ResponsesURL = ""
				s.value.ResponsesKeySource = ""
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := s.value.Validate(); err != nil {
		return nil, err
	}
	if s.value.ModelMappings != nil {
		changed, err := assignMissingMappingIDs(*s.value.ModelMappings)
		if err != nil {
			return nil, err
		}
		if changed {
			if err := s.value.Validate(); err != nil {
				return nil, err
			}
			// Migrate only the owned mapping field, preserving other saved data.
			if raw == nil {
				raw = make(map[string]json.RawMessage)
			}
			raw["model_mappings"], err = json.Marshal(*s.value.ModelMappings)
			if err != nil {
				return nil, err
			}
			b, err = json.MarshalIndent(raw, "", "  ")
			if err != nil {
				return nil, err
			}
			if err := writeConfig(s.path, b); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}
func (s *Store) Dir() string      { return filepath.Dir(s.path) }
func (s *Store) Get() Host        { s.mu.RLock(); defer s.mu.RUnlock(); return cloneHost(s.value) }
func (s *Store) Revision() uint64 { s.mu.RLock(); defer s.mu.RUnlock(); return s.revision }
func (s *Store) Snapshot() (Host, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneHost(s.value), s.revision
}
func (s *Store) Touch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	return s.revision
}
func (s *Store) Update(values map[string]json.RawMessage) (Host, error) {
	return s.UpdateAtRevision(values, nil)
}

// UpdateAtRevision validates and persists a patch while holding the same lock
// used to compare the optional revision. This is the CAS primitive for all
// management APIs; callers must not implement compare-then-Update themselves.
func (s *Store) UpdateAtRevision(values map[string]json.RawMessage, expected *uint64) (Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected != nil && *expected != s.revision {
		return cloneHost(s.value), errors.New("configuration revision conflict")
	}
	if !s.value.OpenAIUnified {
		if _, changesBase := values["upstream_url"]; changesBase {
			return cloneHost(s.value), errors.New("legacy OpenAI settings must be resolved through openai migration")
		}
	}
	for key := range values {
		switch key {
		case "openai_unified", "openai_key_source", "responses_enabled", "responses_url", "responses_key_source":
			return cloneHost(s.value), fmt.Errorf("%s is managed by openai migration", key)
		}
	}
	return s.updateLocked(values)
}

func cloneHost(h Host) Host {
	clone := h
	if h.Providers != nil {
		providers := append([]Provider(nil), (*h.Providers)...)
		for i := range providers {
			if providers[i].Headers != nil {
				headers := make(map[string]string, len(providers[i].Headers))
				for name, value := range providers[i].Headers {
					headers[name] = value
				}
				providers[i].Headers = headers
			}
		}
		clone.Providers = &providers
	}
	if h.ModelMappings != nil {
		mappings := cloneMappings(*h.ModelMappings)
		clone.ModelMappings = &mappings
	}
	if h.Pricing != nil {
		prices := append([]ModelPrice(nil), (*h.Pricing)...)
		clone.Pricing = &prices
	}
	return clone
}

func (s *Store) updateLocked(values map[string]json.RawMessage) (Host, error) {
	v := cloneHost(s.value)
	b, _ := json.Marshal(v)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	for k, x := range values {
		if strings.TrimSpace(string(x)) == "null" {
			return cloneHost(s.value), fmt.Errorf("%s cannot be null", k)
		}
		if _, ok := m[k]; !ok {
			if k == "providers" || k == "model_mappings" || k == "pricing" || k == "queue_timeout_seconds" {
				m[k] = x
				continue
			}
			return v, fmt.Errorf("unknown host configuration %q", k)
		}
		m[k] = x
	}
	b, _ = json.Marshal(m)
	// Decode into a fresh value: JSON fields omitted from replacement rows must
	// not inherit IDs or metadata from whichever row occupied the old index.
	v = Host{}
	if err := json.Unmarshal(b, &v); err != nil {
		return cloneHost(s.value), err
	}
	if v.Providers != nil {
		providers := NormalizeProviders(*v.Providers)
		v.Providers = &providers
		if _, changed := values["providers"]; changed {
			if err := ValidateProviderCredentialRefs(providers); err != nil {
				return cloneHost(s.value), err
			}
		}
	}
	if err := v.Validate(); err != nil {
		return cloneHost(s.value), err
	}
	if v.ModelMappings != nil {
		if _, changed := values["model_mappings"]; changed {
			var previous []ModelMapping
			if s.value.ModelMappings != nil {
				previous = *s.value.ModelMappings
			}
			if err := reconcileMappingIDs(previous, *v.ModelMappings); err != nil {
				return cloneHost(s.value), err
			}
		}
		if _, err := assignMissingMappingIDs(*v.ModelMappings); err != nil {
			return cloneHost(s.value), err
		}
		if err := v.Validate(); err != nil {
			return cloneHost(s.value), err
		}
	}
	b, _ = json.MarshalIndent(v, "", "  ")
	if err := writeConfig(s.path, b); err != nil {
		return cloneHost(s.value), err
	}
	s.value = v
	s.revision++
	return cloneHost(v), nil
}

func writeConfig(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		return err
	}
	return nil
}

// AddProviderModelsAtRevision merges a fetched catalog only if the complete
// configuration is still the snapshot that authorized the network fetch.
func (s *Store) AddProviderModelsAtRevision(providerID string, models []string, expected uint64) (Host, uint64, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revision != expected {
		return cloneHost(s.value), s.revision, 0, errors.New("configuration revision conflict")
	}
	providers := []Provider{}
	mappings := []ModelMapping{}
	if s.value.Providers != nil {
		providers = append(providers, (*s.value.Providers)...)
	}
	if s.value.ModelMappings != nil {
		mappings = append(mappings, (*s.value.ModelMappings)...)
	}
	merged, added, err := MergeProviderModels(providers, mappings, providerID, models)
	if err != nil {
		return cloneHost(s.value), s.revision, 0, err
	}
	if added == 0 {
		return cloneHost(s.value), s.revision, 0, nil
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return cloneHost(s.value), s.revision, 0, err
	}
	host, err := s.updateLocked(map[string]json.RawMessage{"model_mappings": raw})
	return host, s.revision, added, err
}

// MigrateOpenAI selects one existing base and credential slot as the unified
// OpenAI configuration. Secret validation happens in the admin layer; this
// method is the single atomic persistence point for the non-secret selection.
func (s *Store) MigrateOpenAI(source string) (Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value.OpenAIUnified {
		return cloneHost(s.value), errors.New("OpenAI configuration is already unified")
	}
	v, err := s.value.ResolveOpenAIMigration(source)
	if err != nil {
		return cloneHost(s.value), err
	}
	b, _ := json.Marshal(v)
	var values map[string]json.RawMessage
	_ = json.Unmarshal(b, &values)
	values["responses_enabled"] = json.RawMessage("false")
	values["responses_url"] = json.RawMessage(`""`)
	values["responses_key_source"] = json.RawMessage(`""`)
	return s.updateLocked(values)
}

// ResolveOpenAIMigration derives the base and effective existing credential
// together so callers cannot accidentally select a dedicated key for a legacy
// Responses configuration that actually shared the Chat credential.
func (h Host) ResolveOpenAIMigration(source string) (Host, error) {
	v := cloneHost(h)
	switch source {
	case OpenAIKeySourceOpenAI:
		v.OpenAIKeySource = OpenAIKeySourceOpenAI
	case OpenAIKeySourceResponses:
		if !v.ResponsesEnabled || v.ResponsesURL == "" {
			return h, errors.New("legacy Responses settings are unavailable")
		}
		v.UpstreamURL = v.ResponsesURL
		v.OpenAIKeySource = OpenAIKeySourceOpenAI
		if v.ResponsesKeySource == "dedicated" {
			v.OpenAIKeySource = OpenAIKeySourceResponses
		}
	default:
		return h, errors.New("source must be openai or responses")
	}
	v.OpenAIUnified = true
	v.ResponsesEnabled = false
	v.ResponsesURL = ""
	v.ResponsesKeySource = ""
	if err := v.Validate(); err != nil {
		return h, err
	}
	return v, nil
}

func (h Host) OpenAICredentialSlot() string {
	if h.OpenAIUnified && h.OpenAIKeySource == OpenAIKeySourceResponses {
		return "responses-key"
	}
	return "upstream-key"
}
func DefaultDir() string {
	if d := os.Getenv("UART2LLM_DATA_DIR"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return ".uart2llm"
	}
	return filepath.Join(d, "uart2llm")
}
func Schema() []map[string]any {
	defs := []struct {
		n, t, apply string
		min, max    int
	}{
		{"api_listen", "string", "restart", 0, 0}, {"admin_listen", "string", "restart", 0, 0}, {"upstream_url", "string", "next_request", 0, 0},
		{"anthropic_enabled", "boolean", "next_request", 0, 0}, {"anthropic_url", "string", "next_request", 0, 0}, {"anthropic_key_source", "string", "next_request", 0, 0},
		{"serial_port", "string", "reconnect", 0, 0}, {"baud", "integer", "reconnect", 9600, 3000000}, {"flow_control", "boolean", "reconnect", 0, 0}, {"connect_timeout_seconds", "integer", "next_request", 1, 600}, {"header_timeout_seconds", "integer", "next_request", 1, 3600}, {"idle_timeout_seconds", "integer", "next_request", 1, 86400}, {"max_concurrent", "integer", "next_request", 1, 32}, {"queue_timeout_seconds", "integer", "next_request", 0, 120}, {"pool_enabled", "boolean", "next_request", 0, 0}}
	b, _ := json.Marshal(Default())
	var defaults map[string]any
	_ = json.Unmarshal(b, &defaults)
	out := make([]map[string]any, 0, len(defs))
	for _, d := range defs {
		m := map[string]any{"name": d.n, "type": d.t, "default": defaults[d.n], "apply": d.apply, "owner": "host", "persistent": true, "persistence": "config.json", "dependencies": []string{}, "scope": "host_runtime", "secret": false}
		switch d.n {
		case "anthropic_enabled":
			m["dependencies"] = []string{"anthropic_url"}
		case "anthropic_url", "anthropic_key_source":
			m["dependencies"] = []string{"anthropic_enabled"}
		}
		if d.n == "anthropic_key_source" {
			m["enum"] = []string{"shared", "dedicated"}
		}
		if d.max > 0 {
			m["minimum"] = d.min
			m["maximum"] = d.max
		}
		out = append(out, m)
	}
	return out
}
