package main

// Cursor Agent CLI. It keeps two stores, and only one is resumable:
//
//   - ~/.cursor/chats/<md5 of cwd>/<chat id>/{meta.json,store.db}: the CLI's
//     own chats. `agent ls` lists these and `agent --resume <id>` opens them.
//     meta.json has the real cwd, a title and created/updated times.
//   - ~/.cursor/projects/<slug>/agent-transcripts/<id>/<id>.jsonl: plain-text
//     transcripts, for the CLI's chats and also for the Cursor editor's.
//     Resuming an editor-only id opens a blank chat.
//
// So a CLI chat is listed from meta.json, and its prompts are read from the
// transcript with the same id. Chats without a transcript are skipped: there
// is nothing to show or count. Editor chats are listed read-only, with their
// folder decoded from the project folder's name.

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cursorChat struct {
	id   string
	info os.FileInfo // meta.json
	Meta struct {
		Cwd             string `json:"cwd"`
		Title           string `json:"title"`
		CreatedAtMs     int64  `json:"createdAtMs"`
		UpdatedAtMs     int64  `json:"updatedAtMs"`
		HasConversation bool   `json:"hasConversation"`
	}
}

func cursorDir() string { return filepath.Join(home(), ".cursor") }

// cursorSlug is the transcripts folder name for a workspace: every
// non-alphanumeric character becomes '-', without the leading one
// (/Users/me/app -> Users-me-app).
func cursorSlug(cwd string) string {
	return strings.TrimLeft(nonAlnum.ReplaceAllString(cwd, "-"), "-")
}

func cursorFiles(scope *Scope) []candidate {
	metas, _ := filepath.Glob(filepath.Join(cursorDir(), "chats", "*", "*", "meta.json"))
	var out []candidate
	for _, p := range metas {
		c := &cursorChat{id: filepath.Base(filepath.Dir(p))}
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &c.Meta) != nil || !c.Meta.HasConversation || c.Meta.Cwd == "" {
			continue
		}
		// The chat folders are hashed, so filter on the real cwd before
		// touching transcripts. There are only a few dozen meta files.
		if !scope.Match(c.Meta.Cwd) {
			continue
		}
		if c.info, err = os.Stat(p); err != nil {
			continue
		}
		t := filepath.Join(cursorDir(), "projects", cursorSlug(c.Meta.Cwd), "agent-transcripts", c.id, c.id+".jsonl")
		fi, err := os.Stat(t)
		if err != nil { // folder renamed or slug rule changed: find it by id
			found, _ := filepath.Glob(filepath.Join(cursorDir(), "projects", "*", "agent-transcripts", c.id, c.id+".jsonl"))
			if len(found) == 0 {
				continue
			}
			t = found[0]
			if fi, err = os.Stat(t); err != nil {
				continue
			}
		}
		out = append(out, candidate{agent: "cursor", path: t, info: fi, cursor: c})
	}
	return out
}

// apply fills in what only meta.json knows. Its title is the one Cursor shows
// in `agent ls`, like Claude's AI title; the first prompt stays in First.
func (c *cursorChat) apply(s *Session) {
	s.ID, s.Cwd, s.Title = c.id, c.Meta.Cwd, strings.TrimSpace(c.Meta.Title)
	if c.Meta.CreatedAtMs > 0 {
		s.Started = time.UnixMilli(c.Meta.CreatedAtMs)
	}
	if c.Meta.UpdatedAtMs > 0 {
		s.Updated = time.UnixMilli(c.Meta.UpdatedAtMs)
	}
}

// cursorEditorFiles lists transcripts that aren't the CLI's own chats: the
// Cursor editor's. They have no cwd, so scoping uses the project folder name,
// as claudeDirInScope does for Claude, and Load checks the decoded folder.
func cursorEditorFiles(scope *Scope) []candidate {
	cli := map[string]bool{}
	ids, _ := filepath.Glob(filepath.Join(cursorDir(), "chats", "*", "*"))
	for _, p := range ids {
		cli[filepath.Base(p)] = true
	}
	dirs, _ := os.ReadDir(filepath.Join(cursorDir(), "projects"))
	var out []candidate
	for _, d := range dirs {
		if !d.IsDir() || !cursorSlugInScope(d.Name(), scope) {
			continue
		}
		ts, _ := filepath.Glob(filepath.Join(cursorDir(), "projects", d.Name(), "agent-transcripts", "*", "*.jsonl"))
		for _, t := range ts {
			id := filepath.Base(filepath.Dir(t))
			if cli[id] || filepath.Base(t) != id+".jsonl" { // CLI chat, or a subagent's
				continue
			}
			if fi, err := os.Stat(t); err == nil {
				out = append(out, candidate{agent: "cursor", path: t, info: fi, slug: d.Name()})
			}
		}
	}
	return out
}

func cursorSlugInScope(name string, scope *Scope) bool {
	if scope == nil {
		return true
	}
	for _, r := range scope.roots {
		enc := cursorSlug(r)
		if name == enc || (deep(r) && strings.HasPrefix(name, enc+"-")) {
			return true
		}
	}
	return false
}

var slugFolders sync.Map // slug -> folder, per run: many chats share a slug

// cursorFolder decodes a project folder name back to the folder it came from.
// The name replaced every non-alphanumeric character with '-', so each '-'
// is tried as '/', '-', '.', '_' or ' ' against what exists on disk. A
// multi-root workspace file (.code-workspace, workspace.json) stands for its
// first folder. Windows with no folder ("empty-window", a bare number) and
// folders that are gone give "".
func cursorFolder(slug string) string {
	if v, ok := slugFolders.Load(slug); ok {
		return v.(string)
	}
	p := resolveSlug("/", strings.Split(slug, "-"))
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		p = workspaceFolder(p)
	}
	slugFolders.Store(slug, p)
	return p
}

func resolveSlug(base string, parts []string) string {
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	// The next path component is parts[0..j] joined by some mix of separators.
	var comps []string
	var grow func(comp string, j int)
	grow = func(comp string, j int) {
		comps = append(comps, comp)
		if j+1 < len(parts) && len(comps) < 4096 {
			for _, sep := range []string{"-", ".", "_", " "} {
				grow(comp+sep+parts[j+1], j+1)
			}
		}
	}
	grow(parts[0], 0)
	for _, comp := range comps {
		used := len(strings.FieldsFunc(comp, func(r rune) bool { return strings.ContainsRune("-._ ", r) }))
		p := filepath.Join(base, comp)
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if used == len(parts) {
			return p
		}
		if fi.IsDir() {
			if r := resolveSlug(p, parts[used:]); r != "" {
				return r
			}
		}
	}
	return ""
}

// workspaceFolder is the first folder a multi-root workspace file lists, or
// the folder the file is in.
func workspaceFolder(file string) string {
	var w struct {
		Folders []struct{ Path, URI string }
	}
	if b, err := os.ReadFile(file); err == nil && json.Unmarshal(b, &w) == nil {
		for _, f := range w.Folders {
			p := f.Path
			if p == "" {
				p = strings.TrimPrefix(f.URI, "file://")
			}
			if p == "" {
				continue
			}
			if !filepath.IsAbs(p) {
				p = filepath.Join(filepath.Dir(file), p)
			}
			return filepath.Clean(p)
		}
	}
	return filepath.Dir(file)
}

var userQuery = regexp.MustCompile(`(?s)<user_query>(.*?)</user_query>`)

// <timestamp>Monday, Dec 14, 2026, 12:12 PM (UTC-6)</timestamp>
var cursorStamp = regexp.MustCompile(`<timestamp>\w+, (\w+ \d+, \d+, \d+:\d+ [AP]M) \(UTC([+-]\d+)?(?::(\d+))?\)</timestamp>`)

func parseCursorStamp(text string) time.Time {
	m := cursorStamp.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}
	}
	h, _ := strconv.Atoi(m[2])
	min, _ := strconv.Atoi(m[3])
	off := h*3600 + min*60
	if h < 0 {
		off = h*3600 - min*60
	}
	t, err := time.ParseInLocation("Jan 2, 2006, 3:04 PM", m[1], time.FixedZone("", off))
	if err != nil {
		return time.Time{}
	}
	return t
}

// Messages Cursor writes into the user's turn itself, after a background task
// or subagent finishes. They aren't prompts, like Claude's <task-notification>.
var cursorNotices = []string{
	"Perform any necessary follow-up actions in response to the subagent completion",
	"Briefly inform the user about the task result and perform any follow-up actions",
	"The beginning of the above subagent result is already visible to the user",
	"The above subagent result is already visible to the user",
}

// parseCursor reads a transcript: {"role","message":{"content":[parts]}} per
// line, with no timestamps or cwd (those come from meta.json). A user message
// wraps what was typed in <user_query>, next to <timestamp> and context blocks;
// messages without one (MCP catalogs, git status) are context, not prompts.
func parseCursor(r *bufio.Reader) (s Session, ok bool) {
	eachLine(r, func(line []byte) {
		var v struct {
			Role    string
			Message struct{ Content json.RawMessage }
		}
		if json.Unmarshal(line, &v) != nil || v.Role != "user" {
			return
		}
		raw := textOf(v.Message.Content)
		m := userQuery.FindStringSubmatch(raw)
		if m == nil {
			return
		}
		if s.Started.IsZero() { // editor chats have no meta.json; CLI chats' is used instead
			s.Started = parseCursorStamp(raw)
		}
		text := strings.TrimSpace(m[1])
		for _, n := range cursorNotices {
			if strings.HasPrefix(text, n) {
				return
			}
		}
		s.prompt(text)
	})
	return s, true
}

// cursorLive maps chat ids to the given processes running them. A running
// Cursor CLI keeps its chat's store.db open, so lsof names the chat. Only the
// pids passed in are checked (Cursor processes in Herdr terminals), which keeps
// this fast and leaves Cursor's background workers out.
func cursorLive(pids []int) map[string]int {
	live := map[string]int{}
	if len(pids) == 0 {
		return live
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out, _ := exec.Command("lsof", "-a", "-p", strings.Join(list, ","), "-Fpn").Output()
	chats := filepath.Join(cursorDir(), "chats") + "/"
	pid := 0
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(l, "p"):
			pid, _ = strconv.Atoi(l[1:])
		case strings.HasPrefix(l, "n"+chats) && strings.HasSuffix(l, "/store.db"):
			// n~/.cursor/chats/<hash>/<chat id>/store.db
			live[filepath.Base(filepath.Dir(l))] = pid
		}
	}
	return live
}
