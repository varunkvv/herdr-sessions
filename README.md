# Sessions for Herdr

A mod for the [Herdr](https://herdr.dev) desktop app. In Herdr, a space shows the
agents running in it now; once a tab closes, its conversation drops out of view,
even though the agent still has it on disk.

**Sessions** lists every agent conversation a space has had, for as long as the
agent keeps it. Search them, resume one in a new tab or beside the pane you're
in, or jump to the one that's already open.

```
 Sessions · herdr-mods                               [ This space | All spaces ]   Esc
 ┌──────────────────────────────────────────────────────────────────────────────┐
 │ ⌕  Filter by title, prompt, branch or folder…                                │
 └──────────────────────────────────────────────────────────────────────────────┘
 TODAY                                               │ ▣ Legacy Kafka load test
 ▣ Legacy Kafka load test                  16m ago   │ ● Open right now. Enter takes you to it.
   ~/cockpit/migrate-to-warpstream · 19 prompts • open│
 ▣ Migration swimlanes FigJam board        3m ago    │ Agent    Claude Code
   ~/cockpit/migrate-to-warpstream · 13 prompts      │ Folder   ~/cockpit/migrate-to-warpstream
 THIS WEEK                                           │ Started  Tue Dec 15, 11:39
 ▣ Page review handoff                     Thu 10:20 │ FIRST PROMPT
   ~/cockpit/cdi-prod-debug · 2 prompts              │ │ i got the go ahead to start load-testing…
 ↵ go to it   ⌘↵ beside this pane   ⇥ all spaces           5 sessions · Claude keeps 30 days
```

## Install

You need the Herdr desktop app on macOS or Linux, and Go 1.26 or newer to
build the helper that reads agent transcripts.

```sh
git clone https://github.com/varunkvv/herdr-sessions
cd herdr-sessions
./install.sh
```

`install.sh` builds the helper, copies the mod into `~/.config/herdr-app/mods/sessions`
and has the app check it. Run it again to update.

Open it from the command palette (**Sessions: this space's history**), or add
shortcuts to `~/.config/herdr-app/keys.json` (see [`keys.json`](keys.json)): ⌘Y
opens Sessions, and Ctrl+S inside it resumes the picked session beside your pane.

```json
"global":       { "cmd-y": "mod.open:sessions" },
"mod:sessions": { "ctrl-s": "sessions.split" }
```

Or ask the agent in your Herdr window: *"add the Herdr mod at
github.com/varunkvv/herdr-sessions"*.

To remove it: `rm -rf ~/.config/herdr-app/mods/sessions ~/Library/Caches/herdr-sessions`
(on Linux, `~/.cache/herdr-sessions`), and drop the shortcut from `keys.json`.

## Use

| Key | What it does |
| --- | --- |
| type | Filter by title, prompts, branch, folder or agent. Every word must match |
| ↑ ↓, ctrl+p ctrl+n, page up/down | Pick a session |
| Enter | Resume it in a new tab, in its own folder. If it's already open, go to it |
| Cmd+Enter or Ctrl+S | Resume it beside the focused pane |
| Tab | Switch between this space and all spaces |
| Esc | Clear the filter, then close |

Click a row to pick it, click again (or double-click) to open it.

## How it works

- **No copies.** Claude Code, Codex, Pi and Cursor store their transcripts on disk. The
  helper (`indexer/`, installed as `bin/herdr-sessions`) reads those stores and
  keeps a small summary cache, so only changed files are read again. History
  goes back as far as each agent keeps it. Claude Code keeps 30 days by default
  (`cleanupPeriodDays`), and the footer shows your setting.
- **What counts as this space.** A session belongs to a space if it started in
  a folder the space's terminals are in now (the same folders the app names the
  space after), or beneath one, or in another git worktree of the same repo.
  Where the space was first made, or where a shell started before you `cd`'d
  away, doesn't count.
  A space at `~` only includes sessions started in `~` itself; otherwise it
  would claim every session. In All spaces, each session shows the space working
  closest to its folder, and Enter resumes it there (or in a new space).
- **Resume runs where the session started.** Claude only resumes from the folder
  a session started in, so that folder is used even if the agent later `cd`'d
  elsewhere.
- **Open sessions aren't resumed twice.** Claude Code records which process runs
  which session (`~/.claude/sessions/<pid>.json`), and a running Cursor CLI keeps
  its chat's `store.db` open (checked with `lsof`, only for Cursor processes in
  Herdr terminals). The mod matches that to the terminal running the process,
  marks the row *open*, and Enter goes to it. Codex and Pi sessions are marked
  open only when they were started with their session in the command line, as
  Sessions starts them.

| Agent | Store | Title | Resumed with |
| --- | --- | --- | --- |
| Claude Code | `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR`) | `/rename` name, else its AI title | `claude --resume <id>` |
| Codex | `~/.codex/sessions` (interactive sessions, not `codex exec`) | Thread name | `codex resume <id>` |
| Pi | `~/.pi/agent/sessions` | Session name | `pi --session <file>` |
| Cursor (CLI) | `~/.cursor/chats/*/<id>/meta.json`, prompts from `~/.cursor/projects/*/agent-transcripts/<id>/` | Chat title, as in `agent ls` | `agent --resume <id> --workspace <folder>` |

Cursor keeps transcripts for its editor chats too. They're listed read-only:
you can find and read them, but the CLI can't resume them (it opens a blank
chat), so Enter explains that instead. Their folder is decoded from the
transcript's project folder name; a multi-root workspace stands for its first
folder, and chats from a window with no folder (or a workspace that's gone)
appear under All spaces only.

Sessions without a title use their first prompt. Spaces on other machines
aren't supported yet.

## Develop

```sh
go test ./...                                # the indexer
go run ./indexer list --root "$PWD"          # what a space here would show, as JSON
./install.sh                                 # copy into the app; it reloads the mod
herdr-app shot shot.png                      # screenshot the window
```
