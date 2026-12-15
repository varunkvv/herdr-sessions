// herdr-sessions: browse and resume every agent session a Herdr space has had.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
)

func stateDir() string {
	if d := os.Getenv("HERDR_PLUGIN_STATE_DIR"); d != "" {
		return d
	}
	d, _ := os.UserCacheDir()
	return filepath.Join(d, "herdr-sessions")
}

func main() {
	ctx := LoadContext()
	ix := OpenIndex(stateDir())

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "list": // debugging and scripting: `herdr-sessions list [--all]`
			var scope *Scope
			if len(os.Args) < 3 || os.Args[2] != "--all" {
				scope = SpaceScope(ctx)
			}
			ss := ix.Load(scope)
			ix.Save()
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(ss)
			return
		case "warm": // startup hook: index everything so the first open is instant
			ix.Load(nil)
			ix.Save()
			return
		default:
			fmt.Fprintln(os.Stderr, "usage: herdr-sessions [list [--all] | warm]")
			os.Exit(2)
		}
	}

	if _, err := tea.NewProgram(newModel(ctx, ix)).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
