package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func fixture() []Session {
	now := time.Now()
	mk := func(agent, title, first, cwd string, ago time.Duration, turns int) Session {
		return Session{Agent: agent, ID: title, Title: title, First: first, Last: first, Cwd: cwd,
			Turns: turns, Started: now.Add(-ago - time.Hour), Updated: now.Add(-ago)}
	}
	var ss []Session
	for i := range 14 {
		ss = append(ss, mk("claude", fmt.Sprintf("Session number %d", i), "prompt", "/repo", time.Duration(i)*20*time.Hour, i+1))
	}
	ss = append(ss, mk("pi", "Legacy Kafka load test", "load test the cluster", "/repo/sub", 400*time.Hour, 3))
	return ss
}

func drive(t *testing.T, w, h int, keys ...string) model {
	t.Helper()
	m := newModel(Context{WorkspaceLabel: "repo", WorkspaceCwd: "/repo"}, nil)
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: w, Height: h})
	tm, _ = tm.Update(loadedMsg{sessions: fixture(), live: map[string]pane{"Session number 1": {PaneID: "w1:p3"}}})
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		default:
			msg = tea.KeyPressMsg{Code: rune(k[0]), Text: k}
		}
		tm, _ = tm.Update(msg)
	}
	return tm.(model)
}

func screen(m model) string { return ansi.Strip(m.View().Content) }

func TestFilter(t *testing.T) {
	m := drive(t, 100, 30, "k", "a", "f", "k", "a")
	if len(m.shown) != 1 || m.shown[0].Title != "Legacy Kafka load test" {
		t.Fatalf("filter kafka: got %d sessions", len(m.shown))
	}
	m = drive(t, 100, 30, "k", "a", "f", "k", "a", "esc")
	if len(m.shown) != 15 {
		t.Fatalf("esc should clear the filter, got %d", len(m.shown))
	}
}

func TestScrollKeepsSelectionVisibleAndFits(t *testing.T) {
	for _, size := range [][2]int{{140, 36}, {90, 24}, {60, 14}} {
		for n := 0; n < 15; n++ {
			keys := make([]string, n)
			for i := range keys {
				keys[i] = "down"
			}
			m := drive(t, size[0], size[1], keys...)
			out := screen(m)
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			if len(lines) > size[1] {
				t.Fatalf("%v down×%d: %d lines > height %d", size, n, len(lines), size[1])
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Fatalf("%v: line wider than screen (%d): %q", size, w, l)
				}
			}
			if !strings.Contains(out, "▌ "+m.shown[m.sel].Title[:10]) {
				t.Fatalf("%v down×%d: selected row %q not visible:\n%s", size, n, m.shown[m.sel].Title, out)
			}
		}
	}
}

// go test -run Render -v prints the picker, for eyeballing layout changes.
func TestRender(t *testing.T) {
	if os.Getenv("SHOW") == "" {
		t.Skip("set SHOW=1")
	}
	fmt.Println(screen(drive(t, 140, 36, "down", "down", "down")))
	fmt.Println(screen(drive(t, 80, 22, "down")))
}
