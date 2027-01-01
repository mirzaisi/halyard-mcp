# Halyard window: the native side

The window (`halyard`) shows the front end in `app/ui` (docs/APP_UI.md) and carries its calls to the daemon. It holds
no WhatsApp session and no key and decides nothing. It opens a draft for the page and keeps the draft's one-time value
in its own process; a press on Send hands the daemon the draft's id, the hash the page showed and that value, and the
daemon checks them.

| Part | What it does |
|---|---|
| `app/embed.go` | The front end inside the program, file by file. `demo.js` and `app/ui/tools` are left out: without the bridge the page fails to start instead of showing invented drafts |
| `app/window` | The program: Wails v3 window, asset handler, `bridge.js`, the origin check, release settings |
| `internal/appshell` | The bridge, independent of the toolkit: the page's operations mapped onto the daemon's pipe methods, opening drafts and pressing, "Start Halyard", a watch loop |
| `assets` | The logo (`logo.svg`) and the icon drawn from it (`go test ./assets -update`) |

## Toolkit: Wails v3.1.0

Chosen for: no cgo on Windows (`CGO_ENABLED=0`), assets answered in the process with no listener (the TCP server and
MCP modes exist only behind build tags never set), developer tools compiled out by the `production` tag, a raw message
channel that reports the sender's origin, and cgo-free backends for macOS and Linux through the `purego` tag. Compared
on 24 Dec 2026 with Wails v2, webview/webview_go (needs cgo), go-webview2 (we would write the window code ourselves)
and Fyne/Gio (not a web view). It cannot cancel a navigation on Windows; see "Off the network".

## How it works

- **Page and assets.** The handler serves exactly the files in `app.Files` and `bridge.js`, by exact name, GET and HEAD
  only, `no-store`, `nosniff`, and only for the exact host `wails.localhost`. `index.html` gets one
  `<script src="bridge.js">` right before `start.js`, or the page is refused. The page's CSP stays as it is.
- **Messages.** The page uses the raw WebView2 channel: `{id, op, params}` in, answers through `window.__hyReply`,
  events through `window.__hyEvent`. A message counts only when the sending frame and the top document are the
  program's own page. Every message is at most 64 KiB and decoded strictly.
- **The page cannot name a pipe method.** `internal/appshell` has a fixed list of operations: `state`, `drafts`,
  `draft`, `decline`, `send`, `confirm`, `narrow`, `pause`, `privateOn`, `hidingOn`, `pairStart`, `pairCancel`,
  `startDaemon`, `watch`, `chats`, `stats`, `history`, `aiReads`, `clients`, `register`, `unregister`, `snippet`,
  `testRead`, `front`, `setFront`.
- **Opening a draft.** `draft {id}` calls `action.open` with place `window`. The daemon answers the exact frozen
  content, its hash and a one-time value. The bridge keeps the value in memory, gives the page the draft with its hash,
  and never the value. A draft that is no longer pending comes back with the state it ended in (declined, replaced,
  expired, chat removed, pressed elsewhere) when the daemon says so.
- **Send.** `send {id, hash}` presses only a draft this window opened, and only when the hash is the one the page
  showed; it calls `action.approve {id, hash, token, place: "window"}`. Afterwards the window holds no value for it.
  An answer that is not a send draft, or has no value, is never kept.
- **Owner actions (`confirm`).** After the person confirmed the page's dialog, the bridge asks the daemon for the action
  (`policy.set`, `reading.resume_request`, `reading.private_off_request`, `hiding.off_request`,
  `device.disconnect_request`), checks that it is of the one kind the page's action may change (and, for a widening,
  that it changes exactly to the asked list on top of the list the window read), and presses it with the value the
  request returned. Anything else is declined, so it holds no owner slot.
- **Errors.** The page gets codes and plain-word reasons, never daemon text, names or paths (`codes.go`; a test checks
  every daemon text it maps against `internal/approval`'s own errors).
- **State.** From `ping`, `owner.state`, `owner.config`, `app.link`, `policy.get`, `reading.privacy_get`, `hiding.get`
  and `action.list`, always whole, also when the pipe does not answer. Sending is on when the computer is linked and
  WhatsApp has not locked or banned the account. The connection words of `internal/tools/states.go` map to the page's
  link states (locked, banned, a temporary restriction, another program on the link, WhatsApp refusing the connection
  several times). config.json's state comes from the daemon, or, while it does not answer, from the file itself
  (`config.Check`, as `halyard doctor` reads it). "Start Halyard" starts `halyard-daemon` from the window's own `bin`
  folder and turns its exit codes into screens (6 pipe taken, 5 keychain, 8 the archive's key missing, other stopped).
  The watch loop asks every 2 seconds.
- **Start at sign-in** (`setAutostart`, and `autostart` in the State) is done in the window's own process with
  `setup.SetAutostart`, the same code and the same task as `halyard setup --autostart`. The State says on, off, or not
  known (a definition for another install folder), so the page never claims it while it is off. Tests pass a stand-in
  for `schtasks`; no test registers a real task. The trial's window (`HALYARD_TRIAL`, set by `cmd/halyard-trial`) has no
  such switch, because the task name is one per computer.
- **The Send card** (`card`, `setCard`) is the daemon's switch: `card.get` answers `{switch, checked, since}`
  (while the switch was never chosen, the card is on only in the AI apps in `card.Checked`: Claude Desktop so far), the page gets
  `{on, chosen, checked, since}`, `card.set {on}` acts at once; the window reads
  the switch again afterwards and says what is in force. The window uses the shared names `tools.CardGet` and
  `tools.CardSet`. Only a daemon that answers "unknown method" has no card; the page then says this version has no
  Send card. Any other error (or an answer that is not the setting) gives `unreadable: true`: the page says the state
  could not be read and shows neither on nor off.
- **Linking.** `pairStart` opens a pipe connection of its own and calls `pair.begin` there; the bridge asks
  `pair.status` every second, turns each code into the QR module grid (`rsc.io/qr`) and sends only the grid. Why a
  session ended comes from the daemon's stable `reason_id` (a passkey request has its own screen); a locked or banned
  account is refused at `pair.begin` and shown without Try again.
  `pairCancel`, closing the window or leaving the step closes that connection and ends the session.
- **Nothing is logged.** The toolkit's logger is discarded and asset logging is off.
- **Permissions.** Every web view permission is denied (the toolkit's five and every WebView2 kind), so none falls back
  to a prompt.

### Off the network

The web view starts with `--host-resolver-rules="MAP * ~NOTFOUND , EXCLUDE wails.localhost"` and background networking,
updates, sync and pings off; the page has no links or forms; file drops are stopped; context menu, developer tools and
browser keys are off; and a page that is not the program's own cannot use the bridge (origin check). The window makes
no network request of its own.

### Release build only

Build with `-tags production`; without it the toolkit's development mode would turn on developer tools, so `main`
refuses to start such a build. At start the window clears `WEBVIEW2_*`, `FRONTEND_DEVSERVER_URL` and
`WAILS_UPDATER_HELPER*` for itself. The web view's profile is in `<data>/window`.

```
set GOTOOLCHAIN=local& set GOARCH=amd64& set CGO_ENABLED=0
go build -tags production -trimpath -ldflags "-s -w -H windowsgui -X main.version=<v>" -o bin/halyard.exe ./app/window
```

It links no WhatsApp code and no store. Window and daemon versions must match (or both be `dev`).

## Command line

`halyard doctor`, `halyard setup` and `halyard uninstall [--quiet]` (`internal/cli`, plain or `--json`) run without the
window. They change only AI-app configs and start at login; a test checks that `internal/cli` imports neither the pipe
nor the approval package. The window attaches to the console it was started from for these commands.

`halyard --page=<name>` opens the window at a page: `start`, `link`, `chats`, `settings` or `approvals` (`card.WindowURL`; any other
name opens the start). `halyard --draft=<id>` opens it at one draft ("Coming to the front"). The setup card's Open Halyard starts it so, through `halyard-mcp` (docs/DESIGN.md, "The setup
card in the chat"). The window runs once per data folder, with the toolkit's own single instance (`UniqueID`
`halyard.window.` and `paths.InstanceID`): started again, the new process hands its command line to the open window,
which goes to that page and comes to the front, and the new process ends. Only a known `--page` or `--draft` in it
counts, and only the person's own start (no flag) takes the focus.

## Coming to the front

When the AI app that wrote a draft cannot show Halyard's card, `halyard-mcp` opens the window at exactly that draft
(`openDraft` in `cmd/halyard-mcp/draftopen.go`): `halyard --draft=<id>`, the id only in its fixed form (32 lowercase hex
characters, `internal/appshell/front`), never text from the AI or the draft. A window that is open gets the flag from
the second start. It is done only while the setting "Open Halyard's window when my AI app cannot show the card" is on
(on by default): the window writes it to `<data>/window-front.json` (`front`, `setFront`), `halyard-mcp` only reads it;
a missing or unclear file counts as on. The window is raised at most once every 30 seconds, across drafts: a draft made in between waits in the window's list, and its answer says so.

Windows does not let a background program take the keyboard, and the window does not try:

- **Started by the AI app** (`--draft` or a known `--page`): the window is created hidden at its normal size (Windows
  cannot show a window maximised without activating it), never activated by being created, shown, restored or raised.
  It comes up once the page has drawn the asked screen: `bridge.js` posts `halyard:drawn` when `#app` holds it (a
  hidden web view may not paint or run animation frames, so the report does not wait for a frame). Without that report
  it comes up after 2 seconds anyway. Coming up is: restored without activation when minimised (`SW_SHOWNOACTIVATE`),
  put on top and shown with `SetWindowPos(HWND_TOPMOST, SWP_NOACTIVATE|SWP_SHOWWINDOW|…)`, then the toolkit's own
  `Show()` (the window is visible already, so it does nothing there, but the toolkit records it as shown and makes the
  web content visible; a raw show alone leaves it hidden, a black window), then the top place taken back
  (`HWND_NOTOPMOST`, `SWP_NOACTIVATE`), and the taskbar button flashes when it is not the active window. Nothing hides
  or closes it afterwards.
- **Never empty.** The window's background is the page's own (`--ground`, light or dark as the system), and the first
  HTML carries one plain line "Opening Halyard…" (`front.opening`, in the web view's language, no script needed), which
  `bridge.js` removes once the screen is drawn.
- **A second start** with `--draft` asks the page (`window.__hyOpen`): it goes to the draft unless the person typed,
  pressed or scrolled in the last 3 seconds or a text field has the focus, and unless a draft that still waits is open
  (that one stays; the new one is in the list). With `--page` it goes to that page. Neither takes the focus.
- **On the draft's page** (`app/ui/app.js`): a draft that arrives while one is open is added to the list beside it;
  only that list is drawn again, so the draft, a text field being typed in and the focus stay. After Send or Not now
  the next waiting draft opens, with one line on top about the one before ("Sent to …", "Not sent: … set aside"),
  except while a press is still held; with none waiting the outcome shows as before.
- **The switch** is in Settings, under the Send card (`frontPart`, texts `front.*`): no question either way, because it
  only decides whether the window comes up and allows nothing. A window without the setting shows no row.
- **The person's own start** (Start menu, no flag) opens maximised and takes the focus as before, also as a second
  start.
- `halyard-mcp` still calls `AllowSetForegroundWindow` before it starts the window (`setupopen_windows.go`); the window
  never asks for the foreground, so that permission is not used.

Proved without a screen: the order of the calls and that none of them activates (stand-in window, `front_test.go`), the
flags of every `SetWindowPos`, that the front door's files call no `SetForegroundWindow`, `Focus`, toolkit restore or
always-on-top, the hidden start options, the colours against `halyard.css`, the opening line in six languages, and
`openDraft` with stand-ins, and in `app/ui/tools/check.js` (`frontScreens`) the switch, the list that follows new drafts
without moving the screen, the field or the focus, and the next draft after Send and Not now but not during a held
press. Not proved, only the owner's trial at the screen can show it: that the window really never
becomes active (typing in another program keeps going there), that it comes up above the active window and stays
visible after the top place is taken back, that a hidden WebView2 builds the page and reports within 2 seconds, that no
frame is black, and that the taskbar button flashes. macOS and Linux use the toolkit's own calls there, not checked.

## Tests (none opens a window)

- `internal/appshell`: the test binary starts itself again as a real daemon process (`internal/trial`: the daemon wired
  exactly as `cmd/halyard-daemon` wires it, with the fake WhatsApp client, made-up data and a store key in the
  temporary folder) and the bridge talks to it over the real pipe. Covered: daemon not running, exit codes; the first
  chat list as a press; opening a draft gives the page its hash and never the value; another hash or an unopened draft
  sends nothing; Send sends once; a second press is refused; Not now; a draft declined in another view and a chat taken
  off the list are refused and shown as such; widening, pause, resume, private reading, code hiding, disconnect; the
  daemon stopping and starting; linking; the window's lists and AI-app setup; and the end-to-end path from
  `halyard setup` to one sent message through a real `halyard-mcp` over stdio, whose tool list has nothing that opens
  or presses. Against a stand-in on a real pipe: broken answers, slow daemon, that `send` passes exactly the
  opened id, hash and value, the account states and sending, config.json's state, and the Send card switch
  (`status_test.go`); start at sign-in with a stand-in for `schtasks`; exit code 8.
- `app/window`: asset handler, origin filter, release settings, `bridge.js` rules and behaviour (node), every page
  source method exists in `bridge.js`, permissions denied, the logo.
- `app/ui/tools/check.js`: every screen state in every language and look; the Send flow and its refusals; the states
  around the core (start at sign-in, locked and banned accounts, config.json, what Send sent).

## macOS and Linux

The bridge builds everywhere; the window builds with `CGO_ENABLED=0` only with `-tags production,purego`. Linux needs
WebKitGTK; macOS has WKWebView. Sending works the same there (a press, no platform credential), but the window was not
run on either.

## Trial with made-up data

```
set GOTOOLCHAIN=local& set GOARCH=amd64& set CGO_ENABLED=0
<toolchain>\go\bin\go.exe run ./cmd/halyard-trial
```

It makes a temporary data folder, builds the window and `halyard-mcp` into it, runs the daemon with the fake WhatsApp
client and made-up chats, and opens the window. The pairing code is made up (do not scan it); the fake links by itself
after 20 seconds (`-link-after`), or start linked with `-linked`. Sending goes to the fake only. The window's AI-app
step changes only made-up configs inside the trial folder.

## Still open

- Pairing and pipe errors are mapped from English text; codes on the pipe would be sturdier.
- No daemon-made file preview, no group member counts, no `app.watch` (the window polls).
- `app/embed.go` names the front-end files one by one; a new file in `app/ui` must be added there.
- The program file's own icon needs a `.syso`, which the guard refuses until that is decided.
