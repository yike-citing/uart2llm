package usage

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Reserve enough room for the snapshot envelope and the largest status counters.
const recordBudget = MaxFileBytes - 4096

type entry struct {
	record Record
	size   int
}

// Store owns every record and pointer it retains. A Store must be created with
// Open and must not be copied. Close drains the periodic writer and saves once.
type Store struct {
	mu         sync.Mutex
	persistMu  sync.Mutex
	path       string
	records    []entry // ascending (finished_at, id)
	ids        map[string]struct{}
	bytes      int
	since      time.Time
	truncated  bool
	dropped    uint64
	savedAt    *time.Time
	persistErr string
	dirty      bool
	generation uint64
	closed     bool
	closeErr   error
	stop       chan struct{}
	workerDone chan struct{}
	closeDone  chan struct{}
	now        func() time.Time
	// Test seam for exercising blocked and failed disk writes without changing
	// public APIs or depending on filesystem permission behavior.
	writeSnapshot func(string, []byte) error
}

// Open loads a validated snapshot or starts a new ledger if path is absent.
// Invalid files are never renamed, removed, or overwritten. No background
// writer is started until loading and validation have completed successfully.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("usage: snapshot path is empty")
	}
	s := &Store{
		path: path, ids: make(map[string]struct{}), records: make([]entry, 0),
		since: time.Now().UTC(), dirty: true,
		stop: make(chan struct{}), workerDone: make(chan struct{}), closeDone: make(chan struct{}),
		now: time.Now, writeSnapshot: replaceSnapshot,
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	s.pruneLocked(s.now())
	go s.run()
	return s, nil
}

// Append returns true only for a newly retained record. Duplicate IDs are a
// no-op; invalid, expired, and closed-store writes return false. Dropped counts
// invalid records and retention/capacity evictions, but not duplicate IDs.
func (s *Store) Append(record Record) bool {
	// Bound strings before JSON encoding so rejected input cannot allocate an
	// unbounded intermediate buffer. Pointer fields are copied before retention.
	valid := validRecord(record)
	var size int
	if valid {
		record = cloneRecord(record)
		encoded, err := json.Marshal(record)
		size = len(encoded) + 1 // comma/newline allowance per persisted record
		valid = err == nil && size <= MaxRecordBytes
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.pruneLocked(s.now())
	if len(record.ID) <= 128 {
		if _, exists := s.ids[record.ID]; exists {
			return false
		}
	}
	if !valid {
		s.dropLocked(1)
		return false
	}
	if record.FinishedAt.Before(s.now().Add(-Retention)) {
		s.truncated = true
		s.dropLocked(1)
		return false
	}
	i := sort.Search(len(s.records), func(i int) bool { return !recordLess(s.records[i].record, record) })
	s.records = append(s.records, entry{})
	copy(s.records[i+1:], s.records[i:])
	s.records[i] = entry{record: record, size: size}
	s.ids[record.ID] = struct{}{}
	s.bytes += size
	s.changedLocked()
	s.pruneLocked(s.now())
	_, retained := s.ids[record.ID]
	return retained
}

func recordLess(a, b Record) bool {
	if a.FinishedAt.Equal(b.FinishedAt) {
		return a.ID < b.ID
	}
	return a.FinishedAt.Before(b.FinishedAt)
}

func cloneRecord(r Record) Record {
	// Detach even short substrings from potentially huge caller buffers. A
	// shallow string copy could otherwise retain an unbounded backing array.
	r.ID = strings.Clone(r.ID)
	r.ProviderID = strings.Clone(r.ProviderID)
	r.ProviderName = strings.Clone(r.ProviderName)
	r.ClientID = strings.Clone(r.ClientID)
	r.Protocol = strings.Clone(r.Protocol)
	r.Endpoint = strings.Clone(r.Endpoint)
	r.MappingID = strings.Clone(r.MappingID)
	r.PublicModel = strings.Clone(r.PublicModel)
	r.SourceModel = strings.Clone(r.SourceModel)
	r.ResponseModel = strings.Clone(r.ResponseModel)
	r.Outcome = strings.Clone(r.Outcome)
	r.ErrorCode = strings.Clone(r.ErrorCode)
	r.SessionID = strings.Clone(r.SessionID)
	r.Currency = strings.Clone(r.Currency)
	// UTC removes Location pointers (including caller supplied zone names) from
	// stored times and makes the serialized timestamps deterministic.
	r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), r.FinishedAt.UTC()
	if r.Tokens != nil {
		tokens := *r.Tokens
		r.Tokens = &tokens
	}
	if r.FirstByteMS != nil {
		first := *r.FirstByteMS
		r.FirstByteMS = &first
	}
	if r.TTFTMS != nil {
		ttft := *r.TTFTMS
		r.TTFTMS = &ttft
	}
	if r.TPS != nil {
		tps := *r.TPS
		r.TPS = &tps
	}
	if r.CostMicros != nil {
		cost := *r.CostMicros
		r.CostMicros = &cost
	}
	return r
}

func validTime(t time.Time) bool {
	t = t.UTC()
	return !t.IsZero() && t.Year() >= 1 && t.Year() <= 9999
}

func validText(value string, limit int) bool {
	if len(value) > limit || !utf8.ValidString(value) {
		return false
	}
	for _, c := range value {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

func finiteNonnegative(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

func validRecord(r Record) bool {
	if r.ID == "" || !validText(r.ID, 128) || !validTime(r.StartedAt) || !validTime(r.FinishedAt) || r.FinishedAt.Before(r.StartedAt) {
		return false
	}
	for _, value := range []string{r.ProviderID, r.ClientID, r.MappingID, r.SessionID} {
		if !validText(value, 128) {
			return false
		}
	}
	for _, value := range []string{r.ProviderName, r.PublicModel, r.SourceModel, r.ResponseModel} {
		if !validText(value, 512) {
			return false
		}
	}
	switch r.Protocol {
	case "", "unknown", "chat", "responses", "openai", "anthropic":
	default:
		return false
	}
	switch r.Outcome {
	case "succeeded", "failed", "unknown", "cancelled", "rejected":
	default:
		return false
	}
	if !validText(r.Endpoint, 256) || (r.Endpoint != "" && !strings.HasPrefix(r.Endpoint, "/")) || strings.ContainsAny(r.Endpoint, "?#\\ \t") {
		return false
	}
	if r.HTTPStatus != 0 && (r.HTTPStatus < 100 || r.HTTPStatus > 599) {
		return false
	}
	if !finiteNonnegative(r.DurationMS) ||
		(r.FirstByteMS != nil && !finiteNonnegative(*r.FirstByteMS)) ||
		(r.TTFTMS != nil && !finiteNonnegative(*r.TTFTMS)) ||
		(r.TPS != nil && !finiteNonnegative(*r.TPS)) ||
		r.ToolCalls < 0 || r.MessageTurns < 0 ||
		(r.CostMicros != nil && *r.CostMicros < 0) ||
		!validText(r.Currency, 16) {
		return false
	}
	if len(r.ErrorCode) > 64 {
		return false
	}
	for _, c := range r.ErrorCode {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Store) changedLocked() { s.dirty = true; s.generation++ }

func (s *Store) dropLocked(n uint64) {
	s.dropped = saturatingAdd(s.dropped, n)
	s.changedLocked()
}

// pruneLocked also runs on reads, so an idle ledger cannot continue reporting
// expired history indefinitely. Capacity eviction always removes oldest first.
func (s *Store) pruneLocked(now time.Time) {
	cutoff, remove, bytes := now.Add(-Retention), 0, s.bytes
	for remove < len(s.records) {
		if !s.records[remove].record.FinishedAt.Before(cutoff) && len(s.records)-remove <= MaxRecords && bytes <= recordBudget {
			break
		}
		bytes -= s.records[remove].size
		delete(s.ids, s.records[remove].record.ID)
		remove++
	}
	if remove == 0 {
		return
	}
	copy(s.records, s.records[remove:])
	clear(s.records[len(s.records)-remove:])
	s.records = s.records[:len(s.records)-remove]
	s.bytes, s.truncated = bytes, true
	s.dropLocked(uint64(remove))
}

func (s *Store) statusLocked() Status {
	status := Status{Since: s.since, Retained: len(s.records), Truncated: s.truncated, PersistenceError: s.persistErr, Dropped: s.dropped}
	if len(s.records) > 0 {
		oldest := s.records[0].record.FinishedAt
		status.Oldest = &oldest
	}
	if s.savedAt != nil {
		saved := *s.savedAt
		status.LastSavedAt = &saved
	}
	return status
}

func (s *Store) run() {
	defer close(s.workerDone)
	ticker := time.NewTicker(FlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			_ = s.Flush() // error is retained in Status
		}
	}
}

// Flush serializes concurrent writers, captures a bounded snapshot under mu,
// and releases mu before encoding, syncing or replacing files.
func (s *Store) Flush() error { return s.flush(false) }

// Close rejects new appends, waits for the periodic writer and flushes all
// accepted writes. Concurrent/repeated callers receive the same final result.
// Reads remain available; Flush after Close returns ErrClosed.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		done := s.closeDone
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	s.closed = true
	close(s.stop)
	s.mu.Unlock()
	<-s.workerDone
	err := s.flush(true)
	s.mu.Lock()
	s.closeErr = err
	close(s.closeDone)
	s.mu.Unlock()
	return err
}
