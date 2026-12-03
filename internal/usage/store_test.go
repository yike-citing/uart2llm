package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return s
}

func sample(id string, finished time.Time) Record {
	return Record{
		ID: id, StartedAt: finished.Add(-time.Second), FinishedAt: finished,
		ConfigRevision: 7, ProviderID: "provider-a", ProviderName: "合成服务商 A",
		ClientID: "codex", Protocol: "responses", Endpoint: "/v1/responses",
		MappingID: "mapping-a", PublicModel: "published", SourceModel: "source", ResponseModel: "response",
		Outcome: "succeeded", HTTPStatus: 200, Streaming: true, DurationMS: 1000,
	}
}

func queryAll() Query {
	return Query{Start: time.Now().Add(-Retention), End: time.Now().Add(time.Hour), Limit: 100}
}

func setClock(s *Store, now time.Time) {
	s.mu.Lock()
	s.now = func() time.Time { return now }
	s.mu.Unlock()
}

func TestJSONContractAndEmptyLists(t *testing.T) {
	s := openTestStore(t)
	page, summary := s.Records(Query{}), s.Summary(Query{})
	if page.Items == nil || summary.Groups == nil || page.Limit != 50 || page.Status.Oldest != nil || page.Status.LastSavedAt != nil {
		t.Fatalf("invalid empty DTOs: %+v %+v", page, summary)
	}
	for _, value := range []any{page, summary} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(data, &object); err != nil {
			t.Fatal(err)
		}
		for key := range object {
			if strings.ContainsAny(key, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
				t.Fatalf("non snake_case key %q", key)
			}
		}
		if !strings.Contains(string(data), `"oldest":null`) || !strings.Contains(string(data), `"last_saved_at":null`) {
			t.Fatalf("nullable status: %s", data)
		}
	}
	data, _ := json.Marshal(page)
	if !strings.Contains(string(data), `"items":[]`) {
		t.Fatalf("items must be []: %s", data)
	}
	data, _ = json.Marshal(summary)
	if !strings.Contains(string(data), `"groups":[]`) {
		t.Fatalf("groups must be []: %s", data)
	}
	data, _ = json.Marshal(sample("one", time.Now()))
	if !strings.Contains(string(data), `"tokens":null`) || !strings.Contains(string(data), `"first_byte_ms":null`) {
		t.Fatalf("unknown data must be null: %s", data)
	}
}

func TestAppendAndReturnedValuesAreDeepCopies(t *testing.T) {
	s := openTestStore(t)
	r := sample("one", time.Now().Add(-time.Minute))
	first := 42.0
	r.FirstByteMS, r.Tokens = &first, &Tokens{Input: 10, Output: 4, Total: 14}
	if !s.Append(r) {
		t.Fatal("append rejected")
	}
	first, r.Tokens.Input = 999, 999
	page := s.Records(Query{})
	if page.Items[0].Tokens.Input != 10 || *page.Items[0].FirstByteMS != 42 {
		t.Fatal("append kept caller pointers")
	}
	page.Items[0].Tokens.Input, *page.Items[0].FirstByteMS = 777, 777
	page.Items[0].ID = "mutated"
	*page.Status.Oldest = time.Time{}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	page = s.Records(Query{})
	*page.Status.LastSavedAt = time.Time{}
	summary := s.Summary(Query{})
	summary.Groups[0].Tokens.Input, summary.Tokens.Input = 888, 888
	*summary.Status.Oldest, *summary.Status.LastSavedAt = time.Time{}, time.Time{}
	again := s.Records(Query{})
	if again.Items[0].ID != "one" || again.Items[0].Tokens.Input != 10 || *again.Items[0].FirstByteMS != 42 || again.Status.Oldest.IsZero() || again.Status.LastSavedAt.IsZero() {
		t.Fatalf("caller mutated store: %+v", again)
	}
	if got := s.Summary(Query{}); got.Tokens.Input != 10 || got.Groups[0].Tokens.Input != 10 {
		t.Fatalf("summary mutated store: %+v", got)
	}
}

func TestValidationBoundsAndIdempotency(t *testing.T) {
	s := openTestStore(t)
	finished := time.Now().Add(-time.Minute)
	r := sample("existing", finished)
	if !s.Append(r) || s.Append(r) {
		t.Fatal("ID not idempotent")
	}
	r.Outcome = "invalid"
	if s.Append(r) {
		t.Fatal("invalid duplicate accepted")
	}
	if got := s.Records(Query{}).Status.Dropped; got != 0 {
		t.Fatalf("duplicate counted as drop: %d", got)
	}
	cases := []struct {
		name   string
		change func(*Record)
	}{
		{"empty_id", func(r *Record) { r.ID = "" }},
		{"long_id", func(r *Record) { r.ID = strings.Repeat("a", 129) }},
		{"long_provider", func(r *Record) { r.ProviderID = strings.Repeat("a", 129) }},
		{"long_client", func(r *Record) { r.ClientID = strings.Repeat("a", 129) }},
		{"long_mapping", func(r *Record) { r.MappingID = strings.Repeat("a", 129) }},
		{"long_name", func(r *Record) { r.ProviderName = strings.Repeat("a", 513) }},
		{"long_public", func(r *Record) { r.PublicModel = strings.Repeat("a", 513) }},
		{"long_source", func(r *Record) { r.SourceModel = strings.Repeat("a", 513) }},
		{"long_response", func(r *Record) { r.ResponseModel = strings.Repeat("a", 513) }},
		{"invalid_utf8", func(r *Record) { r.ProviderName = string([]byte{0xff}) }},
		{"control", func(r *Record) { r.PublicModel = "bad\nmodel" }},
		{"zero_start", func(r *Record) { r.StartedAt = time.Time{} }},
		{"zero_finish", func(r *Record) { r.FinishedAt = time.Time{} }},
		{"reversed", func(r *Record) { r.StartedAt = r.FinishedAt.Add(time.Second) }},
		{"year", func(r *Record) { r.FinishedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) }},
		{"utc_year_overflow", func(r *Record) {
			r.FinishedAt = time.Date(9999, 12, 31, 23, 59, 0, 0, time.FixedZone("synthetic", -14*3600))
		}},
		{"outcome", func(r *Record) { r.Outcome = "maybe" }},
		{"protocol", func(r *Record) { r.Protocol = "made_up" }},
		{"endpoint_query", func(r *Record) { r.Endpoint = "/v1/responses?secret=synthetic" }},
		{"endpoint_fragment", func(r *Record) { r.Endpoint = "/v1/responses#synthetic" }},
		{"endpoint_url", func(r *Record) { r.Endpoint = "https://example.invalid/v1/responses" }},
		{"endpoint_length", func(r *Record) { r.Endpoint = "/" + strings.Repeat("a", 256) }},
		{"error_text", func(r *Record) { r.ErrorCode = "upstream says synthetic secret" }},
		{"error_length", func(r *Record) { r.ErrorCode = strings.Repeat("a", 65) }},
		{"status", func(r *Record) { r.HTTPStatus = 600 }},
		{"status_negative", func(r *Record) { r.HTTPStatus = -1 }},
		{"negative", func(r *Record) { r.DurationMS = -1 }},
		{"nan", func(r *Record) { r.DurationMS = math.NaN() }},
		{"inf", func(r *Record) { r.DurationMS = math.Inf(1) }},
		{"first_byte", func(r *Record) { v := -1.0; r.FirstByteMS = &v }},
		{"first_nan", func(r *Record) { v := math.NaN(); r.FirstByteMS = &v }},
		{"encoded_length", func(r *Record) {
			r.ID = strings.Repeat("<", 128)
			r.ProviderID = r.ID
			r.ClientID = r.ID
			r.MappingID = r.ID
			r.ProviderName = strings.Repeat("<", 512)
			r.PublicModel = r.ProviderName
			r.SourceModel = r.ProviderName
			r.ResponseModel = r.ProviderName
			r.Endpoint = "/" + strings.Repeat("<", 255)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := sample(tc.name, finished)
			tc.change(&r)
			if s.Append(r) {
				t.Fatal("invalid record accepted")
			}
		})
	}
	if page := s.Records(Query{}); page.Total != 1 || page.Status.Dropped != uint64(len(cases)) {
		t.Fatalf("bad validation accounting: %+v", page)
	}
}

func TestRecordsFilterFinishedTimeAndAllDimensions(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().UTC().Truncate(time.Second).Add(-4 * time.Hour)
	for i := 0; i < 4; i++ {
		r := sample(fmt.Sprint(i), base.Add(time.Duration(i)*time.Hour))
		if i == 1 {
			r.ProviderID = "provider-b"
			r.ClientID = "claude"
			r.Protocol = "anthropic"
			r.Outcome = "failed"
		}
		if i == 2 {
			r.PublicModel = "other"
		}
		if !s.Append(r) {
			t.Fatal("append")
		}
	}
	q := Query{Start: base.Add(time.Hour), End: base.Add(3 * time.Hour)}
	if got := s.Records(q); got.Total != 2 || got.Items[0].ID != "2" || got.Items[1].ID != "1" {
		t.Fatalf("inclusive/exclusive finished range: %+v", got)
	}
	filters := []struct {
		q   Query
		ids []string
	}{
		{Query{ProviderID: "provider-b"}, []string{"1"}},
		{Query{PublicModel: "other"}, []string{"2"}},
		{Query{ClientID: "claude"}, []string{"1"}},
		{Query{Protocol: "anthropic"}, []string{"1"}},
		{Query{Outcome: "failed"}, []string{"1"}},
		{Query{ProviderID: "provider-b", PublicModel: "other"}, []string{}},
		{Query{Start: base.Add(5 * time.Hour), End: base}, []string{}},
	}
	for _, tc := range filters {
		got := s.Records(tc.q)
		ids := make([]string, 0, len(got.Items))
		for _, r := range got.Items {
			ids = append(ids, r.ID)
		}
		if !reflect.DeepEqual(ids, tc.ids) {
			t.Fatalf("filter %+v: %v want %v", tc.q, ids, tc.ids)
		}
		if summary := s.Summary(tc.q); summary.Total != uint64(got.Total) {
			t.Fatalf("filter summary mismatch: %+v", summary)
		}
	}
	if got := s.Records(Query{Start: base.Add(-time.Second), End: base}); got.Total != 0 {
		t.Fatal("used started_at instead of finished_at")
	}
}

func TestDefaultsPaginationAndOrderingSurviveRestart(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC()
	setClock(s, now)
	for i := 0; i < 125; i++ {
		r := sample(fmt.Sprintf("id-%03d", i), now.Add(-time.Hour))
		if !s.Append(r) {
			t.Fatal("append")
		}
	}
	if !s.Append(sample("older-than-default", now.Add(-25*time.Hour))) {
		t.Fatal("append")
	}
	if got := s.Records(Query{}); got.Total != 125 || got.Limit != 50 || len(got.Items) != 50 {
		t.Fatalf("default page: %+v", got)
	}
	got := s.Records(Query{Offset: 99, Limit: 999})
	if got.Total != 125 || got.Limit != 100 || len(got.Items) != 26 || got.Items[0].ID != "id-025" || got.Items[25].ID != "id-000" {
		t.Fatalf("bounded page: %+v", got)
	}
	if got := s.Records(Query{Offset: math.MaxInt, Limit: math.MaxInt}); len(got.Items) != 0 || got.Total != 125 {
		t.Fatalf("offset overflow: %+v", got)
	}
	if got := s.Records(Query{Offset: -1, Limit: -1}); got.Offset != 0 || got.Limit != 50 {
		t.Fatalf("negative normalization: %+v", got)
	}
	before := s.Records(Query{Limit: 100})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := reopened.Records(Query{Start: now.Add(-24 * time.Hour), End: now, Limit: 100})
	if !reflect.DeepEqual(before.Items, after.Items) {
		t.Fatal("order or record content changed after restart")
	}
	if reopened.Append(sample("id-001", now.Add(-time.Hour))) {
		t.Fatal("duplicate accepted after restart")
	}
	if after.Status.Since != before.Status.Since || after.Status.LastSavedAt == nil {
		t.Fatalf("lost persisted status: %+v", after.Status)
	}
}

func TestSummaryOutcomesTokensGroupsAndMissingUsage(t *testing.T) {
	s := openTestStore(t)
	outcomes := []string{"succeeded", "failed", "unknown", "cancelled", "rejected"}
	for i, outcome := range outcomes {
		r := sample(fmt.Sprint(i), time.Now().Add(-time.Minute))
		r.Outcome = outcome
		if i == 4 {
			r.ProviderID = ""
			r.PublicModel = ""
			r.ClientID = ""
			r.Protocol = ""
		}
		if i < 3 {
			r.Tokens = &Tokens{Input: 10, FreshInput: 6, CacheRead: 3, CacheWrite: 1, Output: 7, Reasoning: 2, Total: 17}
		}
		if i == 3 {
			r.Tokens = &Tokens{}
		} // reported zero is different from missing
		if !s.Append(r) {
			t.Fatal("append")
		}
	}
	for _, by := range []string{"", "provider", "model", "client", "protocol"} {
		got := s.Summary(Query{GroupBy: by, Limit: 1, Offset: 99})
		if got.Total != 5 || got.Succeeded != 1 || got.Failed != 1 || got.Unknown != 1 || got.Cancelled != 1 || got.Rejected != 1 || got.UsageReported != 4 || got.UsageMissing != 1 {
			t.Fatalf("counts: %+v", got)
		}
		want := Tokens{Input: 30, FreshInput: 18, CacheRead: 9, CacheWrite: 3, Output: 21, Reasoning: 6, Total: 51}
		if got.Tokens != want || len(got.Groups) != 2 {
			t.Fatalf("tokens/groups: %+v", got)
		}
		var total Group
		for _, g := range got.Groups {
			total.Total += g.Total
			total.UsageMissing += g.UsageMissing
			total.UsageReported += g.UsageReported
			total.Tokens.Total += g.Tokens.Total
		}
		if total.Total != got.Total || total.Tokens.Total != got.Tokens.Total || total.UsageMissing != got.UsageMissing || total.UsageReported != got.UsageReported {
			t.Fatalf("groups not reconciled: %+v", got)
		}
		if !sort.SliceIsSorted(got.Groups, func(i, j int) bool { return got.Groups[i].Key < got.Groups[j].Key }) {
			t.Fatal("unstable group order")
		}
		found := false
		for _, g := range got.Groups {
			if g.Key == "" {
				found = true
				if g.Rejected != 1 {
					t.Fatal("unrouted record lost")
				}
			}
		}
		if !found {
			t.Fatal("missing unattributed group")
		}
	}
}

func TestTokenTotalsSaturateInsteadOfWrapping(t *testing.T) {
	s := openTestStore(t)
	for i := 0; i < 2; i++ {
		r := sample(fmt.Sprint(i), time.Now().Add(-time.Minute))
		r.Tokens = &Tokens{Input: math.MaxUint64, FreshInput: math.MaxUint64, CacheRead: math.MaxUint64, CacheWrite: math.MaxUint64, Output: math.MaxUint64, Reasoning: math.MaxUint64, Total: math.MaxUint64}
		if !s.Append(r) {
			t.Fatal("append")
		}
	}
	got := s.Summary(Query{})
	if got.Tokens.Input != math.MaxUint64 || got.Tokens.Total != math.MaxUint64 || got.Groups[0].Tokens.Total != math.MaxUint64 {
		t.Fatalf("token overflow: %+v", got)
	}
}

func TestEmptyAttributionDoesNotCollideWithLiteralUnknown(t *testing.T) {
	s := openTestStore(t)
	known := sample("known", time.Now().UTC().Add(-time.Minute))
	known.ProviderID, known.PublicModel, known.ClientID, known.Protocol = "unknown", "unknown", "unknown", "unknown"
	known.Tokens = &Tokens{Input: 5, Total: 5}
	absent := sample("absent", known.FinishedAt)
	absent.ProviderID, absent.PublicModel, absent.ClientID, absent.Protocol = "", "", "", ""
	absent.Outcome = "rejected"
	if !s.Append(known) || !s.Append(absent) {
		t.Fatal("append")
	}
	verify := func(s *Store) {
		for _, by := range []string{"provider", "model", "client", "protocol"} {
			got := s.Summary(Query{GroupBy: by})
			if len(got.Groups) != 2 {
				t.Fatalf("%s merged missing and literal identity: %+v", by, got)
			}
			empty, literal := got.Groups[0], got.Groups[1]
			if empty.Key != "" || empty.Total != 1 || empty.Rejected != 1 || empty.UsageMissing != 1 || literal.Key != "unknown" || literal.Total != 1 || literal.Succeeded != 1 || literal.Tokens.Total != 5 {
				t.Fatalf("%s changed identity or accounting: %+v", by, got.Groups)
			}
		}
	}
	verify(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	verify(reopened)
}

func TestRetentionPrunesOnIdleReadAndPersistsStatus(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC()
	setClock(s, now)
	if !s.Append(sample("boundary", now.Add(-Retention))) {
		t.Fatal("inclusive retention boundary rejected")
	}
	if !s.Append(sample("recent", now.Add(-time.Minute))) {
		t.Fatal("append")
	}
	if s.Append(sample("expired", now.Add(-Retention-time.Nanosecond))) {
		t.Fatal("expired accepted")
	}
	setClock(s, now.Add(time.Nanosecond))
	got := s.Records(Query{Start: now.Add(-Retention - time.Hour), End: now})
	if got.Total != 1 || got.Status.Retained != 1 || !got.Status.Truncated || got.Status.Dropped != 2 {
		t.Fatalf("idle retention: %+v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	status := reopened.Records(queryAll()).Status
	if !status.Truncated || status.Dropped != 2 || status.Retained != 1 {
		t.Fatalf("retention status lost: %+v", status)
	}
}

func TestRecordCountRetentionBound(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().Add(-time.Hour)
	for i := 0; i < MaxRecords+3; i++ {
		if !s.Append(sample(fmt.Sprintf("record-%05d", i), base.Add(time.Duration(i)*time.Millisecond))) {
			t.Fatalf("append %d", i)
		}
	}
	got := s.Records(Query{Limit: 1})
	if got.Total != MaxRecords || got.Status.Retained != MaxRecords || got.Status.Dropped != 3 || !got.Status.Truncated || !got.Status.Oldest.Equal(base.Add(3*time.Millisecond)) {
		t.Fatalf("count not bounded: %+v", got.Status)
	}
	if s.Append(sample("too-old-to-fit", base.Add(-time.Second))) {
		t.Fatal("non-retained record reported accepted")
	}
	if s.Records(Query{}).Status.Dropped != 4 {
		t.Fatal("eviction not visible")
	}
}

func TestFileBudgetBoundsLiveMemoryAndDisk(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 7000; i++ {
		r := sample(fmt.Sprintf("record-%05d", i), base.Add(time.Duration(i)*time.Millisecond))
		r.ProviderName = strings.Repeat("<", 512)
		r.PublicModel = r.ProviderName
		r.SourceModel = r.ProviderName
		r.ResponseModel = r.ProviderName
		if !s.Append(r) {
			t.Fatalf("append %d", i)
		}
	}
	status := s.Records(Query{}).Status
	if status.Retained >= 7000 || !status.Truncated || status.Dropped != uint64(7000-status.Retained) {
		t.Fatalf("file budget not enforced: %+v", status)
	}
	s.mu.Lock()
	size := s.bytes
	s.mu.Unlock()
	if size > recordBudget {
		t.Fatalf("memory record budget: %d", size)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Size() > MaxFileBytes {
		t.Fatalf("file too large: %d", stat.Size())
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Records(Query{}).Status; got.Retained != status.Retained || got.Dropped != status.Dropped {
		t.Fatalf("bounded restart mismatch: %+v", got)
	}
}

func TestConcurrentAppendQueryFlushAndClose(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().Add(-time.Hour)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				r := sample(fmt.Sprintf("%d-%03d", worker, i), base.Add(time.Duration(i)*time.Millisecond))
				if !s.Append(r) {
					t.Errorf("append %s", r.ID)
				}
				s.Append(r)
				if i%10 == 0 {
					s.Records(Query{Limit: 7})
					s.Summary(Query{GroupBy: "client"})
					if err := s.Flush(); err != nil {
						t.Errorf("flush: %v", err)
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	if got := s.Records(Query{}); got.Total != 800 || got.Status.Dropped != 0 {
		t.Fatalf("concurrent accounting: %+v", got.Status)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Close(); err != nil {
				t.Errorf("close: %v", err)
			}
		}()
	}
	wg.Wait()
	if s.Append(sample("after-close", base)) {
		t.Fatal("append after close")
	}
	if err := s.Flush(); !errors.Is(err, ErrClosed) {
		t.Fatalf("flush after close: %v", err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Summary(Query{}); got.Total != 800 {
		t.Fatalf("close lost records: %+v", got)
	}
}

func TestCloseRacingWithAppendPersistsEveryAcceptedID(t *testing.T) {
	s := openTestStore(t)
	base := time.Now().Add(-time.Hour)
	accepted := make(chan string, 1600)
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		ready.Add(1)
		done.Add(1)
		go func(worker int) {
			defer done.Done()
			for i := 0; i < 200; i++ {
				if i == 1 {
					ready.Done()
					<-start
				}
				r := sample(fmt.Sprintf("close-%d-%03d", worker, i), base)
				if s.Append(r) {
					accepted <- r.ID
				}
			}
		}(worker)
	}
	ready.Wait()
	close(start)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	done.Wait()
	close(accepted)
	want := make(map[string]bool)
	for id := range accepted {
		want[id] = true
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Summary(Query{}).Total; got != uint64(len(want)) {
		t.Fatalf("accepted=%d persisted=%d", len(want), got)
	}
	total := len(want)
	for offset := 0; offset < total; offset += 100 {
		for _, r := range reopened.Records(Query{Offset: offset, Limit: 100}).Items {
			if !want[r.ID] {
				t.Fatalf("unexpected/repeated persisted ID %q", r.ID)
			}
			delete(want, r.ID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %d accepted IDs", len(want))
	}
}
