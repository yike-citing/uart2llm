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
	"strings"
	"testing"
	"time"
)

func snapshotFixture(t *testing.T, records ...Record) []byte {
	t.Helper()
	if records == nil {
		records = make([]Record, 0)
	}
	now := time.Now().UTC()
	data, err := json.Marshal(snapshot{Version: snapshotVersion, Since: now.Add(-time.Hour), LastSavedAt: now, Records: records})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCorruptSnapshotsAreRejectedAndPreserved(t *testing.T) {
	r := sample("one", time.Now().Add(-time.Minute))
	valid := snapshotFixture(t, r)
	mutate := func(key string, value any) []byte {
		var fields map[string]any
		if err := json.Unmarshal(valid, &fields); err != nil {
			t.Fatal(err)
		}
		fields[key] = value
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	badRecord := r
	badRecord.Outcome = "invalid"
	longRecord := r
	longRecord.PublicModel = strings.Repeat("a", 513)
	cases := map[string][]byte{
		"empty":                 nil,
		"partial":               valid[:len(valid)-1],
		"null":                  []byte("null"),
		"array":                 []byte("[]"),
		"unknown_version":       mutate("version", 999),
		"missing_version":       bytes.Replace(valid, []byte(`"version":1,`), nil, 1),
		"null_version":          mutate("version", nil),
		"bad_version_type":      mutate("version", "1"),
		"zero_since":            mutate("since", time.Time{}),
		"null_saved":            mutate("last_saved_at", nil),
		"duplicate_id":          snapshotFixture(t, r, r),
		"invalid_enum":          snapshotFixture(t, badRecord),
		"invalid_length":        snapshotFixture(t, longRecord),
		"missing_record_fields": mutate("records", []any{map[string]any{"id": "one"}}),
		"unknown_record_field":  bytes.Replace(valid, []byte(`"id":"one"`), []byte(`"id":"one","body":"synthetic-secret-body"`), 1),
		"null_record":           mutate("records", []any{nil}),
		"null_records":          mutate("records", nil),
		"wrong_records_type":    mutate("records", map[string]any{}),
		"unknown_header":        mutate("synthetic_extra", true),
		"trailing_object":       append(append([]byte{}, valid...), []byte("{}")...),
		"trailing_bytes":        append(append([]byte{}, valid...), []byte("garbage")...),
		"duplicate_header":      bytes.Replace(valid, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1),
		"null_dropped":          mutate("dropped", nil),
		"negative_dropped":      mutate("dropped", -1),
		"null_truncated":        mutate("truncated", nil),
		"invalid_utf8":          bytes.Replace(valid, []byte("one"), []byte{0xff}, 1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "usage.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(path)
			if !errors.Is(err, ErrCorrupt) || s != nil {
				if s != nil {
					s.Close()
				}
				t.Fatalf("bad file opened: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(data, after) {
				t.Fatal("corrupt file was modified")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatal("recovery created or renamed files")
			}
		})
	}
}

func TestOversizedFileAndRecordAreRejectedWithoutOverwrite(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "usage.json")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(MaxFileBytes + 1); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("oversized file: %v", err)
		}
		stat, err := os.Stat(path)
		if err != nil || stat.Size() != MaxFileBytes+1 {
			t.Fatalf("oversized input changed: %v", err)
		}
	})
	t.Run("record", func(t *testing.T) {
		data := snapshotFixture(t, sample("one", time.Now().Add(-time.Minute)))
		data = bytes.Replace(data, []byte(`"id":"one"`), []byte(`"id":`+strings.Repeat(" ", MaxRecordBytes)+`"one"`), 1)
		path := filepath.Join(t.TempDir(), "usage.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("oversized serialized record: %v", err)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(data, after) {
			t.Fatal("modified input")
		}
	})
}

func TestSnapshotRecordCountIsBoundedDuringDecode(t *testing.T) {
	finished := time.Now().Add(-time.Minute)
	records := make([]Record, MaxRecords+1)
	for i := range records {
		records[i] = sample(fmt.Sprintf("id-%05d", i), finished)
	}
	data := snapshotFixture(t, records...)
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("overcount snapshot: %v", err)
	}
	stat, _ := os.Stat(path)
	if stat.Size() != int64(len(data)) {
		t.Fatal("overcount snapshot modified")
	}
}

func TestOpenRejectsInvalidPaths(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("empty path accepted")
	}
	if _, err := Open(t.TempDir()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("directory accepted: %v", err)
	}
	parent := filepath.Join(t.TempDir(), "not-directory")
	if err := os.WriteFile(parent, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(parent, "usage.json")); err == nil {
		t.Fatal("open failure hidden")
	}
}

func TestFlushErrorsVisibleAndRecoverableWithoutLosingPreviousSnapshot(t *testing.T) {
	s := openTestStore(t)
	if !s.Append(sample("before", time.Now().Add(-time.Minute))) {
		t.Fatal("append")
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Append(sample("after", time.Now().Add(-time.Second))) {
		t.Fatal("append")
	}
	s.mu.Lock()
	write := s.writeSnapshot
	s.writeSnapshot = func(string, []byte) error { return errors.New("synthetic-sensitive-error") }
	s.mu.Unlock()
	if err := s.Flush(); err == nil {
		t.Fatal("flush failure hidden")
	}
	status := s.Records(Query{}).Status
	if status.PersistenceError != "snapshot_write_failed" || status.LastSavedAt == nil || status.Retained != 2 {
		t.Fatalf("persistence failure not visible: %+v", status)
	}
	after, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(previous, after) {
		t.Fatal("failed save modified previous snapshot")
	}
	encoded, _ := json.Marshal(status)
	if strings.Contains(string(encoded), "synthetic-sensitive-error") {
		t.Fatal("raw error leaked through status")
	}
	s.mu.Lock()
	s.writeSnapshot = write
	s.mu.Unlock()
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if status := s.Records(Query{}).Status; status.PersistenceError != "" || status.LastSavedAt == nil {
		t.Fatalf("recovery not visible: %+v", status)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Records(Query{}); got.Total != 2 {
		t.Fatalf("retry lost records: %+v", got)
	}
}

func TestSnapshotIOReleasesLedgerLockAndNewWritesRemainDirty(t *testing.T) {
	s := openTestStore(t)
	if !s.Append(sample("before", time.Now().Add(-time.Minute))) {
		t.Fatal("append")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	s.mu.Lock()
	write := s.writeSnapshot
	s.writeSnapshot = func(path string, data []byte) error { close(entered); <-release; return write(path, data) }
	s.mu.Unlock()
	flushed := make(chan error, 1)
	go func() { flushed <- s.Flush() }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("writer not entered")
	}
	operated := make(chan bool, 1)
	go func() {
		appended := s.Append(sample("during", time.Now().Add(-time.Second)))
		page, summary := s.Records(Query{}), s.Summary(Query{})
		operated <- appended && page.Total == 2 && summary.Total == 2
	}()
	select {
	case ok := <-operated:
		if !ok {
			close(release)
			<-flushed
			t.Fatal("concurrent ledger operation failed")
		}
	case <-time.After(3 * time.Second):
		close(release)
		<-flushed
		t.Fatal("disk I/O held ledger mutex")
	}
	close(release)
	if err := <-flushed; err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	dirty := s.dirty
	s.writeSnapshot = write
	s.mu.Unlock()
	if !dirty {
		t.Fatal("write during snapshot incorrectly marked saved")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := decodeSnapshot(data)
	if err != nil || len(snap.Records) != 1 {
		t.Fatalf("unstable in-flight snapshot: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Records(Query{}).Total; got != 2 {
		t.Fatalf("close lost concurrent append: %d", got)
	}
}

func TestCloseFailureIsStickyVisibleAndStoreRejectsFurtherWrites(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Append(sample("one", time.Now().Add(-time.Minute))) {
		t.Fatal("append")
	}
	s.mu.Lock()
	s.writeSnapshot = func(string, []byte) error { return errors.New("synthetic disk failure") }
	s.mu.Unlock()
	first := s.Close()
	if first == nil || s.Close() != first {
		t.Fatalf("close failure not stable: %v", first)
	}
	if s.Append(sample("closed", time.Now())) {
		t.Fatal("append after failed close")
	}
	if !errors.Is(s.Flush(), ErrClosed) {
		t.Fatal("flush after failed close")
	}
	if status := s.Records(Query{}).Status; status.PersistenceError != "snapshot_write_failed" || status.LastSavedAt != nil || status.Retained != 1 {
		t.Fatalf("failed close state: %+v", status)
	}
}

func TestRealFilesystemFailureAndTemporaryFileCleanup(t *testing.T) {
	s := openTestStore(t)
	if err := os.Mkdir(s.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err == nil {
		t.Fatal("rename error hidden")
	}
	if got := s.Records(Query{}).Status.PersistenceError; got != "snapshot_write_failed" {
		t.Fatalf("status: %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(s.path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("temporary file leaked or destination removed")
	}
	if err := os.Remove(s.path); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := s.Records(Query{}).Status.PersistenceError; got != "" {
		t.Fatal("recovered error not cleared")
	}
}

func TestPeriodicPersistenceAndNestedStateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state", "usage.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.Append(sample("periodic", time.Now().Add(-time.Minute))) {
		t.Fatal("append")
	}
	deadline := time.NewTimer(2*FlushInterval + time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("periodic snapshot not saved")
		case <-ticker.C:
			status := s.Records(Query{}).Status
			if status.PersistenceError != "" {
				t.Fatalf("periodic save failed: %+v", status)
			}
			if status.LastSavedAt == nil {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := decodeSnapshot(data)
			if err != nil || len(snap.Records) != 1 {
				t.Fatalf("periodic snapshot invalid: %v", err)
			}
			return
		}
	}
}

func TestOpenPrunesExpiredSnapshotAndSortsUnorderedHistory(t *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "usage.json")
	data := snapshotFixture(t, sample("new", now.Add(-time.Minute)), sample("expired", now.Add(-Retention-time.Hour)), sample("older", now.Add(-time.Hour)))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	page := s.Records(Query{})
	if page.Total != 2 || page.Items[0].ID != "new" || page.Items[1].ID != "older" || page.Status.Dropped != 1 || !page.Status.Truncated {
		t.Fatalf("restart retention/order: %+v", page)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := decodeSnapshot(data)
	if err != nil || len(snap.Records) != 2 || snap.Dropped != 1 {
		t.Fatalf("pruned snapshot: %+v %v", snap, err)
	}
}

func TestPersistedRecordAndTokenSchemaRejectsDamagedFields(t *testing.T) {
	r := sample("schema", time.Now().UTC().Add(-time.Minute))
	r.Tokens = &Tokens{Input: 17, Output: 13, Total: 30}
	r.ErrorCode = "local_category"
	valid := snapshotFixture(t, r)
	recordJSON, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal(recordJSON, &original); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, damaged []byte) {
		t.Helper()
		if bytes.Count(valid, recordJSON) != 1 {
			t.Fatal("record fixture selector")
		}
		bad := bytes.Replace(valid, recordJSON, damaged, 1)
		path := filepath.Join(t.TempDir(), "usage.json")
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if s != nil {
			_ = s.Close()
		}
		if s != nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("damaged record accepted: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(after, bad) {
			t.Fatalf("damaged snapshot changed: %v", err)
		}
	}
	marshal := func(value any) []byte {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for name, value := range original {
		if name != "error_code" {
			t.Run("missing_"+name, func(t *testing.T) {
				fields := make(map[string]json.RawMessage)
				for k, v := range original {
					if k != name {
						fields[k] = v
					}
				}
				check(t, marshal(fields))
			})
		}
		if name != "first_byte_ms" && name != "tokens" {
			t.Run("null_"+name, func(t *testing.T) {
				check(t, bytes.Replace(recordJSON, append([]byte(`"`+name+`":`), value...), []byte(`"`+name+`":null`), 1))
			})
		}
		t.Run("duplicate_"+name, func(t *testing.T) {
			key := []byte(`"` + name + `":`)
			check(t, bytes.Replace(recordJSON, key, []byte(`"`+name+`":`+string(value)+`,"`+name+`":`), 1))
		})
		t.Run("case_"+name, func(t *testing.T) {
			check(t, bytes.Replace(recordJSON, []byte(`"`+name+`":`), []byte(`"`+strings.ToUpper(name)+`":`), 1))
		})
	}
	var tokens map[string]json.RawMessage
	if err := json.Unmarshal(original["tokens"], &tokens); err != nil {
		t.Fatal(err)
	}
	for name := range tokens {
		for _, replacement := range []string{"", "null", "1.5", "1e0", "-1", "18446744073709551616", `"1"`, "false", "{}", "[]"} {
			t.Run("token_"+name+"_"+replacement, func(t *testing.T) {
				counts := make(map[string]json.RawMessage)
				for k, v := range tokens {
					counts[k] = v
				}
				if replacement == "" {
					delete(counts, name)
				} else {
					counts[name] = json.RawMessage(replacement)
				}
				check(t, bytes.Replace(recordJSON, original["tokens"], marshal(counts), 1))
			})
		}
		for _, alias := range []string{name, strings.ToUpper(name)} {
			t.Run("token_duplicate_or_case_"+alias, func(t *testing.T) {
				key := []byte(`"` + name + `":`)
				badTokens := bytes.Replace(original["tokens"], key, []byte(`"`+alias+`":0,"`+name+`":`), 1)
				check(t, bytes.Replace(recordJSON, original["tokens"], badTokens, 1))
			})
		}
	}
	for _, tc := range []struct{ name, from, to string }{
		{"escaped_duplicate_key", `"provider_id":`, `"provider\u005fid":"changed","provider_id":`},
		{"unknown_token", `"input":17`, `"unrecognized":1,"input":17`},
		{"revision_fraction", `"config_revision":7`, `"config_revision":7.5`},
		{"revision_exponent", `"config_revision":7`, `"config_revision":7e0`},
		{"status_fraction", `"http_status":200`, `"http_status":200.5`},
		{"streaming_number", `"streaming":true`, `"streaming":1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if bytes.Count(recordJSON, []byte(tc.from)) != 1 {
				t.Fatal("fixture selector")
			}
			check(t, bytes.Replace(recordJSON, []byte(tc.from), []byte(tc.to), 1))
		})
	}
	for i, value := range []string{`"\ud800"`, `"\udc00"`, `"\ud800x"`, `"\ud800\u0041"`, `"\udc00\ud800"`, `"\ud800\ud800"`, `"\ud800\\udc00"`, `"\ud80z"`} {
		t.Run(fmt.Sprintf("invalid_unicode_%d", i), func(t *testing.T) {
			check(t, bytes.Replace(recordJSON, []byte(`"public_model":"published"`), []byte(`"public_model":`+value), 1))
		})
	}
}

func TestStrictSnapshotAcceptsExplicitZeroMissingUsageAndValidUnicode(t *testing.T) {
	for _, tc := range []struct{ name, wire, value string }{
		{"surrogate_pair", `"\ud83d\ude00"`, "😀"},
		{"uppercase_pair", `"\uD83D\uDE00"`, "😀"},
		{"lowest_pair", `"\ud800\udc00"`, "\U00010000"},
		{"highest_pair", `"\udbff\udfff"`, "\U0010ffff"},
		{"literal_escape", `"\\ud800"`, `\ud800`},
		{"replacement_escape", `"\ufffd"`, "�"},
		{"literal_unicode", `"中文😀�"`, "中文😀�"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var records []Record
			for i, tokens := range []*Tokens{nil, {}, {Input: math.MaxUint64, Total: math.MaxUint64}} {
				r := sample(fmt.Sprint(i), time.Now().UTC().Add(-time.Minute))
				r.Tokens = tokens
				records = append(records, r)
			}
			data := snapshotFixture(t, records...)
			data = bytes.ReplaceAll(data, []byte(`"public_model":"published"`), []byte(`"public_model":`+tc.wire))
			path := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if !s.Append(sample("force-save", time.Now().UTC().Add(-time.Second))) {
				t.Fatal("append")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			page := s.Records(Query{PublicModel: tc.value})
			if page.Total != 3 {
				t.Fatalf("unicode changed: %+v", page)
			}
			for _, got := range page.Items {
				matched := false
				for _, want := range records {
					want.PublicModel = tc.value
					if want.ID == got.ID {
						matched = reflect.DeepEqual(got, want)
					}
				}
				if !matched {
					t.Fatalf("record changed: %+v", got)
				}
			}
			if summary := s.Summary(Query{PublicModel: tc.value}); summary.UsageReported != 2 || summary.UsageMissing != 1 {
				t.Fatalf("usage state changed: %+v", summary)
			}
		})
	}
}
