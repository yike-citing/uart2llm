package inspector

import (
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestInspectorOptInTTLRingBufferAndRedaction(t *testing.T) {
	s := New()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	if s.Enabled() {
		t.Fatal("inspector must be disabled by default")
	}
	s.Record(Entry{EntrySummary: EntrySummary{Method: "POST", Path: "/v1/chat/completions"}})
	list, _ := s.List()
	if len(list) != 0 {
		t.Fatal("recorded while disabled")
	}

	st := s.Toggle(true, 10*time.Minute)
	if !st.Enabled || st.ExpiresAt == nil {
		t.Fatalf("unexpected enabled status: %+v", st)
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer topsecrettoken123456")
	hdr.Set("X-Api-Key", "sk-secretkey1234567890")
	hdr.Set("Content-Type", "application/json")

	fakeBodyKey := "sk-" + "secretkey1234567890abcd"
	s.Record(Entry{
		EntrySummary: EntrySummary{ClientID: "claude", Method: "POST", Path: "/anthropic/v1/messages", Bridged: true, Status: 200},
		ReqHeaders:   RedactHTTPHeaders(hdr),
		ReqBody:      `{"secret":"` + fakeBodyKey + `"}`,
		RespBody:     `{"ok":true}`,
	})
	list, st = s.List()
	if len(list) != 1 || st.Count != 1 {
		t.Fatalf("expected 1 entry, got %+v", list)
	}
	e, ok := s.Get(list[0].ID)
	if !ok || e.ReqHeaders["Authorization"] != "[REDACTED]" || e.ReqHeaders["X-Api-Key"] != "[REDACTED]" {
		t.Fatalf("headers not redacted: %+v", e.ReqHeaders)
	}
	if strings.Contains(e.ReqBody, "sk-secretkey") {
		t.Fatalf("secret leaked in body: %s", e.ReqBody)
	}

	now = now.Add(11 * time.Minute)
	if s.Enabled() {
		t.Fatal("expected TTL auto-expiry")
	}
}

func TestClipAndRedactBoundarySecretAndUTF8Safety(t *testing.T) {
	// Place a secret straddling MaxBodyBytes so pre-truncation redaction must catch it.
	prefix := strings.Repeat("a", MaxBodyBytes-6)
	secret := "sk-" + "boundarySecretToken123456"
	redacted, truncated := clipAndRedact(prefix+secret, false)
	if !truncated {
		t.Fatal("expected truncated=true")
	}
	if strings.Contains(redacted, "boundary") || strings.Contains(redacted, "sk-b") {
		t.Fatalf("boundary secret leaked across truncation cut: %q", redacted[len(redacted)-32:])
	}

	// Place 3-byte Chinese runes across MaxBodyBytes and ensure valid UTF-8 output.
	cjk := strings.Repeat("中", (MaxBodyBytes/3)+10)
	cjkOut, cjkTrunc := clipAndRedact(cjk, false)
	if !cjkTrunc || !utf8.ValidString(cjkOut) || len(cjkOut) > MaxBodyBytes {
		t.Fatalf("expected valid UTF-8 <= MaxBodyBytes, trunc=%v valid=%v len=%d", cjkTrunc, utf8.ValidString(cjkOut), len(cjkOut))
	}
}
