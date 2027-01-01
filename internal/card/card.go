// Package card holds what halyard-mcp and the daemon share about Halyard's
// cards in the chat of an AI client that supports MCP Apps: the Send card
// for a draft, with "Not now" on the left and "Send" on the right
// (docs/DESIGN.md, "Approval"), and the setup card that wa_status shows
// while Halyard is not ready to use (docs/DESIGN.md, "The setup card"). It
// decides nothing: the daemon checks every press exactly as a press in
// Halyard's window (internal/approval), with the place "card".
//
// It links no approval or WhatsApp code, so halyard-mcp may import it.
package card

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"

	"halyard/internal/i18n"
)

// MCP Apps names (ext-apps specification 2026-01-26).
const (
	Extension = "io.modelcontextprotocol/ui" // the client capability that announces MCP Apps
	MIME      = "text/html;profile=mcp-app"
	URI       = "ui://halyard/draft-card.html"
	// MetaKey is the key of the draft tool's result _meta that carries the
	// card's data, the one-time value included. Only there: never in the
	// text, structuredContent, a log or an error.
	MetaKey = "halyard/card"
	// WentKey is the key of halyard_card_state's result _meta that carries
	// what went out after the person changed the text the card was drawn
	// with: the text and its tags. Only there, as MetaKey.
	WentKey = "halyard/card-went"
	// SetupURI is the setup card's page, linked to wa_status while Halyard is
	// not ready; SetupMetaKey is the key of wa_status's result _meta that
	// carries its data: step and reason codes and texts, never a chat, a
	// name or a number.
	SetupURI     = "ui://halyard/setup-card.html"
	SetupMetaKey = "halyard/setup"
	// ChatsMetaKey is the key of halyard_chats_list's result _meta that
	// carries the chooser's list: the chats, names included, and the
	// one-time value bound to that list. Only there: never in the text,
	// structuredContent, a log or an error.
	ChatsMetaKey = "halyard/chats"
)

// The card's own tools. They are app-only (_meta.ui.visibility ["app"]) and
// halyard-mcp registers them only for a client that announced Extension.
const (
	ToolSend    = "halyard_card_send"    // Send: action.approve with place "card"
	ToolDismiss = "halyard_card_dismiss" // Not now: action.decline with place "card"
	ToolState   = "halyard_card_state"   // the draft's current state (a card shown again)
	// ToolChoose is "Choose file" on a card opened by wa_draft_message with
	// choose_file: halyard-mcp opens the system's own file dialog, reads the
	// chosen file under internal/draft's rules and makes the draft, which
	// the card then shows with Not now and Send.
	ToolChoose = "halyard_card_choose"
	// ToolEdit keeps the person's change of the draft's text typed on the
	// card: draft.edit with place "card", the card's hash and one-time value.
	ToolEdit = "halyard_card_edit"
	// The setup card's tools. ToolSetupState gives the setup's current step
	// (codes only) so the card follows by itself; ToolSetupOpen opens
	// Halyard's window at the page for that step. Both are app-only and
	// change nothing in Halyard.
	ToolSetupState = "halyard_setup_state"
	ToolSetupOpen  = "halyard_setup_open"
	// The chooser's tools (chats.js, on the setup card and the Send card):
	// ToolChatsList gives the chats and a one-time value bound to that list
	// (card.chats); ToolChatsAllow is the press on Allow (card.allow). Both
	// are app-only.
	ToolChatsList  = "halyard_chats_list"
	ToolChatsAllow = "halyard_chats_allow"
	// ToolLater is "Send later" on the Send card and what follows it
	// (internal/approval/schedule.go, place "card"): act "time" reads a day
	// and time in the computer's time zone; "set" is the press that stores the
	// draft for that moment; "move", "cancel" and "now" (Change time, Cancel,
	// Send now) act on the stored message with the hash and the one-time
	// value of the press that stored it, which only this card holds.
	ToolLater = "halyard_card_later"
)

// AppOnly reports whether name is one of the card's tools.
func AppOnly(name string) bool {
	return name == ToolSend || name == ToolDismiss || name == ToolState || name == ToolChoose || name == ToolEdit ||
		name == ToolSetupState || name == ToolSetupOpen || name == ToolChatsList || name == ToolChatsAllow || name == ToolLater
}

// Checked lists the AI clients in which the card was tried in the real app:
// it is not offered to the model as a tool, and the model never sees the
// card's one-time value (docs/CLAIMS.md has a row per name). An entry is the
// name an MCP client gives in clientInfo.name, exactly, or a prefix of it
// when the entry ends in "*" (an app that puts the person's own server name
// after a fixed start).
// Until the person switches the card in Halyard's window (pipe method
// tools.CardSet), the card is on only for these clients; switched on, it is
// on for every client that announces MCP Apps; switched off, for none. Add a
// name only after such a trial, one line per name, with its shown name in
// Names.
var Checked = []string{
	// Claude Desktop (tried 2026-12-26, version 20.3155.1, chat with the
	// server from claude_desktop_config.json): "local-agent-mode-" and the
	// name of the server's entry in that file, for example
	// "local-agent-mode-halyard".
	ClaudeDesktop,
}

// ClaudeDesktop is the clientInfo.name prefix Claude Desktop gives.
const ClaudeDesktop = "local-agent-mode-*"

// Names maps a Checked entry to the app's name as the window and texts show
// it, so a client is never shown by the raw name an entry matches.
var Names = map[string]string{ClaudeDesktop: "Claude Desktop"}

// matches reports whether client is the Checked entry e.
func matches(e, client string) bool {
	if p, ok := strings.CutSuffix(e, "*"); ok {
		return p != "" && len(client) > len(p) && strings.HasPrefix(client, p)
	}
	return client == e
}

// DefaultFor reports whether the card is on for client while the person has
// not switched it.
func DefaultFor(client string) bool {
	return client != "" && slices.ContainsFunc(Checked, func(e string) bool { return matches(e, client) })
}

// ShownName is how the window and texts name the AI client that gave
// client in clientInfo.name: the app's name for a client that matches an
// entry of Names, else client itself (untrusted text, shown as text).
func ShownName(client string) string {
	for e, n := range Names {
		if matches(e, client) {
			return n
		}
	}
	return client
}

// ShownNames are the Checked entries as the window shows them.
func ShownNames() []string {
	out := make([]string, 0, len(Checked))
	for _, e := range Checked {
		n := e
		if s, ok := Names[e]; ok {
			n = s
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// ShownNameSQL is an SQL expression that gives, for the text column col,
// what ShownName gives, so stored client names group and filter by the name
// the window shows. Only prefix entries of Names need it. The values are
// this package's constants, written as quoted SQL strings.
func ShownNameSQL(col string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var b strings.Builder
	for _, e := range slices.Sorted(maps.Keys(Names)) {
		p, ok := strings.CutSuffix(e, "*")
		if !ok || p == "" {
			continue
		}
		fmt.Fprintf(&b, " WHEN length(%s) > %d AND substr(%s, 1, %d) = %s THEN %s", col, len(p), col, len(p), q(p), q(Names[e]))
	}
	if b.Len() == 0 {
		return col
	}
	return "(CASE" + b.String() + " ELSE " + col + " END)"
}

// A card shows a picture of an image draft, made from the frozen bytes:
// for JPEG, PNG and GIF a small JPEG (draft.Preview), for WebP, which Go's
// standard library cannot decode, the file's own bytes while they are at
// most PreviewMax. Every other file, and an image without a picture, shows
// name, type and size; Send is on for all of them, because the press is
// bound to the file's SHA-256, which the card shows.
const PreviewMax = 256 << 10

// PreviewMIME are the image types a card may show a picture of.
var PreviewMIME = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

// The pages share their look and their messages with the host: card.css
// and card.js go into each page where it says /*@card.css*/ and
// /*@card.js*/, once, when the program starts (no build step). So do the
// hidden-character rule (hidden.js, app/ui/core.js's lines) and the chooser
// (chats.js), inside a page's own script where it says /*@hidden.js*/ and
// /*@chats.js*/.
var (
	//go:embed card.css
	sharedCSS string
	//go:embed card.js
	sharedJS string
	//go:embed hidden.js
	hiddenJS string
	//go:embed chats.js
	chatsJS string
	//go:embed draft-card.html
	draftPage string
	//go:embed setup-card.html
	setupPage string
)

// assemble puts the shared parts into a page.
func assemble(page string) string {
	r := strings.NewReplacer("/*@card.css*/", sharedCSS, "/*@card.js*/", sharedJS, "/*@hidden.js*/", hiddenJS, "/*@chats.js*/", chatsJS)
	return r.Replace(page)
}

// Page is the Send card and SetupPage the setup card: each one
// self-contained HTML file, no network, no library.
var (
	Page      = assemble(draftPage)
	SetupPage = assemble(setupPage)
)

// The pages of Halyard's window the setup card's button opens, by the
// setup's next step: start (Halyard was not running: the window's own
// start), link (link the phone), chats (choose the chats the AI may read)
// and settings (reading is paused). halyard-mcp passes one name to the
// window as --page=<name>; the window turns only these names into its
// page address (WindowURL) and ignores anything else.
var windowPages = map[string]string{
	"start":    "/",
	"link":     "/#screen=setup&step=link",
	"chats":    "/#screen=chats",
	"settings": "/#screen=settings",
	// the waiting drafts, where the person presses Not now (too many waiting)
	"approvals": "/#screen=approvals",
}

// WindowURL is the window's address for the page name, and whether the
// name is one of the setup card's pages.
func WindowURL(page string) (string, bool) {
	u, ok := windowPages[page]
	return u, ok
}

// PageArg is the window's command-line flag for a page: --page=<name>.
const PageArg = "--page="

// textKeys are the Send card's own texts (locales/go, keys "card.*"), as the page
// names them.
var textKeys = []string{
	"title", "title_sent", "to", "not_yet", "scroll", "chars", "hidden", "first_send", "mark_read", "file",
	"not_now", "send", "waiting", "sending", "setting_aside", "no_draft", "no_value", "not_started", "expires_in", "expired_clock",
	// the finished line ("Sent to {name}") and a file's type in plain words ("PNG image", not "image/png")
	"sent_to", "type_image", "type_video", "type_audio", "type_doc", "type_file", "type_other",
	"expired_card", "no_answer", "unknown_answer", "cancelled", "refused",
	"st.sent", "st.sent_window", "st.sent_card", "st.declined", "st.declined_window", "st.declined_card", "st.expired", "st.replaced",
	"st.dropped", "st.gone", "st.used", "st.chat_removed", "st.stale", "st.shown_changed", "st.not_opened", "st.card_off",
	"st.not_sent", "st.unknown", "st.sending",
	"model.sent", "model.declined", "model.not_sent",
	// what the window also warns about
	"group", "group_warn", "self_name", "number_unknown", "own", "lid_warn", "unreadable", "changed", "window_only",
	// tags and audio
	"notifies", "notifies_all", "notifies_all_unknown", "tag_unknown", "plain_at", "voice", "audio", "st.member_left", "st.members_unknown",
	// many joiners, which the window also warns about
	"joiners",
	// choosing the file on the card (wa_draft_message with choose_file)
	"choose", "choose_note", "choosing", "choose_cancelled", "choose_busy", "choose_gone", "model.picked",
	// the person's own changes of the text (ToolEdit)
	"edit", "edit_label", "edited", "undo", "edited_window", "edited_card", "edit_conflict", "edit_failed", "edit_check",
	"lost", "lost_all", "e.refused_char", "e.too_long", "e.empty", "e.secret", "e.no_earlier", "st.edited",
	// Send later (ToolLater): the picker, the message it stored, and why an act was refused
	"send_later", "later_title", "later_lead", "later_day", "later_time", "later_when", "later_on", "later_gap", "later_twice",
	"later_range", "later_pick", "later_suggest", "later_yes", "later_back", "later_move_title", "later_move_yes",
	"sched_title", "sched_at", "sched_cancel", "sched_move", "sched_now", "sched_cancelled", "sched_sending", "sched_reloaded", "changed_before", "changed_waits",
	"sched_changed", "sched_sent", "sched_missed", "sched_restored", "scheduling", "cancelling", "now_window", "st.scheduled",
	"le.bad_time", "le.too_close", "le.time_changed", "le.schedule_full", "le.schedule_gone", "le.sending", "le.sent_already",
	"le.not_this_view", "le.made_again", "model.scheduled", "model.sched_moved", "model.sched_cancelled",
	// the way it goes out: handed to WhatsApp, which sends it by itself, or Halyard's clock (later_on)
	"later_on_whatsapp", "sched_title_whatsapp", "sched_on_whatsapp", "sched_handing", "sched_take_back", "sched_unlinked", "sched_account",
	"sched_wa_refused", "sched_wa_full", "sched_offline", "sched_handover_unknown", "sched_no_word", "sched_wa_failed", "sched_taken_back",
	"sched_sent_whatsapp", "le.way_changed", "le.native_too_close", "le.handing", "le.kept", "le.kept_offline", "le.kept_refused",
	"le.kept_account", "le.not_known", "model.scheduled_whatsapp", "model.sched_not_taken", "model.sched_unknown",
	// while taking a message back from WhatsApp is not proven (approval's
	// takeBackProven): what WhatsApp accepted, and Send now refused
	"sched_cancelled_wa", "model.sched_cancelled_wa", "sched_take_back_accepted", "le.send_now_held", "le.change_taken_back",
}

// setupKeys are the setup card's texts (locales/go, keys "setupcard.*"): the
// steps, the sentence for each reason the next step is not done, and the
// button's answers.
var setupKeys = []string{
	"title", "progress", "step1", "step2", "step3", "done_sr", "next_sr", "later_sr",
	"open", "opening", "opened", "open_failed", "card_off", "ready", "stopped", "no_state", "not_started", "model.ready",
	"why.not_running", "why.daemon_starting", "why.not_answering", "why.starting", "why.not_linked", "why.logged_out", "why.blocked", "why.problem",
	"why.no_chats", "why.paused", "why.list_broken", "why.config_broken",
}

// chatsKeys are the chooser's texts (locales/go, keys "chatscard.*"), as
// chats.js names them.
var chatsKeys = []string{
	"title", "search", "suggested", "list", "readable", "window_only", "group", "person", "members", "last", "no_number",
	"calls_self", "same_name", "no_name", "none_found", "more", "allow_n", "allow", "back", "open", "chosen_n", "max", "effect", "remove",
	"confirm", "loading", "allowing", "done", "done_one", "paused", "model.allowed", "no_answer", "card_off",
	"e.gone", "e.stale", "e.list_changed", "e.policy_changed", "e.account_changed", "e.list_broken", "e.readable",
	"e.window_only", "e.too_many", "e.none", "e.updating", "e.failed",
	// the setup card's step 3 and the Send card's face for a chat that is not readable
	"choose", "draft_lead", "draft_done",
}

// SetupWhy are the reasons the setup's next step is not done, as the
// setup card names them ("why.<reason>").
var SetupWhy = []string{"not_running", "daemon_starting", "not_answering", "starting", "not_linked", "logged_out", "blocked", "problem", "no_chats", "paused", "list_broken", "config_broken"}

// Texts returns the Send card's texts in the language set for Halyard,
// keyed as the page uses them, plus "lang" and "dir".
func Texts(l i18n.L) map[string]string { return texts(l, "card.", textKeys) }

// SetupTexts returns the setup card's texts, as Texts does.
func SetupTexts(l i18n.L) map[string]string { return texts(l, "setupcard.", setupKeys) }

// ChatsTexts returns the chooser's texts, as Texts does.
func ChatsTexts(l i18n.L) map[string]string { return texts(l, "chatscard.", chatsKeys) }

func texts(l i18n.L, prefix string, keys []string) map[string]string {
	out := make(map[string]string, len(keys)+2)
	for _, k := range keys {
		out[k] = l.T(prefix + k)
	}
	out["lang"] = l.Lang()
	out["dir"] = "ltr"
	if l.Lang() == "ar" || strings.HasPrefix(l.Lang(), "ar-") {
		out["dir"] = "rtl"
	}
	return out
}

// Keys lists the locale keys of the cards' texts (for tests).
func Keys() []string {
	out := make([]string, 0, len(textKeys)+len(setupKeys)+len(chatsKeys))
	for _, k := range textKeys {
		out = append(out, "card."+k)
	}
	for _, k := range setupKeys {
		out = append(out, "setupcard."+k)
	}
	for _, k := range chatsKeys {
		out = append(out, "chatscard."+k)
	}
	return out
}
