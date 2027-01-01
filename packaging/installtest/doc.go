// Package installtest proves that Halyard installs, connects an MCP client
// and removes itself cleanly, using the real programs in empty temporary
// folders. It contains tests only and changes no product code.
//
// On Windows the run builds the release zip with packaging/release and
// unpacks it, so every case uses the programs a person downloads; elsewhere
// it builds halyard-daemon, halyard-mcp and the halyard app the same way
// (CGO_ENABLED=0, -trimpath, version stamped). The programs are laid out as
// docs/PACKAGING.md says (<install>/bin/...). TestZipInstall runs the real
// `halyard doctor`, `setup` and `uninstall` commands; the other cases drive
// internal/setup directly. AI clients start the real halyard-mcp from the
// entry written into their config file, with no HALYARD_HOME, so the
// program must find its daemon from its own location.
//
// What it never does: connect to WhatsApp, register or remove a task,
// launch agent or unit of this computer (stand-ins named schtasks,
// launchctl and systemctl come first on PATH), open a window, or read a
// real config. The daemon side is the daemon's own pipe routing over a
// store in the temporary folder with made-up data (+1 555 01xx) and a
// random key in an in-memory keychain; the real halyard-daemon binary is
// run only on paths that stop before the keychain (usage error, old plain
// archive, data folder without write rights). The one touch of the real
// keychain is the doctor's own check in TestZipInstall: it writes, reads
// and deletes a throwaway item (service halyard-doctor), and the test
// checks that it is gone.
//
// The Windows setup (setup_test.go) is run silently, as setups built with
// their own test app id and stand-in programs (see that file), when Inno
// Setup's ISCC.exe is on the PC. Their one trace outside the temporary
// folders is their own Installed apps entry
// (HKCU\...\Uninstall\HalyardInstallTest-<id>_is1), which each test's
// uninstall removes and the test checks is gone.
//
// The run is opt-in because it builds the programs:
//
//	HALYARD_INSTALL_TEST=1 go test -p 2 ./packaging/installtest/
//
// docs/PACKAGING.md ("Install test") lists the cases and what still needs a
// clean Windows, macOS and Linux machine.
package installtest
