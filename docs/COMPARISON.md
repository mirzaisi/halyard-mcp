# Halyard compared with similar tools

Every row was checked on **2026-12-25** with `gh api`: repository metadata, last commit on the default branch,
releases, and the README at that commit (line numbers refer to it). Halyard's own row and lines were brought up to
date on 2026-12-30. "Not found" means the files named in that row do
not say it; it does not prove the feature is missing. Stars are a snapshot, not a quality measure. Corrections are
welcome.

## Closest tools (approval or strict reading)

| Project | Last commit / release / licence / stars | Sending | Can the AI send by itself? | Encryption at rest | Chat limits | Platforms |
|---|---|---|---|---|---|---|
| **Halyard** | v0.1.0 (first release) / GPL-3.0 | text and one file, after a press on Send or Send later (card or window), or an Allow in Claude Code's question | no, unless the person switches on sending without asking (Claude Code only, off by default; at most 10 an hour, 5 to one chat). Otherwise a press on Send or Send later for the exact draft, or an Allow in Claude Code's question (Halyard cannot see who answers it). A program running as the user can imitate a press | yes, archive key in the OS keychain | nothing readable until chosen; names never grant access; widening only by the person, in the window, on the card or with an Allow in Claude Code's question | Windows 10 and 11; macOS and Linux built from source, untried |
| [Gybra/whatsapp-mcp](https://github.com/Gybra/whatsapp-mcp/blob/6589b457981f/README.md) | 6589b45, 2026-12-08 / v0.2.0 / MIT / 0 | text, files, voice, each after approval (l.26) | no: signed by the pi-whatsapp extension over recipient, text and file bytes; single use, 120 s (l.36); the README says it cannot stop a program running as the user (l.134) | no: "protected by permissions only, not encrypted" (l.126) | not found | tested with a real account on macOS and Linux; Windows experimental (l.15-19) |
| [wardedhq/warded-mcp](https://github.com/wardedhq/warded-mcp/blob/6bc19bd1c4d6/README.md) | 6bc19bd, 2026-12-22 / no release / GPL-3.0 / 0 | off by default; then only to allowlisted chats (l.71-72) | approval through MCP elicitation, else an OS dialog with a code (l.176, 186-200); auto-approving elicitations removes the human (l.209-211) | yes, AES-256-XTS, key in the OS keychain (l.59, 80-81) | separate read and write allowlists (l.61, 73); 10 sends an hour, 30 a day (l.77) | all OS, no cgo (l.81) |
| [razvangirgiz/wazap](https://github.com/razvangirgiz/wazap/blob/4e00b59c8d92/README.md) | 4e00b59, 2026-12-22 / v1.14.0 / MIT / 23 | `send_message` drafts, `confirm_send` sends (l.123-124) | yes: "an agent can call both tools unless your client makes you approve the second one" (l.269-273); a real read-only switch (l.274) | not found | per-account send rules and rate limits; no read allowlist found | Node (Baileys) |
| [furkanmeclis/pigeonhole](https://github.com/furkanmeclis/pigeonhole/blob/03e6068d8689/README.md) | 03e6068, 2026-12-25 / v0.0.3 / GPL-3.0 / 0 | text, replies, reactions, media to allowed chats, rate limited (l.60-61, 302-305) | no per-message approval; you approve each agent connection (l.204-205); kill switch, quiet hours (l.62, 80) | database encryption not found | allowed chats grouped in projects (l.27); masks IBAN, Turkish ID and card numbers (l.360-378); audit log (l.68) | macOS app and an unsigned Windows installer (l.15, 179) |
| [SanjaySunil/whatsapp-mcp](https://github.com/SanjaySunil/whatsapp-mcp/blob/4c4c22fc6100/README.md) | 4c4c22f, 2026-12-13 / v1.1.0 / MIT / 0 | off by default (l.88) | yes: the AI calls `draft_message`, shows a preview, then calls `send_draft` itself (l.92); at most 30 sends an hour, 120 a day (l.98-99) | not found | not found | prebuilt for macOS, Linux, Windows (l.9, 25-41) |
| [bee-san/Signet](https://github.com/bee-san/Signet/blob/6eb4d0141c18/README.md) | 6eb4d01, 2026-07-28 / no release / MIT / 1 | a general approval gateway | WebAuthn or TOTP proof bound to one action (l.50-53); "public pre-alpha" | immutable payloads encrypted (l.14) | n/a | WhatsApp only on Linux x86_64 (l.26-27) |
| [Jiksi/reed](https://github.com/Jiksi/reed/blob/d6edf4f5265d/README.md) | d6edf4f, 2026-12-22 / v0.4.0 / MIT / 1 | none: no code path to send (l.121) | n/a | not found | default-deny allowlist; other chats' content is never stored (l.123) | Windows, macOS, Linux (l.193-218) |

## Others

| Project | Last commit / release / licence / stars | Sending and approval | Encryption | Note |
|---|---|---|---|---|
| [lharries/whatsapp-mcp](https://github.com/lharries/whatsapp-mcp/blob/7d6a06dcdce1/README.md) | 7d6a06d, 2025-07-13 / v0.0.1 / MIT / 7,139 | `send_message`, `send_file`, `send_audio_message` (l.139-141); no approval found | not found | inactive since July 2025; Windows needs CGO |
| [verygoodplugins/whatsapp-mcp](https://github.com/verygoodplugins/whatsapp-mcp/blob/aa8aba5294ab/README.md) | aa8aba5, 2026-12-24 / v0.8.0 / MIT fork notice / 402 | `send_message` (l.197), no approval found | "does not encrypt these files at rest" (l.593) | active lharries fork |
| [Sealjay/mcp-whatsapp](https://github.com/Sealjay/mcp-whatsapp/blob/8878f9ee5e77/README.md) | 8878f9e, 2026-12-16 / v0.10.1 / MIT / 34 | sends; `-read-only` removes send tools (l.170, 313) | not found | `-allowed-chats` (l.314) |
| [openclaw/wacli](https://github.com/openclaw/wacli/blob/89c53c4c37f1/README.md) | 89c53c4, 2026-12-24 / v0.31.0 / MIT / 3,029 | CLI, not MCP; sends; `--read-only` (l.73-77) | not found | prebuilt for all three systems |
| [FelixIsaac/whatsapp-mcp-extended](https://github.com/FelixIsaac/whatsapp-mcp-extended/blob/7e3e3d5de3dc/README.md) | 7e3e3d5, 2026-12-24 / v0.4.0 / MIT / 54 | send tools on by default (l.92-101); optional send allowlist (l.70-76) | not found | Go bridge and Python server, Docker |
| [BrOrlandi/whatsapp-mcp-local](https://github.com/BrOrlandi/whatsapp-mcp-local/blob/9ade9c175268/README.md) | 9ade9c1, 2026-12-14 / v1.10.0 / MIT / 179 | many send actions; optional `dry_run`, the AI itself calls again to send | not found | desktop app for all three systems; built on wacli |
| [finereli/whatsapp-mcp](https://github.com/finereli/whatsapp-mcp/blob/eba6f66b3b61/README.md) | eba6f66, 2026-12-23 / no release / MIT / 431 | read-only (l.7, 50) | AES-256-GCM; the hosted operator "could derive that key" (l.52-54) | hosted or self-run; works with ChatGPT |
| [StephanMeijer/whatsapp-mcp](https://github.com/StephanMeijer/whatsapp-mcp/blob/a5e909898bbb/README.md) | a5e9098, 2026-12-15 / v0.6.1 / MPL-2.0 / 1 | sends; `-read-only`; `-allow-recipients` (l.42, 48, 58) | not found | HTTP server; the token gives full access (l.12) |

## Where others are better than Halyard

- **Tested with real accounts.** Gybra tested reading and approved sending with a real account; wacli, wazap and
  verygoodplugins are used by many people. Halyard has been tried by one person with a real account.
- **Released.** Most tools above have releases; wazap, wacli and BrOrlandi have dozens. Halyard is at its first, v0.1.0.
- **Platforms.** wacli and SanjaySunil ship for macOS, Linux and Windows; warded runs everywhere. Halyard has
  a ready-made download for Windows only; on macOS and Linux it is built from source, as an experiment.
- **Storing less.** reed never stores the content of chats outside its allowlist. Halyard archives every message and
  filters what the AI sees, so its archive holds more.
- **Respecting deletions.** wazap deletes a message's text when the sender deletes it for everyone. Halyard keeps the
  original on purpose; some people will not want that.
- **Send controls besides a press.** warded and pigeonhole have rate limits; pigeonhole a kill switch and quiet hours;
  several can limit who may be written to. Halyard relies on a press for each message, except sending without asking,
  which has hourly limits.
- **Hiding more kinds of numbers.** pigeonhole also masks IBANs and Turkish ID numbers; Halyard hides one-time codes and
  card numbers.
- **Features and reach.** wazap, Sealjay and finereli do far more than Halyard's 17 tools; finereli works with ChatGPT
  without extra setup.
- **A press is not unique.** Gybra signs the exact message, Signet binds WebAuthn to one action, warded asks through
  the AI app or a dialog.

## Where Halyard is different

- Outside Claude Code the AI gets no MCP tool that sends, opens or presses a draft. A press covers that exact draft,
  once; a changed draft needs a new press.
- The window shows each draft in full, with hidden characters made visible.
- Encrypted archive; originals kept on edit and delete by database triggers.
- Private reading by default; common one-time-code and card-number shapes hidden from the AI by default (unusual ones
  can slip through); a list of what the AI read.

Halyard's own claims and their proof: [CLAIMS.md](CLAIMS.md).
