package main

// Everything that talks to Herdr goes through its CLI ($HERDR_BIN_PATH), the
// supported plugin API.

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Context struct {
	WorkspaceID    string `json:"workspace_id"`
	WorkspaceLabel string `json:"workspace_label"`
	WorkspaceCwd   string `json:"workspace_cwd"`
	PaneID         string `json:"focused_pane_id"`
	PaneCwd        string `json:"focused_pane_cwd"`
}

func LoadContext() Context {
	var c Context
	_ = json.Unmarshal([]byte(os.Getenv("HERDR_PLUGIN_CONTEXT_JSON")), &c)
	if c.WorkspaceID == "" {
		c.WorkspaceID = os.Getenv("HERDR_WORKSPACE_ID")
	}
	if c.WorkspaceCwd == "" { // run by hand, outside a plugin invocation
		c.WorkspaceCwd, _ = os.Getwd()
	}
	if c.WorkspaceLabel == "" {
		c.WorkspaceLabel = filepath.Base(c.WorkspaceCwd)
	}
	return c
}

func herdr(args ...string) ([]byte, error) {
	bin := os.Getenv("HERDR_BIN_PATH")
	if bin == "" {
		bin = "herdr"
	}
	out, err := exec.Command(bin, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			var e struct{ Error struct{ Message string } }
			if json.Unmarshal(ee.Stderr, &e) == nil && e.Error.Message != "" {
				return nil, errors.New(e.Error.Message)
			}
		}
	}
	return out, err
}

type pane struct {
	PaneID       string `json:"pane_id"`
	TabID        string `json:"tab_id"`
	WorkspaceID  string `json:"workspace_id"`
	Cwd          string `json:"cwd"`
	Agent        string `json:"agent"`
	AgentStatus  string `json:"agent_status"`
	AgentSession *struct {
		Value string `json:"value"`
	} `json:"agent_session"`
	TabLabel string `json:"-"`
}

func panes(workspace string) []pane {
	args := []string{"pane", "list"}
	if workspace != "" {
		args = append(args, "--workspace", workspace)
	}
	out, err := herdr(args...)
	if err != nil {
		return nil
	}
	var r struct{ Result struct{ Panes []pane } }
	_ = json.Unmarshal(out, &r)
	return r.Result.Panes
}

// SpaceScope is the set of folders that make up a space: the folder the space
// was opened on, every folder its panes are in, and every git worktree of the
// repos among them, so a branch checked out elsewhere still counts.
func SpaceScope(c Context) *Scope {
	sc := &Scope{}
	dirs := []string{c.WorkspaceCwd}
	for _, p := range panes(c.WorkspaceID) {
		dirs = append(dirs, p.Cwd)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		sc.Add(d)
		if deep(d) {
			for _, wt := range worktrees(d) {
				sc.Add(wt)
			}
		}
	}
	return sc
}

func worktrees(dir string) []string {
	out, err := exec.Command("git", "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil
	}
	var wts []string
	for _, l := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok && deep(p) {
			wts = append(wts, p)
		}
	}
	return wts
}

// LivePanes maps agent session ids and paths to the pane running them now.
func LivePanes() map[string]pane {
	live := map[string]pane{}
	for _, p := range panes("") {
		if p.AgentSession != nil && p.AgentSession.Value != "" {
			live[p.AgentSession.Value] = p
		}
	}
	if len(live) > 0 {
		labels := tabLabels()
		for k, p := range live {
			p.TabLabel = labels[p.TabID]
			live[k] = p
		}
	}
	return live
}

func tabLabels() map[string]string {
	out, err := herdr("tab", "list")
	if err != nil {
		return nil
	}
	var r struct {
		Result struct {
			Tabs []struct {
				TabID string `json:"tab_id"`
				Label string `json:"label"`
			} `json:"tabs"`
		}
	}
	_ = json.Unmarshal(out, &r)
	m := map[string]string{}
	for _, t := range r.Result.Tabs {
		m[t.TabID] = t.Label
	}
	return m
}

func (s Session) LiveIn(live map[string]pane) (pane, bool) {
	if p, ok := live[s.ID]; ok {
		return p, true
	}
	p, ok := live[s.Path]
	return p, ok
}

// Focus jumps to the pane already running a session.
func Focus(p pane) error {
	_, err := herdr("agent", "focus", p.PaneID)
	return err
}

// Resume reopens a session in its own folder: in a new tab of this space, or
// in a split beside the pane the picker was opened from.
func Resume(c Context, s Session, split bool) error {
	if fi, err := os.Stat(s.Cwd); err != nil || !fi.IsDir() {
		return errors.New("its folder no longer exists: " + tilde(s.Cwd))
	}
	var out []byte
	var err error
	if split && c.PaneID != "" {
		out, err = herdr("pane", "split", c.PaneID, "--direction", "right", "--cwd", s.Cwd, "--focus")
	} else {
		args := []string{"tab", "create", "--cwd", s.Cwd, "--label", label(s), "--focus"}
		if c.WorkspaceID != "" {
			args = append(args, "--workspace", c.WorkspaceID)
		}
		out, err = herdr(args...)
	}
	if err != nil {
		return err
	}
	var r struct {
		Result struct {
			Pane struct {
				PaneID string `json:"pane_id"`
			}
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		}
	}
	_ = json.Unmarshal(out, &r)
	id := r.Result.Pane.PaneID
	if id == "" {
		id = r.Result.RootPane.PaneID
	}
	if id == "" {
		return errors.New("herdr did not return a pane")
	}
	_, err = herdr(append([]string{"pane", "run", id}, shellQuote(s.ResumeArgv())...)...)
	return err
}

func label(s Session) string {
	r := []rune(s.Name())
	if len(r) > 28 {
		return strings.TrimSpace(string(r[:27])) + "…"
	}
	return string(r)
}

func shellQuote(argv []string) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if strings.ContainsAny(a, " '\"$`\\!*?[]{}()<>|&;#~") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return out
}

func tilde(p string) string {
	if h := home(); h != "" && (p == h || strings.HasPrefix(p, h+"/")) {
		return "~" + p[len(h):]
	}
	return p
}
