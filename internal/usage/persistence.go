package usage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unicode/utf8"
)

const snapshotVersion = 1

type snapshot struct {
	Version     int       `json:"version"`
	Since       time.Time `json:"since"`
	Records     []Record  `json:"records"`
	Truncated   bool      `json:"truncated"`
	Dropped     uint64    `json:"dropped"`
	LastSavedAt time.Time `json:"last_saved_at"`
}

func (s *Store) flush(allowClosed bool) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	if s.closed && !allowClosed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.pruneLocked(s.now())
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	saved := s.now().UTC()
	snap := snapshot{Version: snapshotVersion, Since: s.since, Truncated: s.truncated, Dropped: s.dropped, LastSavedAt: saved, Records: make([]Record, len(s.records))}
	for i, item := range s.records {
		snap.Records[i] = cloneRecord(item.record)
	}
	generation := s.generation
	write := s.writeSnapshot
	s.mu.Unlock()

	data, err := json.Marshal(snap)
	code := "snapshot_encode_failed"
	if err == nil && len(data) > MaxFileBytes {
		err = errors.New("usage: snapshot exceeds file size limit")
	}
	if err == nil {
		code = "snapshot_write_failed"
		err = write(s.path, data)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.persistErr, s.dirty = code, true
		return fmt.Errorf("usage: persist snapshot: %w", err)
	}
	s.savedAt, s.persistErr = &saved, ""
	if generation == s.generation {
		s.dirty = false
	}
	return nil
}

// replaceSnapshot never truncates the destination. A same-directory private
// temporary file is fully written, synced and closed before replacement. On
// errors the previous snapshot and any damaged input remain untouched.
func replaceSnapshot(path string, data []byte) error {
	if len(data) > MaxFileBytes {
		return errors.New("usage: snapshot exceeds file size limit")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".usage-*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func (s *Store) load() error {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		// Windows may report PATH_NOT_FOUND even when an existing ancestor
		// is a regular file. Only a genuinely missing directory tree may
		// initialize a new ledger; other path failures must be visible now.
		for parent := filepath.Dir(s.path); ; parent = filepath.Dir(parent) {
			info, parentErr := os.Stat(parent)
			if parentErr == nil {
				if !info.IsDir() {
					return errors.New("usage: snapshot parent is not a directory")
				}
				break
			}
			if !errors.Is(parentErr, os.ErrNotExist) || filepath.Dir(parent) == parent {
				return fmt.Errorf("usage: inspect snapshot parent: %w", parentErr)
			}
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("usage: open snapshot: %w", err)
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return fmt.Errorf("usage: inspect snapshot: %w", err)
	}
	if !stat.Mode().IsRegular() || stat.Size() > MaxFileBytes {
		return ErrCorrupt
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return fmt.Errorf("usage: read snapshot: %w", err)
	}
	if len(data) > MaxFileBytes || !utf8.Valid(data) {
		return ErrCorrupt
	}
	snap, err := decodeSnapshot(data)
	if err != nil {
		return ErrCorrupt
	}
	s.since, s.truncated, s.dropped = snap.Since.UTC(), snap.Truncated, snap.Dropped
	saved := snap.LastSavedAt.UTC()
	s.savedAt, s.dirty = &saved, false
	for _, r := range snap.Records {
		r = cloneRecord(r)
		encoded, _ := json.Marshal(r) // decodeSnapshot has already validated it
		size := len(encoded) + 1
		s.records = append(s.records, entry{record: r, size: size})
		s.ids[r.ID] = struct{}{}
		s.bytes += size
	}
	sort.Slice(s.records, func(i, j int) bool { return recordLess(s.records[i].record, s.records[j].record) })
	return nil
}

// Stream the records array so a 32 MiB file filled with tiny objects cannot
// cause millions of Record allocations before its count limit is checked.
func decodeSnapshot(data []byte) (snapshot, error) {
	var snap snapshot
	if len(data) > MaxFileBytes || !validJSONUnicode(data) {
		return snap, ErrCorrupt
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return snap, ErrCorrupt
	}
	seen := make(map[string]bool)
	ids := make(map[string]bool)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return snap, ErrCorrupt
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return snap, ErrCorrupt
		}
		seen[key] = true
		switch key {
		case "records":
			if token, err = dec.Token(); err != nil || token != json.Delim('[') {
				return snap, ErrCorrupt
			}
			snap.Records = make([]Record, 0)
			for dec.More() {
				if len(snap.Records) >= MaxRecords {
					return snap, ErrCorrupt
				}
				var raw json.RawMessage
				if dec.Decode(&raw) != nil || len(raw)+1 > MaxRecordBytes {
					return snap, ErrCorrupt
				}
				r, recordErr := decodeRecord(raw)
				if recordErr != nil || ids[r.ID] {
					return snap, ErrCorrupt
				}
				ids[r.ID] = true
				snap.Records = append(snap.Records, r)
			}
			if token, err = dec.Token(); err != nil || token != json.Delim(']') {
				return snap, ErrCorrupt
			}
		case "version":
			err = dec.Decode(&snap.Version)
		case "since":
			err = dec.Decode(&snap.Since)
		case "truncated":
			var value *bool
			err = dec.Decode(&value)
			if value == nil {
				return snap, ErrCorrupt
			}
			snap.Truncated = *value
		case "dropped":
			var value *uint64
			err = dec.Decode(&value)
			if value == nil {
				return snap, ErrCorrupt
			}
			snap.Dropped = *value
		case "last_saved_at":
			err = dec.Decode(&snap.LastSavedAt)
		default:
			return snap, ErrCorrupt
		}
		if err != nil {
			return snap, ErrCorrupt
		}
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return snap, ErrCorrupt
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return snap, ErrCorrupt
	}
	if len(seen) != 6 || snap.Version != snapshotVersion || !validTime(snap.Since) || !validTime(snap.LastSavedAt) || snap.Records == nil {
		return snap, ErrCorrupt
	}
	return snap, nil
}
