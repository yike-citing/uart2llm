// Package inspector implements an opt-in, auto-expiring, strictly in-memory
// ring buffer of live gateway HTTP exchanges with header and secret redaction.
package inspector

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	DefaultTTL      = 15 * time.Minute
	MaxTTL          = 60 * time.Minute
	MaxEntries      = 100
	MaxBodyBytes    = 32 << 10
)

var (
	secretRE       = regexp.MustCompile(`sk-[A-Za-z0-9._-]{8,}`)
	vendorSecretRE = regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{16,}|AIza[0-9A-Za-z_-]{20,})`)
	bearerRE       = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

type Status struct {
	Enabled   bool       `json:"enabled"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Count     int        `json:"count"`
	Capacity  int        `json:"capacity"`
}

type EntrySummary struct {
	ID          string    `json:"id"`
	Timestamp   time.Time `json:"timestamp"`
	ClientID    string    `json:"client_id"`
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	ProviderID  string    `json:"provider_id,omitempty"`
	PublicModel string    `json:"public_model,omitempty"`
	SourceModel string    `json:"source_model,omitempty"`
	Bridged     bool      `json:"bridged,omitempty"`
	Status      int       `json:"status"`
	DurationMS  float64   `json:"duration_ms"`
	ReqBytes    int       `json:"req_bytes"`
	RespBytes   int       `json:"resp_bytes"`
}

type Entry struct {
	EntrySummary
	ReqHeaders    map[string]string `json:"req_headers,omitempty"`
	RespHeaders   map[string]string `json:"resp_headers,omitempty"`
	ReqBody       string            `json:"req_body,omitempty"`
	RespBody      string            `json:"resp_body,omitempty"`
	ReqTruncated  bool              `json:"req_truncated,omitempty"`
	RespTruncated bool              `json:"resp_truncated,omitempty"`
}

type Store struct {
	mu        sync.Mutex
	enabled   bool
	expiresAt time.Time
	seq       atomic.Uint64
	entries   []Entry
	now       func() time.Time
}

func New() *Store {
	return &Store{
		now: time.Now,
	}
}

func (s *Store) Toggle(enabled bool, ttl time.Duration) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled {
		s.enabled = false
		s.expiresAt = time.Time{}
		return s.statusLocked()
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	s.enabled = true
	s.expiresAt = s.now().UTC().Add(ttl)
	return s.statusLocked()
}

func (s *Store) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabledLocked()
}

func (s *Store) enabledLocked() bool {
	if !s.enabled {
		return false
	}
	if !s.expiresAt.IsZero() && s.now().UTC().After(s.expiresAt) {
		s.enabled = false
		s.expiresAt = time.Time{}
		return false
	}
	return true
}

func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Store) statusLocked() Status {
	en := s.enabledLocked()
	st := Status{Enabled: en, Count: len(s.entries), Capacity: MaxEntries}
	if en && !s.expiresAt.IsZero() {
		t := s.expiresAt
		st.ExpiresAt = &t
	}
	return st
}

func (s *Store) Clear() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
	return s.statusLocked()
}

func (s *Store) Record(e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabledLocked() {
		return
	}
	idNum := s.seq.Add(1)
	e.ID = fmt.Sprintf("cap-%d", idNum)
	if e.Timestamp.IsZero() {
		e.Timestamp = s.now().UTC()
	}
	e.ReqHeaders = redactHeaders(e.ReqHeaders)
	e.RespHeaders = redactHeaders(e.RespHeaders)
	e.ReqBody, e.ReqTruncated = clipAndRedact(e.ReqBody, e.ReqTruncated)
	e.RespBody, e.RespTruncated = clipAndRedact(e.RespBody, e.RespTruncated)

	if len(s.entries) >= MaxEntries {
		copy(s.entries, s.entries[1:])
		s.entries[len(s.entries)-1] = e
	} else {
		s.entries = append(s.entries, e)
	}
}

func (s *Store) List() ([]EntrySummary, Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.statusLocked()
	out := make([]EntrySummary, 0, len(s.entries))
	for i := len(s.entries) - 1; i >= 0; i-- {
		out = append(out, s.entries[i].EntrySummary)
	}
	return out, st
}

func (s *Store) Get(id string) (Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enabledLocked()
	for i := len(s.entries) - 1; i >= 0; i-- {
		if s.entries[i].ID == id {
			e := s.entries[i]
			e.ReqHeaders = copyHeaders(e.ReqHeaders)
			e.RespHeaders = copyHeaders(e.RespHeaders)
			return e, true
		}
	}
	return Entry{}, false
}

func RedactHTTPHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, vals := range h {
		out[k] = strings.Join(vals, ", ")
	}
	return redactHeaders(out)
}

func RedactHeaders(in map[string]string) map[string]string {
	return redactHeaders(in)
}

func redactHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		low := strings.ToLower(k)
		if strings.Contains(low, "auth") || strings.Contains(low, "key") ||
			strings.Contains(low, "token") || strings.Contains(low, "secret") ||
			strings.Contains(low, "cookie") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = vendorSecretRE.ReplaceAllString(secretRE.ReplaceAllString(bearerRE.ReplaceAllString(v, "Bearer [REDACTED]"), "sk-[REDACTED]"), "[REDACTED]")
		}
	}
	return out
}

func copyHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func clipAndRedact(s string, truncated bool) (string, bool) {
	s = secretRE.ReplaceAllString(s, "sk-[REDACTED]")
	s = vendorSecretRE.ReplaceAllString(s, "[REDACTED]")
	s = bearerRE.ReplaceAllString(s, "Bearer [REDACTED]")
	if len(s) > MaxBodyBytes {
		cut := MaxBodyBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		truncated = true
	}
	return s, truncated
}
