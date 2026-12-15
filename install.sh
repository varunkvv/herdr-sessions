#!/bin/sh
# Install (or update) the Sessions mod in the Herdr desktop app.
# Builds the helper that reads agent transcripts, copies the mod into the app's
# mods folder, then has the app check it. Safe to run again.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
app="${HERDR_APP_HOME:-$HOME/.config/herdr-app}"
dest="$app/mods/sessions"

if ! command -v go >/dev/null 2>&1; then
  echo "Sessions needs Go 1.26 or newer to build its helper: https://go.dev/dl/" >&2
  exit 1
fi
if [ ! -d "$app" ]; then
  echo "No Herdr app home at $app. Open the Herdr app once first." >&2
  exit 1
fi

# Helper first, so the app never loads a mod whose helper is missing.
mkdir -p "$dest/bin"
(cd "$here" && go build -trimpath -o "$dest/bin/herdr-sessions.tmp" ./indexer)
mv -f "$dest/bin/herdr-sessions.tmp" "$dest/bin/herdr-sessions"
cp -R "$here/mods/sessions/." "$dest/"

herdr-app check "$dest" >/dev/null
echo "Installed Sessions in $dest"

if ! grep -q 'mod.open:sessions' "$app/keys.json" 2>/dev/null; then
  cat <<'EOF'

Open it from the command palette (Sessions: this space's history), or add
these to ~/.config/herdr-app/keys.json (the second makes Ctrl+S split, like
Cmd+Enter, while Sessions is open):

    "global":       { "cmd-y": "mod.open:sessions" },
    "mod:sessions": { "ctrl-s": "sessions.split" }
EOF
fi
