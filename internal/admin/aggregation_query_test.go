package admin

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLedgerQueryDefaultsAndBoundaries(t *testing.T) {
	now := time.Date(2026, 10, 23, 6, 0, 0, 0, time.UTC)
	q, err := parseLedgerQuery(nil, now)
	if err != nil || q.Limit != 50 || q.Offset != 0 || q.GroupBy != "provider" || !q.End.Equal(now) || !q.Start.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("defaults=%+v err=%v", q, err)
	}
	for _, raw := range []string{
		"start=2026-09-22T06:00:00Z&end=2026-10-23T06:00:00Z&limit=100&offset=0",
		"end=2026-10-22T00:00:00Z&limit=1&offset=99999999",
		"start=2026-10-22T00:00:00%2B00:00&provider_id=unknown&model=a%2Fb&client_id=codex&protocol=responses&outcome=unknown&group_by=model",
	} {
		values, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		q, err := parseLedgerQuery(values, now)
		if err != nil || !q.Start.Before(q.End) || q.End.Sub(q.Start) > 31*24*time.Hour {
			t.Fatalf("valid range rejected: %s query=%+v err=%v", raw, q, err)
		}
	}
}

func TestLedgerQueryRejectsInvalidAndUnboundedInput(t *testing.T) {
	now := time.Date(2026, 10, 23, 6, 0, 0, 0, time.UTC)
	queries := []string{
		"limit=101", "limit=0", "limit=-1", "limit=1.5", "limit=999999999999999999999999",
		"offset=-1", "offset=bad", "limit=", "outcome=success", "protocol=openai", "group_by=day",
		"start=bad", "start=0001-01-01T00:00:00Z", "end=0001-01-01T00:00:00Z", "start=2026-10-21T00:00:00%2B08:00",
		"start=2026-08-01T00:00:00Z", "start=2026-10-23T06:00:00Z", "start=2026-10-24T00:00:00Z",
		"limit=1&limit=2", "file=synthetic-secret", "model=%0A", "model=%00", "provider_id=" + strings.Repeat("x", 65),
		"client_id=" + strings.Repeat("x", 65), "model=" + strings.Repeat("x", 257),
	}
	for _, raw := range queries {
		t.Run(raw, func(t *testing.T) {
			values, err := url.ParseQuery(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseLedgerQuery(values, now); err == nil || strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatalf("invalid query accepted or echoed: %v", err)
			}
		})
	}
}
