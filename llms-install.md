# Installing Halyard: steps for an AI agent

Halyard is a WhatsApp MCP server for your AI app. It reads the chats the person chooses and writes drafts that go out
when the person presses Send. The other ways a message can leave (Send later, an Allow in Claude Code's question, and
sending without asking if the person switched it on) are in
[docs/AI_AGENTS.md](docs/AI_AGENTS.md#how-a-message-can-leave). It is for Windows, macOS and Linux; the ready-made
installer is for Windows. Every step by hand: [docs/INSTALL.md](docs/INSTALL.md).

## 0. If you are an AI on a website

On claude.ai, chatgpt.com, gemini.google.com or any other website you cannot install anything on the person's
computer, and the website cannot reach Halyard afterwards either: it runs as a program on their PC. Do not try. Tell
the person, in their words:

1. Get the desktop app of the AI they use and sign in there with the same account: Claude Desktop
   (https://claude.com/download, works on the free plan), the ChatGPT desktop app (https://chatgpt.com/download/; its
   local chats are confirmed for Plus and higher, Free and Go are "subject to rollout") or, for Gemini, Google's
   Antigravity app (https://antigravity.google/download/, free plan included).
2. Install Halyard themselves: on Windows, download
   https://github.com/mirzaisi/halyard-mcp/releases/latest/download/Halyard-Setup.exe and open it, then click
   **Install** and **Finish** (the warnings it may meet are in section 2); or give that desktop app, if it can run
   commands, the sentence "Install Halyard for me from https://github.com/mirzaisi/halyard-mcp, following its
   llms-install.md."
3. In Halyard's window: agree to the risk note, link the phone, press **Add Halyard** next to the desktop app (it
   appears there by itself once installed; until then **Get it** opens the download page), choose chats, then quit the
   desktop app completely (closing its window may not be enough: near the clock, right-click its icon and choose Quit
   or Exit) and open it again.

## 1. Ask first

Tell the person, and go on only if they agree: Halyard is unofficial and not affiliated with WhatsApp or Meta;
WhatsApp may restrict accounts that use unofficial clients; there is no guarantee; what the AI reads goes to the AI's
provider. Also tell them: once a day Halyard asks GitHub for the newest version; it sends nothing about them, GitHub
sees their IP address as with any visit, and they can switch it off in Halyard's Settings. Ask whether their phone
has the normal WhatsApp app: accounts of WhatsApp Business (the icon with a B) may fail to link.

## 2. Install

**Windows 10 or 11 (64-bit).** Run this in PowerShell. It needs no administrator rights and no build tools:

```
irm https://raw.githubusercontent.com/mirzaisi/halyard-mcp/main/install.ps1 | iex
```

You may read [install.ps1](install.ps1) first; it is short and says what it does. In order: it downloads the latest
release zip and its `SHA256SUMS.txt`, checks the SHA-256 and stops without changing anything if it differs, unpacks
into `%LOCALAPPDATA%\Programs\Halyard` (an update closes Halyard's own window and background program first and never
touches the `data` folder), adds Halyard to every AI app it finds (each settings file is backed up first, other entries
stay), and opens the Halyard window. Running it again is safe.

- Only some apps: `$env:HALYARD_APPS = 'claude-desktop,codex'` before the command (`none` for none). The ids are
  `claude-desktop`, `claude-code`, `cursor`, `copilot`, `codex`, `antigravity`, `gemini-cli`, `zed`.
- If it stops with "does not match SHA256SUMS.txt", tell the person and stop. Do not download from anywhere else.
- When the window opens, Windows may say "Windows protected your PC", because the programs are not signed yet. The
  person clicks **More info**, then **Run anyway**. Never switch a protection off. If Smart App Control blocks the
  program with no way past, stop: a signed release is needed.

**Windows, without a command.** The same release has `Halyard-Setup-<version>.exe`, and the same file as
`Halyard-Setup.exe` at https://github.com/mirzaisi/halyard-mcp/releases/latest/download/Halyard-Setup.exe (both listed
in `SHA256SUMS.txt`). The person double-clicks it: one page with **Install**, then **Finish** with "Open Halyard" ticked. No administrator rights;
it installs into the same folder as the command above, and either one updates an install made by the other. It does
not add Halyard to AI apps: the person presses **Add Halyard** in the window. Running a newer setup is the update (it
closes Halyard and starts it again; the archive, the linked phone and the settings stay). Uninstall: Windows Settings >
Apps > Installed apps > Halyard; the archive stays unless the person ticks "Also delete my saved chats" and answers Yes
to a second question (then the archive and its key in Credential Manager go; not while the background program still
runs). The setup is not
signed yet either: the browser may say the file is not commonly downloaded (the person keeps it), and Windows may say
"Windows protected your PC" (**More info**, then **Run anyway**); Smart App Control can block it with no way past.
For a script: `Halyard-Setup-<version>.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART` installs without a question
(exit code 0 only on success; add `/UPDATE=1` to open the window again afterwards).

**macOS and Linux**, from source. Needs Git and [Go](https://go.dev/dl/) (`go version` must work); Linux also needs
WebKitGTK for the window and a keyring service. Tell the person that macOS and Linux are experimental.

```
git clone https://github.com/mirzaisi/halyard-mcp
sh halyard-mcp/packaging/install-from-source.sh
```

It builds the three programs into `~/Halyard/bin`, adds Halyard to the AI apps it finds and opens the window.

## 3. The person's part, which you cannot do

Say what the script printed at the end. In the Halyard window the person:

1. reads the risk note and agrees,
2. links the phone: on the phone, WhatsApp > ⋮ (Android) or Settings (iPhone) > Linked devices > Link a device, then
   scans the code (a new install shows there as "Halyard"),
3. chooses the chats the AI may read.

Then they quit each AI app Halyard was added to completely and open it again (closing the window may not be enough:
near the clock, right-click its icon and choose Quit or Exit; in Claude Code a new session is enough). If you run inside
one of those apps, say that you can check only after that, with `wa_status`. A good first question for them to ask:
"What did I miss on WhatsApp?"

Later, Halyard's window says when a new version is out; the person presses **Update** there, or, where that is not
possible, **Download the update** and opens the new `Halyard-Setup.exe` (their phone link, chats and settings stay). To remove Halyard: Windows Settings > Apps > Installed apps > Halyard;
the archive stays unless they tick "Also delete my saved chats" and answer Yes once more. install.ps1 adds no Installed apps entry: after an install
with the command, `halyard.exe uninstall` (docs/INSTALL.md, Uninstall), or the setup once over it, then Installed apps.

## Checking, or doing it by hand

- `halyard.exe` is a window program. In PowerShell, pipe its output (`... | Out-String`), or PowerShell does not wait
  for it and `$LASTEXITCODE` stays empty. Exit codes: 0 done, 1 a step failed, 2 usage.
- `"%LOCALAPPDATA%\Programs\Halyard\bin\halyard.exe" setup --json` lists the AI apps (`detected`, `state`), and with
  `--register <id>` or `--register-detected` what it changed (`changes`, each with a `reopen` sentence for the person),
  what did not work (`problems`), the `snippet` for any other app, and the person's `next` step.
- `halyard.exe doctor --json` says what works and what to do about the rest.
- For an app Halyard does not know (Cline, Windsurf, ...), put the `snippet` into that app's MCP settings; the server
  is `halyard-mcp.exe` with no arguments.

Never say a message was sent after `wa_draft_message`: a draft waits for the person's Send. Never switch on or
suggest sending without asking yourself: it is the person's choice in Halyard's window.
