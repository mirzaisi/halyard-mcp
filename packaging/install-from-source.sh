#!/bin/sh
# Builds Halyard from this source folder on macOS or Linux and sets it up. No administrator rights.
#
#   git clone https://github.com/mirzaisi/halyard-mcp
#   sh halyard-mcp/packaging/install-from-source.sh
#
# What it does, in this order, and nothing else:
#   1. Checks that Go is installed (and, on Linux, warns when WebKitGTK for the window is missing).
#   2. Builds halyard-daemon, halyard-mcp and the halyard window into ~/Halyard/bin. Running it again
#      builds over them; the data folder (~/Halyard/data, your archive) is never touched.
#   3. Adds Halyard to the AI apps it finds (halyard setup --register-detected). Each app's settings
#      file is backed up first, and the other entries in it stay as they are.
#   4. Opens the Halyard window, where you read the risk note, scan the code and choose chats.
#
# Options, as environment variables:
#   HALYARD_INSTALL_DIR=<dir>   another place than ~/Halyard
#   HALYARD_APPS=<id,id>        only these AI apps (claude-desktop, claude-code, cursor, copilot, codex,
#                               antigravity, gemini-cli, zed); "none" for none
#   HALYARD_NO_OPEN=1           do not open the window at the end
# Untested on a Mac and on a Linux desktop so far; see docs/INSTALL.md.
set -eu

say() { printf 'Halyard: %s\n' "$*"; }

cd "$(dirname "$0")/.."
dir=${HALYARD_INSTALL_DIR:-$HOME/Halyard}
want=$(sed -n 's/^go //p' go.mod)

# 1. What the build needs.
if ! command -v go >/dev/null 2>&1; then
	say "Go is not installed. Get Go $want or newer from https://go.dev/dl/ and run this again."
	exit 1
fi
if [ "$(uname -s)" = Linux ] && ! { ldconfig -p 2>/dev/null || /sbin/ldconfig -p 2>/dev/null; } | grep -q 'libwebkit2gtk-4\.[01]'; then
	say "WebKitGTK was not found. The window needs it (for example: sudo apt install libwebkit2gtk-4.1-0)."
fi

# 2. Build. No C compiler is needed.
say "building into $dir/bin with $(go version | cut -d' ' -f3) (a few minutes the first time)"
mkdir -p "$dir/bin"
export CGO_ENABLED=0
go build -trimpath -o "$dir/bin/" ./cmd/halyard-daemon ./cmd/halyard-mcp
go build -trimpath -tags production,purego -o "$dir/bin/halyard" ./app/window
say "built halyard, halyard-daemon and halyard-mcp in $dir/bin"

# 3. The AI apps.
apps=${HALYARD_APPS:-}
set -- setup
if [ -z "$apps" ]; then
	set -- "$@" --register-detected
elif [ "$apps" != none ]; then
	for id in $(printf '%s' "$apps" | tr ',' ' '); do set -- "$@" --register "$id"; done
fi
"$dir/bin/halyard" "$@" || say "some AI apps were not set up; see above"

# 4. The window.
if [ "${HALYARD_NO_OPEN:-}" != 1 ]; then
	say "opening the Halyard window"
	nohup "$dir/bin/halyard" >/dev/null 2>&1 &
fi
echo
say "what only you can do now, in the Halyard window:"
echo "  1. Read the risk note and agree to it."
echo "  2. On your phone: WhatsApp > the three-dot menu (Android) or Settings (iPhone) > Linked devices > Link a device, and scan the code."
echo "  3. Choose the chats your AI may read."
echo "  4. Close and reopen the AI apps Halyard was added to (in Claude Code, a new session is enough)."
echo "If Halyard was already running, the update takes effect after its background program restarts (sign out and in)."
