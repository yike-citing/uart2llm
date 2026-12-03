package usage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUsageCrossRecordByteCeilingAndNumericRoundTrip(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	// RFC3339Nano omits trailing fractional zeros. Exercise every timestamp
	// width so the byte-ceiling fixture cannot depend on the current clock tick.
	nanoseconds := []int{0, 100000000, 120000000, 123000000, 123400000, 123450000, 123456000, 123456700, 123456780, 123456789}
	sawMaxID := false
	for digits, ns := range nanoseconds {
		t.Run(fmt.Sprintf("fractional_digits_%d", digits), func(t *testing.T) {
			if usageCrossRecordByteCeilingRoundTrip(t, base.Add(time.Duration(ns))) == 128 {
				sawMaxID = true
			}
		})
	}
	if !sawMaxID {
		t.Fatal("timestamp variants did not exercise a maximum-length ID")
	}
}

func usageCrossRecordByteCeilingRoundTrip(t *testing.T, finished time.Time) int {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.json")
	s := usageCrossOpen(t, path)
	r := usageCrossRecord("boundary", finished)
	r.ProviderID, r.ClientID, r.MappingID = strings.Repeat("<", 128), strings.Repeat("<", 128), strings.Repeat("<", 128)
	r.PublicModel, r.SourceModel, r.ResponseModel = strings.Repeat("<", 512), strings.Repeat("<", 512), strings.Repeat("<", 512)
	r.Endpoint, r.ErrorCode = "/"+strings.Repeat("<", 255), strings.Repeat("a", 64)
	r.ConfigRevision, r.DurationMS = math.MaxUint64, math.MaxFloat64
	first := math.MaxFloat64
	r.FirstByteMS = &first
	r.Tokens = &Tokens{Input: math.MaxUint64, FreshInput: math.MaxUint64, CacheRead: math.MaxUint64, CacheWrite: math.MaxUint64, Output: math.MaxUint64, Reasoning: math.MaxUint64, Total: math.MaxUint64}
	// Find an exact encoded ceiling without using the implementation's size
	// bookkeeping. '<' expands to six JSON bytes; ID length adjusts the residue.
	found := false
	for n := 0; n <= 512 && !found; n++ {
		r.ProviderName = strings.Repeat("<", n) + strings.Repeat("a", 512-n)
		r.ID = strings.Repeat("i", 128)
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		// ASCII ID bytes each occupy one encoded byte. Compute the length
		// adjustment instead of trying all 128 lengths for every name.
		if excess := len(data) + 1 - MaxRecordBytes; excess >= 0 && excess < len(r.ID) {
			r.ID = r.ID[:len(r.ID)-excess]
			found = true
		}
	}
	if !found {
		t.Fatal("could not construct exact record byte boundary")
	}
	exact, err := json.Marshal(r)
	if err != nil || len(exact)+1 != MaxRecordBytes {
		t.Fatalf("bad exact-boundary fixture size %d: %v", len(exact)+1, err)
	}
	if !s.Append(r) {
		t.Fatal("exact MaxRecordBytes rejected")
	}
	over := r
	// Exercise multi-byte UTF-8 while staying inside the per-field byte limit.
	idx := strings.IndexByte(over.ProviderName, 'a')
	if idx < 0 || !strings.HasPrefix(over.ProviderName[idx:], "aaaaaaa") {
		t.Fatal("boundary fixture requires seven ASCII characters")
	}
	// A different same-length ID avoids the duplicate fast path.
	over.ID = "j" + over.ID[1:]
	// Seven ASCII bytes encode to seven bytes; é plus JSON-escaped '<' encode
	// to eight. This adds exactly one encoded byte while shortening the field
	// by four raw bytes, so even a 128-byte ID needs no spare capacity.
	over.ProviderName = over.ProviderName[:idx] + "é<" + over.ProviderName[idx+7:]
	if len(over.ID) != len(r.ID) || len(over.ProviderName) != len(r.ProviderName)-4 {
		t.Fatal("oversized fixture changed the field-length boundary")
	}
	encoded, err := json.Marshal(over)
	if err != nil || len(encoded)+1 != MaxRecordBytes+1 {
		t.Fatalf("bad over-boundary fixture size %d: %v", len(encoded)+1, err)
	}
	if s.Append(over) {
		t.Fatal("one-byte oversized record accepted")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = usageCrossOpen(t, path)
	page := s.Records(Query{})
	if page.Total != 1 || !reflect.DeepEqual(page.Items[0], r) || page.Status.Dropped != 1 {
		t.Fatalf("maximum fields or numeric precision changed across restart: total=%d status=%+v", page.Total, page.Status)
	}
	usageCrossAssertCounters(t, s.Summary(Query{}), []Record{r})
	return len(r.ID)
}

func TestUsageCrossCountTimeAndFileLimitsCompose(t *testing.T) {
	for _, byteLimited := range []bool{false, true} {
		t.Run(fmt.Sprintf("byte-limited-%t", byteLimited), func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			path := filepath.Join(t.TempDir(), "usage.json")
			s := usageCrossOpen(t, path)
			usageCrossClock(s, now)
			n := MaxRecords + 2
			if byteLimited {
				n = 2800
			}
			var originals []Record
			for i := 0; i < n; i++ {
				r := usageCrossRecord(fmt.Sprintf("bounded-%05d", i), now.Add(-Retention+time.Duration(i+1)*time.Second))
				if byteLimited {
					r.ProviderName, r.PublicModel, r.SourceModel, r.ResponseModel = strings.Repeat("&", 512), strings.Repeat("<", 512), strings.Repeat(">", 512), strings.Repeat("<", 512)
				}
				r.Tokens = &Tokens{Input: uint64(i + 1), Output: 2, Total: uint64(i + 3)}
				if !s.Append(r) {
					t.Fatalf("newest append %d rejected", i)
				}
				originals = append(originals, r)
			}
			q := Query{Start: now.Add(-Retention), End: now}
			before := usageCrossAll(t, s, q)
			status := s.Records(q).Status
			if status.Retained > MaxRecords || len(before) >= n || !status.Truncated || status.Dropped != uint64(n-len(before)) {
				t.Fatalf("capacity accounting: %+v", status)
			}
			if !byteLimited && len(before) != MaxRecords {
				t.Fatalf("20k exact bound retained=%d", len(before))
			}
			// Move the retention cutoff into already capacity-pruned history.
			advance := n / 2
			usageCrossClock(s, now.Add(time.Duration(advance)*time.Second+time.Nanosecond))
			q.End = now.Add(time.Hour)
			after := usageCrossAll(t, s, q)
			want := originals[advance:]
			if len(want) > len(before) {
				want = originals[n-len(before):]
			}
			for i, got := range after {
				if i >= len(want) || !reflect.DeepEqual(got, want[len(want)-1-i]) {
					t.Fatalf("oldest-first pruning differs at %d", i)
				}
			}
			if len(after) != len(want) {
				t.Fatalf("retained after time eviction: got %d want %d", len(after), len(want))
			}
			usageCrossAssertCounters(t, s.Summary(q), want)
			if got := s.Records(q).Status.Dropped; got != uint64(n-len(want)) {
				t.Fatalf("overlapping evictions double counted: got %d want %d", got, n-len(want))
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Size() > MaxFileBytes {
				t.Fatalf("32MiB disk limit: %v %v", info, err)
			}
			reopened := usageCrossOpen(t, path)
			usageCrossClock(reopened, now.Add(time.Duration(advance)*time.Second+time.Nanosecond))
			if got := usageCrossAll(t, reopened, q); !reflect.DeepEqual(got, after) {
				t.Fatal("limit composition changed at restart")
			}
		})
	}
}

func TestUsageCrossRealSaveFailureRestartAndRecovery(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "online")
	path := filepath.Join(dir, "usage.json")
	s := usageCrossOpen(t, path)
	first := usageCrossRecord("durable", time.Now().UTC().Add(-time.Minute))
	if !s.Append(first) {
		t.Fatal("append")
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	savedAt := *s.Records(Query{}).Status.LastSavedAt
	second := usageCrossRecord("pending", first.FinishedAt.Add(time.Second))
	if !s.Append(second) {
		t.Fatal("append")
	}
	offline := filepath.Join(root, "offline")
	if err := os.Rename(dir, offline); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("synthetic path obstruction"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err == nil {
		t.Fatal("real filesystem save failure hidden")
	}
	status := s.Records(Query{}).Status
	if status.PersistenceError != "snapshot_write_failed" || !status.LastSavedAt.Equal(savedAt) || status.Retained != 2 {
		t.Fatalf("save failure status: %+v", status)
	}
	oldPath := filepath.Join(offline, "usage.json")
	after, err := os.ReadFile(oldPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("previous snapshot lost: %v", err)
	}
	// A separate reader restarted from the durable file sees only durable data.
	reader := usageCrossOpen(t, oldPath)
	if got := reader.Records(Query{}); got.Total != 1 || got.Items[0].ID != first.ID {
		t.Fatalf("failed flush was claimed durable: %+v", got)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(offline, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := usageCrossOpen(t, path)
	page := restarted.Records(Query{})
	if page.Total != 2 || page.Status.PersistenceError != "" || page.Items[0].ID != second.ID {
		t.Fatalf("recovery lost pending records: %+v", page)
	}
}

func TestUsageCrossCloseRecoversFailedInflightFlush(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	s := usageCrossOpen(t, path)
	first := usageCrossRecord("before", time.Now().UTC().Add(-time.Minute))
	if !s.Append(first) {
		t.Fatal("append")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	s.mu.Lock()
	write := s.writeSnapshot
	attempt := 0
	s.writeSnapshot = func(p string, data []byte) error {
		attempt++ // calls are serialized by persistMu
		if attempt == 1 {
			close(entered)
			<-release
			return errors.New("synthetic first-write failure")
		}
		return write(p, data)
	}
	s.mu.Unlock()
	flushed := make(chan error, 1)
	go func() { flushed <- s.Flush() }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("flush did not enter writer")
	}
	second := usageCrossRecord("during", first.FinishedAt.Add(time.Second))
	if !s.Append(second) {
		t.Fatal("append while flushing")
	}
	closed := make(chan error, 4)
	for i := 0; i < cap(closed); i++ {
		go func() { closed <- s.Close() }()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		closing := s.closed
		s.mu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close never rejected new writes")
		}
		runtime.Gosched()
	}
	if s.Append(usageCrossRecord("after-close", second.FinishedAt)) {
		t.Fatal("append after Close began")
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-flushed; err == nil {
		t.Fatal("in-flight error lost")
	}
	for i := 0; i < cap(closed); i++ {
		select {
		case err := <-closed:
			if err != nil {
				t.Fatalf("Close should retry dirty snapshot: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent Close deadlocked")
		}
	}
	if !errors.Is(s.Flush(), ErrClosed) {
		t.Fatal("post-close Flush")
	}
	reopened := usageCrossOpen(t, path)
	if got := reopened.Records(Query{}); got.Total != 2 || got.Status.Dropped != 0 || got.Status.PersistenceError != "" {
		t.Fatalf("failed flush/Close interleaving lost accepted records: %+v", got)
	}
}

func TestUsageCrossRejectAmbiguousSnapshot(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	r := usageCrossRecord("original-id", now)
	r.Tokens = &Tokens{Input: 17, Output: 13, Total: 30}
	// Start from a snapshot actually emitted by this Store, then corrupt only
	// the specified record-level fields; never mutate production state.
	sourcePath := filepath.Join(t.TempDir(), "source.json")
	source := usageCrossOpen(t, sourcePath)
	if !source.Append(r) {
		t.Fatal("append")
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	valid, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, old, replacement string }{
		{"duplicate_provider", `"provider_id":"provider-original"`, `"provider_id":"provider-original","provider_id":"other-provider"`},
		{"duplicate_record_id", `"id":"original-id"`, `"id":"original-id","id":"replacement-id"`},
		{"case_alias_provider", `"provider_id":"provider-original"`, `"provider_id":"provider-original","PROVIDER_ID":"other-provider"`},
		{"duplicate_token_count", `"input":17`, `"input":17,"input":999`},
		{"null_token_count", `"input":17`, `"input":null`},
		{"empty_tokens_object", `"tokens":{"input":17,"fresh_input":0,"cache_read":0,"cache_write":0,"output":13,"reasoning":0,"total":30}`, `"tokens":{}`},
		{"invalid_unicode_identity", `"public_model":"public-original"`, `"public_model":"\ud800"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if bytes.Count(valid, []byte(tc.old)) != 1 {
				t.Fatalf("fixture selector %q did not match exactly once", tc.old)
			}
			bad := bytes.Replace(valid, []byte(tc.old), []byte(tc.replacement), 1)
			path := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(path, bad, 0600); err != nil {
				t.Fatal(err)
			}
			s, openErr := Open(path)
			if s != nil {
				page := s.Records(Query{})
				t.Logf("accepted corrupt record: %+v", page.Items[0])
				if page.Items[0].Tokens != nil {
					t.Logf("decoded tokens: %+v", *page.Items[0].Tokens)
				}
				// An ordinary accepted request makes the decoded corruption dirty.
				if !s.Append(usageCrossRecord("new-after-restart", now.Add(time.Second))) {
					t.Fatal("append after restart")
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !errors.Is(openErr, ErrCorrupt) || s != nil || !bytes.Equal(after, bad) {
				t.Fatalf("corrupt snapshot must fail Open and preserve bytes: err=%v opened=%t rewritten=%t", openErr, s != nil, !bytes.Equal(after, bad))
			}
		})
	}
}
