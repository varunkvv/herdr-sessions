package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseClaude(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"type":"user","sessionId":"abc","cwd":"/work/app","gitBranch":"main","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"<command-name>/model</command-name>"}}`,
		`{"type":"user","sessionId":"abc","cwd":"/work/app","timestamp":"2026-12-01T10:01:00Z","message":{"role":"user","content":"fix the   flaky\ntest"}}`,
		`{"type":"assistant","sessionId":"abc","cwd":"/work/app","message":{"role":"assistant","content":"ok"}}`,
		`{"type":"user","sessionId":"abc","cwd":"/tmp","gitBranch":"fix-flake","timestamp":"2026-12-01T10:05:00Z","message":{"role":"user","content":[{"type":"tool_result","content":"x"}]}}`,
		`{"type":"user","sessionId":"abc","cwd":"/tmp","timestamp":"2026-12-01T10:06:00Z","message":{"role":"user","content":"<task-notification>done</task-notification>"}}`,
		`{"type":"user","sessionId":"abc","isMeta":true,"message":{"role":"user","content":"meta"}}`,
		`{"type":"user","sessionId":"abc","cwd":"/tmp","timestamp":"2026-12-01T10:07:00Z","message":{"role":"user","content":"<command-name>/review</command-name>\n<command-args>the diff</command-args>"}}`,
		`{"type":"ai-title","aiTitle":"Flaky test","sessionId":"abc"}`,
		`{"type":"custom-title","customTitle":"Fix flaky CI","sessionId":"abc"}`,
	}, "\n")
	s, ok := parseClaude(bufio.NewReader(strings.NewReader(jsonl)))
	switch {
	case !ok:
		t.Fatal("not ok")
	case s.ID != "abc":
		t.Errorf("id = %q", s.ID)
	case s.Cwd != "/work/app":
		t.Errorf("cwd = %q; must stay the folder the session started in", s.Cwd)
	case s.Branch != "fix-flake":
		t.Errorf("branch = %q; want the latest", s.Branch)
	case s.Title != "Fix flaky CI":
		t.Errorf("title = %q; a user-given title beats the AI one", s.Title)
	case s.First != "fix the flaky test":
		t.Errorf("first = %q", s.First)
	case s.Last != "/review the diff":
		t.Errorf("last = %q", s.Last)
	case s.Turns != 2:
		t.Errorf("turns = %d; bare commands, tool results, notifications and meta don't count", s.Turns)
	}
}

func TestScope(t *testing.T) {
	sc := &Scope{}
	sc.Add(home())
	sc.Add("/work/app")
	for cwd, want := range map[string]bool{
		home():                  true,
		home() + "/elsewhere":   false, // ~ only matches exactly
		"/work/app":             true,
		"/work/app/sub":         true,
		"/work/application":     false,
		"/somewhere/else/again": false,
	} {
		if got := sc.Match(cwd); got != want {
			t.Errorf("Match(%q) = %v, want %v", cwd, got, want)
		}
	}
}

func TestParseCursor(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<mcp_server_catalog>\nThese were the available MCP servers</mcp_server_catalog>"}]}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Monday, Dec 14, 2026, 12:12 PM (UTC-6)</timestamp>\n<user_query>\nwatch the   deploy\nplease\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"On it."},{"type":"tool_use","name":"Shell","input":{"command":"kubectl get pods"}}]}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Monday, Dec 14, 2026, 12:19 PM (UTC-6)</timestamp>\n\n<user_query>Briefly inform the user about the task result and perform any follow-up actions (if needed).</user_query>"}]}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<attached_files>\na.go\n</attached_files>\n<user_query>Perform any necessary follow-up actions in response to the subagent completion above.</user_query>"}]}}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Monday, Dec 14, 2026, 1:02 PM (UTC-6)</timestamp>\n<user_query>stop the watcher</user_query>"}]}}`,
		`{"type":"status","status":"done"}`,
	}, "\n")
	s, ok := parseCursor(bufio.NewReader(strings.NewReader(jsonl)))
	switch {
	case !ok:
		t.Fatal("not ok")
	case s.First != "watch the deploy please":
		t.Errorf("first = %q; want the typed text without <timestamp>/<user_query>", s.First)
	case s.Last != "stop the watcher":
		t.Errorf("last = %q", s.Last)
	case s.Turns != 2:
		t.Errorf("turns = %d; context blocks and Cursor's own follow-up notices don't count", s.Turns)
	}
}

// A fake ~/.cursor with one CLI chat (listed) and one editor-only transcript
// (not listed: `agent --resume` can't open it).
func TestCursorStore(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cwd := h + "/code/my.app"
	cli, editor := "56d51501-c88d-40a3-baf7-fab6bd9019eb", "01356980-a2f6-47fd-aa98-aa4573d5f512"
	write(h+"/.cursor/chats/9ad0/"+cli+"/meta.json",
		`{"schemaVersion":1,"createdAtMs":1797271868625,"hasConversation":true,"title":"Kirby Deployment Monitor","updatedAtMs":1797276184803,"cwd":"`+cwd+`"}`)
	write(h+"/.cursor/chats/9ad0/empty/meta.json", `{"hasConversation":false,"cwd":"`+cwd+`"}`)
	prompt := `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>hello</user_query>"}]}}`
	slug := cursorSlug(cwd)
	if want := strings.TrimPrefix(strings.NewReplacer("/", "-", ".", "-").Replace(cwd), "-"); slug != want {
		t.Fatalf("slug = %q, want %q", slug, want)
	}
	write(h+"/.cursor/projects/"+slug+"/agent-transcripts/"+cli+"/"+cli+".jsonl", prompt)
	write(h+"/.cursor/projects/"+slug+"/agent-transcripts/"+editor+"/"+editor+".jsonl", prompt)

	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	// The editor chat was used 1h later, so it sorts first.
	later := time.UnixMilli(1797276184803).Add(time.Hour)
	if err := os.Chtimes(h+"/.cursor/projects/"+slug+"/agent-transcripts/"+editor+"/"+editor+".jsonl", later, later); err != nil {
		t.Fatal(err)
	}

	in := &Scope{}
	in.Add(h + "/code")
	out := &Scope{}
	out.Add(h + "/elsewhere")

	ix := OpenIndex(t.TempDir())
	ss := ix.Load(in)
	if len(ss) != 2 {
		t.Fatalf("got %d sessions, want the CLI chat and the editor chat: %+v", len(ss), ss)
	}
	ed := ss[0]
	switch {
	case ed.ID != editor || !ed.ReadOnly:
		t.Errorf("editor chat = %s readonly=%v", ed.ID, ed.ReadOnly)
	case ed.Cwd != cwd:
		t.Errorf("editor cwd = %q; want the slug decoded to %q", ed.Cwd, cwd)
	case ed.ResumeArgv() != nil:
		t.Errorf("editor chat must not resume: %q", ed.ResumeArgv())
	case !ed.Updated.Equal(later):
		t.Errorf("editor updated = %v; want the transcript's mtime", ed.Updated)
	}
	s := ss[1]
	switch {
	case s.Agent != "cursor" || s.ID != cli:
		t.Errorf("agent/id = %s/%s", s.Agent, s.ID)
	case s.Cwd != cwd:
		t.Errorf("cwd = %q", s.Cwd)
	case s.Title != "Kirby Deployment Monitor" || s.First != "hello" || s.Turns != 1:
		t.Errorf("title/first/turns = %q/%q/%d", s.Title, s.First, s.Turns)
	case !s.Updated.Equal(time.UnixMilli(1797276184803)) || !s.Started.Equal(time.UnixMilli(1797271868625)):
		t.Errorf("times = %v / %v; want meta.json's", s.Started, s.Updated)
	case strings.Join(s.ResumeArgv(), " ") != "agent --resume "+cli+" --workspace "+cwd:
		t.Errorf("resume = %q", s.ResumeArgv())
	}
	if ss := ix.Load(out); len(ss) != 0 {
		t.Errorf("a space elsewhere got %d Cursor sessions", len(ss))
	}
}

func TestCursorFolder(t *testing.T) {
	h := t.TempDir()
	for _, d := range []string{"/my-repo/sub_dir", "/a.b/c", "/proj/one"} {
		if err := os.MkdirAll(h+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ws := h + "/kirby_and_dashboard.code-workspace"
	if err := os.WriteFile(ws, []byte(`{"folders":[{"path":"proj/one"},{"path":"/elsewhere"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		h + "/my-repo/sub_dir": h + "/my-repo/sub_dir",
		h + "/a.b/c":           h + "/a.b/c",
		ws:                     h + "/proj/one", // a workspace file stands for its first folder
		h + "/gone/away":       "",
	} {
		if got := cursorFolder(cursorSlug(in)); got != want {
			t.Errorf("cursorFolder(%q) = %q, want %q", cursorSlug(in), got, want)
		}
	}
	for _, slug := range []string{"empty-window", "1773937271040"} {
		if got := cursorFolder(slug); got != "" {
			t.Errorf("%s = %q, want no folder", slug, got)
		}
	}
}

func TestParseCursorStamp(t *testing.T) {
	got := parseCursorStamp("<timestamp>Monday, Dec 14, 2026, 12:12 PM (UTC-6)</timestamp>\n<user_query>x</user_query>")
	if want := time.Date(2026, 12, 14, 18, 12, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := parseCursorStamp("<timestamp>Friday, Jul 17, 2026, 10:47 AM (UTC+5:30)</timestamp>"); !got.Equal(time.Date(2026, 7, 17, 5, 17, 0, 0, time.UTC)) {
		t.Errorf("half-hour zone: got %v", got.UTC())
	}
}
