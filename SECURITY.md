# Security policy

This is an early version. v0.1.0 is the first; fixes go into the next version, with no back-ports. Please
read the README's risk note before you do. What the main branch does today, and how far each
part is tested, is in [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) and [docs/CLAIMS.md](docs/CLAIMS.md).

## Reporting a vulnerability

Please report privately. Never put a vulnerability in a public issue, discussion or pull request.

- Use GitHub's private vulnerability reporting: open the repository's **Security** tab and choose **Report a
  vulnerability** ([how it works](https://docs.github.com/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability)).
  Only the maintainers see the report.
- If that button is not there, open a public issue that says only "I have a security report, please open a private
  channel", with no details, and wait for a maintainer.
- Say what you found, how to reproduce it, which version or commit, and what an attacker gains.
- Use made-up data only. Never send real messages, phone numbers, contact or group names, session files, the archive
  or anything from the data folder, QR codes, keys, or unedited logs. The tests use a fake WhatsApp client
  (`internal/waclient/fake`) and made-up numbers (+1 555 01xx); a report that can be shown that way is easiest to
  check.

What to expect:
- A first answer within 7 days.
- An agreed fix and disclosure date, normally within 90 days.
- Credit in the advisory if you want it.

This is a volunteer project. There is no bug bounty.

## In scope

The project is built around two rules. A break of either is the most serious kind of report:

1. **Only allowed chats can be read through the tool.** This covers every MCP tool and every call to the background
   program, for any denied chat in any form: phone number, LID, group, status, search, message id, media path,
   summary, statistics, counts and error messages.
2. **Through MCP, the AI gets no way to send or to widen its own access that the person did not allow.** No MCP tool,
   command-line command, argument, environment variable or config key sends a message or widens the readable-chat
   list other than in the ways below, resumes reading, switches private reading or code hiding off, switches sending
   without asking on, or disconnects the device. A message goes out only after a press on Send for that exact draft
   (the text, file and recipient shown), in Halyard's window or on the Send card in the chat, once at the time picked
   with a press on Send later, or after an Allow comes through Claude Code's question (meant for the person; Halyard
   cannot see who answers it); one press sends once, and a changed draft needs a new press. The readable-chat list
   widens only by the person: in Halyard's window, with a press on the card that shows the chats, or after an Allow
   comes through Claude Code's question on `read_these_whatsapp_chats`. The exception the person can choose: with
   sending without asking switched on in the window, Claude Code sends a waiting text draft with no question
   (docs/THREAT_MODEL.md T31); a way to send without asking while it is off, or to switch it on without the window's
   press, is in scope.

Also in scope:
- the archive being changed or rewritten through the tool;
- the MCP process or the app window reaching keys, the database or WhatsApp;
- a network port being opened, or the window loading anything that is not its own page;
- the QR code or keys appearing in logs, files or tool output, or reaching a pipe connection other than the one that
  opened the pairing session;
- a read receipt, presence or "typing" leaving while private reading is on;
- file sending reading outside the allowed folders;
- prompt-injection framing being bypassed;
- the model pressing Send or Not now on the Send card itself, in an AI app that follows the MCP Apps specification
  ([docs/THREAT_MODEL.md](docs/THREAT_MODEL.md), T17).

Fixed bugs and the items still open are listed in [docs/BUGS_FOUND.md](docs/BUGS_FOUND.md); a report about an open item
is still welcome if it shows more than the list says.

## Out of scope

These are known limits, described in [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md):
- A program running as the same OS user reading the keychain or the session in normal mode.
- Such a program pressing on the pipe as the window does (Send on a waiting draft, widening the chat list, resuming,
  switching private reading or code hiding off, disconnecting), or opening a pairing session while nothing is linked.
  This follows from the pipe not telling callers apart; every press is written to the audit table with its place,
  pairing sessions are not.
- A fake Halyard window.
- An AI app that gives the card's one-time value to the model or lets the model call the card's tools (T18). Switch
  the card off in Settings if the app is not trusted.
- An administrator.
- WhatsApp banning an account, and WhatsApp's own servers or apps.
- Bugs in dependencies (whatsmeow, libsignal, Go, Wails). Please report those upstream, and tell us if
  this project needs to react.

## Supply chain

Dependencies are pinned in `go.mod` and `go.sum`; what each program links is listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The vulnerability scan is described in
[docs/SECURITY_SCAN.md](docs/SECURITY_SCAN.md). Fake WhatsApp libraries have stolen sessions before (for example the
"lotusbail" npm package). Only install this project from its own repository and releases.
