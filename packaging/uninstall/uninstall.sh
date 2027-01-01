#!/bin/sh
# Removes Halyard from this account on macOS or Linux (archive or package
# install). It NEVER deletes the archive: that is a separate step in the
# app ("Delete archive"), which asks you to type a confirmation.
#
#   uninstall.sh [folder with the programs]
#
# Without a folder it finds the app in PATH and leaves program files to
# the package manager that installed them.
set -eu

bindir=${1:-}
find_prog() {
	if [ -n "$bindir" ] && [ -x "$bindir/$1" ]; then
		echo "$bindir/$1"
	elif command -v "$1" >/dev/null 2>&1; then
		command -v "$1"
	fi
}

# 1. Let Halyard remove its own entries from AI apps and turn off start at
#    login (it backs up each AI app's settings first).
app=$(find_prog halyard)
if [ -n "$app" ]; then
	"$app" uninstall || echo "Halyard could not finish its own clean-up; continuing." >&2
else
	# Fallback without the app: turn off start at login by hand.
	case "$(uname -s)" in
		Darwin)
			launchctl bootout "gui/$(id -u)/halyard.daemon" 2>/dev/null || true
			rm -f "$HOME/Library/LaunchAgents/halyard.daemon.plist"
			;;
		Linux)
			systemctl --user disable --now halyard-daemon.service 2>/dev/null || true
			rm -f "${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/halyard-daemon.service"
			systemctl --user daemon-reload 2>/dev/null || true
			;;
	esac
	echo "Remove the \"halyard\" and \"halyard-code\" entries from your AI apps' MCP settings by hand." >&2
fi

# 2. Remove the program files of an archive install. Package installs
#    (deb, rpm, brew) are removed with their package manager instead.
if [ -n "$bindir" ]; then
	for f in halyard halyard-daemon halyard-mcp; do
		if [ -f "$bindir/$f" ]; then
			rm -f "$bindir/$f"
		fi
	done
fi

echo "Halyard was removed. Your archive was kept. To delete it, use \"Delete archive\" in the app before uninstalling."
