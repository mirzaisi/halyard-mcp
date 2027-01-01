# Update check

Proves, with the real built programs of two commits and made-up data, that updating Halyard over an installed
version keeps every message, chat, mark, summary, setting and file, and finds what breaks when it does not. Windows
only. It is not part of `go test ./...` (it needs two builds); run it by hand before a release.

## Run it

From the repository's top folder, with this project's Go (`toolchain\go` beside the repository):

```
set GOTOOLCHAIN=local
set CGO_ENABLED=0
set GOARCH=amd64
..\toolchain\go\bin\go.exe run ./test/update -from <commit of the installed version>
```

- `-to` is the update (default `HEAD`); both are built from `git archive`, so commit what you want checked.
- `-cases C1,C5` runs some cases only; `-keep` keeps the scratch folder (and its test keys) for a look;
  `-reuse-builds` uses the builds already there; `-clean` only removes the scratch folder and its keys.
- It ends with exit code 0 when every case passes. The report is printed and written to `report.md` in the scratch
  folder (`%TEMP%\halyard-update-check`), which is removed at the end unless `-keep` is given.
- About 10 minutes: two builds of three programs, then the cases.

## What it does

1. Builds the three programs of both commits as `packaging/release` does (without the icon), and this folder's data
   maker in each tree. The window is built, but never run: in each test install `bin\halyard.exe` is
   `packaging/installtest/stubapp`, which writes down how it was started (`logs\window-starts.txt`), because
   `halyard-mcp` starts the window when a draft waits there.
2. Makes a test home with the older version. The maker (`maker/`) is a daemon wired like `halyard-daemon` but with
   the fake WhatsApp client, so the home looks linked: thousands of messages (long texts, emoji, Turkish and
   Arabic, quotes, edits, deletions, reactions, media rows with sealed files, voice messages with transcripts,
   status posts; `test/seed` plus `maker/bulk.go`), readable and denied chats, a pause and resume, private reading
   and code hiding switched off, the card switched on, changed `config.json`, the update check off, summaries,
   "read up to here" marks, drafts sent, declined, replaced, changed by the person, refused by WhatsApp, expired,
   left waiting, and a send cut short by a kill, two backups. Then the real older daemon starts on it (its own
   recovery and log) and the older helper reads through it.
3. Runs the cases, each on a fresh copy at the same path, and takes a full inventory before and after each: every
   row of every table (a digest of each), every file with its hash, the integrity check, the settings and chat list
   as the daemon reports them over the pipe, and what an AI reads and searches through `halyard-mcp`.

| Case | What |
|---|---|
| C1 | The update over a running older daemon, as `packaging/windows/halyard.iss` does it: Terminate, rename the programs to `*.old-<time>`, copy, start. Then the AI reads, searches, saves a summary and drafts. |
| C2 | The new daemon is killed during its very first start at several moments, then started normally. |
| C3 | First start with the store read-only, and with the store locked by another program. |
| C4 | The update runs twice. |
| C5 | The archive is damaged (cut to 0, cut to half, header or middle overwritten, missing): it must not be replaced or emptied, and backups and media stay. |
| C6 | An older `halyard-mcp` still open in an AI app talks to the new daemon (also as Claude Code, and its send after Claude's question). |
| C7 | Back to the older programs and forward again, with a message scheduled by the new version. |
| C8 | The older program crashed during a send with drafts waiting, and the update comes next. |
| C9 | A setting switched in the older version (approval in the chat on, then off) stays. |

Every difference between two inventories must be named in `inv.go` (`baseAllowances`) or `expectedSetting` with
its reason; anything else fails the case. A removed or changed archive row always fails.

## Safety

- Nothing connects to WhatsApp: the maker uses the fake client, and the real daemons have no linked session.
- No network: every program gets `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY` set to a closed local port, and the
  update check is switched off in the test home.
- Every program runs from the scratch folder with its own `HALYARD_HOME` and a pipe named
  `\\.\pipe\halyard-update-check-<case>-<random>`; the check refuses a home outside its marked scratch folder or
  inside `%LOCALAPPDATA%\Programs\Halyard` or `%USERPROFILE%\tools\whatsapp-mcp`, refuses a pipe someone already
  answers on, and refuses to start anything next to a `halyard.exe` that is not the stand-in. It stops only the
  processes it started, by their id.
- The store keys go into Windows Credential Manager as the real daemon puts them (`halyard/store-<install id>`, a
  new random id per test home); the check removes exactly those at the end.
- Not done: the setup itself (it was tested on a clean Windows, `packaging/installtest`), and the setup's
  `halyard.exe setup --json` step, which would touch the sign-in task of the real install. Disk full is not
  simulated (it needs a small volume, which needs a system change).
