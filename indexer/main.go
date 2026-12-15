// herdr-sessions indexes the transcripts coding agents keep on disk and prints
// them as JSON for the Sessions mod in the Herdr app.
//
//	herdr-sessions list --root DIR [--root DIR...]   sessions that started in those folders
//	herdr-sessions list --all                        every session
//	  --live-pid PID                                 a Cursor process in a Herdr terminal (repeatable)
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type output struct {
	Retention int       `json:"retention"` // days Claude Code keeps transcripts
	Sessions  []Session `json:"sessions"`
}

func main() {
	if len(os.Args) < 2 || os.Args[1] != "list" {
		fmt.Fprintln(os.Stderr, "usage: herdr-sessions list (--root DIR ... | --all) [--state DIR]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	var roots []string
	fs.Func("root", "a folder of the space (repeatable)", func(s string) error { roots = append(roots, s); return nil })
	var pids []int
	fs.Func("live-pid", "a Cursor process to match to its chat (repeatable)", func(s string) error {
		n, err := strconv.Atoi(s)
		pids = append(pids, n)
		return err
	})
	all := fs.Bool("all", false, "every session, whatever folder it started in")
	state := fs.String("state", defaultStateDir(), "where to keep the summary cache")
	_ = fs.Parse(os.Args[2:])

	var scope *Scope
	if !*all {
		scope = &Scope{}
		for _, r := range roots {
			scope.Add(r)
			if deep(r) {
				for _, wt := range worktrees(r) {
					scope.Add(wt)
				}
			}
		}
	}

	ix := OpenIndex(*state)
	ss := ix.Load(scope)
	ix.Save()

	live := claudeLive()
	cursor := cursorLive(pids)
	for i := range ss {
		ss[i].Resume = ss[i].ResumeArgv()
		switch ss[i].Agent {
		case "claude":
			ss[i].PID = live[ss[i].ID]
		case "cursor":
			ss[i].PID = cursor[ss[i].ID]
		}
	}
	if ss == nil {
		ss = []Session{}
	}
	_ = json.NewEncoder(os.Stdout).Encode(output{Retention: RetentionDays(), Sessions: ss})
}

func defaultStateDir() string {
	d, _ := os.UserCacheDir()
	return filepath.Join(d, "herdr-sessions")
}

// worktrees lists every checkout of the git repo that contains dir, so a
// space on a repo also shows sessions from its other worktrees.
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

// claudeLive maps session ids to the pid of the Claude Code process running
// them now. Claude writes ~/.claude/sessions/<pid>.json for each live process;
// the mod matches that pid to a terminal's foreground process.
func claudeLive() map[string]int {
	live := map[string]int{}
	files, _ := filepath.Glob(filepath.Join(claudeDir(), "sessions", "*.json"))
	for _, f := range files {
		var v struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
		}
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &v) != nil || v.PID <= 0 || v.SessionID == "" {
			continue
		}
		if err := syscall.Kill(v.PID, 0); err == nil || errors.Is(err, syscall.EPERM) {
			live[v.SessionID] = v.PID
		}
	}
	return live
}
