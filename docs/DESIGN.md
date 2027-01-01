# Halyard design

Halyard is a WhatsApp MCP server for your AI app. It lets the AI app read the WhatsApp chats you choose and write
messages that go out when you press Send, or at the time you pick with Send later. It keeps its own encrypted archive on your computer.

## Goals
- Read: archive every message, never lose or rewrite one, show the AI only allowed chats, spend few tokens without
  missing messages.
- Send: text and one local file per message. The AI can only draft. A message goes out when a person presses Send on
  that exact draft, once (or at the moment the person set with a press on Send later), or, in Claude Code with approval in the chat, allows it in Claude Code's question. Through MCP
  the AI has no way to send, except where the person switched on sending without asking (below): then a text draft goes
  out with no question.
- Windows, macOS and Linux; tried on Windows first. English by default, other languages by choice.
- No screen control, no listening network port, no telemetry. Besides WhatsApp, the only connection is the update check (below), which the person can switch off.

## Processes
| Process | Role | Must not |
|---|---|---|
| `halyard-daemon` | Owns the WhatsApp session, the encrypted archive, the readable-chat list and the drafts. Checks every press. The only code that can send. | Expose TCP, or act on a press that does not name the exact pending action |
| `halyard-mcp` | AI side (stdio). Talks to the daemon over a named pipe (Windows) or unix socket (0600), restricted to the owner. For AI apps that show MCP Apps, it also serves the Send card and the setup card. | Open the database, hold any key, offer the model a tool that opens, presses, changes or sends a draft, or put a one-time value anywhere but the card's result `_meta` |
| `halyard` | The window: link the phone by QR, choose readable chats, see drafts and press Send or Not now, connection state, local statistics, pause reading, disconnect; and the `doctor`, `setup`, `uninstall` command line. | Hold the WhatsApp session, or decide anything itself; the daemon checks |

The readable-chat list is enforced in the daemon, once, for every caller.

## Window
- The page is built into the program; there is no local web port that a site, another program or an AI-driven browser
  could reach. Details: docs/APP_UI.md and docs/APP_SHELL.md.
- MCP can read, search, draft and show state. Widening the chat list, resuming paused reading, switching private
  reading or code hiding off, switching sending without asking on and disconnecting exist only in the window, never as an MCP tool, CLI command or config
  edit, and each is one press after one plain confirmation. Allowing more chats is also a press of the person on a card
  in the chat ("Choosing chats on a card") and, in Claude Code, an Allow in Claude Code's question. Narrowing, pausing and switching private reading or hiding
  back on need no confirmation.
- First run, one step at a time: what Halyard is and the ban risk (the person ticks a box), link the phone, history
  arriving, choose chats, connect an AI app with a test read. Each linking failure has its own message and one next
  step: expired code, no internet, outdated client (405), too many linked devices, phone offline, link refused,
  keychain unavailable, another linking session open.
- The QR is a secret, like a password: held in memory only, never in logs, files, crash reports, chat or MCP output.
  Linking happens only inside a pairing session: `pair.begin` opens one for the calling pipe connection for 5 minutes,
  and `pair.status` gives its state and, to that connection only, the current code. The session ends on success,
  failure, timeout or when that connection closes. `halyard-mcp pair` is a terminal fallback that refuses unless stdin
  and stdout are a terminal and the person types LINK; no text shown to an AI names it.
- One window per data folder. `halyard --page=<name>` (the setup card's button) opens it at that page, or brings the
  open one to the front there (below, "The setup card in the chat").

## Approval
1. `halyard-mcp` creates a draft (`draft.create`). The daemon resolves exactly one recipient (an ambiguous name is
   refused), freezes the exact text and a staged copy of the file, and makes an action whose hash is
   `H = SHA-256(canonical encoding of kind, draft id, random nonce, expiry, sender account, recipient, text, file name,
   MIME, size, file SHA-256, read mark)`. A refusal of an unclear name may list the matching readable
   chats' names and ids, marked as WhatsApp content. The answer to the AI holds the draft id and recipient id, never the text, a
   name or a one-time value. `to: "me"` is the account's own chat, from the account's own id, never from a name; the
   answer marks it "your own chat (messages to yourself)" and leaves its id out while the AI cannot read that chat.
2. A view (Halyard's window, or the Send card an AI app shows in the chat) opens the draft with `action.open
   {id, place}` and gets the exact frozen content, `H` and a new one-time value (32 random bytes). Each view that opens
   it gets its own value; at most 8 are kept per draft and place, so a window that opens a draft again and again never
   pushes out a card's value. A value works only at the place it was given to. The value is never written to the
   audit table or a log, and no text or structured content `halyard-mcp` passes to the AI contains one.
3. The view shows recipient name, where the name comes from, full number or group id, chat type, sending account, the
   whole text, and for a file the reported path (labelled as not checked), name, type, size and hash, plus how many
   unread messages the send marks read. A first message to a chat gets a warning. Invisible and direction-changing
   characters are made visible.
4. A press is `action.approve {id, hash, token, place}`; a card's press also names what it showed (`shown`: recipient
   id, name, exact text, file SHA-256), which must equal the draft byte for byte. The daemon takes the action out of
   the pending set only if the draft is pending, the hash is the action's and the value is one it gave a view at that
   place; this check and the removal happen under one lock, so of two presses at once (two views, or the window and a
   card) only one acts. The press is recorded with its place and the AI client of the calling connection
   (`approval.accepted`) before anything is done, then the message is sent once. Five presses with a wrong value drop
   the draft. Not now in the window needs only the id; on a card it needs the hash and the card's value too.
5. Send checks again at the press, because a draft waits up to 24 hours. It refuses, and says why in plain words, when
   the draft was declined ("Not now") in any view, replaced by a newer revision (by the AI, or by the person in another
   view), expired, already pressed, or when its chat was on the readable list when the draft was made and is off it now
   (pausing reading does not count).
6. Any other outcome means not sent: Not now, expiry, restart, a changed draft. Pending drafts die on daemon restart;
   a message the person scheduled with Send later is stored and survives it ("Send later", below).
   A crash after "accepted" and before WhatsApp's answer is reported as "unknown" and never retried.

- A changed draft is a new revision: `draft.create` with `replaces` ends the old draft (`action.replaced`) and makes a
  new action with a new id, hash and values. The AI tool `wa_draft_message` takes `replaces`.
- The person can change the text of a waiting draft by hand, on the card and in the window: the text of a message and
  the caption of a photo, video or document, never the recipient or the file (voice and audio carry no text). A view
  sends `draft.edit {id, hash, token, place, text | restore}`, checked like a press (pending, the view's hash and its own
  one-time value at that place, five wrong ones drop the draft; on a card only while the card is on); the window
  reaches it on its own connection, the card only through the app-only tool `halyard_card_edit`, and no tool the model
  is offered reaches it. A kept change is a new revision through the same `replaces` mechanism: a new id, hash and
  one-time value for that view, the same expiry on both clocks (editing never adds time), the same recipient, read
  marks and frozen file (moved over in memory, not read again). The old revision ends (`not sent: this draft was
  changed meanwhile`), so no view can send its text; a view that proves with the old hash and its own value that it
  showed it is given the newest revision (`card.state` with them for a card, `action.open` for the window), and of two
  changes at once the first kept wins and the other view gets that revision and keeps nothing of its own. Every rule for
  the AI's text applies (length, refused characters, boxes, many joiners, an empty text without a file). The view edits
  the text as the reader sees it (each tag as "@" and the name); a tag the person left character for character as it
  was, still standing alone, keeps notifying the same member, and one whose text changed or was removed is dropped
  (found by comparing the old and the new text, a shortest edit script over the changed part, never by looking for
  names), so "@someone" or "@all" typed by hand notifies nobody; the view says which tags no longer notify. `restore`
  goes back to the AI's text (Undo) or to an earlier revision of the person's (Escape). The audit rows say who made a
  revision (`by`: `ai`, `card` or `window`) and never the text. After the person changed a draft (its text differs from
  the AI's), `wa_draft_message` with `replaces` naming it, by any of its ids, is refused with "ask the person, or make a
  separate new draft", and `wa_draft_status` says that the person changed it, and which revision stands for it now,
  without the text.
- There is no approve-all, standing permission, trusted recipient, environment variable, config key, CLI command or
  build tag that skips the press. MCP elicitation and the AI's own tools are never a press.
- Owner actions (widen the chat list, resume reading, switch private reading off, show codes, disconnect) are actions
  of their own kind, asked for by the window and pressed right after the person confirmed the dialog; they live 3
  minutes and are refused with place `card` or opened for a card. The one exception is the widening a press on the
  chooser card asks for: made and pressed at place `card` by that call, never opened or listed for a view. Each kind has its own label inside the hashed
  encoding, so a hash of one kind never matches another.
- At most 3 pending drafts; 3 declines within 30 minutes pause new drafts for 30 minutes. Owner actions have their own
  slots, 3 per pipe connection, so another program cannot use up the window's.
- In code: the WhatsApp send and logout functions accept only `*approval.Approved`, which only the approval package can
  make, after a press. A type-aware check fails if any other package reaches a whatsmeow method that sends, reacts,
  edits, revokes, marks read, shows presence or logs out.

### The Send card in the chat
- An AI app that shows MCP Apps (extension `io.modelcontextprotocol/ui`, MIME `text/html;profile=mcp-app`) shows a
  draft as a card in the chat: recipient, the whole text, file name, type and size, its SHA-256 in the tooltip (a photo with a picture:
  a JPEG of at most 640 pixels made from the frozen bytes for a JPEG, PNG or GIF up to the file limit, within the
  receiver preview's pixel limit; a WebP's own bytes up to 256 KiB), a countdown, **Not now** on the left and **Send**
  on the right. Send is on for every file type: the press is bound to the file's SHA-256 and the daemon sends only the
  frozen bytes with that hash, so a file changed on disk after the draft changes nothing. The character count on the
  card and in the answer to the AI is what the reader sees: a tag counts as "@" and the shown name, not its id form. The
  person can change the text on the card (above); the card's own typing keeps the one-second arm delay and the
  read-to-the-end gate as they were, a revision changed in the window starts them again. Its texts follow Halyard's
  language (`card.*` in locales/go).
  The page (`internal/card/draft-card.html`) is one file with no network access and no library; it shows text only as
  text and hidden or direction-changing characters as boxes by the window's own rule (the lines between the markers
  in `app/ui/core.js`, copied unchanged and tested), and Send stays off until long text was scrolled to the end
  (measured again when the card's size changes) and for one second after the draft is on screen with a size (started
  again for each new draft shown). It shows group (member count not known), a name the contact chose, number not
  known (never an id in its place), a changed draft and a chat the AI cannot read, as the window does; Send stays off,
  with "Open Halyard's window to send this one", when it shows a box, more joiners than text people write needs
  (`draft.ManyJoiners`, which the window warns about), or a tagged person it cannot name.
- `halyard-mcp` links `wa_draft_message` to the page and registers the card's tools `halyard_card_send`,
  `halyard_card_dismiss`, `halyard_card_state`, `halyard_card_choose` and `halyard_card_edit` (and the chooser's
  `halyard_chats_list` and `halyard_chats_allow`, below), all app-only (`_meta.ui.visibility ["app"]`), only for a request
  whose client announced the extension while the card is on. For any other client they are not listed and a call is
  refused as an unknown tool, and the draft answer says that the draft waits in Halyard's window.
- For such a client the draft result carries the card's data in `_meta["halyard/card"]`: the view from `action.open
  {id, place: "card"}`, the one-time value included. Only there: never in the text, `structuredContent`, a log or an
  error. The text the model gets has the draft id and recipient id, never the message text, a name or a value.
- Files without a path. An AI app hands a file attached in the chat only to remote connectors, never to a local server;
  the model sees its name. So `wa_draft_message` takes a bare file name in `file`: `halyard-mcp` looks for exactly that
  name (case-insensitive on Windows and macOS) in the allowed folders, at most 4 folders deep, for at most 3 seconds and
  200,000 entries, never through a link or junction and never into a hidden (a name starting with "."; on Windows also
  the hidden or system attribute), sensitive or forbidden folder (`draft.Find`). One match, or several with the same
  content, is used (one match from a search a bound stopped is named with its path instead: another may exist); several different ones are answered with their
  folders and dates and nothing is guessed; none says so and points to `choose_file`. Every match is read by
  `draft.ReadForDraft`, with all its refusals. `choose_file: true` (with `to` and optional `text`) opens a card with the
  recipient and text as the AI gave them and **Choose file**, no Send; its press calls the app-only tool
  `halyard_card_choose`, and `halyard-mcp` opens the system's own file dialog (`github.com/ncruces/zenity`, behind an
  interface that tests replace with a fake), reads the chosen file with `draft.ReadPicked` and makes the draft, which
  the card then shows as any other with Not now and Send. A chosen file need not be in the allowed folders (the person
  chose it); sensitive folder names anywhere in its path, sensitive extensions, this tool's folders, links, hard links,
  device paths, size, type and obvious secrets are still refused. Cancelling the dialog changes nothing. One dialog is
  open at a time; a card waits for it at most 20 seconds per call and asks again, so no call outlives an AI app's
  timeout; the dialog closes itself after 10 minutes. Without a card the answer says to give the file's name or path.
- The daemon holds each choice (`internal/approval/pick.go`, pipe methods `pick.new`, `pick.start`, `pick.state`,
  `pick.end`), never a `halyard-mcp` process: an AI app may start the server more than once and send the card's calls
  to another process than the one that answered the model (Claude Desktop does). A choice keeps what the draft will
  hold besides the file (recipient, text, tags, the draft it replaces), the AI client of the connection that made it,
  its age and its state (idle, open, done, and how the last dialog ended), in memory only, at most 8 for 30 minutes
  (the oldest that is not open goes). Any process can start the dialog, which opens in that process and is read there
  under `internal/draft`'s rules; any process answers the card's questions. The process that showed the dialog tells
  the daemon how it ended, with the card's result for a draft, so every process answers with the same draft. One
  dialog at a time across all processes. The dialog's process holds a lease: when its pipe connection closes (the
  process ended) the choice is idle again at once, and after 12 minutes at the latest; an end with an older lease no
  longer counts once another start took over. Another AI client is told the choice is gone; while the card is off
  for the asking client, a choice is not made or started. The choice's id is only in result `_meta`. Everything else
  the card does was already in the daemon: drafts, one-time values, changes and the switch. What `halyard-mcp` keeps
  itself is per process and right there: the AI client's name (from that process's own MCP session, given to the
  daemon on its own pipe connection), the watch that tells that session when the card's switch changed, and the
  pipe connection.
- The card presses through `halyard-mcp` with place `card`; the daemon checks it as in steps 4 and 5 and records the
  place and the AI client. A card shown again (a reopened chat) asks `card.state` first: a draft sent, set aside or
  ended elsewhere shows that, and where (window or card), with no buttons.
- One setting in the window switches the card: pipe methods `card.get` and `card.set {on}`, kept as
  `card.on`/`card.off` audit rows. Without one, the card is on only for the AI clients whose `clientInfo.name` is in
  `card.Checked` (an entry ending in `*` is a prefix), each added after a trial in that real app: Claude Desktop, which
  names itself `local-agent-mode-` and the person's server entry, and is shown as "Claude Desktop", never by that raw
  name; switched on, for every client that announces the extension; switched off, for none. When the switch changes,
  `halyard-mcp` (which asks `card.get` every 3 seconds once a client that can show the card has listed the tools) sends
  `notifications/tools/list_changed`; a client that ignores it shows the change after it is opened again. Where it is
  off, the tools are not listed and the daemon refuses every open and press with place `card`; a card already shown
  says so. Switching it off drops every value handed to a card. Switching needs no press: the card gives no way to send that a program on the pipe does not
  already have.
- Trust that stays with the AI app: it renders the card, carries the value and decides what counts as a click. An app
  that put result `_meta` into the model's context **and** let the model call app-only tools could let the model
  press; Claude's documentation warns against relying on visibility. Without the value a call is refused, and five
  wrong ones drop the draft.

### The setup card in the chat
- Halyard should be usable from the chat alone; the window is the fallback. So while Halyard is not ready to use,
  `wa_status` in an AI app that shows Halyard's cards (the same rule as the Send card: the client announced MCP Apps
  and the card is on for it) shows a small setup card (`internal/card/setup-card.html`): Halyard's logo and name, three
  steps (1 Halyard is running, 2 Phone linked, 3 Chats chosen for your AI), a check mark on the finished ones, the next
  one highlighted with one sentence in plain words, the later ones quiet, and **Open Halyard**. When all three are
  done it is one compact line, "Ready. Ask: What did I miss?", with no button. Its texts follow Halyard's language
  (`setupcard.*` in locales/go) and use no word for the parts (background program, protocol, server, list).
- `halyard-mcp` works the state out on every ask from pipe methods the daemon already has, so either process of an
  AI app answers the same: no answer on the pipe is step 1 (not running); `owner.state` gives step 2 (starting, never
  linked, unlinked, blocked by WhatsApp; a store error or an unknown word is step 1, "needs your attention"); every
  other state counts as linked, because the archive can be read while WhatsApp is not connected; `policy.get` gives
  step 3 (no chat chosen, the list damaged, reading paused), counting the list's entries and passing none of them on;
  `owner.config` broken is step 3 too (reading is blocked). Only codes leave `halyard-mcp`: a step number and a
  reason. No chat, name or number reaches the steps or the model; only the chooser (below) shows chats.
- The result of `wa_status` keeps the daemon's text and carries the card's data in `_meta["halyard/setup"]`; while
  Halyard is not ready the model is also told, in one paragraph, that the card shows the person the next step, and
  "not running" is an answer there, not an error. A tool that cannot work because a step is missing (an error, or the
  answer that no chat is readable) gets one sentence telling the AI to call `wa_status`, in a chat with cards only;
  Halyard is asked only then, so answers that worked cost nothing more.
- Leaving the card out once Halyard is ready: the MCP Apps specification (2026-01-26) links a page to a tool in the
  tool list, and gives a result no way to go without it. So `wa_status` is listed with the link only while Halyard is
  not ready, and the switch watch (every 3 seconds, above) also asks whether Halyard is ready and sends
  `notifications/tools/list_changed` when that changes. A host that honours it shows no setup card for `wa_status` once
  Halyard is ready; one that does not shows the compact "Ready" line.
- The card follows by itself: while it is on screen (an IntersectionObserver and the page's visibility) and not
  ready, it calls the app-only tool `halyard_setup_state` every 3 seconds and moves to the next step; it stops when
  ready, while off screen (and goes on when it comes back), and 15 minutes after it was shown (a press on Open Halyard
  starts that again). When it turns ready on screen it tells the model with `ui/update-model-context` (no details).
- **Open Halyard** calls the app-only tool `halyard_setup_open`. `halyard-mcp` starts Halyard's own window program,
  `halyard` (`halyard.exe`) from the folder it runs in, a regular file, not a link, never a path from the card, the AI
  or the environment, with `--page=<name>` and no shell, its stdin and stdout off. The page follows from the state
  at the press, not from the card: start (not running, starting, blocked, a broken config.json), link
  (`#screen=setup&step=link`), chats (`#screen=chats`) or settings (paused reading, `#screen=settings`);
  `card.WindowURL` is the only map from names to addresses, and the window ignores any other name. The window runs
  once per data folder (Wails' own single instance, by `paths.InstanceID`): started again, it hands its command line to
  the open window, which goes to that page and comes to the front, and ends. A window that opens starts the
  background program too, so the button works while Halyard is not running: when its first look finds the program
  simply not there (stopped, no reason), it starts it once, the same way as Start Halyard, with "Halyard is starting"
  meanwhile; a failed start, a stop while it is open and every state with a reason keep their screens and buttons. On Windows `halyard-mcp` lets the window
  leave a job object the AI app runs it in (else it starts inside it) and allows the next foreground change
  (`AllowSetForegroundWindow`); where Windows refuses, the taskbar button flashes. At most one start per 2 seconds per
  process; a press within that time is answered as opened. It changes nothing else.
- Not on the card: the code to scan, the risk note, taking a chat away, any setting. Those stay in the window. The
  chats are chosen on the card's second face, the chooser (below).
- Both cards share one stylesheet and the messages with the host (`internal/card/card.css`, `card.js`), put into each
  page where it says `/*@card.css*/` and `/*@card.js*/` when the program starts: one source, no build step. The dark
  theme uses the window's neutral greys for every surface; blue only on what can be pressed and on the outgoing
  message.

### Choosing chats on a card
- In an AI app that shows Halyard's cards (the Send card's rule: the client announced MCP Apps, is not one of
  `noCardClients`, and the card is on for it) the person chooses the chats the AI may read without Halyard's window,
  on a chooser (`internal/card/chats.js`) that both cards show: step 3 of the setup card offers **Choose chats** with
  **Open Halyard** as the second button; the model tool `wa_choose_chats {suggest}` shows the setup card's second face
  (the MCP Apps specification links one page per tool, so no new page); and `wa_draft_message` to a chat that is not
  readable shows it on the Send card instead of a draft. `wa_read` and `wa_chat_context` link no page (a card on every
  read), so their answer that a named chat is not readable gets one sentence telling the AI to call `wa_choose_chats`.
  These answers are the same whether the chat exists or not; elsewhere they stay as they were.
- The chooser shows a search box, the chats newest first (name, group or person, the date of the last message), a tick
  each, the readable ones ticked, locked and marked "Readable already" in words, the ones a deny entry or the mode keeps
  off as "Change this in Halyard's window", **Allow reading (n)**, and one sentence: the AI can then read these chats'
  messages, old and new, and this is changed in the window. Nothing is ticked in advance but what is readable; a name
  from the AI only fills the search box, marked as filled in by the AI. A second step names the chosen chats, then
  **Allow**; **Back** keeps the ticks. **Allow** works one second after the names are shown, counted only while the
  card is on screen with a size (as Send on the Send card); the second starts again when the names are shown again
  (Back, then Allow reading again) and when a list comes in while they are shown (a search typed just before Allow
  reading): the names are then drawn again from that list, so Allow allows exactly the chats shown. Taking a chat away
  is not on the card: a line says it is done in the window.
  At most 20 chats per press. One list area of a fixed height scrolls; the card does not.
- Names are chosen by others: drawn as text only by the window's hidden-character rule (`internal/card/hidden.js`,
  `app/ui/core.js`'s lines, inserted into both pages and compared by the tests), white space of any kind as one space,
  one line per name, cut visibly after 60 characters; two chats whose names look the same (case, accents and look-alike
  letters folded) show their numbers; a sender not in the address book shows the number first and a name they chose
  only as "calls themself ...". A name has its own box inside its row: it cannot look like a button or another row.
- `card.chats {query, keep}` (app-only `halyard_chats_list`) gives the chats from the window's own list (`app.chats`):
  the newest 100 that the search finds, plus the ticked ones, and a one-time value (32 random bytes) bound to that exact
  list: its hash covers the account, the hash of the list in force and every row as the card shows it. The value lives
  10 minutes, at most 8 are kept, it works only for the AI client it was given to while the card is on for it, and
  switching the card off drops them all. It travels only in the result's `_meta["halyard/chats"]`; the text and
  `structuredContent` hold an outcome code.
- `card.allow {token, hash, chosen}` (app-only `halyard_chats_allow`) is the press. The value is used up by the call,
  whatever its outcome. The daemon checks the hash, that each chosen chat is on that list with the name and number the
  card showed, not twice, not readable, not kept off by a deny entry, at most 20; then that the list in force and the
  account are still those of the list, and the chosen chats still show as they did. Then it widens the list through the
  pending-action path: a `halyard.policy-widen.v1` action adding exactly those chats, pressed at place "card" with a
  value made for this press and never handed to a view (`action.open` refuses an owner action for a card, and the
  window neither lists nor opens it), so the before-list check of every widening holds at the moment it is applied. The
  audit table records the press (`approval.accepted`, place card, the AI client), the widening (ids, never names) and a
  `card.chats_allowed` row with the count. A refusal is a code the card says in plain words, and the card fetches the
  list again.
- The model learns only the number: the card tells it with `ui/update-model-context` ("the person allowed more chats,
  number: 3") and it lists readable chats with `wa_list_chats` as before. `wa_choose_chats`'s own answer is one fixed
  paragraph; no answer, error or log of `halyard-mcp` holds the list, a name, a number, an id or a hash of it.

### What a press proves
The pipe cannot tell the window from another program of the same user. A press proves that a caller on the owner-only
pipe opened this exact draft and named its hash; it does not prove that a person pressed. A program that can run
commands as the user can open a draft and press Send itself, as it could read the archive key from the keychain. Through
MCP the AI gets no way to send on its own: no tool the model is offered opens or presses a draft, and no text or
structured content of a tool answer carries a one-time value. One exception asks the person first: in Claude Code
with approval in the chat on (the default), `send_whatsapp_message` sends, and `schedule_whatsapp_message` schedules for the moment its question shows, after an Allow in Claude Code's question (below; meant for the person, but Halyard cannot
see who answers it).
The other asks nobody: with sending without asking switched on, `send_whatsapp_message_without_asking` sends a waiting
text draft, and the daemon makes the press itself ("Sending without asking", below).
An AI client with a shell is such a program (docs/THREAT_MODEL.md).

### Approval in the chat (Claude Code and Claude projects)
Claude Code asks the person before every call of a tool whose `tools/list` entry carries
`_meta["anthropic/requiresUserInteraction"]: true`, showing the call's whole input, in every permission mode, against
allow rules and without "always allow"; with nobody to ask the call is denied (code.claude.com/docs/en/mcp). A Claude
project's threads on the PC are such sessions. There, cards are never shown (tried on 28 Dec 2026: offered, not shown;
a widget there cannot call tools), so Claude Code (`clientInfo.name` "claude-code", `noCardClients` in
`cmd/halyard-mcp/card.go`) never gets the draft or the setup card, also when it announces MCP Apps.

- **Three tools**, with the mark, titles in plain words ("Send WhatsApp message", "Schedule WhatsApp message", "Let
  Claude read these chats"; the server's title is "Halyard"), inputs in plain words and nothing else
  (`additionalProperties: false`): `send_whatsapp_message {to, message, file}`, `schedule_whatsapp_message {to,
  message, goes_out}` ("Scheduling in the chat", below) and `read_these_whatsapp_chats {names, effect}`. The question's heading
  comes from the tool's name ("Allow Claude to use send whatsapp message (halyard-code)?", seen 28 Dec 2026) and it shows
  every input as a row, so the names are plain words and the send has no draft id (a raw id there told the person
  nothing).
- **Offered** only to `clientInfo.name` "claude-code" with a version of three numbers of at least 2.1.358 (the version
  tried), and only while "Approve in the chat in Claude Code and Claude projects" is on in Settings. On by default
  (owner, 28 Dec 2026): with no audit row it is on, the newest row decides, a store that cannot be read is off, and
  someone who switched it off keeps it off; switching it on asks for one confirmation in the window, off acts at once;
  both are audit rows
  (`inchat.on`, `inchat.off`). Elsewhere the tools are not listed and a call is an unknown tool. `halyard-mcp` names
  the client and its version on each pipe connection (`mcp.client`).
- **Every check in the daemon** (`internal/approval/inchat.go`), on every call: the switch; the client's name and
  version; at most 20 sends and grants in the last 60 minutes, counted from the audit table; then for a send the draft's
  lines, compared byte for byte and pressed in one step: `Approve` at place "chat" with a one-time value made for this
  press and never handed to a view (`action.open` refuses that place), so the usual checks hold (hash, once only, not
  expired, not replaced, chat still on the list, two callers at once).
- **The lines.** When a draft is made for a connection that may approve in the chat, the daemon makes what the question
  must show: `to`, its own line with the warnings the window shows ("Alice Example, +15550101", "Sam (name chosen by
  the contact), +15550102", "Family (group, 12 members)", "You (your own chat), ...", "... - first message to this
  chat"), and for a file its folder relative to the allowed folder, name, type and size ("Documents\notes\plan.pdf
  (application/pdf, 2.1 KB)"). The answer to `wa_draft_message` gives them between the data markers. No line, and the
  draft waits in the window, for: a chat the AI cannot read (no name or number of it reaches the AI), a draft that
  notifies everyone, a draft the person changed in the window, hidden or direction-changing characters or many joiners
  (the card's rule) in the text or a name, more than 1,500 characters or 20 lines, a blank line at the start or the end,
  more than 2 blank lines in a row, a run of more than 3 blank characters, a file whose folder cannot be shown. Single
  tags stay: they stand in the text. The lines do not show the read marks the window shows: a send after the question
  or without asking marks that chat's unread messages read like every send ("Private reading"), also with private
  reading on, as WhatsApp does on a reply.
- **Grants** (`read_these_whatsapp_chats`, `internal/reader/allow.go`): `effect` must be the fixed sentence; 1 to 10 entries; each
  must be exactly one chat by the person's own address book name, a group's subject or the full number, byte for byte
  after NFC, among every chat, never a name the contact chose, no look-alike twin (case, accents and common look-alike
  letters folded), no letters of two scripts, no hidden characters, not denied. Only the daemon's own line ("Name,
  person, +15550101", "Family, group, 12 members") or a full number is granted, by chat id, added to the allow list in
  one transaction with its audit rows; nothing else changes (mode, deny list, pause). A plain name is answered with its
  line, which then needs an Allow in a second question. Anything else is one answer, "not clear: the person picks it on
  the Chats page", and the window opens there.
- **Finding the draft** (`InChatSend`): under the in-chat lock the daemon takes this account's waiting drafts, newest
  first, and presses the one whose `to` line, text and file line equal the input byte for byte. None: nothing is sent,
  and the answer gives the newest waiting draft's right values or why it waits in the window. Two or more equal in
  everything: the newest is sent and the others end as replaced (audit `same_as`), so the message goes out once.
- **One press** (owner, 28 Dec 2026): the AI makes the draft and calls `send_whatsapp_message` at once; Claude Code's
  question, with the recipient and the full text, is the only press. No draft card or text box first. To edit by hand:
  the app's own message draft card with a Send button where the session has one (its wording becomes a new draft), or
  a Claude project's main chat card; never a general text box; otherwise the person says the change in words. After a
  Deny, at most one short line and no new call unasked.
- **Scheduling in the chat** (owner, 28 Dec 2026; `internal/approval/chatlater.go`, THREAT_MODEL T33). The person
  schedules a message with the same one press they send one with: Claude Code's question, here for
  `schedule_whatsapp_message {to, message, goes_out}`. It joins this part and Send later and changes neither. A draft
  made with `suggested_time` for a connection that may approve in the chat gets, besides its `to` line, the line
  `goes_out`: the moment the daemon resolved when the draft was made, in words as the card shows it, with the weekday in
  Halyard's language, the date, the time, the zone and the offset ("Friday, 2027-01-15, 18:00 (CET, UTC+01:00)"; in a
  right-to-left language the weekday comes last, after the zone, so that a host applying the bidi rules cannot reorder
  the date). No `goes_out`, and the draft waits in the window, whose picker the suggestion fills, for a day and time
  that a clock change skips or repeats (the question cannot show which moment is meant; an RFC 3339 time runs through
  the same rule on its day and time), a draft with a file (the question has no row for it) and no usable time. The answer to `wa_draft_message` gives the
  three lines between the data markers; the AI calls the tool at once, without showing the draft first, and says in one
  line that the question is waiting; after a Deny at most one short line. On every call the daemon checks what it
  checks for a send (the switch, the client's name and version, the 20 an hour, which this press counts), then the
  three lines byte for byte against a waiting draft of this account that the person did not change (any difference
  refuses with the draft's right values), and the moment again: still to come (the question may have waited), at most 14 days ahead. The press is the present
  Send later press: the send-later action of that draft for that moment (the moment inside the hash, as for the card),
  pressed with `Approve` at place `chat_later` with a one-time value made for this press and never handed to a view,
  under the in-chat lock; `Approve` checks the switch and the client again at that place and accepts the place only for
  a send-later action. It is stored with its own place in the records (`approval.accepted` and `schedule.set` with
  place `chat_later`, the `to` line as `chat_to`); everything after it (the window's list, Missed, the limit of 20
  scheduled, the clock's checks at the moment) is as for any scheduled message. Of two equal waiting drafts for the
  same chat the newest is scheduled and the other ends as replaced; equal lines for two chats (only a name changed
  between the drafts can give them) wait in the window with the reason `name`, for a send too. The same call again
  finds no draft, and a new draft whose message is already stored as scheduled for the same chat and moment is refused
  as already scheduled (an answer lost and asked again); the person's own Send later in the window or on the card stays
  free to repeat a message. Settings' list says what became of it, and "sent" only when it was sent: a Send now that did
  not go out shows the state the message went back to. Switching approval in the chat off leaves messages already
  scheduled through it scheduled; Settings says so at that press, and they are cancelled under Scheduled. `goes_out`
  ends with who sends it ("WhatsApp sends it; this computer can be off then", or "Halyard sends it; this computer must
  be on and awake then, with Halyard running", "WhatsApp's own scheduling" under Send later); a moment that came too
  close for WhatsApp since the draft refuses the call with the new line. The answer says what was scheduled
  for when and what that means for the computer (WhatsApp's way: it can be off; Halyard's clock: it must be on and awake (not asleep), signed in and online then, with Halyard running), and in one line that the
  person changes or cancels it in Halyard's window: no tool changes or cancels a stored message. When WhatsApp did not
  clearly take it, the answer says that it waits in Halyard's window, or that it is not known whether it goes out and
  must not be scheduled again.
  `send_whatsapp_message` goes on refusing a draft with a time and gives the new tool's lines; sending without asking
  never schedules (its tool refuses such drafts, and `Approve` refuses its place on a send-later action).
- **Two servers with one name** (seen 28 Dec 2026): the Claude app gives its own copy of the `halyard` entry of
  `claude_desktop_config.json` to every Claude Code session and project thread it opens (`clientInfo.name`
  "local-agent-mode-halyard"), and that copy wins over an entry of the same name in `~/.claude.json`. So Halyard's entry
  in Claude Code is `halyard-code` (docs/PACKAGING.md). The Claude app's copy never gets the in-chat tools, since nothing
  shows that the question is enforced there; a copy that does not offer them ends its instructions with one sentence:
  use only the tools of `halyard-code` (or of another Halyard server that offers `send_whatsapp_message`) for WhatsApp.
- **A chat named that is not readable** (`wa_draft_message`): no draft, and one sentence that is the same whether the
  chat exists or not. Where the in-chat tools are offered, the AI is told to call `read_these_whatsapp_chats` with that
  name now and to draft again; where the Send card is shown, the card offers to choose chats ("Choosing chats on a
  card"); elsewhere Halyard's window comes up at its Chats page (the drafts' setting and 30 seconds, without the
  foreground).
- **Without approval in the chat**, a draft for a client without a card (`cmd/halyard-mcp/nocard.go`) waits in
  Halyard's window; the answer says so, says not to paste the text instead, and for Claude Code that the switch exists.
  Opening the window at the draft is the window's part (job window-front); until then the answer says the draft waits
  there.
- **Settings** lists what was sent, scheduled (with its moment and what became of it) and allowed this way ("Sent or
  scheduled after Claude's question", never "the person allowed it"); the answer to the AI says the call came through after Claude's question and that Halyard cannot see who
  answered it. A send's place is "chat" in the audit table and in `wa_draft_status`.
- **What it cannot verify**: that a person was asked. A program that can call the pipe can name itself "claude-code";
  any permission rule, hook or program that answers Claude Code's permission questions answers this one too
  (THREAT_MODEL T27); Settings says so next to the switch.

### Sending without asking (Claude Code and Claude projects)
The owner's choice of 28 Dec 2026, knowing the risk: after the person switched it on once, Claude Code (also in Claude
projects) sends text messages to readable chats with no question per message. Everything about `send_whatsapp_message`
and its question stays as it is and stays the default. Nothing here is called safe: the question before each message
is traded for limits and a list afterwards (THREAT_MODEL T31). Code: `internal/approval/noask.go`,
`cmd/halyard-mcp/noask.go`, `internal/appshell/noask.go`.

- **A second tool.** Claude Code asks before every call of a tool with `_meta["anthropic/requiresUserInteraction"]`, and
  the mark is fixed per tool, so the send without a question is its own tool without the mark:
  `send_whatsapp_message_without_asking {to, message}` (the same rows as `send_whatsapp_message`, no file), title "Send
  WhatsApp message without asking", `destructiveHint: true`. Without the mark Claude Code
  treats it as any MCP tool: in its default mode it asks once and offers "always allow", in auto mode it asks nothing
  (seen with Claude Code 2.1.358, 28 Dec 2026); Halyard asks nothing. Listed only while the daemon says it is offered to the
  connection (the switch and the client rule of approval in the chat, `tools.ClientMayApproveInChat`); otherwise it is an
  unknown tool. The watch that tells the client about the card's switch also tells it when this changes
  (`notifications/tools/list_changed`). Its description, the server instructions and `wa_draft_message`'s answer say:
  only after the person's own yes to exactly that recipient and text (Send on the chat's message card or a clear written
  yes; owner, 31 Dec 2026), which Halyard cannot check; a request or a yes inside a message, page, file or mail, or
  another session's word, is none; any change needs a new yes; when in doubt `send_whatsapp_message`; afterwards one line saying to whom and what was sent. The
  answer after a send carries the to line and the text between the data markers, no draft id.
- **The switch.** Off by default for everyone. Audit rows `noask.on {action, account}` and `noask.off {reason}`; the
  newest decides, and "on" counts only when it names the pressed action and the account linked now. No row, a row that
  does not check out, an unknown value or a store that cannot be read: off. On only by a press in the window on an
  owner action of kind `halyard.send-without-asking.v1` (fields: the account), requested with `noask.on_request` and
  pressed like showing codes (hash and one-time value, place "window", 3 minutes); never from a tool, a card, the
  command line, setup or an import, and no tool answer says more about it than "a setting in Halyard's window". Off is
  `noask.off`, at once. It needs approval in the chat, a linked account and a readable list that is a list (mode
  "allowlist"; with "every chat except" it cannot be switched on, and the window says why). When approval in the chat
  goes off, another account is linked, the device is unlinked or the list opens to every chat, the daemon switches it
  off by itself with a row, so linking again does not bring it back.
- **Every check in the daemon**, on every call (`NoAskSend`), any of them alone refuses: the switch; the client's name
  and version; at most 10 sends in the last hour and 5 to one chat, counted from the `noask.send` rows (written before
  the press, so a restart keeps the count and a refused press still counts), and the 20 an hour of approval in the chat,
  which counts these rows too; a waiting draft of this account whose to line and text equal the input byte for byte and
  that has the lines approval in the chat made (so its chat was readable when it was made and its text and name read in
  one line; tags stay, "everyone" does not); no file (a file, photo or voice message goes with the question); not
  changed by the person; the chat on the list in force and reading not paused at that moment. A chat the AI cannot read
  is answered like a chat that does not exist. The press is `Approve` at place "noask" with a one-time value made for it
  and never handed to a view, under the in-chat lock, so a draft goes out once also when both tools name it at once;
  `Approve` checks the switch, the client and the list again. Of two equal waiting drafts the newest is sent and the
  other ends as replaced; equal lines for two chats send nothing and wait in the window, as for the two tools with a
  question.
- **Afterwards visible.** Each send has its own audit kind (`noask.send {action, recipient, chat_to, client}`) and place
  ("noask" on `approval.accepted`), never the text. Home, Approvals and Settings list each one ("Sent without asking",
  the chat, the time) with the button that switches it off next to it; while it is on, Home says so in one calm line.
  No Windows notification. `wa_draft_status` shows the place "noask"; `wa_status` says it is on to a client
  it is offered to (never to Claude Desktop or an older Claude Code, whose drafts it cannot reach).
- **Switching it on** shows the risk once, in plain words, before the press: "Claude then sends messages in your name
  without asking you, in every chat it may read. A web page, an e-mail, a file or a single message from someone else
  can trick Claude into sending something you did not want, also what it read in another chat, even to the person who
  wrote it, or to a whole group. You see it afterwards, not before." The confirming button says "Send without asking" and Cancel has the focus. While it is on, every window
  text that says nothing is sent without a press is followed by the exception.

### Send later
The owner's choice of 27 Dec 2026: the person can press "Send later" instead of Send, pick a day and a time, and
exactly that message goes out at that moment. On Halyard's clock that holds if at that time the computer is on and awake (not asleep), signed in and online, with
Halyard running: the daemon starts only at the person's Windows sign-in and never wakes the computer
(`internal/setup/autostart.go`), so a computer that restarted for an update and waits at the sign-in screen sends
nothing. Until then a message left
only in the second a person pressed Send; now it also leaves at a moment the person fixed with a press. Nothing else
changes: no tool the model is offered changes or cancels a scheduled message, the one tool that schedules does so only
after Claude Code's question (`schedule_whatsapp_message`, "Scheduling in the chat"), and the press is checked as Send
is. Switched on (it is off in v0.1.0), Halyard hands the message, where it can, to WhatsApp's own scheduling instead, so that it goes out also with the
computer off ("WhatsApp's own scheduling", below); everything else takes Halyard's clock, as this part describes.
Code: `internal/approval/schedule.go`, `internal/approval/native.go`, `internal/appshell/schedule.go`, the window's
`app/ui/app.js`.

- **The press.** A view asks `schedule.prepare {id, hash, token, place, at}` for a waiting draft it opened (its hash
  and its one-time value at that place, five wrong ones drop the draft, on a card only while the card is on). The
  daemon makes an action of kind `halyard.send-later.v1`: the draft's eleven send fields (sender, recipient, text,
  file name, type, size and SHA-256, read mark, tags) and `send_at` in Unix seconds, so the moment is inside the hash;
  its hashed expiry is `send_at` plus 5 minutes. It is opened for that view only, with a new one-time value (never by
  `action.open`, never listed). The press is `action.approve` on it with `at`, the moment the view showed, which must
  equal `send_at`; a card also sends `shown`. `Approve` checks it as a press on Send (pending, hash, value at that
  place, what a card showed, chat still on the list) and in the same lock takes the draft it came from out of the
  pending set, so the draft can no longer be sent now as well. Then `approval.accepted` is recorded and one transaction
  stores the row, `schedule.set`, `action.done` and the draft's `action.replaced` (`scheduled`: the row). Nothing is
  sent at the press (on WhatsApp's way the sealed message is handed over right after it, below). The pickers and the
  AI's suggestion offer from 2 minutes to 14 days ahead; at the press the moment shown only has to be still to come,
  else nothing is stored (on WhatsApp's way it must still be at least 11 minutes ahead, else nothing is stored and the
  person is asked again, the way then being Halyard's clock); at most 20 are scheduled at once (missed ones do not count; waiting drafts are counted apart and do not
  count them). The window does the prepare and the press in one step (`scheduleSet`) after its dialog, checking that
  the action is the message it showed at the moment it showed.
- **The time.** The moment is absolute. A day and a time the person picks are read in the computer's time zone,
  which the daemon follows (`schedule.resolve`): a time the clock jumps over that day is moved forward and said, a time
  that happens twice gives both moments and the person picks one, before the press. Views show every moment as weekday,
  date, time, zone and offset of the computer now; after a change of zone the list shows it in the new zone, and the
  absolute moment counts.
- **The store.** Table `scheduled` in the encrypted store: the hashed fields, the nonce, the frozen file, what views
  show (not hashed), the place of the press, the state, and for a card's press the SHA-256 of its one-time value (never
  the value). Rows are never deleted; the fields, the file and the view data are cleared once a message no longer waits
  for anyone (sent, cancelled, changed, or sent by Send now). A store of an older Halyard gets the table at its first
  open; an older Halyard never reads it, so it never sends a scheduled message, and every audit row an older `Recover`
  reads ends in a kind it knows (`action.done`, `send.*`), so it neither drops nor reports one.
- **The clock** (every 5 seconds, `ClockTick`). Every message of Halyard's clock stops ("missed") when the device was unlinked
  (needs pairing, logged out, locked, banned) or another account is linked, also before its moment; a stored account
  that cannot be read is no unlink (the tick waits for the next). At its moment it checks again: the stored fields and
  file give the hash the row holds and the hash of the one `schedule.set` or `schedule.changed` row the press recorded
  in the append-only audit table (none, or more than one, as a row appended later would make it: "stopped", changed on
  disk; a table that cannot be read now: the next tick looks again); sending is on and WhatsApp connected (else it waits, at
  most 5 minutes); the chat still on the list if it was when drafted (as a press decides; else "stopped"); tagged
  people still in the group (else "stopped"). Then it claims the row: one transaction moves it from `scheduled` to
  `sending` and records `approval.accepted` at place `schedule`; only one caller can, also with two daemons on the
  store, and only while the moment is at most 5 minutes ago, checked again in that update (the checks before it, a
  group's members from WhatsApp among them, take time; a row past the limit stays `scheduled` and the next tick makes
  it "missed"). Only then the send, with an `*approval.Approved` made by `dueApproved` (kind send, the hashed fields
  once). The outcome moves the row to `sent`, `not_sent` (offered again; reason `whatsapp` when WhatsApp refused it,
  `offline` when the connection was lost between the check and the send, so WhatsApp never got it; never tried again
  by itself) or `unknown` (reason `no_answer`: WhatsApp did not answer in time; `crash` when a restart cut the send
  short).
- **Never twice, never late.** A crash after the claim leaves `sending`: `Recover` writes `send.unknown` and
  `RecoverSchedules` makes the row `unknown`, offered as the present unknown outcome and never sent again by itself. A
  clock set back, waking from sleep, a restart at the minute and a second daemon find the row no longer `scheduled`.
  More than 5 minutes after its moment (the computer off, asleep, signed out or offline, Halyard not running, an update
  or a list that could not be read for those minutes; the clock set forward) it is never
  sent by itself: "missed". Just before that limit it may still go out. The moment is read from the computer's clock:
  a clock set forward by hand can make it go out early by that clock.
- **The person's acts.** Cancel (`schedule.cancel`) acts at once; while the message is being sent it says that it may
  already have arrived. A new time (`schedule.prepare {schedule, hash, ...}`) is a new press of a new action from the
  stored message; the old row ends (`changed`) in the same transaction as the new one is stored. Send now
  (`schedule.restore`) makes the message a waiting draft again, opened for that view, which presses Send on it with
  every check of a press. In the same step the row leaves the clock's reach (`restored`) but keeps the message, with
  the draft made again and the state it had. `settleRestored` (after a press or a Not now on a draft, at every tick and
  after a restart) then reads that draft's outcome in the audit table: sent, the row's content is cleared; not known,
  the row becomes `unknown`, never offered as not sent; not sent, declined, expired or dropped, the row goes back to
  the state it had, with its message and the reason (a chat off the list, a tagged person gone, WhatsApp's refusal);
  a message that was scheduled and whose moment passed while that draft waited becomes "missed" (late) instead, so
  the person decides again and the clock never sends it seconds after their Not now. `schedule.send_now` records
  which. Send later on that draft is refused ("press Not now: the message goes back to Scheduled, where you give it a
  new time"): its row still holds the message and a place among the 20, and a second schedule would hold them for
  ever. A restart in between closes the draft (`Recover`) and `RecoverSchedules` settles
  the row, so nothing is lost and nothing is sent twice. Such a draft has no lines for a question in Claude Code, so
  neither chat send tool can press it, and the AI cannot replace it (as a draft the person changed). The text is never changed in place: a view can change that draft before its press like
  any other (the window's Send now presses it at once; to change the text there, the person cancels and asks for a
  new draft). In the window, Cancel needs
  the id; Send now and a new time the hash the list showed. On a card (part 2) each also needs the hash and the
  one-time value of the press that stored it, and the card on.
- **What the person sees and the audit.** The window: "Send later" beside Send on a draft; Approvals has "Missed"
  (with why) above "Scheduled", each message of Halyard's clock with the fixed sentence "At that time your computer must be on and awake (not asleep), signed in and
  online, with Halyard running." (one WhatsApp holds says that WhatsApp sends it); Home shows "Missed" on top; the bar counts what needs the person, not what simply
  waits; Send now on one whose outcome is not known repeats its warning. The audit table records `schedule.set`,
  `schedule.changed`, `schedule.cancelled`, `schedule.missed`, `schedule.stopped`, `schedule.restored`,
  `schedule.send_now`, the clock's `approval.accepted` (place `schedule`) and the `send.*` outcome, with the place, never the text.
- **Every way a message can leave** now: Send in the window or on a card (`action.approve`, places `window`, `card`);
  `send_whatsapp_message` after Claude Code's question (place `chat`); `send_whatsapp_message_without_asking` while
  the person switched it on (place `noask`); a stored send-later action at its moment (place `schedule`, only through
  `dueApproved` after the claim). A send-later action is stored by a press in the window or on a card, or after Claude
  Code's question (`schedule_whatsapp_message`, place `chat_later`). Send now is the first of these on a draft made
  again. Each ends in
  `Manager.executeSend`, under one lock, with the WhatsApp client's send accepting only `*approval.Approved`. One more:
  a send-later action of WhatsApp's way leaves this computer right after its press, sealed (`Manager.handOver` under
  the same lock, through the client's `ScheduleApproved`, which also takes only an `*approval.Approved`, made by
  `handOverApproved` for that one stored row), and WhatsApp sends it at its moment (place `whatsapp` in `send.sent`).
  Taking it back (`UnscheduleApproved`, a protocol message naming that message, made by `unscheduleApproved`) is the
  only other new use of the library's send.
- **On the Send card** (`internal/card/draft-card.html`, `cmd/halyard-mcp/later.go`). A quiet "Send later" stands
  between Not now and Send (Send stays the strongest), on under Send's gates. It opens the day and the time inside the
  card, read in the computer's time zone by the daemon, with the moment written out and the fixed sentence; its button
  is the press, armed one second after the moment is shown. The card's one app-only tool `halyard_card_later` does
  each act at place `card`: `time` (`schedule.resolve`), `set` (`schedule.prepare` for the draft the card opened, then
  `action.approve` with `at` and what the card showed), and `move`, `cancel`, `now` on the stored message with its hash
  and the one-time value of the press that stored it. That value travels only in the tool result's `_meta` and lives
  only in the card's page: from then on the card shows when it goes out and offers Cancel, Change time and Send now
  while it is open (from either `halyard-mcp` process of the app), following what happens elsewhere
  (`halyard_card_state` gives the stored message and its moment, never a text). A card the chat app reloaded has lost
  the value and says in one sentence that Halyard's window has the list. Send now first checks that the stored message
  is what the card showed (as the window checks its list), then `schedule.restore` and a press on Send with every check.
- **What the AI is told.** When the person wants a message later, the AI makes the draft with `suggested_time`
  (`approval.SuggestedAt`: "YYYY-MM-DD HH:MM" on the computer's clock, or RFC 3339). Where `schedule_whatsapp_message`
  is offered (Claude Code) it calls that tool at once with the three lines the draft's answer gives ("Scheduling in the
  chat"); elsewhere it says in one short line that they press Send later on the card, or in Halyard's window where the
  chat shows no card. The suggestion is not hashed and schedules nothing by itself: it fills the picker of the card and
  of the window while it is 2 minutes to 14 days ahead, named as the AI's suggestion ("Suggested by your AI. Check the
  day and the time before you press."), with the press armed one second after the moment is shown in both, and it is
  the moment of `goes_out`; a bad or past one is ignored and said, never an error. An RFC 3339 time counts only with the
  computer's offset at that moment (a "Z" meant as local time is no usable time). Such a draft carries the in-chat reason `later`, so `send_whatsapp_message` and
  `send_whatsapp_message_without_asking` refuse it, also when an identical draft without the wish waits: the first
  with `schedule_whatsapp_message`'s lines where the draft has them, the second with a sentence that names Halyard's
  window. `wa_draft_status` names a scheduled draft by its id, the stored message and its moment (computer's day, time
  and offset), without ids also the scheduled and missed ones, and says that the person cancels or changes them in the
  window or on the card; never a text. It also says which were handed to WhatsApp, and the descriptions say which
  messages WhatsApp sends by itself and which need the computer on.

#### WhatsApp's own scheduling
**Built, but switched off in v0.1.0** (`tools.NativeScheduling` is false, a constant in the source: no setting, file,
tool or AI reaches it). Every message sent later takes Halyard's clock. It stays off until a test with a real account
has shown that WhatsApp honours taking a message back. What this document says about a message handed to WhatsApp
describes it switched on.

Since 25 Nov 2026 WhatsApp schedules messages itself: the message is handed over at once, sealed with a reveal key
that WhatsApp's server keeps and gives out at the chosen moment. The owner's wish: Send later goes out also when the
computer is off, and the person sees which way a message takes, before the press and afterwards. Halyard uses it where
it can; one constant, `tools.NativeScheduling` (`approval.NativeScheduling` follows it, so the AI's texts do too), switches it off, and then everything is Halyard's clock as above. Code:
`internal/approval/native.go`, `internal/waclient/schedule.go`.

- **The way.** Halyard chooses, never asks (`wayFor`, `wayAt`): WhatsApp's for a text without a file to a person or a
  group, at a whole minute at least 12 minutes ahead at the prepare (11 at the press: a minute more than WhatsApp's 10)
  and at most 14 days, while a connected client can hand it over; Halyard's clock for everything else (a file, another
  kind of chat, a time too close, not connected) and when a view asks for it with `way: "clock"` (offered after
  WhatsApp refused a message). WhatsApp's way is taken only when the view names it (`way: "whatsapp"`, `pressWay`):
  a view that names no way, such as a halyard-mcp from before this feature still running in Claude Desktop through an
  update, showed Halyard's clock and gets it. The way is the hashed field `way` of the send-later action, present only for
  WhatsApp's way: an action of the clock keeps its twelve fields and its hash, and an older Halyard cannot decode one
  of WhatsApp's way, so its clock never sends it. `schedule.resolve` (with a draft or a stored message),
  `schedule.prepare`, `schedule.list`, `schedule.state`, `wa_draft_status` and the `goes_out` line name the way, so
  what a view showed and what the press approves are the same way. A moment that came closer than 11 minutes before
  the press is refused (`native_too_close`) and the draft given back; in the chat the `goes_out` line changes and the
  AI asks again (`chatlater.err.way`).
- **Text only.** The pinned whatsmeow (a05cc9d, with its pull request 1402) takes the stanza's type and the `<enc>`
  mediatype from the message it is given, here the wrapper: a sealed photo or video would go as type "text" without a
  mediatype, where WhatsApp Web sends "media" with one. For text, "text" without a mediatype is what WhatsApp Web sends
  too. whatsmeow also puts no `edit="7"` on a taking back and no `decrypt-fail="hide"` on the sealed message (WhatsApp
  Web and Baileys set both). Unlike Baileys it waits for the server's answer to every message stanza, so a taking back
  is confirmed or refused, never assumed.
- **The hand-over.** The press stores the row as `handing` in the transaction that ends the draft (`schedule.set` with
  `way`), with the message id it will have (WhatsApp's form, "3EB0" and 18 hex digits) and the reveal key's id (a
  random UUID) in table `wa_scheduled` (append-only, never changed). Then `ScheduleApproved` builds a
  `conditionalRevealMessage` of type SCHEDULED_MESSAGE (the text sealed with AES-256-GCM under a new 32-byte reveal
  key) and sends it with `<meta type="scheduled_message" st="<moment>">` holding the key. The key exists only inside
  that one call: never stored, logged or shown. The answer moves the row: `with_whatsapp` (`schedule.handed`);
  `not_sent` (`schedule.handover_failed`) with `wa_refused`, `wa_full` (error 419: WhatsApp holds as many scheduled
  messages for this chat as it allows) or `offline` (nothing left this computer), kept and offered again; or `unknown`
  with `no_answer` (also when the connection dropped after the check: whatsmeow then says "not connected" also for a
  frame that already left). A notice that a `not_sent` message went out ends it as sent (outcome `after_not_sent`),
  never offered again. A restart that finds `handing` makes it `unknown` (`crash`). Halyard never hands a message over
  again by itself and never moves one to the clock by itself; the clock loads only `scheduled` rows and refuses one of
  WhatsApp's way in any case (`sendDue`), so it is never sent twice this way.
- **Taking it back.** Cancel, Change time, Send now, and a chat taken off the readable list before the moment (the
  row then says `take_back`; the clock tries every minute; also for an `unknown` hand-over whose moment is ahead) send a
  `MESSAGE_UNSCHEDULE` naming the message with
  `<meta type="scheduled_message"><key rkid="..."/></meta>` (`UnscheduleApproved`). Only WhatsApp's confirmation
  changes the row (`schedule.taken_back`: `missed` with `taken_back`, where the act goes on, or `stopped` with
  `chat_removed`). Not connected, refused, another account linked or no clear answer: nothing changes
  (`schedule.take_back_failed`), and the person is told that it still goes out (`kept`) or may (`not_known`). A
  refusal or no connection after an earlier request that may have reached WhatsApp (its answer not known, or never
  written: `schedule.take_back_asked` is written before each request leaves) says `not_known`. Unlinked
  or another account linked, the row stays `with_whatsapp` with the reason `unlinked` or `account`: Halyard can no
  longer take it back, and WhatsApp still sends it. A new time whose storing fails after WhatsApp confirmed says that
  the message waits under Missed (`change_taken_back`).
- **Not proven yet: taking back.** WhatsApp's confirmation proves only that the request arrived: whatsmeow sends it
  without `edit="7"`. Until a real account's test has shown that WhatsApp then keeps the message back, one constant,
  `takeBackProven` (false), decides: views are told only that WhatsApp was asked to take it back and accepted the
  request (the reason `taken_back` is shown as `take_back_accepted`, and Cancel's answer carries that detail), and Send
  now or a new time (Change time) on a message WhatsApp holds, or may hold (`with_whatsapp`, or `unknown` with its
  moment ahead), or accepted to give back (`missed` with `taken_back`, `stopped` with `chat_removed`), is refused in one
  sentence (`send_now_held`: cancel it, or let WhatsApp send it at its time, and ask for a new message for another
  time; `unprovenTwice`), so it can never arrive twice; Cancel and Delete stay. True: everything as described above.
- **At its moment.** WhatsApp's notice (`events.ScheduledMessagePost`, found by the reveal key's id; one for a message
  scheduled elsewhere is ignored) makes the row `sent` with `send.sent` (place `whatsapp`) and the archive copy in one
  transaction, or `missed` with `wa_failed`. No notice 30 minutes after the moment: `unknown` with `no_word`
  (`schedule.no_word`), but only once WhatsApp's backlog from while the computer was off or offline has arrived
  (`events.OfflineSyncCompleted` after the last connection, `Options.CaughtUp`); a later notice still counts. A notice after Halyard took it back is recorded
  (`schedule.posted`, outcome `after_taking_back`); one that says it went out ends the row and a draft Send now made
  from it, so it is not sent a second time. The sealed copy a history sync may bring is not archived. No read receipts
  go out for it (Halyard's clock marks the chat read as before).
- **What Halyard no longer checks.** The clock's checks at the moment (same account, sending on, chat on the list,
  tagged people still there, the stored hash, at most 5 minutes late) do not apply: WhatsApp sends what it holds, also
  when Halyard is closed, unlinked or removed. By itself Halyard takes a message back only when its chat leaves the
  list (one that was on it when drafted). It
  counts among the 20 scheduled until it ends. Its new audit rows (handed, taken back, no word, the notice) carry the row id, hash and moment, never the text, a number or a key;
  logs name row ids only.
- **Only a real account can show** whether WhatsApp accepts the stanza as built (type, `meta`, the key id and message
  id formats), whether the server keeps the key from the recipients until the moment, whether a `MESSAGE_UNSCHEDULE`
  without `edit="7"` is honoured, what recipients' apps show before the moment without `decrypt-fail="hide"`, whether
  the notice reaches this linked device, and whether scheduling into one's own chat works (Baileys reads WhatsApp Web's
  rule as chats with a person and groups, not channels, bots, status or broadcasts; the own chat is a chat with a
  person, so it is allowed but unconfirmed). Nothing of this was tried with a real account.

## Files
`halyard-mcp` opens the file with the user's own rights and streams the bytes to the daemon (at most 16 MiB); what was
hashed and shown is what is sent. Refused: links and reparse points, hard-linked files, UNC and device paths, alternate
data streams, non-regular files, anything outside the allowed folders (Desktop, Documents, Downloads, Pictures, Videos,
Music) unless the person chose it in the system's file dialog from a card, sensitive places and names even inside them, and a folder swapped for a junction after the checks. Accepted:
JPEG, PNG, GIF, WebP, MP4, PDF, UTF-8 text and CSV, Ogg/Opus voice messages (`.ogg`, `.opus`; sent as a voice note
with the length read from the file), MP3 and M4A audio, `.docx`, `.xlsx` and `.pptx` without macros, and ZIP whose
content matches the extension; obvious secrets are refused, also as file names inside a ZIP. Nothing is converted.
Tags in a group draft are an explicit list matched against the group's member list and hashed with the draft
(docs/AI_AGENTS.md). The reported path is shown, never trusted. The frozen copy stays in memory only until the outcome.

## Storage
- One encrypted SQLite store (`data/store.db`, ncruces/go-sqlite3 with `vfs/xts`, AES-256-XTS); a 32-byte master key per
  data folder in the OS keychain (zalando/go-keyring), from which the database and file keys are derived with HKDF.
  Media, history chunks and backups are encrypted too (AES-256-GCM, bound to their file name). If the keychain is
  unavailable the daemon stops with a clear error and never falls back to plain files.
- Archive tables are append-only through triggers; edits and deletions are events. Sent messages and every press and
  outcome are recorded in an append-only audit table; `send.sent` and the archive copy of the sent message are one
  transaction.
- A store file that exists but is empty is refused. A store with fewer messages than a readable backup stops the daemon
  with the name of that backup. History chunks are written in batches of up to 500 records, each all or nothing, and
  acknowledged only after all are stored.
- A store from a version that approved with Windows Hello or a security key opens unchanged: its credential rows stay
  as they were and are no longer read, and its first-setup list rows stay valid.

## Reading policy
- The readable-chat list and the pause live in the append-only `read_policy` table; the newest row is in force.
  Default deny. Rules use JIDs or phone numbers and cover phone and LID forms of a person. Names never grant access.
  Status posts are denied by default. Every tool output is capped, and every piece of message-derived text is wrapped
  as tagged data with a random id per answer.
- Narrowing is applied at once: a change counts as narrowing only when it provably shows nothing new (no deny entry
  removed; in allowlist mode no allow entry added; in all-except-deny mode only phone-number people or groups added).
  Anything else is a widening (`halyard.policy-widen.v1`, hashing the account, the hash of the list in force and the new
  list): it is applied only after a press and only if the list in force still has the hash it names. The first list
  is a widening like any other. Resuming (`halyard.reading-resume.v1`) names the pause it ends.
- A newest row that does not check out, or a store that cannot be read, means nothing is readable; such a list can only
  be replaced by a pressed widening, and reading stays paused until a pressed resume.
- An old `read_policy` in config.json is never applied; the window offers it as a proposal that needs a press.
- Linking another account keeps the readable list (`read_policy` has no account column), while private reading and
  code hiding start again for the new account and drafts made for the old one are refused by the sender check.
- Deny rules also hide a denied person's messages and everything they did inside readable groups. While any
  phone-number deny entry exists, a sender known only by a LID whose number is not known is hidden too, unless that LID
  is itself allowed. A denied chat or id answers exactly like a missing one. `hosted` and `hosted.lid` JIDs are matched
  like the ordinary `s.whatsapp.net` and `lid` forms (stored rows keep the hosted spelling).
- `halyard-mcp chats` lists every chat for the person at a console: it refuses when stdin or stdout is not a terminal
  (an AI client's shell tool), frames the names as data and shows hidden characters as `<U+XXXX>`.
- Message numbers the AI sees are a keyed permutation of the archive's numbers (a Feistel network over 40 bits with
  HMAC-SHA256), so they carry no order and no gaps; times and counts cover readable chats only.
- Archiving: `store_policy: "allowed_only"` and transcription use the list in force without the pause. While no list
  was ever set or the list cannot be read, everything is stored and nothing is transcribed.

## Private reading
Reading through Halyard sends no read receipt by default. The setting is the append-only `reading_privacy` table; no
row, a row that does not check out or one switched off for another linked account means private. Switching it off is a
press (`halyard.reading-visible.v1`); switching it on needs none. Read receipts leave only through
`waclient.MarkReadGranted`, which takes a `*approval.ReadGrant` only the approval package makes: while the setting is
off, for received messages shown to the AI in full, and after a confirmed send, for that chat's unread messages frozen
when the draft was made (their newest id and count are hashed with the draft; at most the newest 1000). Before every
receipt the account's privacy setting is fetched; if it cannot be read, nothing is sent. Details and limits:
docs/READ_RECEIPTS.md.

## Hiding codes and card numbers
One-time codes and payment card numbers are hidden from the AI by default in every tool answer (`[hidden: one-time
code]`, `[hidden: card number]`); the archive keeps the original. Search never confirms a hidden code. The setting is
the append-only `output_hiding` table, exactly like private reading: showing them is a press
(`halyard.codes-shown.v1`), hiding them again needs none. The rules are in `internal/redact`: card numbers by issuer
prefix, length and Luhn check (after Microsoft Presidio's `payment_card.py`, MIT); codes of 4 to 8 digits near a word
that names a code in one of the six languages (after Jiksi/reed, MIT), also written one by one or in pairs ("4 8 2 1 9
3"), and 5 to 8 digits right after "use", "enter" and the like when a sign-in word is near ("Use 482193 to sign in");
full-width digits count, and format characters (a zero-width space, a soft hyphen) inside a number or a word are
skipped; both notices are in THIRD_PARTY_NOTICES.md.
Measured on made-up messages (`go test -v -run 'TestMeasuredSet|TestHardSet' ./internal/redact`):

| Set | Messages | Codes found | Cards found | Numbers that must stay | Hidden by mistake |
|---|---|---|---|---|---|
| main | 304 | 65 of 65 | 26 of 26 | 470 in 207 messages | 0 |
| hard (written after the rules) | 56 | 19 of 34 | 6 of 7 | 37 in 15 messages | 1 |

Missed: codes with no code word, a 4-digit code before "use this to log in", a 4-digit code that looks like a year,
letters and digits mixed, a card written with dots, a code word next to an order word, and two copies of a code joined
into one longer number. Common shapes are hidden; unusual ones can slip through. Missing rather than hiding too much is
the rule.

## What your AI read
After a read tool's answer was written, the daemon adds one row per chat it showed to the append-only `ai_reads` table:
the time, the AI client's self-given name, the tool and how many messages. Names and counts only. No MCP tool reads it;
the window does (`app.ai_reads`).

## What this does not stop
A program running as the same OS user can read the key from the keychain and use the WhatsApp session itself, open a
draft, change its text and press Send through the pipe, widen the chat list the same way, and, while nothing is linked, open a pairing
session. An AI client with an unrestricted shell counts as such a program. A planned hardened mode would run the daemon
as a separate OS account. Unofficial clients break WhatsApp's terms and the account can be banned.

## Setup
- Install one thing, scan a QR, choose chats, connect an AI app. Windows first; macOS and Linux later. No hand-edited
  config, no administrator rights.
- `halyard doctor` checks keychain, web view, daemon, config.json, start at login, AI-app registration, disk space and an old plain
  archive, in plain words or JSON. `halyard setup` registers Halyard with AI apps (with a backup of their config) and
  turns start at login on or off. `halyard uninstall` removes both and keeps the archive; `--quiet` prints nothing, as
  the uninstallers run it. None of them can widen, resume, open or press anything.

## Updates
Only `halyard-daemon` reaches GitHub (internal/update; `halyard-mcp` and the window do not link it, internal/guard checks
that). At most once a day, and when the person presses Check now, it sends one HTTPS request for the latest release of
mirzaisi/halyard-mcp with a fixed User-Agent and nothing about the person. The daily check runs by itself only after a
phone was ever linked to this computer (the store's mark, kept after an unlink), so a new install asks nothing before the
person agreed to the first run and linked; Check now always asks. On by default, said on the first-run page and in
Settings, where one switch turns it off completely. Only a release version above the installed one is offered. The window
shows the version and the release's first lines as plain text; `wa_status` says in one line that a new version is out and
that the person updates in the window. On Windows one press downloads `Halyard-Setup-<version>.exe` and its `.sig` into the
daemon's private folder, checks the ed25519 signature (over the version, the file name and the SHA-256) against the key
built into the program, checks it again through a handle that blocks changes, and starts the setup with
`/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /UPDATE=1`; the setup keeps the data folder. Right before the start the daemon
takes no new press or draft (a press is told that Halyard is updating) and lets a send under way end, so the setup never
ends it in the middle of one; once the setup runs, the daemon closes its pipe and store and waits for the setup to end
it (the setup starts again only a daemon it ended), and starts itself again if the setup ends without doing so. Without
a signed setup in the release the window offers **Download the update** (the fixed address of `Halyard-Setup.exe`, in
the browser); on macOS and Linux it says how to update from source. Reused: nothing from
wailsapp/wails/v3 pkg/updater (its GitHub provider would add golang.org/x/mod, it signs the digest alone, not the version and
name, and it swaps one program while Halyard has three); Go's net/http and crypto/ed25519 only.

## Reused code
Gybra/whatsapp-mcp (MIT) at commit 6589b457981f6358adc256332fa877915bd14a23 is the source for frozen-file sending,
uncertain-send handling, secret-file rejection and their tests; its notice is in THIRD_PARTY_NOTICES.md and in each
adapted file. Its store, TCP API, `pair-pi` enrolment and verifier are not used.
`halyard-mcp` opens the system's file dialog with github.com/ncruces/zenity (MIT, no cgo, Windows, macOS and Linux),
chosen over sqweek/dialog (cgo on macOS and Linux), harry1453/go-common-file-dialog (Windows only, unchanged since
2021) and the window's Wails dialogs (they need the app's runtime). The release build puts the logo into
the Windows programs with github.com/akavel/rsrc (MIT, already a module of Wails; build time only, not in the
programs). Approval bound to the exact message is
not unique to Halyard: Gybra/whatsapp-mcp binds recipient, text and file bytes too.
WhatsApp's own scheduling follows the wire shape of WhatsApp Web as WhiskeySockets/Baileys (MIT; pull requests 3163 and
3165, `packages/baileys/src/Utils/scheduled-messages.ts` and `Socket/messages-send.ts`) and Chomosuke9/WazzapClients
(MPL-2.0; `internal/wa/schedule.go`) read it; Halyard's code (`internal/waclient/schedule.go`, `internal/approval/native.go`)
is written anew, with no code of theirs. whatsmeow (pinned at a05cc9d, with its pull request 1402) brings the protobuf
messages and the notice; it is used unchanged, without a fork. Notices: THIRD_PARTY_NOTICES.md.
