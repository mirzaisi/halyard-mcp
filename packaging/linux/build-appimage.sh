#!/bin/sh
# DRAFT: builds Halyard-<version>-x86_64.AppImage from already built
# binaries. Needs appimagetool (https://github.com/AppImage/appimagetool)
# on the build machine; nothing here runs in CI.
#
#   packaging/linux/build-appimage.sh <version> <folder with halyard, halyard-daemon, halyard-mcp> <icon.png>
#
# The AppImage carries only the programs. The archive lives in the person's
# own data folder, so deleting the AppImage never deletes it.
set -eu
version=$1
bins=$2
icon=$3
here=$(cd "$(dirname "$0")" && pwd)
appdir=$(mktemp -d)/Halyard.AppDir
mkdir -p "$appdir/usr/bin"
for f in halyard halyard-daemon halyard-mcp; do
	install -m 0755 "$bins/$f" "$appdir/usr/bin/$f"
done
install -m 0644 "$here/halyard.desktop" "$appdir/halyard.desktop"
install -m 0644 "$icon" "$appdir/halyard.png"
cat > "$appdir/AppRun" <<'RUN'
#!/bin/sh
# The AppImage is mounted at a new path on every start, so autostart and
# AI apps call the AppImage file itself ($APPIMAGE) with "--run <program>":
#   Halyard.AppImage --run halyard-daemon
#   Halyard.AppImage --run halyard-mcp
# Without --run it starts the app window.
here=$(dirname "$(readlink -f "$0")")
if [ "${1:-}" = "--run" ]; then
	case "${2:-}" in
		halyard-daemon|halyard-mcp) prog=$2; shift 2; exec "$here/usr/bin/$prog" "$@" ;;
		*) echo "usage: --run halyard-daemon|halyard-mcp" >&2; exit 2 ;;
	esac
fi
exec "$here/usr/bin/halyard" "$@"
RUN
chmod 0755 "$appdir/AppRun"
ARCH=x86_64 appimagetool "$appdir" "Halyard-$version-x86_64.AppImage"
