# Bugs found by the stress tests (2026-12-24)

The tests are in `internal/stress`. They add no product code and use only
exported functions, the fake WhatsApp client (`internal/waclient/fake`) and the
pipe, on made-up data in temporary folders.

- Normal run: `go test ./internal/stress/` (tests run in parallel; about 50 s
  on the shared test PC on 2026-12-24, most of it the 40 kills of the bug-4 test).
- Bug tests: a test that proves a bug is committed **skipped** through
  `bug(t, "...")` with a reason starting with `BUG:`; `HALYARD_STRESS_BUGS=1` runs
  them. Remove the `bug` line when the bug is fixed. **All 13 bugs below are
  fixed and their tests are on.**
- Proof runs for bugs that show only by chance: `HALYARD_STRESS_KILLS=300` (kills
  of a sending daemon) and `HALYARD_STRESS_ROUNDS=300` (concurrent approvals).
- Long run: `HALYARD_STRESS_LONG=1` (full sizes, sequential, measured numbers in
  the `MEASURE` log lines). First run on 2026-12-24 in four parts; after the
  fixes the weak-point tests were run again in the long form (numbers below).

Severity: **high** breaks one of the two rules in DESIGN.md or loses data
silently; **medium** shows the assistant wrong or missing content, or weakens a
safety check; **low** is cosmetic or needs an unlikely setup.

## Bugs

| # | Severity | Test | Cause (one line) | Fix | Proof |
|---|---|---|---|---|---|
| 1 | high | `TestDeniedPersonUnderUnlinkedLIDInGroup` | A person denied by phone number who writes in a readable group under a LID whose phone is not known yet is shown; `reader` `world.denied` only knew linked LIDs. | Fixed (DESIGN.md, "Policy details"): while a phone deny entry exists, senders known only by an unlinked LID are hidden unless that LID is allowed; `wa_read` says how many were hidden. | Test on, passes. `TestGroupWithThousandMembers` now expects 350 visible messages (the 900 LID-only members are hidden by the unverified-sender rule), not 3,500. |
| 2 | high | `TestCursorNeverPassesUnshownMessage` | A message longer than `limits.max_output_chars` was cut out of the answer by `out.String` while `readNew` moved the cursor past it. | `reader` `msgCap`: one message's text is capped so its line fits in the page budget, also with `full=true`; a longer text is shown cut with "… (+N characters: wa_get_message id=…)". `formatMsg` also caps a line with many notes. A cut message is not counted as read in full. This alone failed below `max_output_chars` of about 1,300 (one line plus 500 characters was more than the page; several lines could also pass the real room left after the head and tail). So `reader` `fitPage` now builds each `wa_read` page (new_only, the first read of a chat, and paged reads), checks it against what `out.String` keeps, and leaves out messages at the far end (or shortens a single one) until nothing is cut. Only then do the cursor, the full-read end and the paging hints move. When not even one shortened line fits (a cap of a few hundred characters), nothing moves. | Test on, now five cases: 200,000 characters with `full=true`; 5,000 characters at `max_output_chars` 2000, 1000 and 600 (normal and full). New `TestPagingNeverSkipsAtAnyLimit`: a chat of 14 short and long messages read to the end with new_only (normal and full) and a forward full read at 500, 600, 800, 1000, 1300, 1600, 2000 and 3000; every message exactly once, nothing cut, the end reached; at 300 the cursor does not move and the message is still new later. With the fit check switched off, the 600 cases and the 500, 600, 800, 1300 and 300 runs fail. |
| 3 | medium | `TestFullReadOfOneHugeMessage` | Same cause in a `from_start full=true` read: no message line on the page, and the paging hint pointed past it. | Same fix. | Test on; it now also pages on to the next message, sees the huge one once, and never sees "[Output cut". |
| 4 | medium | `TestKilledSendKeepsArchiveCopy` | `approval.recordSent` wrote the archive copy of a sent message in its own transaction after `send.sent`; a crash in between lost it. | `send.sent` and the archive copy are one transaction; a crash before it leaves the action accepted, which `Recover` closes as unknown. If only the copy cannot be written, the outcome is recorded alone. | 300 kills, 1,263 actions: 0 sent messages missing from the archive (before: 4 of 106 over 30 kills). |
| 5 | medium | `TestEmptyStoreFileIsRefused` | A 0-byte `store.db` was opened by `archive.Open` as a new empty archive, and old backups aged out of the retention. | `archive.Open` refuses an existing file that is 0 bytes or has no tables (`ErrEmptyStore`, also with `create=true`, as the daemon opens it). The daemon stops at start when the store holds fewer messages than the newest readable backup (`DB.Shrunk`). The daily clean-up never removes a backup holding more messages than the store, or one it cannot count. | Test on (also `create=true` and a smaller store against a backup); `archive` `TestEmptyOrTablelessStoreIsRefused`, `TestShrunkAgainstNewestBackup`; `daemon` `TestPruneKeepsBackupsWithMoreMessages`. |
| 6 | medium | `TestEditsOutOfOrderShowNewest` | `decorate` took the last edit by arrival (`eid`), not by time. | Events are read ordered by their own time, then arrival (edits and reactions); the search index holds the newest edit too (`archive.indexEdit`). | Test on; also checks that search finds the newest edit and not the older one. |
| 7 | low | `TestSignCounterUnderConcurrentApprovals` | `Manager.Approve` read the counter before the lock, so a lower counter could be accepted after a higher one. | Fixed: the statement that stores the counter checks it again. | 300 rounds: 0 lower counters accepted (before: 17 of 30). |
| 8 | low | `TestEditBeforeMessageIsSearchable` | An edit stored before its message was never indexed. | `InsertMessage` indexes the newest edit by the original sender already stored for it. | Test on, passes. |
| 9 | low | `TestLateMarkSurvivesPaging` | `new_only` compared with the time of the message at the cursor, which after one page of late history is itself old. | Late means older than the newest message already passed in the chat (`MAX(ts)` up to the cursor). | Test on, passes. |
| 10 | low | `TestEmojiOnlyMessageIsSearchable` | The FTS `unicode61` tokenizer drops emoji. | Query parts made only of emoji or symbols are matched in the message text (`instr`, variation selectors ignored), at most 8 parts of 32 characters; word parts still use the index. Edits and transcripts are not searched for emoji. | Test on, now six queries (emoji alone, in text, with a word, with and without U+FE0F, not sent) and a denied chat. |
| 11 | low | `TestApprovalClockSetBack` | The 3-minute expiry was compared with the wall clock only. | An action also expires 3 minutes after it was made by Go's monotonic clock (`Options.Real`, replaceable in tests); the signed expiry is unchanged. | Test on: an hour of real time with the clock set back is refused; 2 real minutes with the clock set back an hour is still approved. |
| 12 | low | `TestDSTGapDayFilter` | `since`/`until` a date whose midnight is skipped by DST started one hour early. | `reader` `dayStart`: a date alone starts at the first instant of that day in the zone (the change itself on a gap day); "until" a date ends where the next day starts. | Test on; also "until the day before" in both date forms, and search `since`. |
| 13 | low | `TestHugeDeclaredSizeStoredNegative` | `wamsg.Extract` converted a `uint64` file length to `int64` without a check. | A declared size above the `int64` range is kept as the largest `int64`. | Test on, passes. |

Found while switching the tests on (security fixes had changed things under
the stress package, which no longer built):

- `Reader.Pair` and `Daemon.OpenBrowser` were gone (the QR stays in memory); the
  test helpers were updated.
- Tools now take the assistant's message numbers (DESIGN.md, "Message numbers"), not row ids; the
  tests asked by row id, so the denied-id checks passed for the wrong reason.
  They now use `Reader.PublicID` (Go only, no pipe method).
- **A read during another connection's write lock took 30 s** (and the live
  message waited 32 s): the number key was read, and created on first use,
  through the single writer connection. `archive.Open` now creates the key, and
  the reader reads it through the read pool: 8 ms.

## Weak points measured (no bug test)

| Weak point | Before | Now |
|---|---|---|
| **Large pipe requests take about 7 times their size, no limit on how many run at once.** | Ten 24 MiB requests at once: +1,733 MiB heap (long run). | At most 8 requests are handled at once over all connections, and at most 2 request lines over 1 MiB are read or handled at once; the others wait (their sender's write blocks). Ten 24 MiB requests: +913 MiB, which includes the ten 24 MiB copies the test's own clients hold in the same process; two: +359 MiB (normal run). `ipc` `TestRequestsAtOnceAreLimited`. |
| **Idle pipe connections never time out.** | 200 idle connections: 1.01 goroutines each, kept for ever. | A connection without a complete request for 10 minutes (`ipc.IdleTimeout`) is closed; responses have a 2-minute write deadline; connections end with the server. With the timeout lowered to 1 s, 185 to 198 of the 200 goroutines were gone within seconds, and a client whose connection was closed got its next answer by redialling. `ipc` `TestIdleConnectionIsClosed`. |
| **History stored one transaction per message.** | 15,000 messages in one chat: 242 s (16 ms each), 61 MiB peak heap. | Batches of up to 500 records, each one all-or-nothing transaction, flushed before a conversation's read state; the chunk is acknowledged only after all batches are stored. 15,000 messages: 10.9 s (0.7 ms each), 72 MiB peak heap; 300: 0.3 s. 25 kills during writes: no acknowledged message lost, no chunk marked stored without its messages. |
| **A long write lock stalls the event handler.** | 211 s before giving up; a 2 s lock cost 2.2 s. | **Open.** A 2 s lock now costs 2.3 s; reading during it 8 ms. |
| **A refused write on a full disk costs about 4 s** of retries. | 4 s. | **Open.** |

## Measured numbers

Test PC: Windows 11, shared with other work, so times vary (the same live
test gave 9 ms and 29 ms per message on two runs). The first two columns are
from 2026-12-24 before the fixes; numbers after the fixes are in the weak-point
table above and in the rows marked "after the fixes".

| What | Normal run | Long run |
|---|---|---|
| Live message, stored and acknowledged | 29 ms each (34/s) | 9 ms each (108/s, 2,000 messages) |
| Bulk insert (one transaction) | 20,000 in 3.4 s | 100,000 in 18 s |
| Store size | 6 MiB for 20,000 | 30 MiB for 100,000 |
| `wa_status` / `wa_list_chats` (200 chats) | 137 / 168 ms | 847 / 516 ms |
| `wa_overview` with every message new | 1.0 s, 42 MiB peak heap | 1.5 s (100,000 new), 110 MiB peak heap |
| `wa_read` latest / one full page in the big chat | 9 / 60 ms | 2 / 273 ms |
| `wa_search` common word / rare word / in the big chat | 124 / 92 / 8 ms | 41 / 472 / 9 ms |
| Full read of the big chat, every page | 10,000 in 0.6 s (51 pages) | 50,000 in 4.7 s (250 pages) |
| Group with 1,000 members, 300 denied, 5,000 messages: read 500 / search / overview | 151 / 39 / 894 ms | 56 / 64 / 65 ms |
| 1 MB text: store / read / get / search | 496 / 575 / 73 / 44 ms | 319 / 98 / 39 / 40 ms |
| 20 pipe clients at once with writes going on | 600 calls in 2.5 s; p50 23 ms, p99 511 ms | 6,000 calls in 11.1 s; p50 11 ms, p99 341 ms, max 973 ms |
| 20 real `halyard-mcp` processes (MCP over stdio) | not run | 400 tool calls in 5.4 s; p50 6 ms, p99 706 ms |
| Over-long pipe line (24 MiB + 1 KiB) | connection closed in 0.1 to 0.2 s | same |
| Daemon killed during writes | 3 kills, 228 acknowledged messages checked | 25 kills, 989 messages and 41 history chunks checked |
| Daemon killed during approved sends | 4 kills, 14 actions | 30 kills, 106 actions |
| After the fixes: 20 pipe clients at once with writes going on | 600 calls in 3.0 s; p50 49 ms, p99 509 ms, max 568 ms (at most 8 handled at once; the store has 4 read connections) | not run |
| After the fixes: daemon killed during writes | 3 kills, 155 to 263 acknowledged messages, 7 to 11 history chunks | 25 kills, 1,604 messages and 62 history chunks checked |
| After the fixes: daemon killed during approved sends | 40 kills, 153 actions (default of the bug-4 test) | 300 kills, 1,263 actions (`HALYARD_STRESS_KILLS=300`), 0 copies missing |
| After the fixes: concurrent approvals of different drafts | 60 rounds, 0 lower counters | 300 rounds (`HALYARD_STRESS_ROUNDS=300`), 0 |
| After the fixes: store locked 2 s by another connection | read 7 ms, live message stored after 2.3 s | read 8 ms, 2.3 s |
| Damaged store copies (random pages overwritten) | 12 trials: 10 opened, 2 refused | 100 trials: 77 opened, 23 refused |

## Cases that held

- History late, twice and out of order: every message stored once, all 40 late messages returned by `new_only`, history acknowledged only after it is stored.
- Edits and deletions that arrive before their message are shown once it arrives.
- A person known first only by LID is not readable under a phone rule until the link is known, then readable as one chat with nothing lost and nothing shown twice; the cursor carries over the merge.
- A denied person with a linked LID is hidden in read, search, overview and get_message, also for messages stored before the link; a group of 1,000 members with 300 denied shows exactly the 3,500 allowed messages (before the unverified-sender rule; since then the 900 members known only by an unlinked LID are hidden too, and 350 messages show).
- Right-to-left overrides, bidi isolates, zero-width and tag characters, control characters (NUL, ESC, BEL, C1), line and paragraph separators, combining floods, invalid UTF-8 and fake `<wa-data>` markers in bodies, push names, file names and odd kinds (location, poll, contact): stored exactly, shown on one visible line, never raw, never a line of their own, never a second data block.
- 25 hostile search queries (FTS syntax, SQL, emoji, NUL, 100,000 characters): no SQL or FTS error reaches the caller.
- A 1 MB message is stored whole; every answer stays under `max_output_chars`; `wa_get_message` says how much is not shown; a word at the very end is found.
- False media claims: a size of 2^64-1 or a MIME type with a line break or path parts are shown safely; the media worker refuses a huge claim before downloading and a body over `max_mb` while downloading; the stored size is the real one; `wa_open_media` uses the extension of the claimed type (`.jpg` for EXE bytes claimed as JPEG, `.bin` for an EXE type), never the file name.
- Store locked for 2 s: the live message waits and is stored; reading goes on (16 ms) during the lock. Locked for longer than every retry: not acknowledged, stored once when delivered again.
- Full disk (simulated with `PRAGMA max_page_count`): nothing is acknowledged that was not stored, no half-written row, search index consistent, reading works, a summary is refused, a history chunk is not acknowledged, the redelivered messages are stored once, the file passes `integrity_check`; an approval on a full disk sends nothing.
- Damaged store: 100 copies with random pages overwritten never showed a chat the list does not allow and never crashed a tool. A damaged newest policy row makes nothing readable.
- Missing key, broken keychain entry, wrong key, half a store file: all refused with a clear error.
- History folder not writable: the chunk is retried and not acknowledged.
- Two daemons: the second cannot take the single-instance lock, also with another spelling of the data folder (`\\?\` prefix), and cannot take the pipe. Two writers on one store (if the lock were bypassed): every write lands, file sound.
- 20 pipe clients and 20 MCP processes at once: every call answered with its own id, the denied group never readable.
- 20 drafts at once: exactly 3 kept. One draft approved 20 times at once with valid signatures: sent exactly once.
- Killed during writes (25 kills): store always opens and passes `integrity_check`, no acknowledged message lost, search index consistent, no history chunk marked stored without its messages, every queued chunk processed by the next run.
- Killed during approved sends (30 kills): after `Recover` every action has exactly one outcome; a message that left is `send.sent` or `send.unknown`, never `not_sent` or `dropped`; nothing left without `approval.accepted`; nothing left twice.
- Clock jumping forward past the expiry: the draft can no longer be approved. Message times in 2100, 1970, 1965 or missing: stored (missing = now), ordered, filtered, and a future time does not count as phone activity. The same instant falls on the right day in Tokyo, Kiritimati, Pago Pago, UTC and Santiago. An unknown time zone in config.json fails closed while archiving goes on.
- Malformed pipe requests (25 kinds: bad JSON, wrong types, unknown fields, 100,000-deep nesting, huge numbers, NUL, invalid UTF-8, a 100,000-character method name) all get an error answer and the connection keeps working; 500 pipelined requests are answered in order.

## Not reachable through exported functions or the pipe

- The media worker starts 20 s after connecting and the transcriber and backup loops 2 minutes after start (fixed in code): media is tested in the long run only, transcription and the backup loop (also with clock jumps) not at all.
- The history branch for edits that whatsmeow rewrites (`SourceWebMsg` key id different from `Info.ID`) cannot be produced by the fake's `ParseWebMessage`.
- `cmd/halyard-daemon` (package main) needs the real OS keychain, so the daemon binary itself was not started; two daemons were tested at the level of `daemon.SingleInstance` and `ipc.Listen`, and the approved-send crash test wires `approval.Manager` like `cmd/halyard-daemon/ipc.go` does. The keychain was tested with `keystore.Memory` only.
- A real full disk for sealed files (media and history blobs) was not simulated; a history folder that cannot be written was used instead.
- `ipc.Client.Call` redials and sends the request again after a broken connection; whether that can repeat a request the daemon already carried out was not tested. The idle timeout makes a redial more frequent, but only between requests: the daemon closes a connection only while it waits for a request, so the request that is then resent was never read. A connection broken while the daemon is handling a request (for example a daemon restart) is still open.
