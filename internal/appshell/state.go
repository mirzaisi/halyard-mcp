package appshell

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// The daemon's answers on main (internal/approval).

type rules struct {
	Mode  string   `json:"mode"`
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

type policyView struct {
	Rules    rules  `json:"rules"`
	Paused   bool   `json:"paused"`
	PausedAt int64  `json:"paused_at"`
	Damaged  bool   `json:"damaged"`
	SHA256   string `json:"sha256"`
	Version  int64  `json:"version"` // 0: no list was ever set
}

type policyResult struct {
	State   string `json:"state"` // applied, unchanged, needs_approval
	Pending *view  `json:"pending"`
}

// view is approval.View: one pending action, every field the daemon sends
// (nothing it hashes may be dropped on the way to the page).
// Token, the one-time value, stays in this process: the page never gets it.
type view struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind"`
	Summary       string            `json:"summary"`
	CreatedAt     int64             `json:"created_at"`
	Expires       int64             `json:"expires"`
	Hash          string            `json:"hash"`
	Token         string            `json:"token"`
	Revision      int               `json:"revision"`
	Replaces      string            `json:"replaces"`
	Sender        string            `json:"sender"`
	Recipient     string            `json:"recipient"`
	Name          string            `json:"name"`
	NameSource    string            `json:"name_source"`
	ChatType      string            `json:"chat_type"`
	FirstSend     bool              `json:"first_send"`
	MarkReadCount int               `json:"mark_read_count"`
	MarkReadTotal int               `json:"mark_read_total"`
	Text          string            `json:"text"`
	TextVisible   string            `json:"text_visible"`
	HasHidden     bool              `json:"has_hidden_characters"`
	NameVisible   string            `json:"name_visible"`
	FileNameVis   string            `json:"file_name_visible"`
	FilePathVis   string            `json:"file_path_visible"`
	FileName      string            `json:"file_name"`
	FilePath      string            `json:"file_path"`
	FileMIME      string            `json:"file_mime"`
	FileSize      int64             `json:"file_size"`
	FileSHA256    string            `json:"file_sha256"`
	Fields        map[string]string `json:"fields"`
	PolicyDiff    json.RawMessage   `json:"policy_diff"`
	// plain context of a send (approval.View), never hashed
	Readable        *bool  `json:"readable"`
	Client          string `json:"client"`
	RecipientNumber string `json:"recipient_number"`
	Own             bool   `json:"own"` // the recipient is the account's own chat
	// tags and audio (approval.View): the tagged ids and "everyone" are
	// hashed; names, numbers and the member count are plain context
	Mentions     []draftMention `json:"mentions"`
	MentionAll   bool           `json:"mention_all"`
	GroupMembers int            `json:"group_members"`
	PlainAt      []string       `json:"plain_at"`
	AudioSeconds int            `json:"audio_seconds"`
	Voice        bool           `json:"voice"`
	// the person's own changes (approval.View): the text as the reader
	// sees it, whether it can be changed, who made this revision ("card",
	// "window"; "" the AI), whether it differs from the AI's, and the AI's
	// tags it no longer notifies
	ShownText       string         `json:"shown_text"`
	Editable        bool           `json:"editable"`
	EditedBy        string         `json:"edited_by"`
	Edited          bool           `json:"edited"`
	AIRevision      int            `json:"ai_revision"`
	DroppedMentions []draftMention `json:"dropped_mentions"`
	DroppedAll      bool           `json:"dropped_all"`
	// the person wants it later (approval.View): the AI's suggested moment,
	// while it is far enough ahead; not hashed, it only fills Send later's
	// picker, named as the AI's suggestion
	Later   bool          `json:"later"`
	Suggest *suggestedFor `json:"suggest"`
}

// suggestedFor is approval.ResolvedAt: the AI's suggested moment.
type suggestedFor struct {
	At    int64     `json:"at"`
	Local localTime `json:"local"`
}

// draftMention is one tagged group member: the id (hashed), the "@..." the
// text holds for them, and the name and number the window shows (plain
// context; "" when not known).
type draftMention struct {
	JID        string `json:"jid"`
	At         string `json:"at"`
	Name       string `json:"name"`
	NameSource string `json:"name_source"`
	Number     string `json:"number"`
}

// privacy is approval.Privacy (reading.privacy_get).
type privacy struct {
	Private bool  `json:"private"`
	Since   int64 `json:"since"`
	Damaged bool  `json:"damaged"`
}

// hiding is approval.Hiding (hiding.get).
type hiding struct {
	Hidden  bool  `json:"hidden"`
	Since   int64 `json:"since"`
	Damaged bool  `json:"damaged"`
}

// ---------- State (docs/APP_UI.md "Shapes") ----------

// linkStates maps the daemon's connection word to the page's link state.
var linkStates = map[string]string{
	"connected": "connected", "syncing_history": "connected",
	"connecting": "connecting", "reconnecting": "connecting", "starting": "connecting", "stopped": "connecting",
	"connect_failure": "no_internet", "outdated": "outdated",
	"needs_pairing": "not_linked", "pairing": "not_linked", "logged_out": "logged_out",
	// WhatsApp refused the account: the page never offers to
	// link again for these.
	"locked": "locked", "banned": "banned", "temp_banned": "restricted",
	"stream_replaced": "replaced", "connect_stopped": "stopped_trying",
	"store_error": "connecting",
}

// sendingOff is why sending is off for a link state; "" means on.
var sendingOff = map[string]string{"not_linked": "not_linked", "logged_out": "not_linked", "locked": "locked", "banned": "banned"}

func (s *Shell) opState(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.state(ctx), nil
}

// state always answers a whole State, also when the daemon is down, so the
// page can show the "not running" screens.
func (s *Shell) state(ctx context.Context) map[string]any {
	st := map[string]any{
		"daemon":              map[string]any{"state": "running", "version": ""},
		"link":                map[string]any{"state": "connecting"},
		"reading":             map[string]any{"paused": false, "since": nil, "private": true, "private_since": nil, "hide_codes": true, "hide_codes_since": nil},
		"sending":             map[string]any{"on": false, "why": "not_linked"},
		"drafts_paused_until": nil,
		"setup":               map[string]any{"done": true},
		"account":             map[string]any{"number": ""},
		"pending":             0,
		"autostart":           s.autostartState(),
	}
	if s.DataDir != "" {
		st["data_folder"] = s.DataDir
	}
	// Three different "not there": not running (nothing listens), starting
	// (it answers, still opening the saved chats; also a young process of
	// this install), not answering (it runs but does not answer).
	p := s.probe(ctx)
	switch p.kind {
	case probeStarting:
		st["daemon"] = map[string]any{"state": "starting", "version": p.version, "doing": p.doing}
		st["config"] = s.configState(ctx, false)
		return st
	case probeUp:
		s.mu.Lock()
		if s.started != nil && s.started.state != "restarting" {
			s.started = nil // what an earlier Start found is over
		}
		s.mu.Unlock()
	default:
		st["daemon"] = map[string]any{"state": s.downState(p), "version": ""}
		st["config"] = s.configState(ctx, false)
		return st
	}
	ver := p.version
	dstate := "running"
	if s.Version != "" && s.Version != "dev" && ver != "dev" && ver != s.Version {
		dstate = "version"
	}
	st["daemon"] = map[string]any{"state": dstate, "version": ver}
	if word, e := s.call(ctx, "owner.state", nil); e == nil {
		ls := linkStates[strings.TrimSpace(word)]
		if ls == "" {
			ls = "connecting"
		}
		st["link"] = map[string]any{"state": ls}
	}
	var al appLink
	if e := s.callJSON(ctx, "app.link", nil, &al); e == nil {
		lk := st["link"].(map[string]any)
		lk["device_name"], lk["last_message_at"] = al.DeviceName, al.LastMessageAt
		st["account"] = map[string]any{"number": al.Number}
	}
	// Sending needs a linked account that WhatsApp did not lock or ban.
	if why := sendingOff[st["link"].(map[string]any)["state"].(string)]; why == "" {
		st["sending"] = map[string]any{"on": true, "why": nil}
	} else {
		st["sending"] = map[string]any{"on": false, "why": why}
	}
	st["config"] = s.configState(ctx, true)
	var pv policyView
	if e := s.callJSON(ctx, "policy.get", nil, &pv); e == nil {
		var since any
		if pv.Paused && pv.PausedAt > 0 {
			since = pv.PausedAt
		}
		rd := st["reading"].(map[string]any)
		rd["paused"], rd["since"] = pv.Paused, since
		// first run is over once a readable list was set (with a press)
		st["setup"] = map[string]any{"done": pv.Version > 0}
	}
	// Private reading. Unknown or damaged counts as private, as
	// the daemon itself treats it.
	var pr privacy
	if e := s.callJSON(ctx, "reading.privacy_get", nil, &pr); e == nil {
		rd := st["reading"].(map[string]any)
		rd["private"] = pr.Private || pr.Damaged
		if pr.Since > 0 {
			rd["private_since"] = pr.Since * 1000
		}
	}
	// Codes and card numbers hidden from the AI. Unknown or damaged counts as
	// hidden, as the daemon itself treats it.
	var hd hiding
	if e := s.callJSON(ctx, "hiding.get", nil, &hd); e == nil {
		rd := st["reading"].(map[string]any)
		rd["hide_codes"] = hd.Hidden || hd.Damaged
		if hd.Since > 0 {
			rd["hide_codes_since"] = hd.Since * 1000
		}
	}
	st["scheduled"] = s.scheduledState(ctx)
	st["inchat"] = s.inChatState(ctx)
	st["noask"] = s.noAskState(ctx)
	if list, e := s.list(ctx); e == nil {
		n := 0
		for _, v := range list {
			if v.Kind == kindSend {
				n++
			}
		}
		st["pending"] = n
	}
	return st
}

// ---------- drafts ----------

// Draft is the page's Draft shape: exactly what the daemon opened for this
// window. Hash is what a press on Send names.
type Draft struct {
	ID        string `json:"id"`
	Hash      string `json:"hash"`
	Revision  int    `json:"revision"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	// Client is the AI client that drafted it, as halyard-mcp named it on its
	// connection (mcp.client); "" means not known, and the page says "unknown".
	Client     string     `json:"client"`
	State      string     `json:"state"`
	OutcomeAt  int64      `json:"outcome_at,omitempty"`
	From       draftFrom  `json:"from"`
	To         draftTo    `json:"to"`
	MarksRead  int        `json:"marks_read"`
	MarksTotal int        `json:"marks_total"`
	Text       string     `json:"text"`
	File       *draftFile `json:"file,omitempty"`
	// Mentions are the tagged members, in the draft's order; MentionAll
	// notifies everyone in the group; PlainAt are the "@words" of the text
	// that stay plain text and notify nobody. All empty without tags.
	Mentions   []draftMention `json:"mentions"`
	MentionAll bool           `json:"mention_all"`
	PlainAt    []string       `json:"plain_at"`
	// The person's own changes: Shown is the text as the page shows it
	// (each tag as "@" and the name), what the page edits; Editable is
	// false for voice and audio; EditedBy is where the person made this
	// revision ("card", "window"; "" the AI); Edited, whether the text
	// differs from the AI's (the page offers Undo); Replaces is the revision
	// this one followed; Dropped and DroppedAll are the AI's tags the
	// person's changes no longer notify.
	Shown      string         `json:"shown_text"`
	Editable   bool           `json:"editable"`
	EditedBy   string         `json:"edited_by"`
	Edited     bool           `json:"edited"`
	Replaces   string         `json:"replaces"`
	Dropped    []draftMention `json:"dropped_mentions"`
	DroppedAll bool           `json:"dropped_all"`
	// Later: the person wants it sent later; Suggest the AI's suggested
	// moment (ms, and as the computer's zone shows it), which fills Send
	// later's picker as the AI's suggestion; null when there is none
	Later   bool          `json:"later,omitempty"`
	Suggest *draftSuggest `json:"suggest,omitempty"`
}

// draftSuggest is a Draft's suggested moment.
type draftSuggest struct {
	At    int64     `json:"at"` // ms
	Local localTime `json:"local"`
}

// draftFrom is the account the message is sent from (hashed: sender).
type draftFrom struct {
	JID    string `json:"jid"`
	Number string `json:"number"` // "" : not known
}

type draftTo struct {
	JID        string `json:"jid"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	NameSource string `json:"name_source"`
	// Number is "" when the recipient is known only by a LID: the page says
	// the number is not known and warns.
	Number string `json:"number"`
	// Members is null unless the draft has tags: the archive keeps no group
	// member list, but a tagged draft read the group's own list. Readable
	// is the daemon's answer for the list in force, null when it could not
	// tell. The page says "unknown" for null, never 0 or "not readable".
	Members   *int  `json:"members"`
	FirstTime bool  `json:"first_time"`
	Readable  *bool `json:"readable"`
	// Own: the account's own chat (messages to yourself), as the daemon
	// knows it from the account's id; the page says "You (your own chat)"
	// beside the number.
	Own bool `json:"own"`
}

type draftFile struct {
	Path     string         `json:"path"`
	Name     string         `json:"name"`
	Size     int64          `json:"size"`
	MIME     string         `json:"mime"`
	Detected string         `json:"detected"`
	Mismatch bool           `json:"mismatch"`
	SHA256   string         `json:"sha256"`
	Preview  map[string]any `json:"preview"`
	// Seconds is an audio file's length (0: not audio); Voice: it goes as a
	// voice message. The window does not play it.
	Seconds int  `json:"seconds,omitempty"`
	Voice   bool `json:"voice,omitempty"`
}

type draftOutcome struct {
	d Draft
	// open: the daemon could not say yet how the draft ended (state
	// "untold", or "elsewhere" while the send runs); the next list asks
	// again, at most maxAsks times
	open bool
	asks int
}

// maxAsks bounds how often the window asks the daemon again about one draft
// whose outcome it could not learn (about 5 minutes of watch Polls).
const maxAsks = 100

var nameSources = map[string]string{"address book": "contacts", "group subject": "group", "chosen by the contact": "self"}

func toDraft(v view) Draft {
	d := Draft{ID: v.ID, Hash: v.Hash, Revision: v.Revision, CreatedAt: v.CreatedAt * 1000, ExpiresAt: v.Expires * 1000, State: "pending"}
	d.To = draftTo{Kind: "direct", Name: v.Name, NameSource: nameSources[v.NameSource], FirstTime: v.FirstSend}
	if d.To.NameSource == "" {
		d.To.NameSource = "none"
	}
	d.From.JID, d.To.JID, d.Text = v.Sender, v.Recipient, v.Text
	d.MarksRead = v.MarkReadCount
	if v.FileSHA256 != "" {
		// The daemon accepts a file only when its content matches its
		// extension, so the type it names is also what it found. The
		// preview is not made yet (the window never opens the file). The
		// path is shown, not hashed: the file's SHA-256 is.
		d.File = &draftFile{Path: v.FilePath, Name: v.FileName, Size: v.FileSize, MIME: v.FileMIME, Detected: v.FileMIME,
			SHA256: v.FileSHA256, Preview: map[string]any{"kind": "none"}, Seconds: v.AudioSeconds, Voice: v.Voice}
	}
	d.Mentions, d.MentionAll, d.PlainAt = []draftMention{}, v.MentionAll, []string{}
	for _, m := range v.Mentions {
		src := nameSources[m.NameSource]
		if src == "" {
			src = "none"
		}
		d.Mentions = append(d.Mentions, draftMention{JID: m.JID, At: m.At, Name: m.Name, NameSource: src, Number: m.Number})
	}
	d.PlainAt = append(d.PlainAt, v.PlainAt...)
	d.Shown, d.Editable, d.EditedBy, d.Edited, d.Replaces = v.ShownText, v.Editable, v.EditedBy, v.Edited, v.Replaces
	if d.Shown == "" {
		d.Shown = v.Text
	}
	d.Dropped, d.DroppedAll = []draftMention{}, v.DroppedAll
	for _, m := range v.DroppedMentions {
		src := nameSources[m.NameSource]
		if src == "" {
			src = "none"
		}
		d.Dropped = append(d.Dropped, draftMention{JID: m.JID, At: m.At, Name: m.Name, NameSource: src, Number: m.Number})
	}
	d.Later = v.Later
	if v.Later && v.Suggest != nil && v.Suggest.At > 0 {
		d.Suggest = &draftSuggest{At: v.Suggest.At * 1000, Local: v.Suggest.Local}
	}
	d.MarksTotal = max(v.MarkReadTotal, d.MarksRead)
	d.From.Number = shownNumber(d.From.JID)
	// plain context, never hashed: the AI client, whether the AI can read
	// the chat now, and a LID recipient's number when the archive links it
	d.Client, d.To.Readable = v.Client, v.Readable
	_, server, _ := strings.Cut(d.To.JID, "@")
	if v.ChatType == "group" || server == "g.us" {
		d.To.Kind = "group"
		if v.GroupMembers > 0 { // read from the group's list for its tags
			n := v.GroupMembers
			d.To.Members = &n
		}
	} else {
		d.To.Number = shownNumber(d.To.JID)
		if d.To.Number == "" && v.RecipientNumber != "" && strings.HasPrefix(v.RecipientNumber, "+") {
			d.To.Number = v.RecipientNumber
		}
		d.To.Own = v.Own
	}
	return d
}

func (s *Shell) list(ctx context.Context) ([]view, *Error) {
	var vs []view
	if e := s.callJSON(ctx, "action.list", nil, &vs); e != nil {
		return nil, e
	}
	return vs, nil
}

// drafts returns pending drafts, then the outcomes this window saw.
func (s *Shell) drafts(ctx context.Context) ([]Draft, *Error) {
	vs, e := s.list(ctx)
	if e != nil {
		return nil, e
	}
	now := s.now()
	out := []Draft{}
	seen := map[string]Draft{}
	// a draft the person changed lives on as its newer revision: no outcome
	edited := map[string]bool{}
	for _, v := range vs {
		if v.Kind != kindSend {
			continue
		}
		d := toDraft(v)
		out = append(out, d)
		seen[d.ID] = d
		if v.Replaces != "" && v.EditedBy != "" {
			edited[v.Replaces] = true
		}
	}
	s.mu.Lock()
	if s.outcomes == nil {
		s.outcomes = map[string]draftOutcome{}
	}
	if s.asking == nil {
		s.asking = map[string]chan struct{}{}
	}
	// A draft that left the list without this window acting was sent,
	// declined or replaced in another view (the card in the AI chat), expired,
	// or was dropped. Only the daemon knows which: until it says, the state is
	// "untold" (the page says the outcome is not known and to look at the
	// chat on the phone), never one that says nothing was sent (review-5 M1).
	for id, d := range s.pending {
		if _, still := seen[id]; still || edited[id] {
			continue
		}
		if _, known := s.outcomes[id]; !known {
			d.State, d.OutcomeAt = "untold", now.UnixMilli()
			s.outcomes[id] = draftOutcome{d: d, open: true}
		}
	}
	s.pending = seen
	for id := range s.opened {
		if _, ok := seen[id]; !ok {
			delete(s.opened, id)
		}
	}
	// ask the daemon about each draft whose outcome is still open; one asked
	// by another call already is waited for, so every caller gets its answer
	var ask []string
	var wait []chan struct{}
	for id, o := range s.outcomes {
		if _, still := seen[id]; still || !o.open {
			continue
		}
		if c := s.asking[id]; c != nil {
			wait = append(wait, c)
			continue
		}
		s.asking[id] = make(chan struct{})
		ask = append(ask, id)
	}
	s.mu.Unlock()
	for _, id := range ask {
		st, final := s.whyEnded(ctx, id, nil)
		s.settle(id, st, final)
	}
	for _, c := range wait {
		select {
		case <-c:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	var done []Draft
	for _, o := range s.outcomes {
		if _, still := seen[o.d.ID]; !still {
			done = append(done, o.d)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(done, func(a, b Draft) int { return int(b.OutcomeAt - a.OutcomeAt) })
	return append(out, done...), nil
}

// remember records the outcome of a press or Not now in this window. open:
// the daemon could not say yet what came of it, and drafts asks again.
func (s *Shell) remember(d Draft, state string, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outcomes == nil {
		s.outcomes = map[string]draftOutcome{}
	}
	d.State, d.OutcomeAt = state, s.now().UnixMilli()
	s.outcomes[d.ID] = draftOutcome{d: d, open: open, asks: 1}
}

func (s *Shell) opDrafts(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.drafts(ctx)
}

type idIn struct {
	ID string `json:"id"`
}

// opened is what this window got when it opened a draft: the view the page
// shows and the one-time value a press on Send needs.
type opened struct {
	view  view
	token string
}

// opDraft opens one draft for the page: the daemon hands this window the
// exact content, its hash and a one-time value (kept here). A draft that is
// no longer pending comes back with the state it ended in, when known.
func (s *Shell) opDraft(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in idIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	if in.ID == "" {
		return nil, nil
	}
	var v view
	e := s.callJSON(ctx, "action.open", map[string]string{"id": in.ID, "place": "window"}, &v)
	if e == nil && v.Kind == kindSend && v.Token != "" {
		d := toDraft(v)
		s.mu.Lock()
		if s.opened == nil {
			s.opened = map[string]opened{}
		}
		s.opened[v.ID] = opened{view: v, token: v.Token}
		if s.pending == nil {
			s.pending = map[string]Draft{}
		}
		s.pending[v.ID] = d
		s.mu.Unlock()
		return d, nil
	}
	if e != nil && e.Code == codeStopped {
		return nil, e
	}
	if e != nil && s.asks(in.ID) {
		st, final := s.whyEnded(ctx, in.ID, e)
		s.ended(in.ID, st, final)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.outcomes[in.ID]; ok {
		return o.d, nil
	}
	return nil, nil // the page shows "no longer here" and says to look at the phone
}

// asks reports whether the window should ask the daemon how a draft ended:
// it knew the draft waiting, and has no final outcome for it.
func (s *Shell) asks(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.outcomes[id]; ok {
		return o.open
	}
	_, ok := s.pending[id]
	return ok
}

// draftStatus is what draft.status (reply "json") says about one draft:
// approval.DraftState, the fields the window uses.
type draftStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Current string `json:"current"`
}

// whyEnded is how a draft that left the daemon's list ended, as the daemon
// recorded it. First the audit trail (draft.status): it knows whether a
// press elsewhere sent the draft, and it outlives a restart. Then the reason
// the daemon keeps in memory (action.open, or openErr when the caller just
// asked it): it names a chat taken off the list and a tagged person who
// left, which the audit trail records only as dropped.
//
// "" means the draft waits on, as the newer revision the person made: no
// outcome. "untold" means the daemon cannot say; final is false when it may
// say later (no answer yet, or the send still runs), and the window asks
// again. The window never says that nothing was sent unless the daemon
// recorded so (review-5 M1).
func (s *Shell) whyEnded(ctx context.Context, id string, openErr *Error) (state string, final bool) {
	var sts []draftStatus
	audit, told := "", false
	if e := s.callJSON(ctx, "draft.status", map[string]any{"ids": []string{id}, "reply": "json"}, &sts); e == nil && len(sts) == 1 && sts[0].ID == id {
		audit, told = sts[0].State, true
	}
	switch audit {
	case "waiting":
		return "", true
	case "sent", "declined", "expired", "replaced", "unknown":
		return audit, true
	case "not_sent", "failed":
		return "failed", true
	case "approved, sending":
		// Send was pressed in another view and WhatsApp has not answered yet
		return "elsewhere", false
	}
	// dropped, an id the audit trail does not know, or no answer
	e := openErr
	if e == nil {
		var v view
		if e = s.callJSON(ctx, "action.open", map[string]string{"id": id, "place": "window"}, &v); e == nil {
			return "", true // it waits on (as the newer revision the person made)
		}
	}
	switch st := endedState(e); st {
	case "chat_removed", "member_left", "declined", "replaced", "expired":
		return st, true
	case "elsewhere":
		// pressed elsewhere; what came of it is asked again
		return st, false
	}
	switch {
	case audit == "dropped":
		return "gone", true // removed without a press: the daemon recorded that nothing was sent
	case told:
		return "untold", true // the daemon has no record of how it ended
	}
	return "untold", false
}

// ended records how a draft this window knew ended, as whyEnded found it. It
// replaces an outcome only while that is still open ("untold", or a press
// elsewhere whose result was not known yet).
func (s *Shell) ended(id, state string, final bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outcomes == nil {
		s.outcomes = map[string]draftOutcome{}
	}
	if o, ok := s.outcomes[id]; ok {
		if !o.open {
			return false
		}
		if state == "" {
			delete(s.outcomes, id) // it waits on as its newer revision
			return true
		}
		o.asks++
		changed := o.d.State != state
		o.d.State, o.open = state, !final && o.asks < maxAsks
		s.outcomes[id] = o
		return changed
	}
	if d, ok := s.pending[id]; ok && state != "" {
		d.State, d.OutcomeAt = state, s.now().UnixMilli()
		s.outcomes[id] = draftOutcome{d: d, open: !final, asks: 1}
		return true
	}
	return false
}

// settle records what drafts asked the daemon about id and lets callers
// waiting for that answer go on. An outcome that changed on a later ask (the
// daemon answered at last, or the send elsewhere finished) reaches the page
// as a draft.outcome event; the first answer goes with the watch loop's own.
func (s *Shell) settle(id, state string, final bool) {
	s.mu.Lock()
	later := s.outcomes[id].asks > 0
	s.mu.Unlock()
	changed := s.ended(id, state, final)
	s.mu.Lock()
	if c := s.asking[id]; c != nil {
		close(c)
		delete(s.asking, id)
	}
	s.mu.Unlock()
	if changed && later && state != "" {
		s.emit(Event{"type": "draft.outcome", "id": id, "state": state})
	}
}

func (s *Shell) findDraft(ctx context.Context, id string) (view, *Error) {
	vs, e := s.list(ctx)
	if e != nil {
		return view{}, e
	}
	for _, v := range vs {
		if v.ID == id && v.Kind == kindSend {
			return v, nil
		}
	}
	return view{}, fail(codeNotPending, "not_found")
}

func (s *Shell) opDecline(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in idIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	v, e := s.findDraft(ctx, in.ID)
	if e != nil {
		return nil, e
	}
	if _, e := s.call(ctx, "action.decline", idIn{ID: v.ID}); e != nil {
		return nil, e
	}
	s.mu.Lock()
	delete(s.opened, v.ID)
	s.mu.Unlock()
	s.remember(toDraft(v), "declined", false)
	s.emit(Event{"type": "draft.outcome", "id": v.ID, "state": "declined"})
	return map[string]any{"outcome": "declined"}, nil
}

// ---------- the chat list and the pause ----------

type jidsIn struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

// MaxChange caps one list change from the page (the daemon caps the list at
// 5000 entries).
const MaxChange = 5000

func cleanJIDs(in []string) ([]string, *Error) {
	if len(in) == 0 || len(in) > MaxChange {
		return nil, fail(codeInvalid, "")
	}
	out := make([]string, 0, len(in))
	for _, j := range in {
		if j == "" || len(j) > 128 || strings.ContainsAny(j, " \t\r\n") {
			return nil, fail(codeInvalid, "")
		}
		out = append(out, j)
	}
	return out, nil
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func minus(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(x string) bool { return slices.Contains(b, x) })
}

// widened is the list with add made readable.
func widened(r rules, add []string) rules {
	n := rules{Mode: r.Mode, Allow: r.Allow, Deny: minus(r.Deny, add)}
	if n.Mode == "" {
		n.Mode = "allowlist"
	}
	if n.Mode == "allowlist" {
		n.Allow = union(r.Allow, add)
	}
	return n
}

// narrowed is the list with remove no longer readable.
func narrowed(r rules, remove []string) rules {
	n := rules{Mode: r.Mode, Allow: minus(r.Allow, remove), Deny: r.Deny}
	if n.Mode == "" {
		n.Mode = "allowlist"
	}
	if n.Mode == "all_except_deny" {
		n.Deny = union(r.Deny, remove)
	}
	return n
}

func nonNil(r rules) rules {
	if r.Allow == nil {
		r.Allow = []string{}
	}
	if r.Deny == nil {
		r.Deny = []string{}
	}
	return r
}

// setList writes a whole list. A change the daemon calls widening comes
// back as a pending action, opened for this window, to be pressed.
func (s *Shell) setList(ctx context.Context, r rules) (*policyResult, *Error) {
	var res policyResult
	if e := s.callJSON(ctx, "policy.set", nonNil(r), &res); e != nil {
		return nil, e
	}
	return &res, nil
}

func (s *Shell) opNarrow(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in jidsIn
	if e := decode(raw, &in); e != nil || in.Add != nil {
		return nil, fail(codeInvalid, "")
	}
	remove, e := cleanJIDs(in.Remove)
	if e != nil {
		return nil, e
	}
	var pv policyView
	if e := s.callJSON(ctx, "policy.get", nil, &pv); e != nil {
		return result(e), nil
	}
	res, e := s.setList(ctx, narrowed(pv.Rules, remove))
	if e != nil {
		return result(e), nil
	}
	if res.State == "needs_approval" { // never for a narrowing; refuse rather than press
		s.declineOwn(ctx, res.Pending)
		return result(fail(codeNotPending, "changed")), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}

func (s *Shell) opPause(ctx context.Context, _ json.RawMessage) (any, *Error) {
	if _, e := s.call(ctx, "reading.pause", nil); e != nil {
		return result(e), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}

// opHidingOn hides codes and card numbers from the AI again. It needs no
// confirmation: it only shows the AI less.
func (s *Shell) opHidingOn(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var res policyResult
	if e := s.callJSON(ctx, "hiding.on", nil, &res); e != nil {
		return result(e), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}

// opPrivateOn switches private reading back on. It needs no confirmation:
// it only stops read receipts.
func (s *Shell) opPrivateOn(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var res policyResult
	if e := s.callJSON(ctx, "reading.private_on", nil, &res); e != nil {
		return result(e), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}

// result is the page's {ok, error} answer.
func result(e *Error) map[string]any {
	if e == nil {
		return map[string]any{"ok": true}
	}
	m := map[string]any{"ok": false, "error": e.Code}
	if e.Reason != "" {
		m["reason"] = e.Reason
	}
	return m
}

// declineOwn drops an owner action the window asked for and will not press,
// so it does not hold one of the daemon's owner slots until it expires.
func (s *Shell) declineOwn(ctx context.Context, v *view) {
	if v == nil || v.ID == "" || v.Kind == kindSend {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = s.call(dctx, "action.decline", idIn{ID: v.ID})
}

func (s *Shell) emit(ev Event) {
	if s.Emit != nil {
		s.Emit(ev)
	}
}
