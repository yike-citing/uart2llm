package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatStoreCRUDAndLRULimits(t *testing.T) {
	dir := t.TempDir()
	store := NewChatStore(dir)

	saved, err := store.Upsert(ChatThread{
		ID:    "thread-1",
		Title: "测试周报总结",
		Model: "gpt-4o",
		Messages: []ChatMessage{
			{Role: "user", Content: "帮我整理周报"},
			{Role: "assistant", Content: "好的，请提供本周要点。"},
		},
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if saved.CreatedAt == "" || saved.UpdatedAt == "" {
		t.Fatalf("expected timestamps: %+v", saved)
	}

	// Re-open from disk to prove persistence.
	reopened := NewChatStore(dir)
	list, err := reopened.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].Title != "测试周报总结" || len(list[0].Messages) != 2 {
		t.Fatalf("unexpected persisted threads: %+v", list)
	}

	// Enforce 100-thread cap.
	for i := 0; i < 105; i++ {
		if _, err := reopened.Upsert(ChatThread{
			ID:       fmt.Sprintf("bulk-%03d", i),
			Title:    "bulk",
			Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		}); err != nil {
			t.Fatalf("bulk Upsert %d: %v", i, err)
		}
	}
	afterBulk, err := reopened.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(afterBulk) != MaxChatThreads {
		t.Fatalf("expected %d threads after cap, got %d", MaxChatThreads, len(afterBulk))
	}

	// Enforce 4 MiB total store limit via LRU eviction.
	bigText := strings.Repeat("A", 1200*1024)
	for i := 0; i < 5; i++ {
		if _, err := reopened.Upsert(ChatThread{
			ID:       fmt.Sprintf("big-%d", i),
			Title:    "big",
			Messages: []ChatMessage{{Role: "user", Content: bigText}},
		}); err != nil {
			t.Fatalf("big Upsert %d: %v", i, err)
		}
	}
	afterBig, err := reopened.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(afterBig) >= 5 {
		t.Fatalf("expected LRU eviction under 4 MiB cap, still got %d threads", len(afterBig))
	}

	deleted, err := reopened.Delete("big-4")
	if err != nil || !deleted {
		t.Fatalf("Delete failed: deleted=%v err=%v", deleted, err)
	}
}

func TestChatStoreRejectsInvalidIDAndRole(t *testing.T) {
	store := NewChatStore(t.TempDir())
	if _, err := store.Upsert(ChatThread{ID: "../escape", Messages: []ChatMessage{{Role: "user", Content: "x"}}}); err == nil {
		t.Fatal("expected invalid thread id error")
	}
	if _, err := store.Upsert(ChatThread{ID: "ok-1", Messages: []ChatMessage{{Role: "tool", Content: "x"}}}); err == nil {
		t.Fatal("expected invalid role error")
	}
}

func TestChatStorePreservesCorruptFileAndSortsVariableNanoTimestamps(t *testing.T) {
	dir := t.TempDir()
	chatFile := filepath.Join(dir, "web-chats.json")
	corruptRaw := []byte(`{"version":1,"threads":[broken`)
	if err := os.WriteFile(chatFile, corruptRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewChatStore(dir)
	if _, err := store.Upsert(ChatThread{ID: "t-1", Messages: []ChatMessage{{Role: "user", Content: "hello"}}}); err == nil {
		t.Fatal("expected Upsert to fail rather than overwrite corrupt web-chats.json")
	}
	onDisk, err := os.ReadFile(chatFile)
	if err != nil || string(onDisk) != string(corruptRaw) {
		t.Fatalf("corrupt web-chats.json was overwritten: %q", string(onDisk))
	}

	// Verify chronological sorting when variable-precision RFC3339 timestamps exist on disk.
	dir2 := t.TempDir()
	rawOrdered := `{"version":1,"threads":[` +
		`{"id":"older","title":"older","created_at":"2026-12-13T04:00:00.9Z","updated_at":"2026-12-13T04:00:00.9Z","messages":[]},` +
		`{"id":"newer","title":"newer","created_at":"2026-12-13T04:00:01Z","updated_at":"2026-12-13T04:00:01Z","messages":[]}` +
		`]}`
	if err := os.WriteFile(filepath.Join(dir2, "web-chats.json"), []byte(rawOrdered), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := NewChatStore(dir2)
	list, err := s2.List()
	if err != nil || len(list) != 2 || list[0].ID != "newer" {
		t.Fatalf("expected newer timestamp first, got err=%v list=%+v", err, list)
	}
}
