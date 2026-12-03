package usage

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"uart2llm/internal/config"
)

// Cross tests deliberately do not use the implementation author's fixtures,
// groupKey/addRecord/matches/normalizeQuery, or snapshot decoder as an oracle.
func usageCrossOpen(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func usageCrossRecord(id string, at time.Time) Record {
	return Record{ID: id, StartedAt: at.Add(-time.Second), FinishedAt: at,
		ProviderID: "provider-original", ProviderName: "Original provider", ClientID: "codex",
		MappingID: "mapping-original", ConfigRevision: 42, PublicModel: "public-original",
		SourceModel: "source-original", ResponseModel: "response-original", Protocol: "responses",
		Endpoint: "/v1/responses", Outcome: "succeeded", HTTPStatus: 200, DurationMS: 1000}
}

func usageCrossClock(s *Store, at time.Time) {
	s.mu.Lock()
	s.now = func() time.Time { return at }
	s.mu.Unlock()
}

func usageCrossAll(t *testing.T, s *Store, q Query) []Record {
	t.Helper()
	var out []Record
	q.Limit = 37 // deliberately cross the default and maximum page boundaries
	for q.Offset = 0; ; q.Offset += q.Limit {
		page := s.Records(q)
		out = append(out, page.Items...)
		if len(out) >= page.Total {
			if len(out) != page.Total {
				t.Fatalf("pagination duplicated records: %d vs %d", len(out), page.Total)
			}
			return out
		}
		if len(page.Items) == 0 {
			t.Fatal("pagination made no progress")
		}
	}
}

// Sum the public JSON counters, independently of the store's Go aggregation.
func usageCrossCounters(t *testing.T, records []Record) map[string]uint64 {
	t.Helper()
	out := map[string]uint64{"total": uint64(len(records))}
	for _, r := range records {
		out[r.Outcome]++
		if r.Tokens == nil {
			out["usage_missing"]++
			continue
		}
		out["usage_reported"]++
		data, err := json.Marshal(r.Tokens)
		if err != nil {
			t.Fatal(err)
		}
		var tokens map[string]uint64
		if err := json.Unmarshal(data, &tokens); err != nil {
			t.Fatal(err)
		}
		for k, v := range tokens {
			out["tokens."+k] += v // fixtures stay far below uint64 overflow
		}
	}
	return out
}

func usageCrossAssertCounters(t *testing.T, actual any, records []Record) {
	t.Helper()
	data, err := json.Marshal(actual)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	want := usageCrossCounters(t, records)
	for _, k := range []string{"total", "succeeded", "failed", "unknown", "cancelled", "rejected", "usage_reported", "usage_missing"} {
		var got uint64
		if err := json.Unmarshal(object[k], &got); err != nil || got != want[k] {
			t.Errorf("%s: got %d want %d (decode=%v)", k, got, want[k], err)
		}
	}
	var tokens map[string]uint64
	if err := json.Unmarshal(object["tokens"], &tokens); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"input", "fresh_input", "cache_read", "cache_write", "output", "reasoning", "total"} {
		if tokens[k] != want["tokens."+k] {
			t.Errorf("tokens.%s: got %d want %d", k, tokens[k], want["tokens."+k])
		}
	}
}

func TestUsageCrossMatrixReconcilesEveryPageAndGroupAfterRestart(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	path := filepath.Join(t.TempDir(), "usage.json")
	s := usageCrossOpen(t, path)
	usageCrossClock(s, now)
	var fixtures []Record
	for i := 0; i < 263; i++ {
		r := usageCrossRecord(fmt.Sprintf("matrix-%03d", i), now.Add(-time.Duration(i%29+1)*time.Hour))
		r.ProviderID = []string{"provider-original", "provider-b", ""}[i%3]
		r.PublicModel = []string{"public-original", "public-b", "public-c", ""}[i%4]
		r.ClientID = []string{"codex", "claude", "legacy", ""}[(i/3)%4]
		r.Protocol = []string{"responses", "chat", "anthropic", ""}[(i/7)%4]
		r.Outcome = []string{"succeeded", "failed", "unknown", "cancelled", "rejected"}[i%5]
		if i%3 == 0 {
			r.Tokens = &Tokens{Input: uint64(i + 5), FreshInput: uint64(i + 2), CacheRead: 2, CacheWrite: 1, Output: uint64(i + 7), Reasoning: 3, Total: uint64(2*i + 12)}
		} else if i%3 == 1 {
			r.Tokens = &Tokens{} // reported zero must remain distinct from absent
		}
		fixtures = append(fixtures, r)
	}
	// Deliberately unrelated insertion and completion order, with many ties.
	for i := range fixtures {
		if !s.Append(fixtures[(i*97)%len(fixtures)]) {
			t.Fatal("append")
		}
	}
	queries := []Query{
		{Start: now.Add(-30 * time.Hour), End: now},
		{Start: now.Add(-24 * time.Hour), End: now},
		{Start: now.Add(-20 * time.Hour), End: now.Add(-3 * time.Hour), ProviderID: "provider-b", ClientID: "claude"},
		{Start: now.Add(-30 * time.Hour), End: now, PublicModel: "public-c", Protocol: "anthropic", Outcome: "failed"},
		{Start: now.Add(-30 * time.Hour), End: now, ProviderID: "no-such-provider"},
	}
	verify := func(store *Store) {
		for qi, q := range queries {
			var want []Record
			for _, r := range fixtures {
				if (r.FinishedAt.Equal(q.Start) || r.FinishedAt.After(q.Start)) && r.FinishedAt.Before(q.End) &&
					(q.ProviderID == "" || r.ProviderID == q.ProviderID) && (q.ClientID == "" || r.ClientID == q.ClientID) &&
					(q.PublicModel == "" || r.PublicModel == q.PublicModel) && (q.Protocol == "" || r.Protocol == q.Protocol) && (q.Outcome == "" || r.Outcome == q.Outcome) {
					want = append(want, r)
				}
			}
			sort.Slice(want, func(i, j int) bool {
				if want[i].FinishedAt.Equal(want[j].FinishedAt) {
					return want[i].ID > want[j].ID
				}
				return want[i].FinishedAt.After(want[j].FinishedAt)
			})
			if got := usageCrossAll(t, store, q); !reflect.DeepEqual(got, want) {
				t.Fatalf("query %d paginated details changed (got=%d want=%d)", qi, len(got), len(want))
			}
			for _, by := range []string{"provider", "model", "client", "protocol"} {
				q.GroupBy, q.Offset, q.Limit = by, math.MaxInt, 1
				summary := store.Summary(q)
				usageCrossAssertCounters(t, summary, want)
				buckets := map[string][]Record{}
				for _, r := range want {
					key := map[string]string{"provider": r.ProviderID, "model": r.PublicModel, "client": r.ClientID, "protocol": r.Protocol}[by]
					// The approved contract preserves absent attribution as "";
					// the literal identity "unknown" is a separate bucket.
					buckets[key] = append(buckets[key], r)
				}
				if len(summary.Groups) != len(buckets) {
					t.Fatalf("%s buckets: got %d want %d", by, len(summary.Groups), len(buckets))
				}
				for gi, g := range summary.Groups {
					if gi > 0 && summary.Groups[gi-1].Key >= g.Key {
						t.Fatal("group order unstable")
					}
					usageCrossAssertCounters(t, g, buckets[g.Key])
				}
			}
		}
	}
	verify(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := usageCrossOpen(t, path)
	usageCrossClock(restarted, now)
	verify(restarted)
}

func TestUsageCrossOriginalAttributionSurvivesDuplicateAndRevisionChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	s := usageCrossOpen(t, path)
	r := usageCrossRecord("same-request", time.Now().UTC().Add(-time.Minute))
	r.Tokens = &Tokens{Input: 17, Output: 13, Total: 30}
	want := r
	want.Tokens = &Tokens{Input: 17, Output: 13, Total: 30}
	if !s.Append(r) {
		t.Fatal("append")
	}
	// A later configuration has the same visible alias but a different route.
	r.ConfigRevision = 43
	r.ProviderID, r.ProviderName = "replacement-provider", "Renamed provider"
	r.MappingID, r.SourceModel, r.ResponseModel = "replacement-mapping", "replacement-source", "replacement-response"
	r.ClientID, r.Protocol = "claude", "anthropic"
	r.Tokens.Input = 999
	if s.Append(r) {
		t.Fatal("same request was reattributed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = usageCrossOpen(t, path)
	got := s.Records(Query{ProviderID: want.ProviderID, PublicModel: want.PublicModel})
	if got.Total != 1 || !reflect.DeepEqual(got.Items[0], want) || got.Status.Dropped != 0 {
		t.Fatalf("original attribution changed: %+v", got)
	}
	if s.Summary(Query{ProviderID: r.ProviderID}).Total != 0 || s.Summary(Query{ClientID: r.ClientID}).Total != 0 {
		t.Fatal("record moved to the new configuration's identity")
	}
	if s.Append(r) {
		t.Fatal("duplicate accepted after restart")
	}
}

func TestUsageCrossNanosecondWindowsAndTerminalPagination(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := usageCrossOpen(t, filepath.Join(t.TempDir(), "usage.json"))
	usageCrossClock(s, now)
	start := now.Add(-24 * time.Hour)
	at := []time.Time{start.Add(-time.Nanosecond), start, start.Add(time.Nanosecond), now.Add(-time.Nanosecond), now, now.Add(time.Nanosecond)}
	for i, tm := range at {
		r := usageCrossRecord(fmt.Sprint(i), tm.In(time.FixedZone("synthetic+8", 8*3600)))
		if !s.Append(r) {
			t.Fatal("append")
		}
	}
	for _, q := range []Query{{}, {Start: start, End: now}, {End: now}} {
		page := s.Records(q)
		if page.Total != 3 || len(page.Items) != 3 || page.Items[0].ID != "3" || page.Items[2].ID != "1" || s.Summary(q).Total != 3 {
			t.Fatalf("half-open/default range: %+v", page)
		}
	}
	for _, offset := range []int{2, 3, 4, math.MaxInt} {
		q := Query{Offset: offset, Limit: 100}
		page := s.Records(q)
		want := 0
		if offset == 2 {
			want = 1
		}
		if len(page.Items) != want || page.Items == nil || page.Total != 3 || page.Offset != offset {
			t.Fatalf("terminal pagination: %+v", page)
		}
		if offset >= 3 {
			data, _ := json.Marshal(page)
			var obj map[string]json.RawMessage
			_ = json.Unmarshal(data, &obj)
			if string(obj["items"]) != "[]" {
				t.Fatalf("empty terminal page JSON = %s", obj["items"])
			}
		}
	}
}

func TestUsageCrossUnknownIdentityGroups(t *testing.T) {
	// These are accepted real configuration identities, not invalid test input.
	p := config.Provider{ID: "unknown", DisplayName: "Known provider named unknown", BaseURL: "https://example.invalid", CredentialRef: "synthetic-only", Enabled: true}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (config.ModelMapping{SourceProvider: p.ID, SourceModel: "upstream", DownstreamModel: "unknown", Enabled: true}).Validate(map[string]config.Provider{p.ID: p}); err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{"provider", "model"} {
		t.Run(by, func(t *testing.T) {
			s := usageCrossOpen(t, filepath.Join(t.TempDir(), "usage.json"))
			known := usageCrossRecord("routed", time.Now().UTC().Add(-time.Minute))
			known.ProviderID, known.PublicModel = "unknown", "unknown"
			unrouted := usageCrossRecord("unrouted", known.FinishedAt)
			unrouted.ProviderID, unrouted.PublicModel, unrouted.Outcome = "", "", "rejected"
			if !s.Append(known) || !s.Append(unrouted) {
				t.Fatal("append")
			}
			summary := s.Summary(Query{GroupBy: by})
			q := Query{}
			if by == "provider" {
				q.ProviderID = "unknown"
			} else {
				q.PublicModel = "unknown"
			}
			if len(summary.Groups) != 2 {
				t.Fatalf("known identity and absent identity merged: groups=%+v; exact identity details=%d", summary.Groups, s.Records(q).Total)
			}
		})
	}
}
