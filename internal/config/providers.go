package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxProviders          = 64
	MaxModelMappings      = 4096
	MaxModelMappingsBytes = 4 << 20
)

// Provider is non-secret upstream metadata. CredentialRef names a Windows
// credential-store entry; its value is never persisted in this structure.
type Provider struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	BaseURL       string `json:"base_url"`
	CredentialRef string `json:"credential_ref"`
	// Protocol selects the provider's native API family. Empty is retained as
	// the backwards-compatible OpenAI value for existing config files.
	Protocol       string            `json:"protocol,omitempty"`
	Enabled        bool              `json:"enabled"`
	Priority       int               `json:"priority"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Headers        map[string]string `json:"headers,omitempty"`
}

// ModelMapping exposes a stable public model while selecting a provider's
// source model. Capability labels are descriptive and do not contain secrets.
type ModelMapping struct {
	ID              string         `json:"id,omitempty"`
	SourceProvider  string         `json:"source_provider"`
	SourceModel     string         `json:"source_model"`
	DownstreamModel string         `json:"downstream_model"`
	Order           int            `json:"order"`
	Enabled         bool           `json:"enabled"`
	Capabilities    []string       `json:"capabilities,omitempty"`
	Metadata        *ModelMetadata `json:"metadata,omitempty"`
}

// ModelMetadata records explicitly declared capabilities; absent values are unknown.
type ModelMetadata struct {
	DisplayName      string   `json:"display_name,omitempty"`
	APIs             []string `json:"apis,omitempty"`
	ContextWindow    int      `json:"context_window,omitempty"`
	MaxOutputTokens  int      `json:"max_output_tokens,omitempty"`
	InputModalities  []string `json:"input_modalities,omitempty"`
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	SupportsTools    *bool    `json:"supports_tools,omitempty"`
	Source           string   `json:"source,omitempty"`
}

func (p Provider) NativeProtocol() string {
	if p.Protocol == "" {
		return "openai"
	}
	return p.Protocol
}

var providerIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

var reservedCredentialRefs = map[string]bool{
	"admin-token": true, "api-token": true,
	"device-username": true, "device-password": true,
	"upstream-key": true, "responses-key": true, "anthropic-key": true,
}

// NormalizeProviders gives every new provider an isolated credential slot.
// Explicit custom references remain supported, but validation prevents them
// from aliasing another provider or one of the application's own secrets.
func NormalizeProviders(providers []Provider) []Provider {
	out := append([]Provider(nil), providers...)
	for i := range out {
		if strings.TrimSpace(out[i].CredentialRef) == "" && providerIDPattern.MatchString(out[i].ID) {
			out[i].CredentialRef = "provider-" + out[i].ID
		}
		if out[i].Headers != nil {
			headers := make(map[string]string, len(out[i].Headers))
			for name, value := range out[i].Headers {
				headers[name] = value
			}
			out[i].Headers = headers
		}
	}
	return out
}

func (p Provider) Validate() error {
	if !providerIDPattern.MatchString(p.ID) {
		return fmt.Errorf("provider id must be 1..64 letters, digits, _ or -")
	}
	if strings.TrimSpace(p.DisplayName) == "" || len(p.DisplayName) > 128 {
		return errors.New("provider display_name is required")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "..") {
		return errors.New("provider base_url must be HTTPS without credentials, query or fragment")
	}
	if strings.TrimSpace(p.CredentialRef) == "" || len(p.CredentialRef) > 128 || strings.ContainsAny(p.CredentialRef, "\r\n") {
		return errors.New("provider credential_ref is required")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.CredentialRef)), "client-binding-") {
		return errors.New("provider credential_ref uses a reserved client binding prefix")
	}
	if p.Protocol != "" && p.Protocol != "openai" && p.Protocol != "anthropic" {
		return errors.New("provider protocol must be openai or anthropic")
	}
	if p.Priority < 0 || p.Priority > 1_000_000 {
		return errors.New("provider priority must be 0..1000000")
	}
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = 120
	}
	if p.TimeoutSeconds < 1 || p.TimeoutSeconds > 3600 {
		return errors.New("provider timeout_seconds must be 1..3600")
	}
	for k, v := range p.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(lk, "auth") || strings.Contains(lk, "key") ||
			strings.Contains(lk, "token") || strings.Contains(lk, "secret") ||
			strings.Contains(lk, "cookie") {
			return errors.New("provider headers cannot contain credentials")
		}
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return errors.New("provider headers contain invalid characters")
		}
	}
	return nil
}

func (m ModelMapping) Validate(providers map[string]Provider) error {
	if m.ID != "" && !mappingIDPattern.MatchString(m.ID) {
		return errors.New("mapping id must be 1..128 letters, digits, _ or -")
	}
	if strings.TrimSpace(m.SourceProvider) == "" || strings.TrimSpace(m.SourceModel) == "" || strings.TrimSpace(m.DownstreamModel) == "" {
		return errors.New("mapping provider, source_model and downstream_model are required")
	}
	if len(m.SourceModel) > 256 || len(m.DownstreamModel) > 256 || strings.ContainsAny(m.SourceModel+m.DownstreamModel, "\r\n") {
		return errors.New("mapping model name is invalid")
	}
	p, ok := providers[m.SourceProvider]
	if !ok {
		return fmt.Errorf("mapping references unknown provider %q", m.SourceProvider)
	}
	if !p.Enabled && m.Enabled {
		return fmt.Errorf("mapping provider %q is disabled", m.SourceProvider)
	}
	if m.Order < 0 {
		return errors.New("mapping order must be non-negative")
	}
	for _, c := range m.Capabilities {
		if strings.TrimSpace(c) == "" || len(c) > 64 {
			return errors.New("mapping capability is invalid")
		}
	}
	return m.Metadata.Validate()
}

func ValidateProvidersAndMappings(providers []Provider, mappings []ModelMapping) error {
	if len(providers) > MaxProviders {
		return fmt.Errorf("at most %d providers are allowed", MaxProviders)
	}
	if len(mappings) > MaxModelMappings {
		return fmt.Errorf("at most %d model mappings are allowed", MaxModelMappings)
	}
	if encoded, err := json.Marshal(mappings); err != nil || len(encoded) > MaxModelMappingsBytes {
		return fmt.Errorf("model mappings exceed the %d-byte encoded limit", MaxModelMappingsBytes)
	}
	byID := make(map[string]Provider, len(providers))
	for _, p := range providers {
		if _, exists := byID[p.ID]; exists {
			return fmt.Errorf("duplicate provider id %q", p.ID)
		}
		if err := p.Validate(); err != nil {
			return err
		}
		byID[p.ID] = p
	}
	seenDownstream := map[string]bool{}
	seenIDs := map[string]bool{}
	for _, m := range mappings {
		if err := m.Validate(byID); err != nil {
			return err
		}
		if m.ID != "" {
			if seenIDs[m.ID] {
				return fmt.Errorf("duplicate mapping id %q", m.ID)
			}
			seenIDs[m.ID] = true
		}
		if m.Enabled {
			if seenDownstream[m.DownstreamModel] {
				return fmt.Errorf("duplicate enabled downstream model %q", m.DownstreamModel)
			}
			seenDownstream[m.DownstreamModel] = true
		}
	}
	return nil
}

// ValidateProviderCredentialRefs applies to provider writes. It is separate
// from Host.Validate so older saved configurations can still be opened and
// migrated without silently rewriting or losing their credential reference.
func ValidateProviderCredentialRefs(providers []Provider) error {
	credentialRefs := make(map[string]string, len(providers))
	for _, provider := range providers {
		ref := strings.ToLower(strings.TrimSpace(provider.CredentialRef))
		if reservedCredentialRefs[ref] || strings.HasPrefix(ref, "client-binding-") {
			return fmt.Errorf("provider %q credential_ref is reserved", provider.ID)
		}
		if owner, exists := credentialRefs[ref]; exists {
			return fmt.Errorf("providers %q and %q share credential_ref", owner, provider.ID)
		}
		credentialRefs[ref] = provider.ID
	}
	return nil
}

// MergeProviderModels appends defaults for newly discovered source models.
// Existing rows (including aliases and disabled rows) are never modified.
func MergeProviderModels(providers []Provider, mappings []ModelMapping, providerID string, models []string) ([]ModelMapping, int, error) {
	found := false
	providerEnabled := false
	for _, provider := range providers {
		if provider.ID == providerID {
			found = true
			providerEnabled = provider.Enabled
			break
		}
	}
	if !found {
		return nil, 0, fmt.Errorf("provider %q is not configured", providerID)
	}
	out := cloneMappings(mappings)
	existingSource := make(map[string]bool, len(out))
	usedDownstream := make(map[string]bool, len(out))
	order := 0
	for _, mapping := range out {
		if mapping.SourceProvider == providerID {
			existingSource[mapping.SourceModel] = true
		}
		usedDownstream[mapping.DownstreamModel] = true
		if mapping.Order >= order {
			order = mapping.Order + 1
		}
	}
	unique := make(map[string]bool, len(models))
	sorted := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model != "" && len(model) <= 256 && !strings.ContainsAny(model, "\r\n") && !unique[model] {
			unique[model] = true
			sorted = append(sorted, model)
		}
	}
	sort.Strings(sorted)
	added := 0
	for _, model := range sorted {
		if existingSource[model] {
			continue
		}
		downstream := model
		if usedDownstream[downstream] {
			downstream = collisionMappingName(providerID, model)
		}
		if usedDownstream[downstream] {
			for suffix := 2; ; suffix++ {
				candidate := suffixedMappingName(collisionMappingName(providerID, model), suffix)
				if !usedDownstream[candidate] {
					downstream = candidate
					break
				}
			}
		}
		out = append(out, ModelMapping{SourceProvider: providerID, SourceModel: model, DownstreamModel: downstream, Order: order, Enabled: providerEnabled})
		existingSource[model], usedDownstream[downstream] = true, true
		order++
		added++
	}
	if err := ValidateProvidersAndMappings(providers, out); err != nil {
		return nil, 0, err
	}
	return out, added, nil
}

func collisionMappingName(providerID, model string) string {
	name := providerID + "/" + model
	if len(name) <= 256 {
		return name
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(model)))[:12]
	room := 256 - len(providerID) - len(hash) - 2
	if room < 1 {
		room = 1
	}
	modelPrefix := model
	for len(modelPrefix) > room {
		_, size := utf8.DecodeLastRuneInString(modelPrefix)
		if size == 0 {
			break
		}
		modelPrefix = modelPrefix[:len(modelPrefix)-size]
	}
	return providerID + "/" + modelPrefix + "-" + hash
}

func suffixedMappingName(base string, suffix int) string {
	ending := fmt.Sprintf("-%d", suffix)
	if len(base)+len(ending) > 256 {
		limit := 256 - len(ending)
		for len(base) > limit {
			_, size := utf8.DecodeLastRuneInString(base)
			if size == 0 {
				break
			}
			base = base[:len(base)-size]
		}
	}
	return base + ending
}

func SortMappings(mappings []ModelMapping) []ModelMapping {
	out := cloneMappings(mappings)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].DownstreamModel < out[j].DownstreamModel
	})
	return out
}

func FindModelMapping(providers []Provider, mappings []ModelMapping, downstream string) (Provider, ModelMapping, bool) {
	return FindModelMappingForProtocol(providers, mappings, downstream, "")
}

// FindModelMappingForProtocol resolves only mappings native to protocol when a
// protocol is supplied. An empty protocol preserves the historical lookup.
func FindModelMappingForProtocol(providers []Provider, mappings []ModelMapping, downstream, protocol string) (Provider, ModelMapping, bool) {
	byID := make(map[string]Provider, len(providers))
	for _, p := range providers {
		byID[p.ID] = p
	}
	for _, m := range SortMappings(mappings) {
		if m.Enabled && m.DownstreamModel == downstream {
			p, ok := byID[m.SourceProvider]
			if ok && p.Enabled && (protocol == "" || p.NativeProtocol() == protocol) {
				return p, m, true
			}
		}
	}
	return Provider{}, ModelMapping{}, false
}
