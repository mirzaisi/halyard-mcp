# Halyard window: front end and its contract

The window (`halyard`) is a static front end in `app/ui/`: plain JavaScript and CSS, no framework, no build step, no
request to any network address. It shows what the daemon tells it and passes the person's presses on; it holds no
WhatsApp session, no key, and decides nothing. The daemon checks every press.

| File | What it does |
|---|---|
| `index.html` | One page, strict CSP (`default-src 'none'`, scripts, styles and fonts only from the program itself, images also from `blob:`) |
| `halyard.css` | The "Bright harbour" look (chosen 26 Dec 2026): design values first (colour, type, space, shape, motion), then the parts. Light and dark |
| `fonts/` | Figtree (Latin) and Noto Sans Arabic, cut to the characters the texts use, woff2, SIL OFL 1.1 (THIRD_PARTY_NOTICES.md). Served from memory like the rest; the release builder refuses a zip whose notices miss one |
| `core.js` | Element helpers without HTML strings; the icons (Lucide, ISC); texts, plural forms, numbers, dates and lists with the platform's `Intl`; the language choice; `HY.shown`: untrusted text with hidden characters made visible (`HY.plain` writes them as `[U+XXXX]` where only text fits) |
| `art.js` | The first run's drawings (one per step and the end) and the small marks of the five steps, built with `HY.svg`, decorative |
| `text.js` | Every text in every language: the copy of `locales/app/*.json` made by `tools/texts.js`, never edited by hand (docs/LANGUAGES.md) |
| `app.js` | The screens |
| `demo.js` | The made-up source: invented people (+1 555 0100 to 0199), long, right-to-left, emoji, hostile and empty data |
| `start.js` | Reads the URL hash and starts; uses `window.HYBridge` inside the window, else the demo |
| `tools/check.js` | The checks: `node app/ui/tools/check.js` from the repository root |
| `tools/texts.js` | Copies `locales/app/*.json` into `text.js` after a text changed; `--check` only compares |
| `tools/browser.js` | A headless Chromium-family browser (Playwright's own Chromium, else Chrome or Edge; `HALYARD_BROWSER` picks one) driven over the DevTools protocol with Node's own WebSocket: no package. Serves `app/ui` on 127.0.0.1 only while a run lasts, with a new temporary profile |
| `tools/look.js` | Pictures of the screens: `node app/ui/tools/look.js --out <folder> [--only home,chats] [--theme light\|dark\|both] [--lang tr] [--size 360x520] [--zoom 1.5] [--hash "#..." --name x]` |

The window opens maximized every time (the title bar and the taskbar stay; it is not full screen), so the pages are
drawn for 1920 x 1040 first; restored it is 1120 x 780, and it can be made as small as 360 x 520. Every page works at all
of these sizes. The frame: Halyard's mark and name, the tabs (Home, Approvals with the number waiting, Chats, What your AI
read, Settings) and the connection state as a pill on the end side; under it the page, at most 1600 px wide and centred.
Harbour blue is the colour of the one thing to do (Send, Continue, Allow, Review) and of a switch that is on; the strong
blue panel belongs to the first run only; sail red marks only what needs the person.

To look at it without the window: `node app/ui/tools/look.js --out <folder>`, or from `app/ui`,
`py -m http.server 8000 --bind 127.0.0.1`, then open `http://127.0.0.1:8000/#screen=home`. Those servers are only for
taking pictures; the window itself never opens a port.

## Screens and states

Every screen and state opens by URL hash. Add `&lang=<code>` (`en`, `tr`, `es`, `de`, `pt-BR`, `ar`; default: like the
system) and `&theme=dark` or `&theme=light`. `data=` picks the made-up data: `normal` (default), `long`, `rtl`, `emoji`,
`emoji_bits`, `hostile`, `empty`, `unknown`, `many` (800 chats, and 1500 unread in draft d3). `refuse=` makes the demo daemon refuse a press on Send:
`declined`, `replaced`, `chat_removed` or `used`. `tools/check.js` renders every hash below in every language and both
looks.

### First run
Five steps: welcome, link, connect your AI, choose chats, start at sign-in; then the end. Messages arriving is not a step:
from linking on, the **sync strip** sits between the header and the step on every later step (and on Home and Chats): a
moving bar, how much has arrived so far (never "0 messages"), and that the person can go on. When everything is here it
says so for a few seconds and leaves; nothing waits for it. Back and Continue stay in the window at every size: a step
taller than the window scrolls inside its card. From 1100 px wide the window splits in two: on the start side a harbour
blue panel with the step's drawing, "Step n of 5" and the five steps by name (the current one marked), on the end side
the step itself on white; narrower, only the step shows, with its own header that names the step.

| Hash | What it shows |
|---|---|
| `#fresh` | A new install: opens at the welcome step |
| `#screen=setup&step=welcome` | 1 of 5: what Halyard is (a WhatsApp MCP server for your AI app), what it does, that what the AI reads goes to the AI's provider, that Halyard asks GitHub once a day for a new version (switch in Settings), the calm risk text; Continue waits for the box; the language choice |
| `#screen=setup&step=link` | 2 of 5: large code, Android and iPhone taps, countdown to the next code |
| `#screen=setup&step=link&state=success` | Linking succeeds after 2.5 s and moves on to connect your AI |
| `#screen=setup&step=link&state=expired` | Failure: the code expired, with "Show a new code" |
| `#screen=setup&step=link&state=no_internet` | Failure: no internet |
| `#screen=setup&step=link&state=outdated` | Failure: outdated client (405) |
| `#screen=setup&step=link&state=too_many` | Failure: too many linked devices |
| `#screen=setup&step=link&state=phone_offline` | Failure: phone offline |
| `#screen=setup&step=link&state=refused` | Failure: link refused |
| `#screen=setup&step=link&state=keychain` | Failure: keychain unavailable |
| `#screen=setup&step=link&state=busy` | Failure: another program has a linking session open |
| `#screen=setup&step=link&state=passkey` | Failure: WhatsApp asked for the account's passkey, which Halyard cannot answer |
| `#screen=setup&step=link&state=blocked` | Failure: the account is locked or banned; no Try again, linking is offered one day later |
| `#screen=setup&step=client&fresh` | 3 of 5, the sync strip above it: the AI apps found, each with Add Halyard and its state; after Add, "Close <app> completely and open it again" (the app reads its settings only at start) and the kept copy's file name; the apps not found folded under one line, settings file paths only in that fold; the settings to paste into any other app folded too; "Use Claude, ChatGPT or Gemini on the website?" folded under one line with the three "Get it" rows; the list looks again every few seconds; no waiting test |
| `#screen=setup&step=client&state=no_clients&fresh` | 3 of 5 with no AI app found: the main content says that the websites cannot reach a program on the computer, so the person chats in the maker's desktop app with the same account; three rows (Claude Desktop, ChatGPT, Antigravity for Gemini), one short line each and one "Get it" that opens the maker's download page in the browser; the settings to paste are open |
| `#screen=setup&step=client&state=installs&fresh` | 3 of 5, no AI app at first; the list looks again every 3 s and, about 6 s in, Claude Desktop appears with Add Halyard by itself (announced; the focus moves to its Add Halyard only if the control that had it is gone) |
| `#screen=setup&step=client&state=history_wait` | 3 of 5 right after linking, no message yet: the strip says the first ones are on their way; after three minutes, what to do on the phone |
| `#screen=setup&step=chats&fresh` | 4 of 5 on a first install: most recent chats first, nothing on, a line that what the AI reads goes to its provider; the list scrolls in its own box while the title, search, filter, the count of chosen chats with "Switch all off" (never "all on") and Continue stay in view; one Tab stop, arrow keys inside; Allow asks for one confirmation |
| `#screen=setup&step=chats` | 4 of 5 entered again: the chats readable before are on and a line says so |
| `#screen=setup&step=chats&data=empty` | 4 of 5 with no chats yet |
| `#screen=setup&step=chats&data=empty&state=history_wait` | 4 of 5 while the first chats are on their way: they appear by themselves; what is under the pointer or the focus never moves |
| `#screen=setup&step=chats&data=long` | 4 of 5 with 330 chats: 200 drawn, search finds the rest |
| `#screen=setup&step=chats&data=many&fresh` | 4 of 5 with 800 chats; `tools/check.js` measures in a real browser that Continue stays in the window at 360 x 520 |
| `#screen=setup&step=start&fresh` | 5 of 5: start Halyard when you sign in, switched on by default; Continue switches it on (the same task as `halyard setup --autostart on`) |
| `#screen=setup&step=start&state=autostart_fails&fresh` | 5 of 5: the task was refused: the step says so, start at sign-in stays off, Continue goes on |
| `#screen=setup&step=start&state=autostart_na` | 5 of 5 where this computer offers no start at sign-in: what to do instead |
| `#screen=setup&step=start&state=history_done` | 5 of 5 after everything arrived: the strip never showed loading in this window, so it shows nothing |
| `#screen=setup&step=done` | Ready: phone, AI apps, chats and start at sign-in as rows; the sentence to paste into the AI app ("What did I miss on WhatsApp?") with Copy; one button to Home |
| `#screen=setup&step=done&state=autostart_off` | Ready; says that Halyard does not start by itself, and how to start it |
| `#screen=home&state=history_loading` | Home while older messages still load in the background: the sync strip |
| `#screen=home&state=history_slow` | Home with a slow phone: the strip stays, the count grows slowly |

### Home
| Hash | What it shows |
|---|---|
| `#screen=home` | What needs you (drafts with the time left), connection, reading, whether an AI app has used Halyard yet (the read log: which apps, when the first time), sending, local statistics |
| `#screen=home&data=empty` | Nothing needs you; no AI app has used Halyard yet, with the sentence to ask and Copy; the line changes by itself at the first read |
| `#screen=home&data=hostile` | Draft cards with hidden characters as boxes |
| `#screen=home&data=long` | Very long names and texts cut to the card |
| `#screen=home&state=paused` | Reading paused; Resume asks for one confirmation |
| `#screen=home&state=reconnecting` | Connection dropped, retrying |
| `#screen=home&state=phone_offline` | Phone offline for 12 days |
| `#screen=home&state=logged_out` | Unlinked from the phone, with "Link again"; sending is off |
| `#screen=home&state=no_internet` | No internet |
| `#screen=home&state=outdated` | Outdated client (405) |
| `#screen=home&state=declines` | New drafts paused after several declines |
| `#screen=home&state=locked` | WhatsApp locked the account: what to do on the phone, never "Link again"; sending is off |
| `#screen=home&state=banned` | WhatsApp banned the account: never "Link again"; sending is off |
| `#screen=home&state=restricted` | A temporary restriction: Halyard waits and tries again by itself |
| `#screen=home&state=link_replaced` | Another program took over the connection |
| `#screen=home&state=stopped_trying` | WhatsApp refused the connection several times; Halyard stopped trying |
| `#screen=home&state=config_broken` | config.json has a mistake: reading is blocked, the banner names the file, line, column and the mistake (on every screen of the frame) |
| `#screen=home&state=config_broken_noplace` | config.json has a mistake the file cannot place (a wrong value): the file and the mistake |
| `#screen=home&state=noask_on` | Sending without asking is on: a calm line with Switch off among what is true now, and "Sent without asking" with each message's chat and time, the switch-off button next to it |
| `#screen=home&state=scheduled` | Scheduled messages that were not sent by themselves need you: "Missed" on top of what waits, counted in the title and in the bar's number (scheduled ones that simply wait are not counted) |
| `#screen=home&state=autostart_off` | Start at sign-in is off: what that means after a restart, with "Switch on" |
| `#screen=home&state=autostart_unknown` | Start at sign-in was set up for another Halyard folder: neither on nor off is claimed |
| `#screen=home&state=update_new` | A new version: a calm line at the top of "now" with the version, the release's first lines as plain text, the download size, Update and Later (Later puts it off on Home for a week). Update runs through downloading (size and progress), checking and "Halyard closes for a moment and comes back" |
| `#screen=home&state=update_page` | A new version while this build has no release key yet: the release page in the browser and how to update from it, no Update |
| `#screen=home&state=update_source` | A new version on macOS or Linux: how to update from source, and the release page |
| `#screen=home&state=update_done` | Just updated: "Halyard is up to date" with OK |
| `#screen=home&state=update_done_apps` | Just updated while an AI app still runs the old halyard-mcp: close and open that app |
| `#screen=home&state=update_fail` | The download stopped: the old version keeps working, check the internet and press Update again |
| `#screen=home&state=update_signature` | The download was not signed by Halyard: deleted, nothing installed, the release page |
| `#screen=home&state=update_unfinished` | The setup did not finish: the old version keeps working, Update again |
| `#screen=home&state=update_install_fails` | A new version whose Update is refused: a short note, the line stays |
| `#screen=home&state=update_new&data=hostile` | The release's lines with hidden characters as boxes |

### Approvals
| Hash | What it shows |
|---|---|
| `#screen=approvals` | Three drafts waiting, with the time left |
| `#screen=approvals&state=sent` | Earlier outcomes |
| `#screen=approvals&state=unknown` | Earlier outcomes that are unclear, in the signal colour |
| `#screen=approvals&data=empty` | No drafts |
| `#screen=approvals&state=logged_out` | Sending off: not linked |
| `#screen=approvals&state=declines` | New drafts paused |
| `#screen=approvals&state=banned` | Sending off: the account is banned; no "Link again" |
| `#screen=approvals&state=scheduled` | Send later: "Missed" on top (each with why it was not sent, Send now, New time, Delete), then "Scheduled" with the fixed sentence "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running." and each message's recipient, text and moment (weekday, date, time, zone and offset of the computer now) with Cancel, Change time and Send now; then the drafts, which ended as scheduled here |
| `#screen=approvals&state=noask_on` | Sending without asking is on: the lead names the exception, and "Sent without asking" lists each message's chat and time with the switch-off button next to it |
| `#screen=approval&id=d1` | A text to a contact. A card: who drafted it and the time left in a band, the title with the recipient large under it (number and name source), the warnings, the whole text in a large bubble, Not now on the start side and Send on the end side with what each does between them. Beside it "Before you send": recipient, number and id, chat and whether the AI can read it, the sending account, tags, the read-mark line; under that the other drafts that wait |
| `#screen=approval&id=d2` | A file to a first-time recipient with a self-chosen name, second version of the draft: path, size, type, hash, picture |
| `#screen=approval&id=d3` | A long text to a group: Send waits until the text was scrolled to its end |
| `#screen=approval&id=d3&data=many` | 1500 unread: the newest 1000 are marked, the window says the older 500 stay unread |
| `#screen=approval&id=d1&data=hostile` | Zero-width, right-to-left override, line separator, soft hyphen and bell characters as boxes |
| `#screen=approval&id=d2&data=hostile` | A file named `report<U+202E>fdp.exe`, named as PDF but detected as a program |
| `#screen=approval&id=d3&data=tags` | A group draft that tags one member and everyone, with a plain `@team` |
| `#screen=approval&id=d2&data=tags` | A voice message: length, kind, and that the window does not play it |
| `#screen=approval&id=d1&data=edited` | A draft the person changed on the card in the chat: "Changed on the card in the chat. Read it again" among the warnings, "Edited by you" with Undo under the text |
| `#screen=approval&id=d3&data=edited` | A group draft changed in the window: the tagged member and "everyone" are no longer notified, each said in its own line |
| `#screen=approval&id=d1&data=rtl` | Arabic and Hebrew name and text, isolated |
| `#screen=approval&id=d1&data=own` | A note to the account's own chat (to "me"): "You (your own chat)" beside the number, in the facts and under the title |
| `#screen=approval&id=d1&data=emoji` | Emoji (a family, a heart, a keycap): nothing flagged |
| `#screen=approval&id=d1&data=emoji_bits` | Variation selectors that change nothing (boxes) and many joiners between emoji (a warning) |
| `#screen=approval&id=d1&data=long` | A very long name and a 6,000-word text |
| `#screen=approval&id=d1&state=later` | Send later pressed on the draft: a dialog with the day and the time (an hour ahead), the moment they make as the computer's zone shows it (weekday, date, time, zone and offset), the fixed sentence, Cancel with the focus and "Send later", which is the press |
| `#screen=approval&id=d1&state=later_gap` | Send later at a time the clock jumps over that day (summer time begins): the dialog says that it does not exist and the moment it becomes |
| `#screen=approval&id=d1&state=later_suggest` | Send later on a draft the AI gave a time for (`suggested_time`): the dialog starts at that day and time and says "Suggested by your AI. Check the day and the time before you press."; its Send later button arms 1 second (`ARM_MS`) after the moment is shown, as on the card |
| `#screen=approval&id=d1&state=later_twice` | Send later at a time that happens twice that day (summer time ends): the dialog shows both moments with their offsets and nothing is chosen until the person picks one |
| `#screen=approval&id=d1&state=sending` | Send pressed: the outcome follows |
| `#screen=approval&id=d1&refuse=declined` | Send refused: the draft was declined in another view |
| `#screen=approval&id=d1&refuse=replaced` | Send refused: the AI replaced the draft |
| `#screen=approval&id=d1&refuse=chat_removed` | Send refused: the chat was taken off the list after the draft was made |
| `#screen=approval&id=d1&refuse=used` | Send refused: Send was already pressed in another view |
| `#screen=approval&id=d1&state=logged_out` | Send unavailable: not linked |
| `#screen=approval&id=d1&state=locked` | Send unavailable: the account is locked |
| `#screen=approval&id=d1&state=scheduled` | Outcome: scheduled with Send later; where to find it and cancel it |
| `#screen=approval&id=d1&state=sent` | Outcome: sent, to whom, and below it the recipient and the whole message that went out |
| `#screen=approval&id=d1&state=declined` | Outcome: declined |
| `#screen=approval&id=d1&state=expired` | Outcome: expired |
| `#screen=approval&id=d1&state=unknown` | Outcome: not clear whether it was sent; never retried |
| `#screen=approval&id=d1&state=failed` | Outcome: WhatsApp refused, with its error |
| `#screen=approval&id=d1&state=changed` | Outcome: what was pressed was not the draft's current content |
| `#screen=approval&id=d1&state=replaced` | Outcome: replaced by a newer draft |
| `#screen=approval&id=d1&state=chat_removed` | Outcome: chat taken off the list |
| `#screen=approval&id=d1&state=elsewhere` | Outcome: Send was pressed elsewhere |
| `#screen=approval&id=d1&state=gone` | Outcome: Halyard removed it (for example at a restart); the daemon recorded that nothing was sent |
| `#screen=approval&id=d1&state=untold` | Outcome: the draft ended elsewhere and the daemon cannot say how: not known whether it was sent, look at the chat on the phone |
| `#screen=approval&id=d1&data=unknown` | What the daemon does not know: the client's name, whether the AI can read the chat, the number of a recipient known only by a private id. Each says "unknown" |
| `#screen=approval&id=d3&data=unknown` | A group whose member count is not known |
| `#screen=approval&id=zz` | A draft that no longer exists |

### Chats and settings
| Hash | What it shows |
|---|---|
| `#screen=chats` | Two lists side by side, "Your AI can read" and "Hidden from your AI", each with its count, each scrolling in its own box while the title and the search stay in view (one under the other below 900 px); a chat stays in its list until the change is saved; switching on asks for one confirmation, switching off does not |
| `#screen=chats&data=empty` | No chats yet |
| `#screen=chats&data=long` | 330 chats, a 230-character name |
| `#screen=chats&data=hostile` | Names with hidden characters and line breaks |
| `#screen=chats&data=rtl` | Right-to-left names |
| `#screen=chats&data=emoji` | Emoji names |
| `#screen=settings` | Three groups and one fold. Everyday: language, look, start at sign-in (a switch). What your AI sees: reading (Pause or Resume), private reading and hiding codes (switches). Connections: the linked phone with Disconnect, the AI apps found with Add or Remove (the three "Get it" rows folded under "Use Claude, ChatGPT or Gemini on the website?"), the Send card in the chat (a switch; never chosen: on only in the AI apps Halyard checked, here Claude Desktop, and it says so). Advanced, folded: version, data folder, that the archive opens only on this computer for now, what reaches the AI's provider, the phone's details and what Disconnect does, the other AI apps (where their settings are, the settings to paste) |
| `#screen=settings&state=no_clients` | Connections with no AI app found: where to get a desktop app (the three "Get it" rows) in place of the list |
| `#screen=settings&state=noask_on` | "Send without asking each time" switched on, in red, with Switch off and its limits; below it "Sent without asking" with each message's chat and time. Switching it on (from the default) first shows the risk in plain words with "Send without asking" as a button that does not have the focus |
| `#screen=settings&state=noask_all_chats` | Reading is open to every chat: "Send without asking each time" cannot be switched on, says why and has no switch |
| `#screen=settings&state=noask_self_off` | Halyard switched "Send without asking each time" off by itself (here: another WhatsApp account was linked): the row says so in one plain sentence; the switch is off and can be switched on again only with the same press as the first time |
| `#screen=settings&state=card_unchecked` | The Send card never chosen and no AI app checked yet: the switch is off and says "none yet" |
| `#screen=settings&state=autostart_off` | Start at sign-in off, with "Switch on" |
| `#screen=settings&state=card_on` | The Send card switched on (every AI app that can show it), with Hide it |
| `#screen=settings&state=card_off` | The Send card switched off; showing it asks for one confirmation |
| `#screen=settings&state=no_card` | A daemon without the Send card (it answers "unknown method"): the window says this version has none |
| `#screen=settings&state=card_unreadable` | The Send card's switch could not be read (any other error): the window says so and shows neither on nor off |
| `#screen=settings&state=paused` | Reading paused |
| `#screen=settings&state=reading_visible` | Private reading off, in the signal colour |
| `#screen=settings&state=codes_shown` | Codes and card numbers shown to the AI, in the signal colour |
| `#screen=settings&state=update_new` | Everyday has "New versions": the daily check's switch, when it last worked and Check now, then the version found with Update |
| `#screen=settings&state=update_off` | The check switched off: no request is made at all; nothing about versions is shown |

### What your AI read
| Hash | What it shows |
|---|---|
| `#screen=reads` | Every recorded answer, newest first: chat, tool, message count, AI client, time |
| `#screen=reads&view=chat` | Per chat: answers, messages, AI clients, when last |
| `#screen=reads&view=client` | Per AI client: answers, messages, chats, when last |
| `#screen=reads&data=empty` | Nothing read yet |
| `#screen=reads&data=hostile` | A client name with hidden characters, as boxes |
| `#screen=reads&data=long` | 400 records: the newest 200 are listed and the page says so |

### Daemon not running
| Hash | What it shows |
|---|---|
| `#state=stopped` | Background program stopped, with "Start Halyard"; start at sign-in is on, and the text says so |
| `#state=stopped_autostart_off` | Stopped while start at sign-in is off: the text says it does not start by itself |
| `#state=stopped_autostart_unknown` | Stopped, start at sign-in not known: the text claims neither |
| `#state=starting` | Starting: the background program answers but still opens the saved chats (or was started a moment ago); no button |
| `#state=not_answering` | The background program runs but has not answered for a while, with "Restart Halyard" |
| `#state=restarting` | "Halyard is running but does not answer. Restarting it." while Restart ends and starts it; no button |
| `#state=pipe_taken` | Another program holds Halyard's pipe name (daemon exit code 6) |
| `#state=keychain` | Keychain unavailable: the daemon stopped and never falls back to plain files |
| `#state=key_missing` | The keychain works but the archive's key is not in it (a data folder from another PC or Windows account, daemon exit code 8): an archive opens only where it was made, for now |
| `#state=version` | Window and daemon versions differ |

## Rules the window follows

- **One press sends once.** Send, or the press on Send later for a moment the person set, is the only way a draft
  leaves, and it goes out exactly as shown. The page sends the
  draft's id and the hash of what it shows; the window's native side adds the one-time value it got when it opened the
  draft, and the daemon checks all three. Send has no dialog after it. Not now declines and sends nothing.
- **Send later is a press like Send.** "Send later" stands beside Send on a waiting draft, inactive under the same
  rules (read to the end, one second, sending on); Not now, Send later and Send stay in one row (Send at the end, the
  strongest) down to a 600 px wide window, where Send later goes under them. Missed and Scheduled on Approvals are
  rows across the page, like the waiting drafts, each with its buttons in one row at its end (stacked below 760 px). It opens one dialog: the day and the time, read in the computer's
  time zone by the daemon (`scheduleResolve`), the moment that makes in words (weekday, date, time, zone and offset), a
  time the clock jumps over said and moved forward, a time that happens twice offered as two moments with nothing
  chosen, the fixed sentence "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running.", and Cancel with the focus. Its
  button is the press: the page names the draft's id, its hash and the moment (`scheduleSet`); the native side asks the
  daemon for the send-later action of the draft it opened, checks that it is that message at that moment and presses
  it with its own one-time value. Approvals lists "Missed" (with why, Send now, New time, Delete) above "Scheduled"
  (Cancel, Change time, Send now); Home shows "Missed" on top. Cancel and Delete act at once; a cancel while the
  message is being sent says it may already have arrived. Change time is a new press of a new action from the stored
  one (`scheduleChange`, with the hash the list showed). Send now shows the whole message once more, then the daemon
  makes it a waiting draft again and the native side presses Send on it (`scheduleSendNow`). The bar's number counts
  the drafts that wait and the scheduled messages that need the person, never those that simply wait.
- **The way is shown before the press and in the list** (WhatsApp's own scheduling, docs/DESIGN.md; switched off in
  v0.1.0, where every message takes Halyard's clock and the page says so). `scheduleResolve`
  names the draft (or the stored message) so each moment comes with its way; under the moment the dialog says either
  "WhatsApp sends it at that time by itself. Your computer can be off then." (and that cancelling or changing it first
  asks WhatsApp to give it back, and it still goes out if WhatsApp does not) or the fixed sentence of Halyard's clock.
  `scheduleSet` and `scheduleChange` carry the way the page showed; when the prepared action has another way nothing is
  pressed and the answer is `way_changed` with the new way, which the dialog shows before the press arms again. Each
  waiting row in Scheduled is tagged "Handed to WhatsApp" or "Halyard's clock", and what each way means stands once
  above the list. After WhatsApp refused a message (reasons `wa_refused`, `wa_full`) its row offers "Use Halyard's
  clock" (`scheduleChange` with `clock`). A hand-over that WhatsApp did not take (`not_sent`) or did not clearly answer
  (`unknown`) is no error: the message is under Scheduled with the reason. An answer of `kept`, `kept_offline`,
  `kept_refused`, `kept_account`, `not_known` or `handing` to Cancel, Change time or Send now stays on that row, says
  that the message still goes out (or may), and changes nothing else.
- **Send is hard to press by accident.** Nothing on the draft screen has focus except its title. Send is inactive
  (`aria-disabled`, reachable by keyboard and screen reader, with the reason next to it) until the whole text was
  scrolled into view and at least 1 second has passed (`ARM_MS`). "Into view" means the message box is scrolled to its
  end and that end is on the screen with nothing over it: the box scrolls on its own, so when the person scrolls it to
  the end while its lower part is still below the window, the page brings it up first (never when the draft opens).
  `tools/check.js` tries this in a real browser with the mouse wheel and with End. Enter or Esc never send.
- **A refused press is explained.** If the draft was declined or replaced in another view, expired, was already sent, or
  its chat was taken off the list, the screen shows that outcome in plain words; nothing is sent.
- **The person can change the text.** The text, and a small pencil "Edit" beside its heading, turn into a text field of
  the same look that grows with the text, the cursor at the end. Typing is kept by itself 0.7 s after the last key (no
  Save button; an input method's composition is kept once it is committed); each kept change is a new revision in the
  daemon (`edit`), whose id the screen and the address follow without a redraw. Escape goes back to the text from before
  this edit; "Edited by you" with Undo (back to the AI's text) stays under the text. Ctrl+Enter does nothing; Enter is a
  line break. The character count follows the typing. Send pressed while the last typing is not kept yet keeps it
  first and sends what it shows; a refused or failed keeping sends nothing. A kept change that brings something new to
  see (a tag dropped, a box) is shown and Send needs another press. A tag shows as "@" and the name; one left as it was
  keeps notifying, one whose text changed is dropped and the screen says "Name is no longer notified" (or that everyone
  is no longer notified). The person's own typing never resets "read to the end" or the one-second arm delay; a change
  made on the card in the chat does: the screen opens that revision (it asks every 2 s), says "Changed on the card in
  the chat", and keeps what was typed here if the card's change came first. Voice and audio carry no text: no pencil.
- **Owner actions get one confirmation.** Letting the AI read more chats, resuming reading, switching private reading or
  code hiding off, switching sending without asking on and disconnecting each open one dialog that says what will
  change; Cancel has the focus. Narrowing, pausing, switching private reading or hiding back on and switching sending
  without asking off need none.
- **What is sent is shown.** Every field the daemon hashes for a send has a place on the screen: the sending account,
  the recipient, the whole text, the file's name, type, size and SHA-256, and the read-mark line. `tools/check.js` and an
  appshell test keep that list complete.
- **Unknown is said.** A value the daemon does not know says "unknown", never 0, "not readable" or an empty text.
- **Untrusted text is shown honestly.** Names, subjects, message text, file names, paths and errors enter only through
  `HY.shown` or `HY.line`: isolated in `<bdi dir="auto">`, every invisible or direction-changing character replaced by a
  box with its code point. Emoji stay as they are only where a selector or joiner changes the picture; a selector that
  changes nothing is a box, and more joiners and non-joiners than text people write needs (among n visible
  characters, more than 2 + n/10 between letters or 3 + n/40 between emoji) get a warning; the
  Send card keeps Send off for them. The rule equals the
  daemon's `draft.HiddenRune` (checked).
- **The QR is a secret.** It arrives as a grid, is drawn into an SVG in memory, and is removed when the person leaves the
  step; leaving ends the linking session. It is never logged, copied, stored or put in the URL.
- **Accessibility, languages, looks.** Every screen focuses its title, every control has a name, the time left is spoken
  at 60, 30 and 10 seconds only, reduced motion stops animation, the layout works from 360 px. Texts come from
  `locales/app`; a missing critical text shows English with a visible note. Arabic mirrors the layout; numbers, ids,
  paths and hashes stay left to right. Light and dark meet 4.5:1 for text and 3:1 for controls; the QR is black on white.
- **Fonts and pictures come from the program.** Figtree and Noto Sans Arabic are woff2 files inside the program
  (`font-src 'self'`); the icons are Lucide paths in `core.js` and the drawings are SVG built in `art.js`. Nothing is
  loaded from the network, and `tools/check.js` allows a `url()` in the CSS only for these two font files.

## The bridge (page to native side)

The page calls `window.HYBridge()` (`app/window/bridge.js`); each call is one message to `internal/appshell`, which
talks to the daemon's owner-only pipe. The page never sees the pipe or a one-time value.

| Op | Params | Answer | Daemon methods |
|---|---|---|---|
| `state` | | State | `ping`, `owner.state`, `app.link`, `policy.get`, `reading.privacy_get`, `hiding.get`, `action.list` |
| `drafts` | | `[Draft]`: pending, then outcomes this window saw | `action.list`; for a draft that left the list, `draft.status` with `reply: "json"` (the daemon's record), then `action.open` |
| `draft` | `{id}` | Draft, opened for this window (or its outcome) | `action.open` with place `window`; for an ended draft also `draft.status` |
| `send` | `{id, hash}` | `{ok, outcome}` or `{ok: false, error, reason}` | `action.approve` with the one-time value |
| `decline` | `{id}` | `{outcome: "declined"}` | `action.decline` |
| `edit` | `{id, hash, text}` or `{id, hash, restore: "ai" \| an earlier revision's id}` | `{ok, outcome: edited\|unchanged, draft, notice}`, `{ok: false, outcome: changed_elsewhere, draft}` or `{ok: false, error, reason, char}` | `draft.edit` with place `window` and the one-time value; the window keeps the new revision's value |
| `confirm` | `{action, params}`: `policy.widen {add}`, `reading.resume`, `reading.private_off`, `hiding.off`, `inchat.on`, `inchat.off`, `noask.on` (the request, then `action.approve` on exactly that action), `noask.off` (at once), `device.disconnect` | `{ok}` or `{ok: false, error, reason}` | the request, then `action.approve` |
| `narrow`, `pause`, `privateOn`, `hidingOn` | | `{ok}` | `policy.set`, `reading.pause`, `reading.private_on`, `hiding.on` |
| `chats`, `stats`, `history`, `aiReads` | | lists | `app.chats`, `app.stats`, `app.history`, `app.ai_reads` |
| `clients`, `register`, `unregister`, `snippet` | | AI-client setup, done in the window's own process | none |
| `openPage` | `{id}`: `claude-desktop`, `chatgpt`, `antigravity` or `release` (Halyard's own newest release) | `{ok}`; the native side opens that fixed page in the person's browser (internal/appshell/open.go). The page never passes an address; an unknown id is refused and opens nothing; nothing loads in the window | none |
| `pairStart`, `pairCancel` | | `{ok}`; then `pair.*` events | `pair.begin`, `pair.status` on a connection of its own |
| `testRead`, `startDaemon`, `watch` | | | (the page no longer calls `testRead`: an AI app sees Halyard only after it is reopened, so a test inside the setup cannot succeed there) |
| `setAutostart` | `{on}` | `{ok, on}` or `{ok: false, error, on}` | none: the window's own process (`setup.SetAutostart`) |
| `card`, `setCard` | `{}`, `{on}` | `{available, unreadable, on, default, since}`, `{ok}` | `card.get`, `card.set` |
| `update`, `updateCheck`, `updateSet`, `updateLater`, `updateInstall`, `updateSeen` | `{}`; `updateSet` `{on}` | Update, or `{ok: false, error}`; `update` answers null when the daemon has no update side | `update.get`, `update.check`, `update.set`, `update.later`, `update.install`, `update.seen` (internal/update; only the daemon reaches GitHub) |

`confirm` checks that the action the daemon made is the one the page asked for (for a widening: exactly the asked list
on top of the list the window read) before it presses it, and declines it otherwise.

### Shapes

- **State** `{daemon: {state: running|starting|not_answering|restarting|stopped|pipe_taken|keychain|version, version, doing}, link: {state:
  connected|connecting|phone_offline|logged_out|no_internet|outdated|not_linked, …}, reading: {paused, since, private,
  private_since, hide_codes, hide_codes_since}, sending: {on, why: not_linked|locked|banned|null}, drafts_paused_until,
  setup: {done}, account: {number}, pending, autostart: {available, on: true|false|null}, config: {state:
  ok|missing|broken|unknown, path, line, column, detail}, data_folder}`. `setup.done` is true once a readable list was
  set. Link states also include `locked`, `banned`, `restricted`, `replaced` and `stopped_trying`; the daemon state also
  `key_missing` (exit code 8). `doing` is set while starting (`opening_store`). A call that ran out of time while the
  background program is there is never `stopped`: it fails with `slow`. `startDaemon` answers `{ok}` once the program
  answers (ready or starting), else `{ok: false, error: stopped|not_available, reason}` with `reason` `no_daemon`, `start`,
  `not_answering`, `restart_failed`, `stopped` or a daemon state (`pipe_taken`, `keychain`, `key_missing`): the page
  says each one under the button.
- **Draft** `{id, hash, revision, created_at, expires_at, client, state:
  pending|sent|declined|expired|unknown|failed|changed|replaced|chat_removed|member_left|elsewhere|gone|untold, outcome_at,
  from: {jid, number}, to: {jid, kind, name, name_source, number, members, first_time, readable}, marks_read,
  marks_total, text, file: {path, name, size, mime, detected, mismatch, sha256, preview, seconds, voice}, mentions:
  [{jid, at, name, name_source, number}], mention_all, plain_at}`. A draft waits 24 hours. `mentions` are the tagged
  group members (the text holds each one's `at`, which the page shows as "@" and the name), `mention_all` notifies
  everyone, `plain_at` lists the "@words" that notify nobody; `to.members` is known only for a draft with tags.
  `seconds` and `voice` describe an audio file; the page does not play it. For the person's own change: `shown_text`
  (the text as shown, each tag as "@" and the name: what the page edits), `editable` (false for voice and audio),
  `edited_by` (`card` or `window` when a person made this revision), `edited` (the text differs from the AI's: Undo),
  `replaces` (the revision it followed), `dropped_mentions` and `dropped_all` (the AI's tags it no longer notifies).
  `later` (the person wants it sent later) and `suggest` `{at, local}` (the AI's suggested moment, while it is 2 minutes
  to 14 days ahead): Send later's dialog starts at it and names it as the AI's suggestion; neither is hashed.
- **Update** `{on, current, last_ok, version, notes, size, way: install|page|source, later, phase:
  ""|downloading|checking|starting|started|failed, fail: network|signature|changed|too_large|disk|start|unfinished, got,
  total, updated, from, old_apps}`. `notes` are the release's first lines as plain text (the window shows them as
  untrusted text); `old_apps` is true after an update while an AI app still runs the replaced halyard-mcp.
- **Errors** of `send` and `confirm`: `error` is `expired`, `not_pending`, `not_available`, `too_many_pending`,
  `drafts_paused`, `stopped`, `slow` (ran out of time: look again before trying again), `invalid_params` or `internal`; `reason` (`declined`, `replaced`, `used`, `chat_removed`,
  `member_left`, `members_unknown` (the draft waits on), `gone`, `changed`, `edited` (changed in another view: the page
  opens the newer revision), `not_opened`, `not_linked`, `account_changed`, `not_paused`, `already`, `policy_damaged`) picks the
  plain-word text. `edit` also answers `error: "edit"` with `reason` `refused_char` (and `char`, "U+XXXX"), `too_long`,
  `empty`, `secret` or `no_earlier`; nothing was kept. An error never carries message text, names or paths.
- **Events** `state`, `draft.new {id}`, `draft.outcome {id, state}`, `pair.code {grid, expires_at, n}`, `pair.success`,
  `pair.error {code}`, `history {…}`, `client.read {jid, client, count, at}`.

## Window toolkit

Wails v3 (MIT): no cgo on Windows, assets embedded and served without a port, WebView2 permissions all denied, dev mode
refused in release builds (docs/APP_SHELL.md).

## What only a rendered look can confirm

The checks run the screens in a small fake DOM: every state opens, has one focused title, shows no raw key, no "null"
and no credential word, and the Send flow behaves. When a Chromium-family browser is on the computer (`tools/browser.js`),
they also measure in it: the chat step with 800 chats at 360 x 520, 1120 x 780, 150 % text size and 1920 x 1040 in
every language (Continue, title, search, filter and count in view, the list scrolling in its own box, the page not
scrolling), every first-run step at 360 x 520, the Tab path on the chat step and on a draft with a visible focus ring at
each stop, and Not now and Send in view on a long draft. At 1920 x 1040, the maximized window, they open every main
screen in both looks in English, German and Arabic and measure the contrast of every text on its real background (4.5:1,
3:1 for large text), that nothing is wider than the window, that Figtree is in use, and that Home, the waiting message,
Chats and Settings reach well into the lower half of the window; the Chats screen with 800 chats at 1920 x 1040 and
1120 x 780 keeps the title, the search and both lists' headings in view while each list scrolls in its own box; the first
run shows its blue side from 1100 px on and not below. Without a browser that part says SKIP. They still cannot show the
look against the design pictures, the QR on a real phone, a real screen reader, or WebView2's own handling of
`aria-disabled` and `<dialog>`. The pictures of every main screen at 1920 x 1040, light and dark, are in the project's
`ux/final` folder (outside the repository). Look first at `#screen=approval&id=d1`, `#screen=approval&id=d2`,
`#screen=approval&id=d1&refuse=chat_removed`, `#screen=settings` and `#screen=setup&step=welcome` in `de`, `es` (longest
texts) and `ar` (right to left), light and dark.
