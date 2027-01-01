package tools

// Every state, reason and exit code the window can show is listed here once,
// with a stable name. The daemon sets only these; the window maps only
// these to its screens and texts, never the human detail next to them
// (that detail may change wording, these names may not).

// Connection states: the word of the pipe method OwnerState and the state
// in wa_status.
const (
	StateStarting       = "starting"
	StateConnecting     = "connecting"      // also right after a scan, until the library reports the connection
	StateConnected      = "connected"       // only after the library's events.Connected
	StateReconnecting   = "reconnecting"    // connection lost; the library reconnects by itself
	StateNeedsPairing   = "needs_pairing"   // not linked; waiting for a pairing session
	StatePairing        = "pairing"         // a pairing session is open
	StateLoggedOut      = "logged_out"      // the phone removed this device (401) or the app unlinked it; may link again
	StateLocked         = "locked"          // WhatsApp locked the account (403); do not link again
	StateBanned         = "banned"          // WhatsApp banned the account (406); do not link again
	StateTempBanned     = "temp_banned"     // a temporary restriction; retried after it ends
	StateStreamReplaced = "stream_replaced" // another program uses the same session
	StateOutdated       = "outdated"        // WhatsApp refused the client version (405)
	StateConnectFailure = "connect_failure" // a refused connection; retried a few times
	StateConnectStopped = "connect_stopped" // the same refusal several times in a row; no more automatic tries
	StateStoreError     = "store_error"
	StateStopped        = "stopped"
)

// Pairing session states (PairStatus.state).
const (
	PairWaiting = "waiting"
	PairCode    = "code"
	PairPaired  = "paired"
	PairClosed  = "closed"
	PairFailed  = "failed"
)

// Why a pairing session ended (PairStatus.reason_id). The human reason next
// to it is for logs only.
const (
	PairEndExpired     = "expired"        // the QR codes or the session's time ran out
	PairEndNoInternet  = "no_internet"    // no connection to WhatsApp
	PairEndOutdated    = "outdated"       // WhatsApp refused the client version
	PairEndPasskey     = "passkey"        // WhatsApp asked for the account's passkey; Halyard cannot answer that
	PairEndNoMultiDev  = "no_multidevice" // scanned by a phone without linked devices
	PairEndRefused     = "refused"        // any other pairing error
	PairEndConnClosed  = "conn_closed"    // the connection that opened the session closed
	PairEndStopped     = "stopped"        // the daemon stopped
	PairEndPhoneEnded  = "phone_ended"    // WhatsApp ended the pairing without a reason
	PairEndStartFailed = "start_failed"   // the pairing could not start
)

// Exit codes of halyard-daemon (cmd/halyard-daemon).
const (
	ExitOK         = 0 // also: another copy already runs
	ExitSetup      = 2 // folders or the log cannot be created; or the daemon runs (reset-credential)
	ExitStore      = 3 // the store cannot be opened, or is smaller than a backup
	ExitLegacy     = 4 // a plain archive from the read-only predecessor is present
	ExitKeychain   = 5 // the OS keychain cannot be used at all
	ExitPipe       = 6 // the pipe name is taken by another process
	ExitUsage      = 7 // unknown command line
	ExitKeyMissing = 8 // the keychain works, but the store's key is not in it (moved or copied data folder, another PC)
	ExitPipeLost   = 9 // the pipe broke and could not be opened again for a minute; the start at sign-in starts it anew
)

// Config states (the pipe method OwnerConfig and wa_status). A broken
// config.json never stops archiving; it blocks reading until it is fixed.
const (
	ConfigOK      = "ok"
	ConfigMissing = "missing" // no config.json: defaults
	ConfigBroken  = "broken"  // config.json has a mistake; reading is blocked
)
