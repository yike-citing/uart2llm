package sessions

import (
	"fmt"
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
