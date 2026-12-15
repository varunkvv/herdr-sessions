package main

import (
	"bufio"
	"strings"
	"testing"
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

func TestResumeMissingFolder(t *testing.T) {
	err := Resume(Context{}, Session{Agent: "claude", ID: "x", Cwd: "/definitely/not/here"}, false)
	if err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v", err)
	}
}
