package main

// Session discovery. Each agent already keeps its own transcripts on disk for
// its own retention period (Claude Code: cleanupPeriodDays, default 30). We
// never copy them: we index what is there, cache the summary per file, and
// resume through the agent's own CLI.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type Session struct {
	Agent   string    `json:"agent"` // claude | codex | pi
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Cwd     string    `json:"cwd"`
	Branch  string    `json:"branch,omitempty"`
	Title   string    `json:"title,omitempty"` // agent- or user-given name
	First   string    `json:"first,omitempty"` // first real prompt
	Last    string    `json:"last,omitempty"`  // latest prompt
	Turns   int       `json:"turns"`
	Started time.Time `json:"started"`
	Updated time.Time `json:"updated"`

	// Cursor editor chats: listed and searchable, but the CLI can't resume them.
	ReadOnly bool `json:"readonly,omitempty"`

	// Filled in for output only, never cached.
	Resume []string `json:"resume,omitempty"` // argv that reopens it, run in Cwd
	PID    int      `json:"pid,omitempty"`    // live process running it, if any
}

// Name is what the list shows: the session's title, else its first prompt.
func (s Session) Name() string {
	if s.Title != "" {
		return s.Title
	}
	if s.First != "" {
		return s.First
	}
	return "Untitled session"
}

// ResumeArgv reopens the session in its own working directory.
func (s Session) ResumeArgv() []string {
	if s.ReadOnly {
		return nil
	}
	switch s.Agent {
	case "claude":
		return []string{"claude", "--resume", s.ID}
	case "codex":
		return []string{"codex", "resume", s.ID}
	case "pi":
		return []string{"pi", "--session", s.Path}
	case "cursor":
		// `agent` is how the Herdr app starts Cursor; --workspace pins the folder.
		return []string{"agent", "--resume", s.ID, "--workspace", s.Cwd}
	}
	return nil
}

// ---- scope ------------------------------------------------------------------

// Scope decides which sessions belong to a space. A root matches its own
// directory and everything beneath it, except $HOME and "/", which only match
// exactly; otherwise a space opened in ~ would claim every session.
type Scope struct{ roots []string }

func (sc *Scope) Add(dir string) {
	if dir = filepath.Clean(dir); dir != "." && dir != "" {
		for _, r := range sc.roots {
			if r == dir {
				return
			}
		}
		sc.roots = append(sc.roots, dir)
	}
}

func deep(root string) bool {
	home, _ := os.UserHomeDir()
	return root != "/" && root != home
}

func (sc *Scope) Match(cwd string) bool {
	if sc == nil {
		return true
	}
	cwd = filepath.Clean(cwd)
	for _, r := range sc.roots {
		if cwd == r || (deep(r) && strings.HasPrefix(cwd, r+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

// ---- index ------------------------------------------------------------------

type cacheEntry struct {
	Size int64   `json:"size"`
	Mod  int64   `json:"mod"`
	S    Session `json:"s"`
	Skip bool    `json:"skip,omitempty"` // not a resumable interactive session
}

type Index struct {
	path  string
	mu    sync.Mutex
	files map[string]cacheEntry
	dirty bool
}

func OpenIndex(stateDir string) *Index {
	ix := &Index{path: filepath.Join(stateDir, "index.json"), files: map[string]cacheEntry{}}
	if b, err := os.ReadFile(ix.path); err == nil {
		_ = json.Unmarshal(b, &ix.files)
	}
	return ix
}

func (ix *Index) Save() {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if !ix.dirty {
		return
	}
	for p := range ix.files {
		if _, err := os.Stat(p); err != nil {
			delete(ix.files, p) // the agent pruned it
		}
	}
	b, _ := json.Marshal(ix.files)
	_ = os.MkdirAll(filepath.Dir(ix.path), 0o755)
	tmp := ix.path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, ix.path)
	}
}

type candidate struct {
	agent, path string
	info        os.FileInfo
	cursor      *cursorChat // Cursor CLI chats: the chat's meta.json
	slug        string      // Cursor editor chats: the transcript's project folder name
}

// Load returns sessions in scope (nil scope = everything), newest first.
func (ix *Index) Load(scope *Scope) []Session {
	var cands []candidate
	cands = append(cands, claudeFiles(scope)...)
	cands = append(cands, globFiles("codex", filepath.Join(home(), ".codex", "sessions", "*", "*", "*", "*.jsonl"))...)
	cands = append(cands, globFiles("pi", filepath.Join(piDir(), "sessions", "*", "*.jsonl"))...)
	cands = append(cands, cursorFiles(scope)...)
	cands = append(cands, cursorEditorFiles(scope)...)

	out := make([]Session, 0, len(cands))
	var outMu sync.Mutex
	work := make(chan candidate)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range work {
				e := ix.entry(c)
				if !e.Skip && scope.Match(e.S.Cwd) {
					outMu.Lock()
					out = append(out, e.S)
					outMu.Unlock()
				}
			}
		}()
	}
	for _, c := range cands {
		work <- c
	}
	close(work)
	wg.Wait()

	// Newest first; ties (files touched together) in a fixed order, so the
	// list doesn't reshuffle between opens.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Updated.Equal(b.Updated) {
			return a.Updated.After(b.Updated)
		}
		if a.Agent != b.Agent {
			return a.Agent < b.Agent
		}
		return a.ID < b.ID
	})
	return out
}

func (ix *Index) entry(c candidate) cacheEntry {
	size, mod := c.info.Size(), c.info.ModTime().UnixNano()
	if m := c.cursor; m != nil { // a rename only touches meta.json
		size += m.info.Size()
		mod = max(mod, m.info.ModTime().UnixNano())
	}
	ix.mu.Lock()
	e, ok := ix.files[c.path]
	ix.mu.Unlock()
	if ok && e.Size == size && e.Mod == mod {
		return e
	}
	var s Session
	var keep bool
	if f, err := os.Open(c.path); err == nil {
		r := bufio.NewReaderSize(f, 256<<10)
		switch c.agent {
		case "claude":
			s, keep = parseClaude(r)
		case "codex":
			s, keep = parseCodex(r)
		case "pi":
			s, keep = parsePi(r)
		case "cursor":
			s, keep = parseCursor(r)
			if c.cursor != nil {
				c.cursor.apply(&s)
			} else { // an editor chat: no meta.json, so the folder comes from the slug
				s.ID, s.ReadOnly = filepath.Base(filepath.Dir(c.path)), true
				s.Cwd = cursorFolder(c.slug)
			}
		}
		f.Close()
	}
	s.Agent, s.Path = c.agent, c.path
	if s.Updated.IsZero() || c.agent == "claude" { // Claude appends every event: mtime is last activity
		s.Updated = c.info.ModTime()
	}
	e = cacheEntry{Size: size, Mod: mod, S: s, Skip: !keep || s.ID == "" || s.Turns == 0}
	ix.mu.Lock()
	ix.files[c.path], ix.dirty = e, true
	ix.mu.Unlock()
	return e
}

// ---- file discovery ---------------------------------------------------------

func home() string { h, _ := os.UserHomeDir(); return h }

func piDir() string {
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), ".pi", "agent")
}

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), ".claude")
}

func globFiles(agent, pattern string) []candidate {
	paths, _ := filepath.Glob(pattern)
	out := make([]candidate, 0, len(paths))
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			out = append(out, candidate{agent: agent, path: p, info: fi})
		}
	}
	return out
}

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// Claude keeps one folder per cwd, named by replacing every non-alphanumeric
// character with '-'. For a scoped load we only open folders whose names can
// match a root, which keeps a 1 GB+ history cheap to browse. The encoding is
// lossy, so Scope.Match still checks each session's real cwd afterwards.
func claudeFiles(scope *Scope) []candidate {
	base := filepath.Join(claudeDir(), "projects")
	dirs, _ := os.ReadDir(base)
	var out []candidate
	for _, d := range dirs {
		if !d.IsDir() || !claudeDirInScope(d.Name(), scope) {
			continue
		}
		out = append(out, globFiles("claude", filepath.Join(base, d.Name(), "*.jsonl"))...)
	}
	return out
}

func claudeDirInScope(name string, scope *Scope) bool {
	if scope == nil {
		return true
	}
	for _, r := range scope.roots {
		enc := nonAlnum.ReplaceAllString(r, "-")
		if name == enc || (deep(r) && strings.HasPrefix(name, enc+"-")) {
			return true
		}
	}
	return false
}

// ---- parsers ----------------------------------------------------------------

func eachLine(r *bufio.Reader, fn func([]byte)) {
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			fn(line)
		}
		if err == io.EOF || err != nil {
			return
		}
	}
}

func ts(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func (s *Session) stamp(t time.Time) {
	if t.IsZero() {
		return
	}
	if s.Started.IsZero() || t.Before(s.Started) {
		s.Started = t
	}
	if t.After(s.Updated) {
		s.Updated = t
	}
}

func (s *Session) prompt(text string) {
	text = oneLine(text)
	if text == "" {
		return
	}
	if s.First == "" {
		s.First = text
	}
	s.Last = text
	s.Turns++
}

// oneLine collapses whitespace and caps length; prompts are previews only.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 400 {
		s = string(r[:400])
	}
	return s
}

// textOf flattens a message content field: a string, or an array of parts
// where only text parts count (tool results are not prompts).
func textOf(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var parts []struct {
		Type, Text string
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b []string
	for _, p := range parts {
		if p.Type == "text" || p.Type == "input_text" {
			b = append(b, p.Text)
		}
	}
	return strings.Join(b, " ")
}

// Harness noise that shows up as user messages but was not typed by the user.
func isNoise(t string) bool {
	t = strings.TrimSpace(t)
	for _, p := range []string{"<command-", "<local-command", "<system-reminder", "<task-notification", "<bash-",
		"<user-prompt-submit-hook", "Caveat:", "[Request interrupted",
		"<environment_context", "<user_instructions", "<permissions", "<INSTRUCTIONS", "# AGENTS.md", "<turn_aborted"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return t == ""
}

// Slash commands are recorded as <command-name>/foo</command-name>; keep them
// as a readable prompt so sessions driven by commands still get a name.
var slashCmd = regexp.MustCompile(`<command-name>(/[^<]+)</command-name>(?:[\s\S]*<command-args>([^<]*)</command-args>)?`)

var (
	kUser  = []byte(`"type":"user"`)
	kTitle = []byte(`"type":"custom-title"`)
	kAI    = []byte(`"type":"ai-title"`)
	kSum   = []byte(`"type":"summary"`)
)

func parseClaude(r *bufio.Reader) (s Session, ok bool) {
	var custom, ai, summary string
	eachLine(r, func(line []byte) {
		isUser := bytes.Contains(line, kUser)
		switch {
		case bytes.Contains(line, kTitle):
			var v struct{ CustomTitle string }
			if json.Unmarshal(line, &v) == nil && v.CustomTitle != "" {
				custom = v.CustomTitle
			}
			return
		case bytes.Contains(line, kAI):
			var v struct{ AiTitle string }
			if json.Unmarshal(line, &v) == nil && v.AiTitle != "" {
				ai = v.AiTitle
			}
			return
		case bytes.Contains(line, kSum) && !isUser:
			var v struct{ Summary string }
			if json.Unmarshal(line, &v) == nil && v.Summary != "" {
				summary = v.Summary
			}
			return
		case !isUser:
			return // only user lines carry what we need; skip decoding the rest
		}
		var v struct {
			Type, SessionId, Cwd, GitBranch, Timestamp string
			IsMeta, IsSidechain                        bool
			Message                                    struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(line, &v) != nil || v.IsSidechain {
			return
		}
		if v.SessionId != "" && s.ID == "" {
			s.ID = v.SessionId
		}
		if v.Cwd != "" && s.Cwd == "" {
			// The first cwd is the session's home: Claude files the transcript
			// under it and only resumes from there, even if the agent cd'd away.
			s.Cwd = v.Cwd
		}
		if v.GitBranch != "" && v.GitBranch != "HEAD" {
			s.Branch = v.GitBranch
		}
		s.stamp(ts(v.Timestamp))
		if v.Type != "user" || v.IsMeta || v.Message.Role != "user" {
			return
		}
		text := textOf(v.Message.Content)
		if m := slashCmd.FindStringSubmatch(text); m != nil {
			if strings.TrimSpace(m[2]) == "" {
				return // bare /model, /clear…: setup, not conversation
			}
			text = strings.TrimSpace(m[1] + " " + m[2])
		} else if isNoise(text) {
			return
		}
		s.prompt(text)
	})
	s.Title = firstNonEmpty(custom, ai, summary)
	return s, true
}

func parseCodex(r *bufio.Reader) (s Session, ok bool) {
	ok = true
	var sawUserEvent bool
	var fallback []string
	eachLine(r, func(line []byte) {
		var v struct {
			Timestamp string
			Type      string
			Payload   struct {
				Type, ID, Cwd, Source, Role, Message, ThreadName string
				Git                                              struct{ Branch string }
				Content                                          json.RawMessage
			}
		}
		if json.Unmarshal(line, &v) != nil {
			return
		}
		s.stamp(ts(v.Timestamp))
		p := v.Payload
		switch {
		case v.Type == "session_meta":
			s.ID, s.Cwd, s.Branch = p.ID, p.Cwd, p.Git.Branch
			if p.Source == "exec" { // one-shot `codex exec` runs aren't conversations
				ok = false
			}
		case v.Type == "event_msg" && p.Type == "user_message":
			if !isNoise(p.Message) {
				sawUserEvent = true
				s.prompt(p.Message)
			}
		case v.Type == "event_msg" && p.Type == "thread_name_updated" && p.ThreadName != "":
			s.Title = p.ThreadName
		case v.Type == "response_item" && p.Type == "message" && p.Role == "user":
			if t := textOf(p.Content); !isNoise(t) {
				fallback = append(fallback, t)
			}
		}
	})
	if !sawUserEvent { // older rollouts only have response items
		for _, t := range fallback {
			s.prompt(t)
		}
	}
	return s, ok
}

func parsePi(r *bufio.Reader) (s Session, ok bool) {
	eachLine(r, func(line []byte) {
		var v struct {
			Type, ID, Cwd, Timestamp, Name string
			Message                        struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(line, &v) != nil {
			return
		}
		s.stamp(ts(v.Timestamp))
		switch v.Type {
		case "session":
			s.ID, s.Cwd = v.ID, v.Cwd
		case "session_info":
			if v.Name != "" {
				s.Title = v.Name
			}
		case "message":
			if v.Message.Role == "user" {
				if t := textOf(v.Message.Content); !isNoise(t) {
					s.prompt(t)
				}
			}
		}
	})
	return s, true
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// RetentionDays reports how long Claude Code keeps transcripts, so the picker
// can say how far back history goes instead of implying it is forever.
func RetentionDays() int {
	for _, name := range []string{"settings.local.json", "settings.json"} {
		var v struct {
			CleanupPeriodDays *int `json:"cleanupPeriodDays"`
		}
		if b, err := os.ReadFile(filepath.Join(claudeDir(), name)); err == nil &&
			json.Unmarshal(b, &v) == nil && v.CleanupPeriodDays != nil {
			return *v.CleanupPeriodDays
		}
	}
	return 30
}
