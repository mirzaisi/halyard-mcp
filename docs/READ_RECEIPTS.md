# Read receipts: what other people and your phone see

Halyard links to WhatsApp as its own device. This page says, for each situation, what the person who wrote to you sees
and what your own phone shows, and how sure each answer is. Decisions are in docs/DESIGN.md ("Decided: private
reading").

Every cell says where it comes from:

- **code**: proved in this repository by the code and a test with the fake client (test names below).
- **library**: stated by the WhatsApp library Halyard uses, whatsmeow v0.0.0-20261221172530-a05cc9d48b9a (file:line in
  its source).
- **WhatsApp**: stated by WhatsApp's help pages (link).
- **not proved**: what WhatsApp's apps show here is not proved by a test. Private reading was checked by hand with a real
  account on both sides (Dec 2026). Halyard's tests never
  connect to WhatsApp.

## The four situations

1. **Private reading on** (the default): the AI reads through Halyard.
2. **Private reading off** (signed in the app): the AI is shown messages in full.
3. **After an approved send**: WhatsApp confirmed a message you approved in the app.
4. **Your account's own read receipts are off** (WhatsApp: Settings, Privacy, Read receipts), combined with 2 or 3.

## What the other person sees

| | Direct chat | Group |
|---|---|---|
| Blue ticks, private reading on | None caused by Halyard: no read receipt is sent (code). | None caused by Halyard (code). |
| Blue ticks, private reading off | A `read` receipt goes out for each message shown in full, grouped per chat (code). That the sender's app shows blue ticks: not proved. | A `read` receipt per sender (code). That the group shows the messages as read by you: not proved. |
| Blue ticks, after an approved send | A `read` receipt for the unread messages counted when the draft was made, and nothing later (code). Blue ticks on the sender's side: not proved. | The same, one receipt per sender (code); not proved what members see. |
| Blue ticks, your read receipts off | The library sends `read-self` instead of `read` (library: receipt.go:221-226; code). `read-self` "means the current user read a message from a different device, and has read receipts disabled" (library: types/presence.go:46). No blue ticks for the sender: not proved. | The library sends `read-self` in groups too (library: receipt.go:221). WhatsApp says switching read receipts off does not cover groups (WhatsApp: https://faq.whatsapp.com/665923838265756/). Which of the two the members see: not proved. |
| Grey ticks (delivered) | Halyard's own delivery receipts are of type `inactive`, "transmitted to the sender, but not rendered in the official WhatsApp apps" (library: receipt.go:245-258, 285-293). Halyard never turns on visible delivery receipts (code: guard). The grey ticks your phone causes are unchanged by Halyard: not proved. | Same as direct chats (library; not proved). |
| Online | Never set by Halyard: presence is off the allowed list (code: guard cases `waclient_presence`, `presence`). | Same (code). |
| Typing… or recording… | Never (code: guard case `waclient_typing`). | Never (code). |
| Last seen | Halyard sends no presence (code). Whether a linked device that is connected changes "last seen": not proved. | Same. |
| Voice message "played" (blue microphone) | Never: the one receipt call has no receipt type (code: guard case `waclient_markread_played`). A voice message is marked read only when its transcript was shown, and only as "read". | Same (code). |
| Status posts, channels, broadcast lists | Never marked: a "read" there is a visible "viewed" (code). | — |

## What your own phone shows

| | Direct chat and group |
|---|---|
| Unread badge, private reading on | Halyard sends nothing, so it does not change the badge (code). That nothing else from a linked device clears it: not proved. |
| Unread badge, private reading off or after a send | Halyard sends a receipt from this linked device (code). The library reports such receipts to the account's other devices as "another device reads an incoming message" (library: types/events/events.go:472), so the phone is expected to clear the badge for those messages: not proved. |
| Messages you read on the phone | Halyard sees your other devices' read receipts and "mark chat as read" and never counts those messages as unread again (code; library: message.go:127-140 for the own-device receipt source). |
| Linked devices list | Halyard appears there as a linked device, with the name chosen at linking (code: `store.SetOSInfo`). |

## How Halyard knows what is unread

A message counts as read unless Halyard knows it is unread, so the number in the approval window can be too low but is
never invented.

- **Messages archived before this version** have no known read state and count as read (code: archive
  `TestOldArchiveCountsAsRead`). Sending to such a chat marks only what arrived since.
- **History sync**: each conversation says how many of its newest messages are unread (`unreadCount`, and its newest
  message time `lastMsgTimestamp`; library: proto/waHistorySync/WAWebProtobufsHistorySync.proto:85-86). Only that many
  of the newest received messages count as unread; when the newest message is still in a chunk to come, every archived
  one counts as read (code: archive `TestHistoryUnreadCountIsTheStart`, `TestHistoryUnreadWhenTheNewestAreNotArchivedYet`;
  daemon `TestGroupReadOnThePhoneButRarelyWrittenIn`). WhatsApp may count notices Halyard does not keep as messages; how
  exactly the phone fills these fields: not proved.
- **Later, from the phone**: your other devices' read receipts (library: types/events/events.go:472) and a whole chat
  marked read (library: appstate.go:370, types/events/appstate.go:94; it arrives only with app-state sync) make messages
  read, also when they arrive before the messages do (code: archive `TestReadOnThePhoneBeforeArchived`, daemon
  `TestMarkChatReadBeforeMessagesArrive`, `TestOwnReadsOnThePhoneAreRecorded`). A chat marked unread on the phone is
  not taken over. Writing in a chat from the phone counts as reading it; sending through Halyard does not.
- **More than 1000 unread**: a send marks the newest 1000, and the window says how many older ones stay unread (code:
  approval `TestSendMarksTheNewestThousand`, archive `TestNewestThousandOfFifteenHundred`).

## When nothing is sent

- Private reading on: never a receipt from reading (code).
- Your account's privacy setting cannot be read, or holds an unknown value: no receipt at all. The library would
  otherwise send a visible `read`, because on a failed fetch it uses an empty setting (library: privacysettings.go:47-58,
  receipt.go:221) (code).
- Not connected, another WhatsApp account linked than the one the setting or the send was signed for: nothing (code).
- A send that ended `not_sent` or `unknown`: nothing (code).
- Search hits, overviews, chat lists, summaries, counts, status answers and errors: never (code).
- A message line cut in the answer (by `max_chars_per_message` or the output cap): not marked (code).
- A failed or skipped receipt is written to the audit table and never turns a sent message into a failure or a resend
  (code).

## The exact receipts in the tests

All with made-up numbers (+1 555 01xx) and the fake client, which records the receipts the real client would send (the
real one fetches the privacy setting first and calls the library's `MarkRead` once per receipt).

| Case | Receipts sent | Test |
|---|---|---|
| Private reading on, AI shown A1, A2, G1, G2 | none | daemon `TestPrivateReadingSendsNoReceipt` |
| Off, AI shown A1, A2 (Alice) and G1, G2, G3 (group: Alice, Bob, Alice) | `read` Alice [A1,A2]; `read` group from Alice [G1,G3]; `read` group from Bob [G2]; shown again: nothing more | daemon `TestReadingOffMarksWhatWasShownPerSender` |
| Off, account read receipts "none" | `read-self` Alice [A1]; `read-self` group from Bob [G2] | daemon `TestAccountReadReceiptsOffSendsReadSelf` |
| Off, privacy fetch fails / no value / offline | none; audit `read.mark_skipped` | daemon `TestUnknownPrivacySettingMarksNothing` |
| Off, the library call fails | none recorded as read; audit `read.mark_failed` | daemon `TestFailedMarkIsRecorded` |
| Off, then private reading switched on while receipts wait | none | daemon `TestSwitchingPrivateOnStopsQueuedMarks` |
| Off, A1 read on the phone, group read up to G2 on another device | `read` Alice [A2]; `read` group from Alice [G3] | daemon `TestOwnReadsOnThePhoneAreRecorded` |
| Off, a status post shown | none | daemon `TestStatusAndChannelsNeverGetReceipts` |
| Send to Alice; A0 answered from the phone, A1, A2 unread, A3 arrives while the window is open | count 2 shown and signed; `read` Alice [A1,A2]; A3 stays unread | approval `TestSendMarksUnreadUpToTheDraft` |
| Send with nothing unread | none, no line in the window | approval `TestSendMarksNothingWhenNothingIsUnread` |
| Send to a chat with 1500 unread | count 1000 of 1500 shown, 1000 signed; 20 `read` receipts M0500..M1499; M0000..M0499 stay unread | approval `TestSendMarksTheNewestThousand` |
| Group read on the phone, rarely written in: 40 synced messages, `unreadCount` 2 | 2 unread (the newest two); after one live message 3; after "mark chat as read" on the phone 0 | daemon `TestGroupReadOnThePhoneButRarelyWrittenIn` |
| Send ends `not_sent`, `unknown`, or WhatsApp is offline | none | approval `TestNoMarksUnlessWhatsAppConfirmed` |
| Send; A1 read on the phone while the window is open | `read` Alice [A2] | approval `TestSendMarksSkipWhatWasReadMeanwhile` |
| Send to a group; G1, G3 from Alice, G2 from Bob | `read` group from Alice [G1,G3]; `read` group from Bob [G2] | approval `TestGroupSendMarksPerSender` |
| Send to a person stored under phone number and LID | `read` LID chat [L1]; `read` phone chat [A1] | approval `TestSendMarksCoverBothFormsOfAPerson` |

What the AI is shown in full is tested in reader `TestReadReportsOnlyWhatWasShownInFull`,
`TestCutAnswerReportsOnlySurvivingLines`, `TestDeniedSenderAndAudioWithoutTextNeverReported`,
`TestOtherToolsReportNothing` and `TestGetMessageReportsOnlyAWholeBody`; the signed setting in approval
`TestPrivateOffNeedsItsOwnSignature`, `TestPrivateOnNeedsNoSignature`, `TestPrivateOffIsBoundToTheAccount` and
`TestDamagedSettingMeansPrivate`; the one call site in guard `TestBypassCorpusIsCaught` (`waclient_markread_*`).

## What is not hidden

- WhatsApp's servers see that a linked device is connected. Its `inactive` delivery receipts reach the sender's
  devices (library: receipt.go:250); the official apps do not show them, another client could.
- Your phone lists Halyard among linked devices.
- A message you approved is sent from your account and marks that chat's earlier unread messages read.
- With private reading off, the people who wrote to you can see that what the AI read was read.
