// Package sessions provides read-only bounded inspection of local Claude Code
// and Codex CLI session JSONL transcripts without mutating client files.
package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxScannedFiles   = 200
	maxFileReadBytes  = 8 << 20
	maxMessagesOutput = 120
	maxContentRunes   = 4000
)

var (
	secretKeyRE      = regexp.MustCompile(`sk-[A-Za-z0-9._-]{8,}`)
	vendorSecretRE   = regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{16,}|AIza[0-9A-Za-z_-]{20,})`)
	bearerRE         = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	xmlInjectedBlock = regexp.MustCompile(`(?is)<\s*(environment_context|permissions[^>\s]*|user_instructions|collaboration_mode|system-reminder|INSTRUCTIONS)[^>]*>.*?</\s*(environment_context|permissions[^>\s]*|user_instructions|collaboration_mode|system-reminder|INSTRUCTIONS)[^>]*>`)
	agentsHeaderRE   = regexp.MustCompile(`(?im)^#\s*AGENTS\.md instructions[^\n]*\n?`)
	pureXMLTagLineRE = regexp.MustCompile(`^\s*</?[A-Za-z0-9_.:-]+(?:\s+[^>]*)?/?>\s*$`)
)

type LocalSummary struct {
	ID           string    `json:"id"`
	Client       string    `json:"client"` // claude | codex
	Title        string    `json:"title"`
	Model        string    `json:"model,omitempty"`
	Cwd          string    `json:"cwd,omitempty"`
	MessageCount int       `json:"message_count"`
	UpdatedAt    time.Time `json:"updated_at"`
	SizeBytes    int64     `json:"size_bytes"`
}

type LocalMessage struct {
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Model     string    `json:"model,omitempty"`
	Timestamp time.Time `json:"timestamp,omitempty"`
}

type LocalDetail struct {
	Summary  LocalSummary   `json:"summary"`
	Messages []LocalMessage `json:"messages"`
}

type Scanner struct {
	claudeDir string
	codexDir  string
}

func NewDefaultScanner() *Scanner {
	home, _ := os.UserHomeDir()
	claudeDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if claudeDir == "" && home != "" {
		claudeDir = filepath.Join(home, ".claude")
	}
	codexDir := os.Getenv("CODEX_HOME")
	if codexDir == "" && home != "" {
		codexDir = filepath.Join(home, ".codex")
	}
	return &Scanner{claudeDir: claudeDir, codexDir: codexDir}
}

func NewScanner(claudeDir, codexDir string) *Scanner {
	return &Scanner{claudeDir: claudeDir, codexDir: codexDir}
}

type discoveredFile struct {
	id      string
	client  string
	path    string
	modTime time.Time
	size    int64
}

func (s *Scanner) List(clientFilter string, limit int) []LocalSummary {
	if limit <= 0 || limit > maxScannedFiles {
		limit = 50
	}
	files := s.discover(clientFilter)
	if len(files) > limit {
		files = files[:limit]
	}
	out := make([]LocalSummary, 0, len(files))
	for _, f := range files {
		detail, ok := parseSessionFile(f, false)
		if !ok {
			continue
		}
		out = append(out, detail.Summary)
	}
	return out
}

func (s *Scanner) Get(client, id string) (LocalDetail, bool) {
	if (client != "claude" && client != "codex") || strings.TrimSpace(id) == "" {
		return LocalDetail{}, false
	}
	for _, f := range s.discover(client) {
		if f.id == id {
			return parseSessionFile(f, true)
		}
	}
	return LocalDetail{}, false
}

func (s *Scanner) discover(clientFilter string) []discoveredFile {
	var all []discoveredFile
	if (clientFilter == "" || clientFilter == "claude") && s.claudeDir != "" {
		all = append(all, walkSafeJSONL("claude", filepath.Join(s.claudeDir, "projects"))...)
	}
	if (clientFilter == "" || clientFilter == "codex") && s.codexDir != "" {
		all = append(all, walkSafeJSONL("codex", filepath.Join(s.codexDir, "sessions"))...)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].modTime.Equal(all[j].modTime) {
			return all[i].modTime.After(all[j].modTime)
		}
		return all[i].id < all[j].id
	})
	if len(all) > maxScannedFiles {
		all = all[:maxScannedFiles]
	}
	return all
}

func walkSafeJSONL(client, root string) []discoveredFile {
	st, err := os.Lstat(root)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil
	}
	var results []discoveredFile
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		id := sanitizeID(strings.TrimSuffix(filepath.ToSlash(rel), ".jsonl"))
		if id == "" {
			return nil
		}
		results = append(results, discoveredFile{
			id:      id,
			client:  client,
			path:    path,
			modTime: info.ModTime().UTC(),
			size:    info.Size(),
		})
		if len(results) >= maxScannedFiles*2 {
			return io.EOF
		}
		return nil
	})
	return results
}

func sanitizeID(rel string) string {
	rel = strings.ReplaceAll(rel, "/", "__")
	var b strings.Builder
	b.Grow(len(rel))
	for _, r := range rel {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func redactText(s string, limit int) string {
	s = secretKeyRE.ReplaceAllString(s, "sk-[REDACTED]")
	s = vendorSecretRE.ReplaceAllString(s, "[REDACTED]")
	s = bearerRE.ReplaceAllString(s, "Bearer [REDACTED]")
	s = strings.TrimSpace(s)
	if limit > 0 {
		runes := []rune(s)
		if len(runes) > limit {
			return string(runes[:limit]) + "…"
		}
	}
	return s
}

func parseSessionFile(f discoveredFile, includeMessages bool) (LocalDetail, bool) {
	file, err := os.Open(f.path)
	if err != nil {
		return LocalDetail{}, false
	}
	defer file.Close()

	summary := LocalSummary{
		ID:        f.id,
		Client:    f.client,
		UpdatedAt: f.modTime,
		SizeBytes: f.size,
	}
	var messages []LocalMessage
	scanner := bufio.NewScanner(io.LimitReader(file, maxFileReadBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if f.client == "claude" {
			parseClaudeLine(line, &summary, &messages, includeMessages)
		} else {
			parseCodexLine(line, &summary, &messages, includeMessages)
		}
	}
	if summary.Title == "" {
		summary.Title = f.id
	}
	return LocalDetail{Summary: summary, Messages: messages}, true
}

func parseClaudeLine(line []byte, sum *LocalSummary, msgs *[]LocalMessage, include bool) {
	var row struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Cwd       string          `json:"cwd"`
		Message   json.RawMessage `json:"message"`
	}
	if json.Unmarshal(line, &row) != nil {
		return
	}
	if row.Cwd != "" && sum.Cwd == "" {
		sum.Cwd = redactText(row.Cwd, 200)
	}
	if len(row.Message) == 0 {
		return
	}
	var m struct {
		Role    string          `json:"role"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(row.Message, &m) != nil || m.Role == "" {
		return
	}
	if m.Model != "" {
		sum.Model = m.Model
	}
	text := extractMessageContent(m.Content)
	if text == "" {
		return
	}
	sum.MessageCount++
	if m.Role == "user" && sum.Title == "" {
		if title := cleanUserPromptTitle(text); title != "" {
			sum.Title = redactText(title, 96)
		}
	}
	if include && len(*msgs) < maxMessagesOutput {
		ts, _ := time.Parse(time.RFC3339, row.Timestamp)
		*msgs = append(*msgs, LocalMessage{
			Role:      m.Role,
			Content:   redactText(text, maxContentRunes),
			Model:     m.Model,
			Timestamp: ts.UTC(),
		})
	}
}

func parseCodexLine(line []byte, sum *LocalSummary, msgs *[]LocalMessage, include bool) {
	var row struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &row) != nil || len(row.Payload) == 0 {
		return
	}
	switch row.Type {
	case "session_meta":
		var meta struct {
			Cwd   string `json:"cwd"`
			Model string `json:"model"`
		}
		if json.Unmarshal(row.Payload, &meta) == nil {
			if meta.Cwd != "" && sum.Cwd == "" {
				sum.Cwd = redactText(meta.Cwd, 200)
			}
			if meta.Model != "" && sum.Model == "" {
				sum.Model = meta.Model
			}
		}
	case "turn_context":
		var ctx struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(row.Payload, &ctx) == nil && ctx.Model != "" {
			sum.Model = ctx.Model
		}
	case "response_item":
		var item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(row.Payload, &item) != nil || item.Type != "message" || item.Role == "" {
			return
		}
		text := extractMessageContent(item.Content)
		if text == "" {
			return
		}
		sum.MessageCount++
		if item.Role == "user" && sum.Title == "" {
			if title := cleanUserPromptTitle(text); title != "" {
				sum.Title = redactText(title, 96)
			}
		}
		if include && len(*msgs) < maxMessagesOutput {
			ts, _ := time.Parse(time.RFC3339, row.Timestamp)
			*msgs = append(*msgs, LocalMessage{
				Role:      item.Role,
				Content:   redactText(text, maxContentRunes),
				Timestamp: ts.UTC(),
			})
		}
	}
}

func extractMessageContent(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	if raw[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				switch {
				case b.Text != "":
					parts = append(parts, b.Text)
				case b.Type == "tool_use" && b.Name != "":
					parts = append(parts, "[tool_use: "+b.Name+"]")
				case b.Type == "tool_result":
					parts = append(parts, "[tool_result]")
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func cleanUserPromptTitle(text string) string {
	cleaned := xmlInjectedBlock.ReplaceAllString(text, "\n")
	cleaned = agentsHeaderRE.ReplaceAllString(cleaned, "\n")
	trimmedAll := strings.TrimSpace(cleaned)
	if strings.HasPrefix(trimmedAll, "The following is the Codex agent history") {
		return "[Codex 安全审查子会话]"
	}
	lines := strings.Split(cleaned, "\n")
	inFilesBlock := false
	firstFileName := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || pureXMLTagLineRE.MatchString(trimmed) {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "# files mentioned by the user") || strings.HasPrefix(lower, "## files mentioned by the user") {
			inFilesBlock = true
			continue
		}
		if inFilesBlock {
			if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "`") ||
				(len(trimmed) >= 3 && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/')) ||
				strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "## ") {
				if firstFileName == "" && !strings.HasPrefix(trimmed, "#") {
					candidate := strings.TrimSpace(strings.TrimLeft(trimmed, "-*`"))
					candidate = strings.TrimRight(candidate, "`")
					if idx := strings.LastIndexAny(candidate, `/\`); idx >= 0 && idx+1 < len(candidate) {
						candidate = candidate[idx+1:]
					}
					if candidate != "" {
						firstFileName = candidate
					}
				}
				continue
			}
			inFilesBlock = false
		}
		if strings.HasPrefix(lower, "# user request") || strings.HasPrefix(lower, "## user request") || strings.HasPrefix(lower, "# request:") {
			continue
		}
		return trimmed
	}
	if firstFileName != "" {
		return "文件上下文会话（" + firstFileName + "）"
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return s[:idx]
	}
	return s
}
