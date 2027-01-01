package archive

// Disappearing messages. The archive keeps a disappearing
// message like any other; next to it the daemon stores one event of kind
// EventDisappearing whose target is the message and whose body is the
// timer in seconds. The reader uses it to add a note once the timer has
// ended, or to stop showing the message (config disappearing_messages).
const EventDisappearing = "disappearing"

// DefaultDisappearingSeconds is the timer used when a message came wrapped
// as disappearing but carried no timer: 24 hours, WhatsApp's shortest
// timer, so the note (or the hiding) never comes later than on the phone.
const DefaultDisappearingSeconds = 24 * 60 * 60

// DisappearedCond is an SQL condition, true for a message row m whose
// disappearing timer ended before the time given as its one argument
// (Unix seconds).
const DisappearedCond = `EXISTS (SELECT 1 FROM message_events de WHERE de.chat_jid = m.chat_jid AND de.target_id = m.msg_id
	AND de.kind = '` + EventDisappearing + `' AND m.ts + CAST(de.body AS INTEGER) <= ?)`
