package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalScannerClaudeCodexRedactionAndSafety(t *testing.T) {
	base := t.TempDir()
	claudeProj := filepath.Join(base, "claude", "projects", "proj-a")
	codexSess := filepath.Join(base, "codex", "sessions", "2026", "12")
	if err := os.MkdirAll(claudeProj, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexSess, 0700); err != nil {
		t.Fatal(err)
	}

	fakeKey := "sk-" + "testsecretkey1234567890abcdef"
	claudeJSONL := `{"type":"user","timestamp":"2026-12-03T10:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Check key ` + fakeKey + `"}}` + "\n" +
		`{"type":"assistant","timestamp":"2026-12-03T10:00:05Z","message":{"role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"Bearer mysecrettokenvalue12345 handled"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeProj, "sess-1.jsonl"), []byte(claudeJSONL), 0600); err != nil {
		t.Fatal(err)
	}

	codexJSONL := `{"type":"session_meta","timestamp":"2026-12-03T11:00:00Z","payload":{"cwd":"/work/codex","model":"gpt-5"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-03T11:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Explain bug"}]}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-03T11:00:04Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Fixed!"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(codexSess, "rollout-1.jsonl"), []byte(codexJSONL), 0600); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner(filepath.Join(base, "claude"), filepath.Join(base, "codex"))
	list := sc.List("", 20)
	if len(list) != 2 {
		t.Fatalf("expected 2 local sessions, got %d: %+v", len(list), list)
	}
	var claudeID, codexID string
	for _, s := range list {
		if strings.Contains(s.Title, "sk-testsecret") {
			t.Fatalf("secret leaked in title: %s", s.Title)
		}
		if s.Client == "claude" {
			claudeID = s.ID
		} else if s.Client == "codex" {
			codexID = s.ID
		}
	}

	detail, ok := sc.Get("claude", claudeID)
	if !ok || len(detail.Messages) != 2 || strings.Contains(detail.Messages[0].Content, "sk-testsecret") || strings.Contains(detail.Messages[1].Content, "mysecrettokenvalue") {
		t.Fatalf("unexpected claude detail: ok=%v detail=%+v", ok, detail)
	}
	codexDetail, ok := sc.Get("codex", codexID)
	if !ok || codexDetail.Summary.Model != "gpt-5" || len(codexDetail.Messages) != 2 {
		t.Fatalf("unexpected codex detail: ok=%v detail=%+v", ok, codexDetail)
	}
	if _, ok := sc.Get("claude", "../escape"); ok {
		t.Fatal("path traversal id was accepted")
	}
}

func TestCodexSkipsEnvironmentContextForTitle(t *testing.T) {
	base := t.TempDir()
	codexSess := filepath.Join(base, "codex", "sessions", "2026", "12")
	if err := os.MkdirAll(codexSess, 0700); err != nil {
		t.Fatal(err)
	}
	content := `{"type":"session_meta","timestamp":"2026-12-24T01:00:00Z","payload":{"cwd":"D:/work","model":"gpt-5"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-24T01:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n  <cwd>D:/work</cwd>\n  <shell>powershell</shell>\n</environment_context>"}]}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-24T01:00:02Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<permissions instructions>Read only</permissions instructions>\n帮我排查串口超时问题"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(codexSess, "rollout-env.jsonl"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	sc := NewScanner(filepath.Join(base, "claude"), filepath.Join(base, "codex"))
	list := sc.List("codex", 10)
	if len(list) != 1 || list[0].Title != "帮我排查串口超时问题" {
		t.Fatalf("expected cleaned Codex title, got %+v", list)
	}

	// File-context header skipped in favor of actual prompt.
	filesContent := `{"type":"session_meta","timestamp":"2026-12-24T01:05:00Z","payload":{"cwd":"D:/work","model":"gpt-5"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-24T01:05:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"\n# Files mentioned by the user:\n- D:/work/main.go\n\n帮我解释这个文件"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(codexSess, "rollout-files.jsonl"), []byte(filesContent), 0600); err != nil {
		t.Fatal(err)
	}
	// Guardian review prompt gets friendly Chinese label.
	guardianContent := `{"type":"session_meta","timestamp":"2026-12-24T01:06:00Z","payload":{"cwd":"D:/work","model":"gpt-5"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-24T01:06:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"The following is the Codex agent history whose request action you are assessing."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(codexSess, "rollout-guardian.jsonl"), []byte(guardianContent), 0600); err != nil {
		t.Fatal(err)
	}
	list2 := sc.List("codex", 10)
	foundFiles, foundGuardian := false, false
	for _, s := range list2 {
		if s.Title == "帮我解释这个文件" {
			foundFiles = true
		}
		if s.Title == "[Codex 安全审查子会话]" {
			foundGuardian = true
		}
	}
	if !foundFiles || !foundGuardian {
		t.Fatalf("expected cleaned file & guardian titles, got %+v", list2)
	}
}
