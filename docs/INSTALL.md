# Installing Halyard

Halyard is a WhatsApp MCP server for your AI app: it lets the AI app read the WhatsApp chats you choose and write
messages that go out when you press Send, or at the time you pick with Send later.

*Unofficial. Not affiliated with or endorsed by WhatsApp or Meta. WhatsApp may restrict accounts that use unofficial
programs; read the [risk note](../README.md#risk) first.*

> **Status:** Halyard is for Windows, macOS and Linux. On Windows there is a double-click setup, a ready-made zip and a
> one-command install script; on macOS and Linux a script builds it from source. It has been tried on Windows only so
> far. Maintainer details are in [PACKAGING.md](PACKAGING.md). An AI app can do all of this for you: give it the
> repository link and [llms-install.md](../llms-install.md).

You need a phone with an active WhatsApp account and a computer that stays on while you want to receive messages. You
do not need WhatsApp Desktop: Halyard links as its own device and keeps its own encrypted archive. It never reads
WhatsApp Desktop's files. No administrator rights are needed.

## 1. Install

### Windows 10 or 11 (64-bit): the setup

Download [`Halyard-Setup.exe`](https://github.com/mirzaisi/halyard-mcp/releases/latest/download/Halyard-Setup.exe)
(the newest version; the [release page](https://github.com/mirzaisi/halyard-mcp/releases/latest) has the same file
with the version in its name, `Halyard-Setup-<version>.exe`) and open it. Your browser and then Windows warn you
first, because Halyard is not signed yet: read [If Windows or macOS warns you](#if-windows-or-macos-warns-you) before
you click. The setup shows one page: click **Install**. When it
has finished, "Open Halyard" is ticked: click **Finish** and the window shows the next step (section 2). It installs
for you only, without administrator rights, into `%LOCALAPPDATA%\Programs\Halyard` (the same place as the command
below, so either one can update the other) and adds a Start menu entry "Halyard". A desktop icon only if you tick it.
The setup does not change your AI apps: you add Halyard to them in the window (section 3). Its checksum is in
`SHA256SUMS.txt` next to it (step 1 of the zip, below, shows how to check it).

### Windows 10 or 11 (64-bit): one command

In PowerShell (no administrator rights):

```
irm https://raw.githubusercontent.com/mirzaisi/halyard-mcp/main/install.ps1 | iex
```

[install.ps1](../install.ps1) does the steps below for you and says each one as it goes: it downloads the latest zip and
`SHA256SUMS.txt`, checks the SHA-256 (and stops, changing nothing, if it differs), unpacks into
`%LOCALAPPDATA%\Programs\Halyard`, adds Halyard to the AI apps it finds (section 3) and opens the window (section 2).
Running it again is safe, and it is also how you update. Options, set before the command:

| Setting | Does |
|---|---|
| `$env:HALYARD_APPS = 'claude-desktop,codex'` | adds Halyard only to these apps (`none`: to none) |
| `$env:HALYARD_VERSION = '0.1.0'` | installs that release instead of the latest |
| `$env:HALYARD_SOURCE = 'C:\Downloads\halyard'` | takes the zip and `SHA256SUMS.txt` from that folder instead of GitHub |
| `$env:HALYARD_NO_OPEN = '1'` | does not open the window at the end |
| `$env:HALYARD_START_MENU = 'none'` | makes no Start menu entry (it makes "Halyard" by default) |

The checksum comes from the same release page as the zip: it shows that the download is complete and unchanged
since it was published, not who published it. The script itself is not signed.

### Windows 10 or 11 (64-bit): the zip, by hand

1. Download `halyard-<version>-windows-x64.zip` and `SHA256SUMS.txt` from the release.
2. Check the download. In PowerShell, in the folder with the zip:

   ```
   Get-FileHash .\halyard-<version>-windows-x64.zip -Algorithm SHA256
   ```

   (or `certutil -hashfile halyard-<version>-windows-x64.zip SHA256` in Command Prompt). The value must equal the
   zip's line in `SHA256SUMS.txt`; upper or lower case does not matter. If it differs, delete the zip.
3. Unpack the whole zip into a folder of your own, for example `%LOCALAPPDATA%\Programs`. You get a `Halyard` folder
   with `bin\halyard.exe`, `bin\halyard-daemon.exe`, `bin\halyard-mcp.exe`, `LICENSE`, `THIRD_PARTY_NOTICES.md` and
   `README.txt`.
4. Keep that folder where it is. Your archive is kept in its `data` folder, created at the first start.

> **An archive opens only on the computer where it was made, for now.** Its key is kept in that computer's system
> keychain (Windows Credential Manager, macOS Keychain, or the keyring service on Linux), for that user account, and
> nowhere else. A copy of the `data` folder (or a backup) cannot be opened on
> another computer or under another user account yet: Halyard then stops and the window says that the archive's key is
> missing. Nothing is changed or deleted. Moving the whole `Halyard` folder on the same computer and account is fine.

### macOS and Linux: from source

You need Git and the [Go](https://go.dev/dl/) version named in `go.mod` (a newer Go also works). Linux also needs
WebKitGTK for the window (for example `libwebkit2gtk-4.1-0`) and a keyring service (GNOME Keyring or KWallet). No C
compiler is needed.

```
git clone https://github.com/mirzaisi/halyard-mcp
sh halyard-mcp/packaging/install-from-source.sh
```

[The script](../packaging/install-from-source.sh) checks for Go (and on Linux for WebKitGTK), builds the three programs
into `~/Halyard/bin`, adds Halyard to the AI apps it finds and opens the window. `HALYARD_APPS`, `HALYARD_NO_OPEN` and
`HALYARD_INSTALL_DIR` work as on Windows. The same by hand:

```
cd halyard-mcp
export CGO_ENABLED=0
mkdir -p ~/Halyard/bin
go build -trimpath -o ~/Halyard/bin/ ./cmd/halyard-daemon ./cmd/halyard-mcp
go build -trimpath -tags production,purego -o ~/Halyard/bin/halyard ./app/window
~/Halyard/bin/halyard
```

Keep the three programs together in `bin`; the archive is kept in `~/Halyard/data`. To update, `git pull` and run the
script again (or build again over them).

All three programs compile for macOS (Intel and Apple silicon) and Linux (x86-64 and ARM64). Both are
built from source and experimental; reports and contributions are welcome. Please
[open an issue](https://github.com/mirzaisi/halyard-mcp/issues) with what worked and what did not.

### Easier installs (planned)

| System | How |
|---|---|
| Windows, winget | `winget install Halyard.Halyard` (draft manifests for the setup, not submitted yet) |
| macOS | `brew install <tap>/halyard` (builds from source, so macOS does not block it) |
| Debian, Ubuntu | `sudo apt install ./halyard_<version>_amd64.deb` |
| Fedora, openSUSE | `sudo dnf install ./halyard-<version>.x86_64.rpm` |
| Other Linux | an AppImage |

### If Windows or macOS warns you

The programs are not signed yet, so the system warns before opening them:

- **Windows** warns about every program whose maker has not bought a signing certificate yet; Halyard is new and free
  and has none. The warning does not mean a virus was found. Go on only if you downloaded the file from the release
  page or the links above; checking the checksum is how you know the files are the published ones.
  - **The browser** may say the file is not commonly downloaded. In Edge: point at the download, click **…** and choose
    **Keep**; if it asks again, open **Show more** and choose **Keep anyway**. Other browsers have a similar choice.
  - **Windows** then shows a blue box, **"Windows protected your PC"**, with "Unknown publisher": click **More info**,
    then **Run anyway**.
  - If Windows blocks Halyard and there is **no Run anyway** button, *Smart App Control* is on (common on new PCs).
    Halyard cannot run on this PC until a signed version is out. Do not switch Smart App Control off for Halyard: it
    protects your whole PC.
- **macOS** (later releases) says it cannot check the app for malicious software. Open **System Settings > Privacy &
  Security** and click **Open Anyway**. (Since macOS Sequoia, Control-click no longer does this.) The Homebrew install
  avoids the warning.

## 2. Link your phone and choose chats

Open `bin\halyard.exe`. It starts the background program and guides you. On your phone, open WhatsApp > **⋮**
(Android) or **Settings** (iPhone) > Linked devices > Link a device, and scan the code shown. Then choose which chats
AI apps may read. History is limited to what your phone sends at linking, plus everything received afterwards.

Halyard itself keeps everything on this PC. What your AI app reads goes to the company behind that app (for example
Anthropic for Claude), as everything you type there does.

If linking fails, the window says why: for example that the code expired, or that WhatsApp asked for the account's
passkey, which Halyard cannot answer. If WhatsApp has locked or banned the account, the window says so, tells you to
open WhatsApp on the phone, and does not offer to link again (linking is offered again one day later).

## 3. Connect your AI app

In the window's third setup step (Connect your AI), or later under Settings > Connections, press **Add Halyard** next
to each AI app you use, then quit that app completely (closing its window may not be enough: near the clock, right-click
its icon and choose **Quit** or **Exit**) and open it again; it reads its settings only when it starts. Halyard finds Claude Desktop, Claude Code,
Cursor, GitHub Copilot (VS Code and the Copilot CLI), the ChatGPT desktop app and Codex (they share one settings file,
`~/.codex/config.toml`, so one Add covers both), Antigravity (Google; free and Google AI plans), Gemini CLI (Google;
other plans) and Zed. It backs up each app's settings file first,
adds only its own `halyard` entry, and leaves everything else as it was. It will not change a settings file it cannot
read, a read-only one, one it has no right to change, or an entry called `halyard` that runs another program; it tells
you why instead, and you can paste the snippet below by hand. Running this step again is safe: it changes nothing that
is already set up.

The backup sits next to the settings file (`<file>.halyard-backup-<time>`) and is a full copy, so it can hold that app's
own tokens or keys. Halyard keeps only the newest three backups per file and removes older ones. Uninstalling lists the
backups left, and you can delete them then.

**Using Claude, ChatGPT or Gemini only on the website?** A website cannot reach a program on your computer, so you
chat in that company's desktop app instead, signed in with the same account. When Halyard finds no AI app, this step
shows three rows, each with **Get it**, which opens the maker's download page in your browser (Halyard holds a fixed
list of these pages; nothing opens inside its window). With an app found, the same rows are folded under "Use Claude,
ChatGPT or Gemini on the website?". The list looks again every few seconds, so the app you just installed appears with
**Add Halyard** without going back. Plans, from the makers' pages on 26 Dec 2026:

| You use | Get | Plan |
|---|---|---|
| Claude | Claude Desktop, https://claude.com/download | the free plan works |
| ChatGPT | the ChatGPT desktop app, https://chatgpt.com/download/ | its local chats: Plus and higher; Free and Go "subject to rollout" |
| Gemini | Antigravity, Google's app, https://antigravity.google/download/ | the free plan works |

For any other MCP app, copy the snippet Halyard shows into that app's MCP settings. It usually looks like this:

```json
{
  "mcpServers": {
    "halyard": {
      "command": "C:\\Users\\you\\AppData\\Local\\Programs\\Halyard\\bin\\halyard-mcp.exe"
    }
  }
}
```

On macOS and Linux the command is the full path of `halyard-mcp`, for example `/home/you/Halyard/bin/halyard-mcp`.
Restart the AI app afterwards.

## 4. Sending

Your AI app writes drafts. A draft goes out when you press **Send**, or at the time you pick with **Send later**. In
Claude Code, and project threads in the Claude desktop app (projects on the claude.ai website cannot reach Halyard),
Claude can also send after your **Allow** in its question, and without asking only if
you switched that on ([How sending works](../README.md#how-sending-works)).

Each draft waits in Halyard's window for 24 hours, or until the computer or Halyard restarts; then ask your AI again.
Open it, read it to the end, then press **Send** (it goes out once) or **Not now**. If your AI changes a draft, the new
version waits as its own draft.

Or press **Send later** and pick a day and time, from 2 minutes to 14 days ahead. Halyard sends that message once at
that moment, if at that time this computer is on and awake (not asleep), signed in and online, with Halyard running
(with start at sign-in on, the default, Halyard starts when you sign in; it never wakes the computer); it is listed
under **Scheduled** on Approvals, where you can cancel it, change its time or send it now. One that is more than 5 minutes late (at that time the computer was off, asleep,
signed out or offline, or Halyard was not running), or whose phone was unlinked, is never sent by itself: it waits
under **Missed**.

## 5. Start when you sign in

Halyard saves new messages and lets your AI read only while its background program runs. The last setup step, "Start
Halyard when you sign in", is switched on by default: Continue registers a per-user task, so Halyard starts by itself
each time you sign in, without the window. You can switch it off there, and later on Home or in Settings ("Start when
you sign in"). While it is off, the window says so, and after a restart nothing is saved until you open the window, which
starts the background program by itself. `halyard setup --autostart on|off` does the same from the command line. It uses your system's
own per-user mechanism (Task Scheduler on Windows, a LaunchAgent on macOS, a systemd user unit on Linux) and needs no
administrator rights.

## 6. When something is wrong

The window says what is true and what to do next:

| The window shows | What it means | What to do |
|---|---|---|
| Halyard is not running | The background program is stopped: the window's own start failed (the reason is shown below the button), or it stopped while the window was open | Press **Start Halyard**; switch on start at sign-in if it is off |
| Halyard cannot open your saved chats here | The archive's key is not in this computer's system keychain: the `data` folder comes from another computer or user account | Nothing was changed. To start over with an empty archive, close the window, move the `data` folder elsewhere, open Halyard again and link your phone again |
| The system keychain is not available | The keychain cannot be used at all | Sign in with your normal account, not a temporary profile. On Linux, start a keyring service |
| Your AI cannot read: config.json has a mistake | A hand edit left a mistake; the window shows the file, line and column | Fix that place in a text editor and save; Halyard notices it. Archiving goes on meanwhile |
| WhatsApp locked / banned this account | WhatsApp removed this PC from the account | Open WhatsApp on the phone and follow what it says. Do not link again; sending is off |
| WhatsApp restricted this account for a while | A temporary restriction | Wait; Halyard tries again by itself |
| WhatsApp asked for a passkey | The account asks for its passkey at linking, which Halyard cannot answer | Halyard cannot link such an account |

## Check that everything works

`halyard doctor` lists what is working and what to do about the rest, in plain words. `halyard doctor --json` gives the
same as data, so an AI app can run the setup steps for you. `halyard setup` registers Halyard with AI apps
(`--register <app>` or `--register-detected`), turns start at login on or off (`--autostart on|off`) and prints the
snippet; add `--json` for data. It never changes which chats are readable and never sends anything. Scanning, choosing
chats and pressing Send happen in the window.

## Update

Once a phone was linked, Halyard asks GitHub, the website where Halyard is published, once a day whether a new version
is out. It sends nothing
about you; like any website, GitHub sees your internet address. You can switch it off in Settings, under New versions
(**Check now** asks at once). When a new version is out, the window says so on Home and in Settings. On Windows,
**Update** there downloads the new setup, checks that it is signed by Halyard and runs it for you; where that is not
possible (a release without a signed setup), **Download the update** gets `Halyard-Setup.exe` in your browser: open it
(Windows warns as the first time).

Right before Halyard's own Update starts the setup, Halyard takes no new Send and no new draft, and a send under way
finishes first. A Send pressed in that moment, in the window or on a card in your AI app, says that Halyard is updating
and that nothing was sent. Drafts still waiting end with the update (they are kept in memory only): ask your AI for
them again afterwards. Once the setup runs, the background program closes its saved chats and waits for the setup,
which ends it and starts the new version.

If you installed with the setup, open the newer `Halyard-Setup-<version>.exe` (or `Halyard-Setup.exe`). It closes
Halyard's window and background program, replaces the programs and starts Halyard again; your saved chats, your linked
phone and your settings stay as they are. If an AI app was using Halyard at that moment, the last page says so: quit
it completely and open it again to finish. Halyard's own Update button runs the same setup without questions.

On Windows, you can also run the install command again. It closes Halyard's window and background program from its folder, replaces
only the files that changed and leaves the `data` folder as it is. A `halyard-mcp.exe` that an AI app still runs is
renamed and removed on a later run; reopen your AI apps so they use the new one.

By hand: close your AI apps and the Halyard window, end `halyard-daemon.exe` in Task Manager (Details tab), then unpack
the new zip over the same folder and replace the files.

## Uninstall

If you installed with the setup: Windows Settings > Apps > Installed apps > Halyard > Uninstall. It removes Halyard
from your AI apps, turns off start at sign-in and removes the programs. **Your saved chats are kept** unless you tick
"Also delete my saved chats" and answer Yes when Halyard asks once more (No is the default). Then every chat Halyard
saved on this computer is deleted for good, with its key in Windows Credential Manager; this cannot be undone, and a
copy of the data folder can no longer be opened either. If Halyard was still running, the chats are kept and the
uninstall says so. Your phone still lists this computer under Linked devices (Halyard gives itself the name "Halyard"
there; an install from before this name came in may show as "Desktop"), until you remove it there (or choose
**Settings > Connections > Disconnect…** in Halyard first). Messages scheduled with Send later are not sent after Halyard
is removed or replaced by an older version.

For the zip or the install command:

```
bin\halyard.exe uninstall
```

removes Halyard from your AI apps and turns off start at login. **It keeps your archive.** Add `--remove-backups` to
also delete the settings backups it lists (`--quiet` prints nothing, as the uninstallers run it). Then close your AI apps, end `halyard-daemon.exe` in Task Manager and delete
the `bin` folder.

Deleting the whole `Halyard` folder also deletes your archive (the `data` folder) for good. Deleting the archive from
the app, with a typed confirmation, is planned; it is not in the window yet.
