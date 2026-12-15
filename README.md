# Sessions for Herdr

A space in Herdr shows the agents running in it now. Once a pane closes, its
conversation drops out of view, even though the agent still has it on disk.

**Sessions** lists every agent conversation a space has had, for as long as
the agent keeps it. You can search them, resume one in a new tab or a split,
or jump to the pane where it is already open.

```
  Sessions  ·  cockpit                                    This space   All spaces

    Filter by title, prompt, branch or folder

  TODAY                                              │  Legacy Kafka load test
  ▌ Legacy Kafka load test        ● live · claude · 2m│
      ~/cockpit/migrate-to-warpstream  ·  9 prompts   │  ● Open in “Kafka load”. Enter jumps there.
    Migration swimlanes FigJam board    claude · 47m  │
      ~/cockpit/migrate-to-warpstream  ·  13 prompts  │  Agent   claude
                                                      │  Folder  ~/cockpit/migrate-to-warpstream
  YESTERDAY                                          │  Started Tue Dec 15, 11:39
    Production-deploy-monitoring       claude · 12:29 │  Prompts 9
      2 prompts                                       │
                                                      │  FIRST PROMPT
                                                      │  │ i got the go ahead to start load-testing…

  ↵ jump to it   ctrl+s split   tab all spaces   esc close     20 sessions · Claude keeps 30d
```

## How it works

- **No copies.** Claude Code, Codex and Pi each store their transcripts on
  disk. Sessions reads those stores and keeps a small summary cache in the
  plugin's state directory. Retention is up to each agent. Claude Code, for
  example, keeps 30 days by default (`cleanupPeriodDays`), and the footer
  shows the value you have set.
- **What counts as this space.** A session belongs to a space if it started
  in one of these folders, or in a folder beneath one:
  - the folder the space was opened on,
  - any folder one of the space's panes is in,
  - any git worktree of those repos.

  A space opened on `~` only includes sessions started in `~` itself.
  Otherwise it would claim every session on the machine.
- **Resume runs in the session's own folder.** Claude only resumes from the
  folder a session started in, so that folder is used even if the agent later
  `cd`'d somewhere else. Herdr's agent integration then recognises the resumed
  agent as usual.
- **Open sessions are not resumed twice.** If a session is already running in
  a pane, it is marked `● live` and Enter focuses that pane.

## Keys

| Key | Action |
| --- | --- |
| type | Filter by title, prompts, branch, folder or agent (every word must match) |
| `↑` `↓` / `ctrl+p` `ctrl+n` | Move. `pgup` `pgdown` `home` `end` work too |
| `enter` | Resume in a new tab in this space, or jump to the pane if it's open |
| `ctrl+s` | Resume in a split to the right of the current pane |
| `tab` | Switch between this space and all spaces |
| `esc` | Clear the filter, then close |
| mouse | Scroll with the wheel. Click to select, click again to open |

## Install

Needs Go 1.26+ to build.

```bash
herdr plugin install varunkvv/herdr-sessions
```

Then bind a key in `~/.config/herdr/config.toml`:

```toml
[[keys.command]]
key = "prefix+shift+h"
type = "plugin_action"
command = "varunkvv.sessions.open"
description = "sessions"
```

You can also run the **Sessions: browse this space** action from Herdr.

### Develop

```bash
go build -o bin/herdr-sessions . && herdr plugin link "$PWD"
go test ./...
bin/herdr-sessions list [--all]   # print the index as JSON
```

## Supported agents

| Agent | Store | Title | Resume |
| --- | --- | --- | --- |
| Claude Code | `~/.claude/projects` | `/rename` name, else the AI title | `claude --resume <id>` |
| Codex | `~/.codex/sessions` (interactive only, not `codex exec`) | Thread name | `codex resume <id>` |
| Pi | `~/.pi/agent/sessions` | Session name | `pi --session <file>` |

Sessions without a title use their first prompt.
