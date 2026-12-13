package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	MaxChatThreads    = 100
	MaxChatStoreBytes = 4 * 1024 * 1024
	chatTimestampFmt  = "2006-01-02T15:04:05.000000000Z"
)

type ChatMessage struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at,omitempty"`
	Model     string `json:"model,omitempty"`
}

type ChatThread struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	Model     string        `json:"model,omitempty"`
	System    string        `json:"system,omitempty"`
	CreatedAt string        `json:"created_at"`
	UpdatedAt string        `json:"updated_at"`
	Messages  []ChatMessage `json:"messages"`
}

type chatDiskFile struct {
	Version int          `json:"version"`
	Threads []ChatThread `json:"threads"`
}

type ChatStore struct {
	mu      sync.Mutex
	path    string
	loaded  bool
	threads []ChatThread
}

func NewChatStore(dir string) *ChatStore {
	return &ChatStore{path: filepath.Join(dir, "web-chats.json")}
}

func validThreadID(id string) bool {
	if len(id) == 0 || len(id) > 80 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func normalizeThread(in ChatThread) (ChatThread, error) {
	id := strings.TrimSpace(in.ID)
	if !validThreadID(id) {
		return ChatThread{}, errors.New("invalid chat thread id")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "新对话"
	}
	if runes := []rune(title); len(runes) > 160 {
		title = string(runes[:160])
	}
	now := time.Now().UTC().Format(chatTimestampFmt)
	created := strings.TrimSpace(in.CreatedAt)
	if created == "" {
		created = now
	}
	updated := now
	msgs := make([]ChatMessage, 0, len(in.Messages))
	for idx, m := range in.Messages {
		role := strings.TrimSpace(strings.ToLower(m.Role))
		if role != "user" && role != "assistant" && role != "system" {
			return ChatThread{}, fmt.Errorf("unsupported message role %q", m.Role)
		}
		mid := strings.TrimSpace(m.ID)
		if mid == "" {
			mid = fmt.Sprintf("m-%d", idx+1)
		}
		msgs = append(msgs, ChatMessage{
			ID:        mid,
			Role:      role,
			Content:   m.Content,
			CreatedAt: m.CreatedAt,
			Model:     strings.TrimSpace(m.Model),
		})
	}
	return ChatThread{
		ID:        id,
		Title:     title,
		Model:     strings.TrimSpace(in.Model),
		System:    in.System,
		CreatedAt: created,
		UpdatedAt: updated,
		Messages:  msgs,
	}, nil
}

func (s *ChatStore) loadLocked() error {
	if s.loaded {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.loaded = true
			return nil
		}
		return err
	}
	var disk chatDiskFile
	if err := json.Unmarshal(raw, &disk); err != nil {
		return fmt.Errorf("parse web-chats.json: %w", err)
	}
	s.threads = disk.Threads
	s.sortLocked()
	s.loaded = true
	return nil
}

func (s *ChatStore) sortLocked() {
	sort.SliceStable(s.threads, func(i, j int) bool {
		ti, errI := time.Parse(time.RFC3339Nano, s.threads[i].UpdatedAt)
		tj, errJ := time.Parse(time.RFC3339Nano, s.threads[j].UpdatedAt)
		if errI == nil && errJ == nil {
			return ti.After(tj)
		}
		return s.threads[i].UpdatedAt > s.threads[j].UpdatedAt
	})
}

func (s *ChatStore) saveLocked() ([]byte, error) {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	data, err := json.Marshal(chatDiskFile{Version: 1, Threads: s.threads})
	if err != nil {
		return nil, err
	}
	tmpFile, err := os.CreateTemp(dir, "web-chats-*.tmp")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return data, nil
}

func (s *ChatStore) List() ([]ChatThread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	out := make([]ChatThread, len(s.threads))
	copy(out, s.threads)
	return out, nil
}

func (s *ChatStore) Upsert(in ChatThread) (ChatThread, error) {
	t, err := normalizeThread(in)
	if err != nil {
		return ChatThread{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return ChatThread{}, err
	}

	next := make([]ChatThread, 0, len(s.threads)+1)
	next = append(next, t)
	for _, existing := range s.threads {
		if existing.ID == t.ID {
			if existing.CreatedAt != "" && in.CreatedAt == "" {
				next[0].CreatedAt = existing.CreatedAt
			}
			continue
		}
		next = append(next, existing)
	}
	sort.SliceStable(next, func(i, j int) bool {
		ti, errI := time.Parse(time.RFC3339Nano, next[i].UpdatedAt)
		tj, errJ := time.Parse(time.RFC3339Nano, next[j].UpdatedAt)
		if errI == nil && errJ == nil {
			return ti.After(tj)
		}
		return next[i].UpdatedAt > next[j].UpdatedAt
	})
	if len(next) > MaxChatThreads {
		next = next[:MaxChatThreads]
	}

	// Enforce total store size ceiling (4 MiB) via LRU eviction of oldest threads.
	for len(next) > 1 {
		encoded, err := json.Marshal(chatDiskFile{Version: 1, Threads: next})
		if err != nil {
			return ChatThread{}, err
		}
		if len(encoded) <= MaxChatStoreBytes {
			break
		}
		// Never evict the just-saved thread even if it became older due to clock skew.
		evictIdx := len(next) - 1
		if next[evictIdx].ID == t.ID {
			evictIdx = len(next) - 2
		}
		next = append(next[:evictIdx], next[evictIdx+1:]...)
	}
	if single, err := json.Marshal(chatDiskFile{Version: 1, Threads: next}); err == nil && len(single) > MaxChatStoreBytes {
		return ChatThread{}, errors.New("chat thread exceeds maximum 4 MiB store size")
	}

	prev := s.threads
	s.threads = next
	if _, err := s.saveLocked(); err != nil {
		s.threads = prev
		return ChatThread{}, err
	}
	return next[0], nil
}

func (s *ChatStore) Delete(id string) (bool, error) {
	id = strings.TrimSpace(id)
	if !validThreadID(id) {
		return false, errors.New("invalid chat thread id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return false, err
	}
	found := false
	next := make([]ChatThread, 0, len(s.threads))
	for _, t := range s.threads {
		if t.ID == id {
			found = true
			continue
		}
		next = append(next, t)
	}
	if !found {
		return false, nil
	}
	s.threads = next
	if _, err := s.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}
