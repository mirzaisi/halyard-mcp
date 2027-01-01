# Packaging and setup

How Halyard is packaged, how setup changes AI clients' config files, and what has been proved on which system.

Status: the first package, **v0.1.0 for Windows, is a zip** built by `packaging/release`; macOS and Linux build from
source (docs/INSTALL.md). Nothing has been published.
The Windows setup, `Halyard-Setup-<version>.exe`, is built by `packaging/release` next to the zip from
`packaging/windows/halyard.iss` with Inno Setup 6.7 (when `ISCC.exe` is on the build PC), with a copy named
`Halyard-Setup.exe` for the fixed address `https://github.com/mirzaisi/halyard-mcp/releases/latest/download/Halyard-Setup.exe`;
`SHA256SUMS.txt` lists all three. The winget manifests, the GoReleaser config, the Homebrew formula and the Linux
recipes are drafts for later releases; no CI runs them.
`packaging/installtest` proves install, client setup and uninstall end to end with the real programs (see
"Install test"). Two scripts install in one command: `install.ps1` (Windows, the zip) and
`packaging/install-from-source.sh` (macOS and Linux); see "Install scripts".

Goal: install one thing, scan, choose chats, connect any MCP client. No administrator rights, no hand-edited config,
no hard-coded paths.

## The Windows zip (v0.1.0)

Build it from the repository root, with the Go version in `go.mod`:

```
set GOTOOLCHAIN=local& set CGO_ENABLED=0& set GOARCH=amd64
go run ./packaging/release -version 0.1.0 -out %TEMP%\halyard-release
```

It builds the three programs (`CGO_ENABLED=0`, `GOOS=windows`, `GOARCH=amd64`, `-trimpath`, `-ldflags "-s -w -X
main.version=<version>"`, the window with `-tags production`, the window and the background program with `-H windowsgui`) and writes, into the output
folder only:

- `halyard-<version>-windows-x64.zip`
- with Inno Setup on the build PC: `Halyard-Setup-<version>.exe` and the same file again as `Halyard-Setup.exe` (the
  README links `releases/latest/download/Halyard-Setup.exe`; Halyard's Update button and its `.sig` use the name with
  the version)
- `SHA256SUMS.txt`, one line per file in `sha256sum` format: `<sha256>  halyard-<version>-windows-x64.zip`, then the
  setup's two names

The output folder must be outside the repository; the builder refuses anything inside it (also through links and
junctions). Set `SOURCE_DATE_EPOCH` to give every file in the zip that time. The zip holds one folder:

```
Halyard/README.txt               version, unsigned-program warning, how to check the checksum, start, update, uninstall
Halyard/LICENSE                  GPL-3.0
Halyard/THIRD_PARTY_NOTICES.md
Halyard/bin/halyard.exe          the window, and `halyard doctor`, `setup`, `uninstall`
Halyard/bin/halyard-daemon.exe
Halyard/bin/halyard-mcp.exe
```

The programs must stay in `bin`: `internal/paths` puts the data folder next to `bin` (`Halyard\data`), so a zip install
keeps its archive inside the unpacked folder. README.txt says so, and that deleting the whole folder deletes the
archive (see "Open design points").

The programs are not signed. README.txt tells the person that Windows shows "Windows protected your PC" (More info, then
Run anyway), that Smart App Control may block them, and how to compare the checksum with `Get-FileHash` or
`certutil -hashfile`. `go test ./packaging/release` checks the layout, the checksum file, the README text and the
refusals without compiling anything; the install test below builds and installs the real zip.

## The Windows setup: install, update, uninstall

What the person sees, as the README and docs/INSTALL.md say it:

- **The setup file first.** The README's step 3 is "download `Halyard-Setup.exe` and open it", right after step 2
  explains the two Windows warnings; the sentence for an AI app that runs commands (Claude Code, Codex) comes after it,
  marked as not for the normal Claude Desktop chat.
- **Quit the AI app completely.** After Add Halyard, the setup's finish page and a silent update's log say "quit <app>
  completely and open it again" (`ReopenApp`, `ReopenAnyApp`), with the way near the clock (right-click, Quit or Exit),
  because closing its window may leave it running.
- **The name on the phone.** A new install's `config.json` says `"device_name": "Halyard"`, so the phone lists the
  computer as "Halyard" under Linked devices; a `config.json` written before keeps "Desktop" (`internal/config`).
- **Update.** The window's **Update** downloads `Halyard-Setup-<version>.exe` and its `.sig` and starts the setup
  with `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /UPDATE=1` (internal/update). Right before the start the background
  program takes no new press or draft and lets a send under way end (at most the send's 2-minute limit), so the setup
  never ends it in the middle of a send; a press in that moment is refused with "Halyard is updating" and nothing is
  sent. Once the setup runs, the background program closes its pipe and store and waits: the setup ends it
  (`StopHalyard`, still the fallback) and starts the new version, because it starts again only a background program it
  ended itself. If the setup ends without ending it (it failed early, or it installs into another folder), the
  background program starts itself again. The setup is started out of the background program's job object when the
  job allows it; a job that allows no breakaway (a background program started at sign-in by Task Scheduler) keeps it
  inside, and that is enough: tried on one Windows 11 PC on 28 Dec 2026, a program started by a scheduled task whose
  job allows no breakaway goes on after the task's own program has ended. Where Update is not possible (a release
  without a signed setup), **Download the update** hands the fixed address of `Halyard-Setup.exe` to the browser.
- **Uninstall.** Installed apps > Halyard > Uninstall runs `halyard uninstall --quiet` (AI apps and start at sign-in)
  and removes the programs. The saved chats stay unless the person ticks "Also delete my saved chats" and answers Yes
  to a second question whose default is No; then `data\` is deleted (never through a link inside it, and not while a
  background program of the install still runs) with the store's key in Windows Credential Manager. The uninstall box
  says that the phone still lists the computer under Linked devices, and that copies of the data folder can no longer
  be opened either: the key is named by `data\install-id`, which a copied or moved data folder takes along. When the
  chats are kept although the person chose to delete them (a background program did not end, or Windows could not say
  where every `halyard-daemon` runs from, as for another user's Halyard on a shared PC), or not all of `data\` could
  be deleted, a message box says so with the folder's path; a silent uninstall only logs it.
  Known gap: an archive from before the install id has its key under an older name worked out from the data folder's
  path. The uninstall works that name out only for a path in plain ASCII letters; under a Windows user name such as
  `Müşteri` that older entry stays in Credential Manager. With the data folder gone it opens nothing, and only installs
  made before the install id have one.

## What is reused and what is built

| Need | Chosen | Why / compared with |
|---|---|---|
| Windows package for v0.1.0 | Zip from `packaging/release` (Go standard library: `archive/zip`, `crypto/sha256`) | GoReleaser does the same (archives, checksums, version) but is not installed on the build PC, and installing it was not part of this release. An installer (WiX, Inno Setup) is left for later. PowerShell's `Compress-Archive` was not used, so entry names, order and times stay under the builder's control. |
| Later releases, all systems | [GoReleaser](https://goreleaser.com) v2 (MIT), `packaging/goreleaser.yaml` (draft) | One config covers every Go target and uses nfpm for .deb and .rpm. Compared: hand-written scripts, nfpm alone. The app is not in it yet. |
| Windows setup | [Inno Setup](https://jrsoftware.org/isinfo.php) 6.7.3 (free, own licence, already on the build PC), `packaging/windows/halyard.iss` | Per user without administrator rights (`PrivilegesRequired=lowest`), Installed apps entry and uninstaller, silent switches, 6 languages from Inno's own translations (English, Arabic, German, Spanish, Brazilian Portuguese, Turkish), Pascal code for what Halyard needs: closing its own programs from its folder (WMI, by path), renaming programs an AI app holds open (as install.ps1 does), putting them back if the install fails, refusing an older version (pre-release names compared part by part, numbers as numbers: `rc9` before `rc10`). Compared: WiX/MSI (the draft was never built; WiX v7 asks for its Open Source Maintenance Fee EULA, and an MSI cannot replace a file an AI app holds open without a restart), MSIX (needs signing to install at all). |
| Windows store-like install (later) | [winget](https://learn.microsoft.com/windows/package-manager/) manifests, `packaging/winget/` (draft) | They point at the setup (`InstallerType: inno`, `ProductCode: Halyard_is1`) with `Scope: user` and `ElevationRequirement: elevationProhibited`. |
| macOS (later) | Homebrew formula in an own tap that builds from source, `packaging/homebrew/halyard.rb`; GoReleaser cask once signed | See "Signing". A cask download gets the quarantine flag, and Homebrew disables casks that fail Gatekeeper. A source build is never quarantined. |
| Linux (later) | .deb/.rpm through GoReleaser/nfpm; AppImage recipe `packaging/linux/build-appimage.sh` ([appimagetool](https://github.com/AppImage/appimagetool)) | The packages put the programs in `/usr/bin`. The AppImage is for systems without them. |
| Claude Desktop one-click (later) | [MCPB bundle](https://github.com/modelcontextprotocol/mcpb) `packaging/mcpb/manifest.json` (manifest 0.3, `server.type: binary`) | MCPB 0.3 is the version its [MANIFEST.md](https://github.com/modelcontextprotocol/mcpb/blob/main/MANIFEST.md) names as current; 0.4 only adds the `uv` type. One bundle per OS and architecture. |
| One-command install, Windows | `install.ps1` at the repository root, PowerShell 5.1 built-ins only (`Invoke-WebRequest`, `Get-FileHash`, `Expand-Archive`), run as `irm <raw url> \| iex` | The same pattern as Scoop's own installer and MCP servers such as [toloco/whasapo](https://github.com/toloco/whasapo) and [KevinBonnoron/native-mcp](https://kevinbonnoron.github.io/native-mcp/install) (download, check SHA-256, unpack). Compared: an MCPB bundle (Claude Desktop only, and blocked by open design point 1), winget and a Scoop bucket (both need publishing first, and winget wants the MSI), an MSI (not built yet). None of them is a library; the script is about 130 lines. |
| One-command install, macOS and Linux | `packaging/install-from-source.sh`, POSIX `sh` | The six build commands of docs/INSTALL.md plus `halyard setup --register-detected` and opening the window. Homebrew (formula draft) needs a tap to be published first. |
| Per-user autostart | Generated by `internal/setup/autostart.go`: Task Scheduler XML (`schtasks /Create /XML`), launchd LaunchAgent, systemd user unit | Built-in OS tools, no admin rights. A Windows Service or a system unit would need admin rights and would run outside the person's session. |
| Editing client configs | Own small splicing editors (`jsonedit.go`, `tomledit.go`) | Compared: [tailscale/hujson](https://github.com/tailscale/hujson) (BSD-3, JSONC with comments kept, RFC 6902 patches) and [BurntSushi/toml](https://github.com/BurntSushi/toml) (MIT, decodes but cannot rewrite while keeping comments). hujson could replace `jsonedit.go` later; the TOML editor stays either way, because no maintained Go library rewrites TOML and keeps comments. |

## Commands

The window program `halyard` has a command line that works without the window (`internal/cli`). Each command prints
plain words, or JSON with `--json` so an AI client can run setup:

```
halyard doctor [--json]
halyard setup [--json] [--register <client>|--register-detected] [--unregister <client>] [--autostart on|off]
halyard uninstall [--json] [--quiet] [--remove-backups]
```

`setup` without flags only reports the clients, start at login and the snippet. `uninstall` = remove every Halyard
entry from the clients + turn off and remove start at login; it never touches the data folder. `--quiet` prints
nothing and exits 0 also when a part failed, for installers; the Windows setup and both uninstall scripts call plain
`uninstall`. None of them can widen the readable chats, resume reading, open or press a draft, or send. `halyard` without arguments opens the window. Deleting the
archive (`setup.DeleteArchive`: the person types `delete my archive`, the daemon must be stopped, links are refused)
exists in `internal/setup` but is not wired to a command or the window yet. The visible texts are in
`internal/setup/text.go` and `locales/go` under stable keys.

## Client registration

`setup.Register` / `Unregister` / `Scan` work on these user-level files. Each path comes from `setup.Env`, so tests run
in temporary folders. Formats were checked against the vendors' current documents on 25 Dec 2026.

| Client | File | Table | Source |
|---|---|---|---|
| Claude Desktop | Windows, the first that exists: `%LOCALAPPDATA%\Claude-Data\claude_*\claude_desktop_config.json` (newer versions, seen on one PC), `%LOCALAPPDATA%\Packages\Claude_*\LocalCache\Roaming\Claude\claude_desktop_config.json` (Microsoft Store), `%APPDATA%\Claude\claude_desktop_config.json`; macOS: `~/Library/Application Support/Claude/claude_desktop_config.json` (no Linux build) | `mcpServers` | https://modelcontextprotocol.io/docs/develop/connect-local-servers |
| Claude Code | `~/.claude.json` (user scope) | `mcpServers`, with `"type": "stdio"`, under the name `halyard-code` (below) | https://code.claude.com/docs/en/mcp |
| Cursor | `~/.cursor/mcp.json` | `mcpServers`, with `"type": "stdio"` (the field table marks it required) | https://cursor.com/docs/mcp |
| GitHub Copilot (VS Code and Copilot CLI) | `~/.copilot/mcp-config.json` (`$COPILOT_HOME`) | `mcpServers`, with `"type": "stdio"`, `"tools": ["*"]` | https://code.visualstudio.com/docs/agents/reference/mcp-configuration |
| ChatGPT desktop app and Codex (they share the file; on Windows the app is also found by its package folder `%LOCALAPPDATA%\Packages\OpenAI.Codex_*`) | `~/.codex/config.toml` (`$CODEX_HOME`) | `[mcp_servers.halyard]` | https://learn.chatgpt.com/docs/extend/mcp |
| Antigravity (Google; free and Google AI plans; App, IDE and CLI share the file) | `~/.gemini/config/mcp_config.json` | `mcpServers` | https://antigravity.google/docs/cli/mcp |
| Gemini CLI (Google; other plans) | `~/.gemini/settings.json` | `mcpServers` | https://geminicli.com/docs/tools/mcp-server |
| Zed | `%APPDATA%\Zed\settings.json`, `~/.config/zed/settings.json` (JSONC) | `context_servers` | https://zed.dev/docs/ai/mcp |
| Others (Windsurf, LM Studio, Cline, Continue, ...) | snippet only (`setup.GenericSnippet`) | `mcpServers` | Their current documents did not give a user-level path that could be verified. |

In Claude Code the entry is called `halyard-code`, everywhere else `halyard`. The Claude app gives its own copy of the
`halyard` entry of `claude_desktop_config.json` to every Claude Code session and Claude project thread it opens
(client name `local-agent-mode-halyard`), and that copy wins over an entry of the same name in `~/.claude.json` (seen
on 28 Dec 2026), so Claude Code's own entry, the only one offered approval in the chat, never ran there. An older
Halyard's `halyard` entry in `~/.claude.json` that runs `halyard-mcp` is replaced by `halyard-code` at setup, by Add
Halyard in Settings, and once by `halyard setup --json` (which the setup program runs at an update); `halyard setup`
never adds Halyard to a Claude Code that had no entry. An entry called `halyard` that runs another program stays.
Removing and uninstalling take out both names; the doctor and Settings show an old entry as out of date
(`internal/setup/codename_test.go`).

Rules the code enforces (each has a test in `internal/setup/clients_test.go`):

- **Backup first.** The old file is copied next to it as `<file>.halyard-backup-<UTC time>` (mode 0600, never printed).
  Only the newest three backups per file are kept, because they may hold the client's own tokens; `uninstall` lists
  the ones left and `--remove-backups` deletes them.
- **Atomic.** The new file is written to a temporary file in the same folder and then renamed. If another app changed the
  file in between, Halyard reads it again (up to 3 times).
- **Only Halyard's entry changes.** Unknown keys, key order, comments, trailing commas, indentation, line endings and
  the byte order mark stay. Removing the entry always gives back the original meaning. For indented JSON and JSONC it
  also gives back the original bytes. Compact one-line JSON can keep an extra line break, and TOML keeps the blank
  line added before the table (plus a final newline if the file had none).
- **Idempotent.** A second register writes nothing. Inside the entry only `command`, `args`, `env` (and `type`) are
  managed; other fields such as `disabled` stay.
- **Refuse, never overwrite.** A file that does not parse, has duplicate keys on the path to Halyard's entry (the
  servers table or the entry itself; duplicates elsewhere are left as they are), a non-object table, a TOML form the
  editor does not follow (dotted keys, inline tables, arrays of tables), or a link to nothing is left unchanged with a
  plain message giving the line and column. A read-only file is refused before any backup is made, and a file or
  folder Halyard has no right to change gets a plain message naming the config file. Messages and the doctor never
  include file content, so tokens in other servers' entries are never shown.
- **Not ours, not touched.** An entry named `halyard` whose command is not `halyard-mcp` (or that has no command) is
  reported as `other_program`. Register, unregister and uninstall all leave it alone.
- **Read back before writing.** The edited text must parse and must read back as "registered" (or "gone"), or nothing
  is written.
- Symbolic links are followed, so a config kept in a dotfiles folder is edited in place.

The JSON and TOML editors are also fuzzed (`edit_fuzz_test.go`): no panic, the result parses, and nothing outside the
entry changes meaning.

## Doctor

`setup.Doctor(input, probes)` returns a `Report` with `.Text()` for a person and `.JSON()` (schema 1) for an AI that runs
setup. The checks: keychain, webview, daemon, config.json, autostart, client registration, disk space and an old plain archive. Each
has a `level` (`ok`, `warn`, `fail`, `unknown`), plain-word `advice` and, for steps a program can do, a `fix` id
(`register_client`, `install_autostart`, `start_daemon`, `install_webview`, `migrate_archive`). Scanning and choosing
chats stay with the person and have no `fix`. `halyard doctor` exits 1 when a check fails. The keychain check writes,
reads and deletes a throwaway item (service `halyard-doctor`), never the store's key. Whether start at login is turned
on is not asked from the OS yet; an installed autostart file shows as "in place; whether it is turned on was not
checked".

## Open design points

1. **Data folder.** `internal/paths` puts the data next to the programs (`<install>/data`). DESIGN.md asks for per-OS
   standard folders (`%LOCALAPPDATA%\Halyard`, `~/Library/Application Support/Halyard`, `$XDG_DATA_HOME/halyard`), so that
   an update or uninstall never sits next to the archive. For the v0.1.0 zip this means the archive lives in the
   unpacked `Halyard\data` folder, and deleting the folder deletes it. Elsewhere it is worse: a `.deb`/`.rpm` puts the
   programs in `/usr/bin`, so the daemon would look for `/usr/data`, which a person cannot write (it stops with exit 2);
   Homebrew resolves the link into the versioned `Cellar/halyard/<version>/bin`, so each upgrade would start a new,
   empty archive and `brew cleanup` would delete the old one; an AppImage's mount is read-only. An MCPB bundle's copy of
   `halyard-mcp` lives in Claude's extension folder and would look for the daemon in the wrong place. The non-zip
   packages need this settled first.
2. **AppImage.** Autostart and AI apps must call the AppImage file itself (`$APPIMAGE --run halyard-mcp`), because its
   mount path changes on every start. The ownership check then matches by exact path only, so after the AppImage file
   moves, the old entry shows as `other_program` until the person removes it.

## Signing: costs and what an unsigned build shows

| System | Unsigned: what the person sees | Signing option and cost | Sources |
|---|---|---|---|
| Windows | Microsoft Defender SmartScreen shows "Windows protected your PC". The person clicks "More info", then "Run anyway". With Smart App Control on, unsigned apps can be blocked with no way past. | Azure Artifact Signing (formerly Trusted Signing), Basic plan $9.99 per month for 5,000 signatures. Microsoft says it gives no instant SmartScreen trust: reputation builds with downloads. EV certificates (about $400+ per year) have not skipped SmartScreen since 2024. | [Artifact Signing pricing](https://azure.microsoft.com/pricing/details/artifact-signing/), [Code signing options](https://learn.microsoft.com/windows/apps/package-and-deploy/code-signing-options), [SmartScreen prompt](https://learn.microsoft.com/windows/security/operating-system-security/virus-and-threat-protection/microsoft-defender-smartscreen/) |
| macOS | Gatekeeper blocks a quarantined unsigned or un-notarized app. Since macOS Sequoia, Control-click no longer gets past it: the person must open System Settings > Privacy & Security and click "Open Anyway". Homebrew disables casks that fail Gatekeeper (announced for September 2026) and removed `--no-quarantine` in 5.0.0. | Apple Developer Program, $99 per year (individual or organisation; organisations need a D-U-N-S number). That covers Developer ID signing and notarization. | [Apple: Sequoia runtime protection](https://developer.apple.com/news/?id=saqachfa), [Apple Developer Program](https://developer.apple.com/programs/enroll/), [Homebrew 5.0.0](https://brew.sh/2025/11/12/homebrew-5.0.0), [Homebrew 6.0.0](https://brew.sh/2026/06/11/homebrew-6.0.0/) |
| Linux | No system warning. Package managers check the repository's GPG key, not the program. | Free: a GPG key for an apt/rpm repository, optional for an AppImage. | — |

v0.1.0 is unsigned: the zip's README.txt describes the SmartScreen steps and the checksum check. Signing can come later
without changing anything else.

## What was validated on the build PC

| Item | How | Result |
|---|---|---|
| Release builder | `go test ./packaging/release` | pass |
| Install from the zip, clients, uninstall | `HALYARD_INSTALL_TEST=1 go test -p 2 ./packaging/installtest/` | pass (see "Install test") |
| `internal/setup`, `internal/cli` | `go test`; `go vet` for windows, linux, darwin | pass |
| JSON and TOML editors | `go test -fuzz`, 60 s each (24 Dec 2026) | no failures |
| winget manifests | `winget validate` (24 Dec 2026) | succeeded |
| `install.ps1` | `go test -run TestInstallScript ./packaging/installtest/` (opt-in, 26 Dec 2026); by hand from a local release folder in a made-up profile | pass. **Not run:** the download from GitHub (nothing is published), `irm ... \| iex` from the raw address |
| `packaging/install-from-source.sh` | under WSL (Ubuntu), made-up home, `go` replaced by a stand-in that copies programs cross-built on Windows (no Go in WSL), 26 Dec 2026 | pass: no Go: plain message, exit 1; with the stand-in: builds called with `CGO_ENABLED=0`, Claude Code and Codex registered, second run changes nothing. **Not run:** a real build on Linux or macOS, the window, anything on a Mac |
| Windows setup | `go test ./packaging/release` (compiles `halyard.iss` with the real ISCC); `HALYARD_INSTALL_TEST=1 go test -run 'TestSetup|TestReleaseHasSetup' ./packaging/installtest/` (27 Dec 2026) | pass (see "Install test"). **Not run:** the pages and the uninstall question looked at by a person; a browser download and SmartScreen on a PC that has never seen the setup; Smart App Control |
| Task Scheduler's own parser, GoReleaser, Homebrew, appimagetool, mcpb | — | **not run** |

## Install scripts

**`install.ps1`** (Windows 10 and 11, 64-bit; Windows PowerShell 5.1 or later; no administrator rights). Read top to
bottom it is the person's install by hand:

1. `SHA256SUMS.txt` first, from `https://github.com/mirzaisi/halyard-mcp/releases/latest/download/` (or
   `.../releases/download/v<version>/` with `HALYARD_VERSION`, or any folder or https address with `HALYARD_SOURCE`).
   It must name exactly one `halyard-<version>-windows-x64.zip`; that line gives the version, so "latest" needs no
   version-free asset name. **Release convention this relies on:** the tag is `v<version>` and the release holds the
   zip and `SHA256SUMS.txt` as packaging/release writes them.
2. The zip; its SHA-256 must equal the line, or the script stops before anything is unpacked. The checksum shows the
   download is complete and unchanged since it was published, not who published it (same page, no signature).
3. `Expand-Archive` into a new folder under `%TEMP%` (removed at the end, also on failure). Only `README.txt`,
   `LICENSE`, `THIRD_PARTY_NOTICES.md` and `bin\*.exe` are accepted, and the three programs must be there.
4. Only files whose SHA-256 differs from the installed copy are replaced, so a second run of the same version changes
   nothing. Before replacing, `halyard.exe` and `halyard-daemon.exe` processes whose program is in this install's `bin`
   are stopped (`Stop-Process`; the window starts the daemon again). A `halyard-mcp.exe` an AI app runs is not stopped:
   Windows lets a running program be renamed, so each file is copied as `<name>.new`, the old one renamed to
   `<name>.old-<ticks>`, the new one moved in; `.old-*` copies are removed on a later run once they are free.
   `data\` is never read or written.
5. `halyard.exe setup --json --register-detected` (or `--register <id>` per `HALYARD_APPS`), piped so that PowerShell
   waits for the window program; the script prints each change with its backup, problems, the apps already set up,
   and the snippet when no app is.
6. `Start-Process halyard.exe` unless `HALYARD_NO_OPEN=1`, then what only the person does, and which apps to reopen.

The whole script runs inside one script block, so `irm | iex` leaves no variables or preference changes behind, and a
failure is a thrown error (exit 1 with `-File`) that first prints `Halyard: stopped: <reason>`; it never calls `exit`,
which would close the agent's PowerShell. It does not set up start at sign-in: the window's last step does.

**`packaging/install-from-source.sh`** (macOS, Linux; `sh`): checks `go` (stops with where to get it), warns on Linux
when `ldconfig` lists no WebKitGTK 4.0/4.1, builds with `CGO_ENABLED=0` into `$HALYARD_INSTALL_DIR/bin` (default
`~/Halyard/bin`), runs `halyard setup --register-detected` (or `HALYARD_APPS`) and starts the window with `nohup`
unless `HALYARD_NO_OPEN=1`. A running daemon keeps the old program until it restarts.

## Install test

`packaging/installtest` (tests only; opt-in because it builds the programs, about 1 to 3 minutes on the build PC):

```
HALYARD_INSTALL_TEST=1 GOTOOLCHAIN=local GOARCH=amd64 CGO_ENABLED=0 go test -p 2 -count=1 -v ./packaging/installtest/
```

How it works: on Windows it runs `packaging/release` and unpacks the zip, so every case uses the programs a person
downloads; on macOS and Linux it builds `halyard-daemon`, `halyard-mcp` and the `halyard` app the same way
(`CGO_ENABLED=0`, `-trimpath`, version stamped, the app with `-tags production`, plus `purego` outside Windows). The
programs are laid out in an empty temporary folder as `<install>/bin/...`. Home, AppData and every client folder are
temporary. Each AI client is a Go MCP SDK client (`installtest-client`, not a Claude client) that starts `halyard-mcp`
exactly as its config entry says, with no `HALYARD_HOME`, so the program has to find its daemon from its own location.
The daemon side is the daemon's pipe routing over a store in the install's data folder, with the seed data
(+1 555 01xx), a random key in an in-memory keychain (through the daemon's own key code) and an allowlist with one chat.

What it never does: connect to WhatsApp, open a window, read a real config, or register a task, launch agent or unit:
stand-ins named `schtasks`, `launchctl` and `systemctl` come first on PATH for the app and record their arguments. The
real `halyard-daemon` binary is run only on paths that stop before the lock and the keychain. The one touch of the real
keychain is the doctor's throwaway item in `TestZipInstall`, which the test checks is gone afterwards.

| Case | What the test does | Result (Windows 11, 25 Dec 2026) |
|---|---|---|
| The zip (`TestZipInstall`) | check SHA256SUMS.txt; unpack into an empty `İndirilenler Ğüşİıöç\Halyard sürüm 0.1` under a temporary home; exactly the six files; `halyard-mcp version`; real `halyard doctor --json` and `halyard doctor`; daemon up; `halyard setup --register-detected --register claude-code --autostart on --json`, then `halyard setup`; doctor again; each of the 7 clients starts `halyard-mcp` from its entry; `halyard uninstall --json`, then `halyard uninstall`; delete `bin` | pass. Before setup the doctor exits 1 and names `start_daemon`, `register_client`, `install_autostart`, in JSON and in plain words; setup registers all 7 and runs `schtasks /Create /TN \Halyard\Daemon /XML ...` (stand-in); the second setup changes nothing; the doctor then exits 0; every client reads the allowed chat and never the hidden one; uninstall removes all 7 entries, runs `schtasks /Delete /TN \Halyard\Daemon /F` (stand-in), keeps every file in the data folder byte for byte; the second uninstall removes nothing; after `bin` is deleted the store opens with the same message count; no `halyard-doctor` keychain item is left |
| Fresh install (`TestFreshInstall`) | lay out the programs; `halyard-mcp version`; `halyard-daemon no-such-command`; doctor; MCP call with no daemon; start the daemon; register every client; write autostart; doctor; each of the 7 clients starts `halyard-mcp` from its entry | pass. Before setup the doctor names `start_daemon`, `register_client`, `install_autostart`; the client gets "Halyard's background program is not running ... ask the person to open the Halyard app". After setup the doctor is OK and every client reads |
| Setup twice (`TestSetupTwice`) | register and autostart again | pass: nothing written, no backup, no temporary file |
| Upgrade: programs (`TestUpgrade`) | old `halyard-mcp`, store with data and entries; stop; new programs over it; reopen | pass: same message count, entries not rewritten, new version runs, reads work |
| Upgrade: older install place | entries point to an old `bin` folder | pass: all `outdated`, doctor offers `register_client`, update makes a backup, reads work |
| Upgrade: plain archive | `data/archive.db` from the read-only version; real daemon | pass: exit 4, "nothing was changed", file byte-identical, no store created, doctor `migrate_archive` |
| Interrupted (`TestInterrupted`) | register stopped after 3 of 7 clients plus a cut-off temporary file; client killed mid-session; program copied halfway | pass: the second run finishes the rest and leaves the first 3 unchanged; a new session works after the kill; a half-copied program does not run, copying again repairs it |
| Spaces, Turkish letters, emoji (`TestPathWithSpecialCharacters`) | every folder under `Program Files Ğüşİıöç Çalışma 🚢 test` | pass: all 7 entries hold the exact path and start; autostart file written and recognised; uninstall removes all 7, store kept |
| No write rights (`TestNoWriteRights`) | deny on a client folder (icacls on the test folder only); deny on the install folder, then the real daemon | pass: plain "has no right to change ..." message, file and backups unchanged, the other clients still register, uninstall skips this one; the daemon stops with exit 2 "mkdir ...\data: Access is denied." before the keychain |
| Missing keychain (`TestMissingKeychain`) | the daemon's key code with a broken keychain, and with a store whose key is gone; doctor with a failing probe | pass: "the OS keychain is not available ... will not start without it", "refusing to create a new key"; doctor `fail` with advice and no automatic fix |
| Each known client config (`TestClientConfigStates`, 7 clients x 6 states) | absent, normal (another server with a made-up token), with comments, broken, read-only, foreign `halyard` entry | pass. Absent: created. Normal: added, backup equals the old file, uninstall gives back the same bytes (TOML: same lines). Comments: kept for Zed (JSONC) and Codex (TOML); refused for the strict-JSON clients ("line 1, column 1"). Broken: refused with line and column. Read-only: refused, no backup. Foreign: left alone. No message shows the token |
| Unknown client (`TestUnknownClientSnippet`) | `GenericSnippet` pasted into another app's `mcp.json` | pass: valid JSON, the entry starts and reads |
| Uninstall keeps the archive (`TestUninstallKeepsArchive`) | uninstall clients and autostart; again; then `uninstall.ps1` (`uninstall.sh` on macOS and Linux) with the real app | pass: every config byte-identical to before Halyard, autostart file gone, second run does nothing, the script runs `halyard uninstall` (which turns start at login off through the stand-in) and removes only the three programs, every file in the data folder unchanged, the store reopens with the same message count |
| Deleting the archive is its own choice (`TestDeleteArchiveNeedsItsOwnChoice`) | delete while the daemon runs; wrong phrases; no daemon check; right phrase | pass: refused until the daemon is stopped and the exact phrase is typed; then only the data folder goes, programs and client entries stay |
| install.ps1, fresh and again (`TestInstallScriptFreshAndAgain`) | a person with Claude Desktop, Claude Code and Codex, each holding another server with a made-up token; `install.ps1 -Source <release folder> -NoOpen` with that home, AppData, LocalAppData and TEMP; then the same command again | pass: the three programs equal the release, the three apps registered, each backup equals the old file, the other servers kept, no token in the output, no data folder made, TEMP empty; each entry starts `halyard-mcp` and reads. Second run: "no file was changed", "already set up", every config and backup byte-identical |
| install.ps1, wrong checksum (`TestInstallScriptWrongChecksum`) | the zip with one extra byte; a `SHA256SUMS.txt` naming no Windows zip | pass: exit 1, "Halyard: stopped: ... does not match SHA256SUMS.txt", no install folder, configs untouched, TEMP empty |
| The setup (`setup_test.go`) | setups built with `-setup-bin` and `-test-id` (own app id, shortcuts inside the install folder, stand-in programs), run with `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART` | pass: new install (programs, README, Start menu entry, no desktop icon unless `/DESKTOPICON=1`, Installed apps version, no data folder, AI apps untouched); an older setup refused with exit 7 and nothing changed; pre-release numbers (`TestSetupPreReleaseNumbers`, 27 Dec 2026): `0.3.0-rc10` over `0.3.0-rc9` installs, `rc9` over `rc10` is refused with exit 7, `0.3.0` over `rc10` installs; over install.ps1 and install.ps1 over it; uninstall runs `halyard uninstall --quiet` (real program: entries gone from AI apps, `schtasks /Delete`), keeps the archive byte for byte, or deletes it with `/DELETEARCHIVE=1`; silent update with `/UPDATE=1` while the window, the background program and an AI app's `halyard-mcp` run: the first two closed and started again, `halyard-mcp` renamed and left running, log line "Reopen needed: To finish, quit your AI app completely and open it again", the next run removes the old copy; a failed update (a folder where LICENSE goes) exits non-zero, puts the old programs back and starts the old background program again |
| install.ps1, update over a running Halyard (`TestInstallScriptUpdateOverRunning`) | an older release installed; its "background program" (a copy of `halyard-mcp`, which waits on its input) and `halyard-mcp.exe` running; a file in `data`; the new release | pass: the background program is stopped, the AI app's `halyard-mcp` keeps running and its file is set aside as `.old-*`, every program equals the new release, the `data` file unchanged, nothing registered again; after `halyard-mcp` ends, the next run changes nothing and removes the old copy |
| Non-Claude MCP client over stdio | every case above that reads | pass: `wa_read` of the allowed chat shows its messages; the hidden group is refused like a missing chat, and `wa_list_chats` and `wa_search` never show it |

### Known limits

- The data folder sits next to the programs ("Open design points" 1).
- On Windows a running `halyard-mcp.exe` or `halyard-daemon.exe` cannot be replaced or deleted. `install.ps1` stops
  the daemon of its own install and renames a running `halyard-mcp.exe` instead. `halyard uninstall` does not stop
  the daemon; the zip's README.txt says to close the AI apps and end `halyard-daemon.exe` first.
- An edit cut off between writing the temporary file and the rename leaves a hidden `.<file>.halyard-tmp-*` copy
  (0600) next to the config.

## What needs a clean machine to prove

- Windows: `irm https://raw.githubusercontent.com/mirzaisi/halyard-mcp/main/install.ps1 | iex` against the published
  release, and whether its download carries the Mark of the Web (then SmartScreen asks when the window opens). Download
  the zip in a browser (Mark of the Web), check the SmartScreen flow on a PC that has never seen the
  programs, and with Smart App Control on. Load the generated task XML with Task Scheduler's own parser, register it
  with `schtasks /Create /XML` and check that it starts at logon. Update over an older version while an AI app and the
  daemon run (files in use). The real daemon's first start (key written to Credential Manager), and its stop
  with exit 5 when the key is gone. The setup by hand: its pages (one Install page, progress, Finish with "Open
  Halyard" ticked) in light and dark mode and at 150 % scaling, in each of the six languages; the uninstall question
  with its tick box; the "quit it completely and open it again" line with a real AI app (it names Claude, ChatGPT, Codex, Cursor, VS
  Code, Antigravity, Zed or Windsurf when it finds the app); winget install from a local manifest.
- macOS: the source formula builds and runs, the LaunchAgent bootstraps in `gui/<uid>`, and the keychain item survives
  a rebuild. A source-built binary has a new ad-hoc signature after every rebuild, so the keychain may ask again. Where
  the data folder lands under Homebrew and whether it survives `brew upgrade` (open design point 1). The unix socket
  path (`data/daemon.sock`) under a deep or non-ASCII home must stay within macOS's 104-byte limit.
- Linux: .deb/.rpm install and remove, systemd user unit with and without a desktop session (`loginctl enable-linger`
  is needed to receive while logged out), WebKitGTK detection on Debian/Ubuntu/Fedora, the AppImage `--run` entries.
  A system without a Secret Service (the daemon must stop with exit 5 and the doctor must say so). The install test
  itself on Linux and macOS (it is written for them, with `uninstall.sh`, but was run only on Windows; under WSL the
  other packages' tests ran, see docs/CLAIMS.md, "Test state").
- Every client: that the app really loads the registered entry (Claude Desktop, Claude Code, Cursor, Copilot in VS Code
  and the CLI, Codex, Antigravity, Gemini CLI, Zed), plus one test through the MCP Inspector.
- Claude Desktop installs the MCPB bundle and starts `halyard-mcp` from it.
