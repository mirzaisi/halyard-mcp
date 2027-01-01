package approval

// Approval in the chat (docs/DESIGN.md "Approval in the chat",
// docs/THREAT_MODEL.md T25-T28). In Claude Code, a tool whose listing carries
// tools.ApprovalMark is asked about before every call, with the call's whole
// input, in every mode. halyard-mcp offers send_whatsapp_message and read_these_whatsapp_chats
// only to that client, and only while the person switched this on in the
// window. The daemon checks every condition again on every call, because any
// program on the owner-only pipe can claim to be Claude Code:
//
//   - the switch (audit rows "inchat.on" / "inchat.off"; on by default
//     (owner, 28 Dec 2026): no row is on, the newest row decides, a store
//     that cannot be read is off),
//   - the client's name and version, as halyard-mcp named them,
//   - at most tools.InChatMaxPerHour sends, grants and answers with a
//     chat's line in the last hour,
//     counted from the audit table (so a restart does not reset it),
//   - for a send: the draft's to line, text and file line, which the person
//     read in the question, compared byte for byte with the stored draft and
//     approved in one step under the manager's lock (Approve, place "chat");
//     a draft whose text or recipient cannot be shown safely in one line of
//     a question is never sent this way: it waits in the window,
//   - for a grant: each chat named by its line (internal/reader/allow.go),
//     added to the readable list by id, nothing else changed.
//
// What this does not stop is said in THREAT_MODEL: a program that can call
// the pipe could already press Send in the window's place, and any hook or
// program that answers Claude Code's permission questions answers this one
// too.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"halyard/internal/archive"
	"halyard/internal/draft"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// PlaceChat is a press that came through after Claude's question ("sent after
// Claude's question"). Halyard cannot see who answered that question: the
// person, or a rule, a hook or another program in their place (T27).
// No view is ever handed a one-time value for it: InChatSend makes one for
// its own press only.
const PlaceChat = "chat"

// Audit kinds of approval in the chat.
const (
	AuditInChatOn      = "inchat.on"
	AuditInChatOff     = "inchat.off"
	AuditInChatAllowed = "inchat.allowed"
	// AuditInChatNamed: an Allow in the chat answered plain names with their
	// lines (a number or group size the AI may not have known); it counts
	// towards the hourly limit like a grant
	AuditInChatNamed = "inchat.named"
)

// changeInChat is the read_policy change of a grant from the chat.
const changeInChat = "allow_chat"

// Errors of approval in the chat.
var (
	ErrInChatOff    = errors.New("not done: approval in the chat is switched off in Halyard's window (Settings)")
	ErrInChatClient = errors.New("not done: approval in the chat works only in Claude Code " + tools.InChatMinVersion + " or later")
	ErrInChatLimit  = fmt.Errorf("not done: the limit of %d messages and chat permissions an hour in the chat is reached; the person uses Halyard's window for now", tools.InChatMaxPerHour)
	// ErrInChatWindow: this draft is not sent from the chat; it waits in
	// Halyard's window (Why says why, as a code).
	ErrInChatWindow = errors.New("not sent: this draft cannot be approved in the chat; it waits in Halyard's window, where the person presses Send")
	// ErrInChatDiffers: what the question showed is not the stored draft.
	ErrInChatDiffers = errors.New("not sent: what the question showed is not this draft exactly")
	ErrInChatEffect  = errors.New("not allowed: effect must be exactly the sentence the tool's description gives")
	ErrInChatNames   = fmt.Errorf("not allowed: give 1 to %d chats", tools.InChatMaxNames)
)

// inChatErrKeys are the refusals above and their texts (locales/go); the
// English text is the error's own.
var inChatErrKeys = []struct {
	err  error
	key  string
	args []any
}{
	{ErrInChatOff, "inchat.err.off", nil},
	{ErrInChatClient, "inchat.err.client", []any{tools.InChatMinVersion}},
	{ErrInChatLimit, "inchat.err.limit", []any{tools.InChatMaxPerHour}},
	{ErrInChatWindow, "inchat.err.window", nil},
	{ErrInChatDiffers, "inchat.err.differs", nil},
	{ErrInChatEffect, "inchat.err.effect", nil},
	{ErrInChatNames, "inchat.err.names", []any{tools.InChatMaxNames}},
}

// inChatErr is err in the language set for Halyard: the person may read it
// in Claude's chat.
func (m *Manager) inChatErr(err error) string {
	l := m.lang()
	for _, e := range inChatErrKeys {
		if errors.Is(err, e.err) {
			return l.T(e.key, e.args...)
		}
	}
	return err.Error()
}

// Why a draft cannot be approved in the chat (ChatLines.Why). Codes only:
// none of them says anything about a chat the AI cannot read.
const (
	WhyEdited      = "edited"       // the person changed it in Halyard
	WhyText        = "text"         // hidden characters, too long, too many lines or blank space
	WhyEveryone    = "tag_everyone" // it notifies everyone in a group
	WhyName        = "name"         // the chat's name has hidden characters, a look-alike twin, or looks like a line
	WhyNotReadable = "not_readable" // a chat the AI cannot read: the window shows it
	WhyFile        = "file"         // the file's folder or name cannot be shown
	WhyNoNumber    = "no_number"    // a person whose number is not known and who has no name
	// made before the switch was on (or by another client): no lines were
	// made, so the AI makes it again (replaces) and gets them
	WhyBeforeSwitch = "before_switch"
	// the person wants it sent later (wa_draft_message's suggested_time): only
	// their press on Send later in a view fixes the time, so neither chat tool
	// sends it. Its lines are kept, so a call that names it exactly is told so.
	WhyLater = "later"
)

// ChatLines is what Claude's question must show for a draft: the to line
// and the file line the daemon made, or Why it cannot be shown there.
type ChatLines struct {
	To   string `json:"to,omitempty"`
	File string `json:"file,omitempty"`
	Why  string `json:"why,omitempty"`
	// Message is the text as it goes out, only when it is not the text the
	// AI gave (its tags were written as the members' ids)
	Message string `json:"message,omitempty"`
	// With Why "later" (chatlater.go): GoesOut is the moment the AI suggested,
	// in words with date, time and offset, the line schedule_whatsapp_message
	// shows in Claude's question; or, when there is none, Later says why
	// (LaterNoTime, LaterClockChange, LaterFile) and the draft waits in
	// Halyard's window, whose picker the suggestion fills
	GoesOut string `json:"goes_out,omitempty"`
	Later   string `json:"later,omitempty"`
}

// InChatSetting is the switch and whether the calling connection may use it.
type InChatSetting struct {
	On      bool  `json:"on"`
	Since   int64 `json:"since,omitempty"` // Unix seconds of the switch in force (0: never switched)
	Offered bool  `json:"offered"`         // on, and the calling connection's client is Claude Code new enough
}

// inChat is the switch in force, read once and kept (only this file writes it).
type inChat struct {
	mu  sync.Mutex
	set *InChatSetting
	// one in-chat send or grant at a time, so the hourly count holds
	op sync.Mutex
}

func loadInChat(ctx context.Context, q rowQuerier) InChatSetting {
	var kind string
	var at int64
	err := q.QueryRowContext(ctx, `SELECT kind, at FROM audit WHERE kind IN (?, ?) ORDER BY id DESC LIMIT 1`, AuditInChatOn, AuditInChatOff).Scan(&kind, &at)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return InChatSetting{On: true} // never switched: on by default (owner, 28 Dec 2026)
	case err != nil:
		return InChatSetting{} // the store cannot be read: off
	}
	return InChatSetting{On: kind == AuditInChatOn, Since: at}
}

// InChatGet is the switch, with Offered for the calling connection.
func (m *Manager) InChatGet(ctx context.Context) InChatSetting {
	m.ic.mu.Lock()
	if m.ic.set == nil {
		s := loadInChat(ctx, m.o.DB)
		m.ic.set = &s
	}
	s := *m.ic.set
	m.ic.mu.Unlock()
	s.Offered = s.On && m.inChatClient(ctx)
	return s
}

// InChatSet switches approval in the chat on or off, at once, as an audit
// row. The window asks for one confirmation before switching it on.
func (m *Manager) InChatSet(ctx context.Context, on bool) (*PolicyResult, error) {
	m.ic.mu.Lock()
	defer m.ic.mu.Unlock()
	cur := loadInChat(ctx, m.o.DB)
	if cur.On == on && cur.Since > 0 {
		m.ic.set = &cur
		return &PolicyResult{State: "unchanged"}, nil
	}
	kind := AuditInChatOff
	if on {
		kind = AuditInChatOn
	}
	if err := m.audit(ctx, kind, map[string]any{}); err != nil {
		return nil, err
	}
	s := loadInChat(context.WithoutCancel(ctx), m.o.DB)
	m.ic.set = &s
	if s.On != on {
		return nil, errors.New("the setting could not be stored")
	}
	if !on {
		// sending without asking needs it: off with it (noask.go)
		if _, err := m.noAskOff(ctx, NoAskInChatOff); err != nil {
			return nil, err
		}
	}
	if on {
		return &PolicyResult{State: "on"}, nil
	}
	return &PolicyResult{State: "off"}, nil
}

// inChatClient reports whether the calling connection's AI client is
// Claude Code at tools.InChatMinVersion or later.
func (m *Manager) inChatClient(ctx context.Context) bool {
	if m.o.ClientInfo == nil {
		return false
	}
	name, version := m.o.ClientInfo(ctx)
	return tools.ClientMayApproveInChat(name, version)
}

// inChatGate is the switch and the client, checked on every call.
func (m *Manager) inChatGate(ctx context.Context) error {
	s := m.InChatGet(ctx)
	switch {
	case !s.On:
		return ErrInChatOff
	case !m.inChatClient(ctx):
		return ErrInChatClient
	}
	return nil
}

// inChatCount is how many sends, grants and answers with a chat's line were
// approved in the chat in the last hour, sends without asking (noask.go)
// and messages scheduled after Claude's question (chatlater.go) included
// (audit rows, so a restart keeps them).
func (m *Manager) inChatCount(ctx context.Context) (int, error) {
	var n int
	err := m.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE at > ? AND ((kind = ? AND (detail LIKE '%"place":"chat"%' OR detail LIKE '%"place":"chat_later"%')) OR kind IN (?, ?, ?))`,
		m.now().Add(-3600e9).Unix(), AuditAccepted, AuditInChatAllowed, AuditInChatNamed, AuditNoAskSend).Scan(&n)
	return n, err
}

// ---------- the lines a question shows ----------

// chatLines makes a new draft's lines for Claude's question: whether the AI
// can read the chat (the list in force; not known counts as no) and, for a
// group, its size from WhatsApp's own member list (0: not known).
func (m *Manager) chatLines(ctx context.Context, p *pending) *ChatLines {
	readable := false
	if m.o.OnList != nil {
		readable, _ = m.o.OnList(ctx, p.rcpt.JID)
	}
	members := p.members
	if p.rcpt.ChatType == "group" && members == 0 && m.o.Members != nil && readable {
		if ms, err := m.o.Members(ctx, p.rcpt.JID); err == nil {
			members = len(ms)
		}
	}
	var roots []string
	if m.o.Roots != nil {
		roots = m.o.Roots()
	}
	l := chatLinesFor(p, readable, members, roots)
	if l.Why == WhyLater {
		l.GoesOut, l.Later = m.goesOut(p)
	}
	return &l
}

// chatLinesFor makes the lines of a new draft for Claude's question (only
// for a connection that may use it). rc is the resolved recipient, readable
// whether the AI can read the chat, members the group's size (0 not known).
func chatLinesFor(p *pending, readable bool, members int, roots []string) ChatLines {
	a := p.act
	text := a.Field("text")
	switch {
	case p.edited || p.editedBy != "":
		return ChatLines{Why: WhyEdited}
	case a.Field("mention_all") == "1":
		return ChatLines{Why: WhyEveryone}
	case !questionText(text):
		return ChatLines{Why: WhyText}
	case !readable:
		// a chat the AI cannot read: no name, no number, nothing about it
		// in an answer; the window shows it with every warning
		return ChatLines{Why: WhyNotReadable}
	}
	rc := p.rcpt
	// a name another chat's name looks like, or one that imitates the
	// daemon's own words ("Mom, +1 555 0101", "Family (group, 12 members)"),
	// could make two chats read the same in the question: the window
	if rc.Name != "" && (!questionName(rc.Name) || tools.MarkerLike(rc.Name) || rc.Twin || strings.ContainsAny(rc.Name, "()") || strings.Contains(rc.Name, ", +")) {
		return ChatLines{Why: WhyName}
	}
	var to string
	switch {
	case p.own:
		to = "You (your own chat)"
		if rc.Number != "" {
			to += ", " + rc.Number
		}
	case rc.ChatType == "group":
		name := rc.Name
		if name == "" {
			name = "Group"
		}
		if members > 0 {
			to = fmt.Sprintf("%s (group, %d members)", name, members)
		} else {
			to = name + " (group)"
		}
	default:
		switch {
		case rc.Name != "" && rc.NameSource == "chosen by the contact":
			to = rc.Name + " (name chosen by the contact)"
		case rc.Name != "":
			to = rc.Name
		}
		switch {
		case rc.Number != "" && to != "":
			to += ", " + rc.Number
		case rc.Number != "":
			to = rc.Number
		case to != "":
			to += " (number not known)"
		default:
			return ChatLines{Why: WhyNoNumber}
		}
	}
	if !rc.WrittenBefore {
		to += " - first message to this chat"
	}
	out := ChatLines{To: to}
	if a.Field("file_sha256") != "" {
		f := fileLine(p.filePath, a.Field("file_name"), a.Field("file_mime"), a.Field("file_size"), roots)
		if f == "" {
			return ChatLines{Why: WhyFile}
		}
		out.File = f
	}
	if p.later {
		out.Why = WhyLater
	}
	return out
}

// fileLine is "Documents\notes\plan.pdf (application/pdf, 2.1 KB)": the
// folder relative to its allowed folder, the name, type and size. "" when
// the path is not inside one of roots or does not end in the file's name.
func fileLine(path, name, mime, size string, roots []string) string {
	if path == "" || filepath.Base(path) != name || !questionName(name) {
		return ""
	}
	clean := filepath.Clean(path)
	for _, r := range roots {
		if r == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(r), clean)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		shown := filepath.Join(filepath.Base(filepath.Clean(r)), rel)
		if !questionName(shown) {
			return ""
		}
		n, _ := strconv.ParseInt(size, 10, 64)
		return fmt.Sprintf("%s (%s, %s)", shown, mime, humanSize(n))
	}
	return ""
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d bytes", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

// questionName reports whether a name can stand in a question as it is: no
// hidden or direction-changing character (the card's rule), not many
// joiners, no line break.
func questionName(s string) bool {
	rs := []rune(s)
	for i := range rs {
		if draft.Boxed(rs, i) || rs[i] == '\n' || rs[i] == '\r' {
			return false
		}
	}
	return !draft.ManyJoiners(s)
}

// questionText reports whether a text can be read in full in a question: the
// card's rule for hidden characters, at most tools.InChatMaxText characters
// and 20 lines, no blank line at the start or the end, at most 2 blank lines
// in a row, and no run of more than 3 spaces (or other blank characters).
func questionText(s string) bool {
	if utf8.RuneCountInString(s) > tools.InChatMaxText || strings.ContainsRune(s, '\r') || !questionName(strings.ReplaceAll(s, "\n", " ")) {
		return false
	}
	if s == "" {
		return true // a file without text
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 20 || strings.TrimSpace(lines[0]) == "" || strings.TrimSpace(lines[len(lines)-1]) == "" {
		return false
	}
	blank := 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			if blank++; blank > 2 {
				return false
			}
		} else {
			blank = 0
		}
	}
	run := 0
	for _, r := range s {
		if r != '\n' && unicode.IsSpace(r) {
			if run++; run > 3 {
				return false
			}
		} else {
			run = 0
		}
	}
	return true
}

// ChatLinesOf is a waiting draft's lines (nil: none were made for it).
func (m *Manager) ChatLinesOf(id string) *ChatLines {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pending[id]; p != nil && p.chat != nil {
		l := *p.chat
		return &l
	}
	return nil
}

// ---------- send_whatsapp_message ----------

// InChatSendIn is send_whatsapp_message's input as halyard-mcp forwards it: what
// the person read in Claude's question, and nothing else (no draft id, which
// the question would show as a raw row).
type InChatSendIn struct {
	To      string `json:"to"`
	Message string `json:"message"`
	File    string `json:"file"`
	// Draft is sent by a halyard-mcp of 4c802a2 (wa_send_draft) that an AI
	// app still runs after an update (the setup renames, never ends it).
	// Ignored: the draft is found by the lines its question showed, as for
	// the present tool (review 103, F2; checked by test/update).
	Draft string `json:"draft,omitempty"`
}

// InChatSendOut is the answer: the outcome, or why nothing was sent, and
// for a difference the right values (the draft's own lines).
type InChatSendOut struct {
	Outcome *Outcome   `json:"outcome,omitempty"`
	Error   string     `json:"error,omitempty"`
	Why     string     `json:"why,omitempty"`
	Right   *ChatLines `json:"right,omitempty"`
	Message *string    `json:"message,omitempty"` // with Right: the draft's text
	// Draft is the draft the answer is about (sent, refused, or the one whose
	// right values Right gives); "" when no draft waits
	Draft string `json:"draft,omitempty"`
}

// InChatSend sends the waiting draft that Claude's question showed. The
// draft is found by what the person read: the one waiting draft of this
// account whose to line, text and file line equal the input byte for byte,
// looked up and pressed under the in-chat lock, with the press itself
// Approve's, at place "chat", with a one-time value made for this press
// only. None equal: nothing is sent, and the answer gives the right values
// of the newest waiting draft (as wa_draft_message gave them) or why it
// waits in the window. Two or more waiting drafts equal in everything: the
// newest is sent and the others end as replaced by it, so the message goes
// out once.
func (m *Manager) InChatSend(ctx context.Context, in InChatSendIn) InChatSendOut {
	fail := func(err error) InChatSendOut { return InChatSendOut{Error: m.inChatErr(err)} }
	if err := m.inChatGate(ctx); err != nil {
		return fail(err)
	}
	m.ic.op.Lock()
	defer m.ic.op.Unlock()
	if n, err := m.inChatCount(ctx); err != nil || n >= tools.InChatMaxPerHour {
		return fail(ErrInChatLimit)
	}
	tok, err := newToken()
	if err != nil {
		return fail(err)
	}
	account := ""
	if m.o.Account != nil {
		account = m.o.Account()
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	// this account's waiting drafts, newest first
	var waiting []*pending
	for _, p := range m.pending {
		if p.act.Kind == KindSend && p.act.Field("sender") == account {
			waiting = append(waiting, p)
		}
	}
	slices.SortFunc(waiting, newestFirst)
	var same []*pending
	var later *pending
	for _, p := range waiting {
		if l := sendable(p); l != nil && in.To == l.To && in.Message == p.act.Field("text") && in.File == l.File {
			same = append(same, p)
		}
		if l := p.chat; later == nil && l != nil && l.Why == WhyLater && in.To == l.To && in.Message == p.act.Field("text") && in.File == l.File {
			later = p
		}
	}
	if later != nil {
		// the person wants this message later: never at once, also when an
		// identical draft without that wish waits. With a moment Claude's
		// question can show, the answer gives the lines of
		// schedule_whatsapp_message (chatlater.go)
		out := InChatSendOut{Error: m.inChatErr(ErrInChatWindow), Why: WhyLater, Draft: later.act.ID}
		if l := laterLines(later); l != nil {
			right, text := *l, later.act.Field("text")
			out.Right, out.Message = &right, &text
		}
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return out
	}
	if len(same) == 0 {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if len(waiting) == 0 {
			return fail(ErrNoAction)
		}
		p := waiting[0]
		if l := sendable(p); l != nil {
			right, text := *l, p.act.Field("text")
			return InChatSendOut{Error: m.inChatErr(ErrInChatDiffers), Right: &right, Message: &text, Draft: p.act.ID}
		}
		return InChatSendOut{Error: m.inChatErr(ErrInChatWindow), Why: whyWindow(p), Draft: p.act.ID}
	}
	p := same[0]
	if !sameChat(same) {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return InChatSendOut{Error: m.inChatErr(ErrInChatWindow), Why: WhyName, Draft: p.act.ID}
	}
	p.tokens = addToken(p.tokens, viewToken{value: tok, place: PlaceChat})
	id, hash := p.act.ID, p.hash
	// the same message waiting more than once: only the newest goes out
	var twins []*pending
	for _, o := range same[1:] {
		delete(m.pending, o.act.ID)
		m.endLocked(o.act.ID, ErrReplaced)
		twins = append(twins, o)
	}
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	for _, o := range twins {
		if !sharesFile(o.file, p.file) {
			clear(o.file)
		}
		of := actionFields(o.act)
		of["replaced_by"], of["by"], of["same_as"] = id, PlaceChat, true
		_ = m.audit(ctx, AuditReplaced, of)
	}
	// Approve looks the draft up again under the lock: the same id, hash and
	// value, once only, not expired, the chat still on the list
	out, err := m.Approve(ctx, Press{ID: id, Hash: hash, Token: tok, Place: PlaceChat})
	if err != nil {
		r := fail(err)
		r.Draft = id
		return r
	}
	return InChatSendOut{Outcome: out, Draft: id}
}

// sameChat reports whether waiting drafts with equal lines all go to the
// chat of the first (review 098, m8). Equal lines for two chats mean a name
// changed between the drafts: which chat the question meant is not clear, so
// they wait in the window (WhyName) and none ends as replaced.
func sameChat(same []*pending) bool {
	for _, o := range same[1:] {
		if o.act.Field("recipient") != same[0].act.Field("recipient") {
			return false
		}
	}
	return true
}

// sendable is a waiting draft's lines for Claude's question when it may be
// sent from the chat (nil: it waits in the window, whyWindow says why).
func sendable(p *pending) *ChatLines {
	if p.chat == nil || p.chat.Why != "" || p.edited || p.editedBy != "" {
		return nil
	}
	return p.chat
}

// whyWindow is why a waiting draft is not sent from the chat.
func whyWindow(p *pending) string {
	switch {
	case p.edited || p.editedBy != "":
		return WhyEdited
	case p.chat == nil:
		return WhyBeforeSwitch // made before the switch was on, or by another client
	}
	return p.chat.Why
}

// newestFirst orders waiting drafts by when they were made, newest first.
func newestFirst(a, b *pending) int {
	if c := b.act.born.Compare(a.act.born); c != 0 {
		return c
	}
	if c := b.act.Expires.Compare(a.act.Expires); c != 0 {
		return c
	}
	return strings.Compare(b.act.ID, a.act.ID)
}

// ---------- read_these_whatsapp_chats ----------

// AllowMatch is what one entry names (internal/reader/allow.go): State
// "line" (grant JID), "name" (answer with Line), "readable" or "unclear".
type AllowMatch struct {
	State, JID, Line string
}

// InChatAllowIn is read_these_whatsapp_chats's input.
type InChatAllowIn struct {
	Names  []string `json:"names"`
	Effect string   `json:"effect"`
}

// AllowEntry is the answer for one entry.
type AllowEntry struct {
	Entry string `json:"entry"`
	State string `json:"state"` // allowed, readable, call_with_line, unclear
	Line  string `json:"line,omitempty"`
}

// InChatAllowOut is read_these_whatsapp_chats's answer.
type InChatAllowOut struct {
	Entries []AllowEntry `json:"entries,omitempty"`
	Paused  bool         `json:"paused,omitempty"` // reading is paused: allowed chats are read once it is resumed
	Error   string       `json:"error,omitempty"`
}

// InChatAllow adds the chats named by their lines to the readable list.
func (m *Manager) InChatAllow(ctx context.Context, in InChatAllowIn) InChatAllowOut {
	fail := func(err error) InChatAllowOut { return InChatAllowOut{Error: m.inChatErr(err)} }
	if err := m.inChatGate(ctx); err != nil {
		return fail(err)
	}
	// the sentence as listed: in the language set for Halyard, or English
	if in.Effect != tools.AllowEffect && in.Effect != m.lang().T("inchat.effect") {
		return fail(ErrInChatEffect)
	}
	if len(in.Names) == 0 || len(in.Names) > tools.InChatMaxNames {
		return fail(ErrInChatNames)
	}
	m.ic.op.Lock()
	defer m.ic.op.Unlock()
	if n, err := m.inChatCount(ctx); err != nil || n >= tools.InChatMaxPerHour {
		return fail(ErrInChatLimit)
	}
	if m.o.Policy == nil || m.o.AllowLookup == nil {
		return fail(ErrKindNotAvailable)
	}
	var out InChatAllowOut
	var grant, lines, named []string
	for _, e := range in.Names {
		r, err := m.o.AllowLookup(ctx, e)
		if err != nil {
			return fail(err)
		}
		ae := AllowEntry{Entry: e, State: "unclear"}
		switch r.State {
		case "line":
			if !slices.Contains(grant, r.JID) {
				grant, lines = append(grant, r.JID), append(lines, r.Line)
			}
			ae.State, ae.Line = "allowed", r.Line
		case "name":
			ae.State, ae.Line = "call_with_line", r.Line
			named = append(named, r.Line)
		case "readable":
			ae.State, ae.Line = "readable", r.Line
		}
		out.Entries = append(out.Entries, ae)
	}
	if len(named) > 0 {
		// recorded before the answer goes out: a line the AI gets is counted
		f := map[string]any{"lines": named, "place": PlaceChat}
		if c := m.clientOf(ctx); c != "" {
			f["client"] = c
		}
		if err := m.audit(ctx, AuditInChatNamed, f); err != nil {
			return fail(err)
		}
	}
	if len(grant) > 0 {
		paused, err := m.grantChats(ctx, grant, lines)
		if err != nil {
			return fail(err)
		}
		out.Paused = paused
	}
	return out
}

// grantChats adds jids to the allow list in one transaction with its audit
// rows. It never removes anything and never changes the mode or the pause.
func (m *Manager) grantChats(ctx context.Context, jids, lines []string) (bool, error) {
	wctx := context.WithoutCancel(ctx)
	tx, err := m.o.DB.BeginTx(wctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	cur, err := loadState(wctx, tx)
	if err != nil || cur.Damaged {
		return false, ErrPolicyDamaged
	}
	next := cur.Rules
	next.Allow = append(slices.Clone(cur.Rules.Allow), jids...)
	next.Deny = slices.Clone(cur.Rules.Deny)
	next, err = policy.Normalize(next)
	if err != nil {
		return false, err
	}
	if err := m.writePolicy(wctx, tx, next, cur.Paused, cur.PausedAt, changeInChat, ""); err != nil {
		return false, err
	}
	df := diffFields(cur, next)
	df["place"] = PlaceChat
	if err := m.auditTo(wctx, tx, AuditPolicyWidened, df); err != nil {
		return false, err
	}
	f := map[string]any{"jids": jids, "lines": lines, "place": PlaceChat}
	if c := m.clientOf(ctx); c != "" {
		f["client"] = c
	}
	if err := m.auditTo(wctx, tx, AuditInChatAllowed, f); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	m.o.Policy.invalidate()
	return cur.Paused, nil
}

// ---------- the window's list ----------

// InChatRecord is one thing done through approval in the chat.
type InChatRecord struct {
	At     int64  `json:"at"`               // Unix seconds
	Kind   string `json:"kind"`             // sent, scheduled, allowed, on, off
	Action string `json:"action,omitempty"` // sent: the draft id
	To     string `json:"to,omitempty"`     // sent: the to line the question showed
	State  string `json:"state,omitempty"`  // sent: sent, not_sent, unknown, approved, sending; scheduled: chatLaterStates
	// scheduled: the moment it goes out (Unix seconds) and as the
	// computer's time zone shows it now
	SendAt int64      `json:"send_at,omitempty"`
	Local  *LocalTime `json:"local,omitempty"`
	Chats  []string   `json:"chats,omitempty"` // allowed: the lines
	Client string     `json:"client,omitempty"`
}

// InChatList is the newest records first, at most 100. A message scheduled
// after Claude's question is listed with its moment and what became of it
// (chatLaterStates); like a send, it says it came through the question,
// never that the person allowed it.
func (m *Manager) InChatList(ctx context.Context) ([]InChatRecord, error) {
	kinds := []string{AuditInChatOn, AuditInChatOff, AuditInChatAllowed, AuditAccepted, AuditSent, AuditNotSent, AuditUnknown}
	kinds = append(kinds, chatLaterKinds...)
	rows, err := m.o.DB.QueryContext(ctx, `SELECT at, kind, COALESCE(detail, '') FROM audit WHERE kind IN (`+archive.Placeholders(len(kinds))+`) ORDER BY id`,
		archive.StrArgs(kinds)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InChatRecord
	sends := map[string]int{}  // draft id -> index in out
	laters := map[string]int{} // send-later action (the stored schedule's id) -> index in out
	for rows.Next() {
		var at int64
		var kind, detail string
		if rows.Scan(&at, &kind, &detail) != nil {
			continue
		}
		var f map[string]any
		_ = json.Unmarshal([]byte(detail), &f)
		str := func(k string) string { s, _ := f[k].(string); return s }
		switch kind {
		case AuditInChatOn, AuditInChatOff:
			out = append(out, InChatRecord{At: at, Kind: strings.TrimPrefix(kind, "inchat.")})
		case AuditInChatAllowed:
			r := InChatRecord{At: at, Kind: "allowed", Client: str("client")}
			if ls, ok := f["lines"].([]any); ok {
				for _, l := range ls {
					if s, ok := l.(string); ok {
						r.Chats = append(r.Chats, s)
					}
				}
			}
			out = append(out, r)
		case AuditAccepted:
			switch str("place") {
			case PlaceChat:
				sends[str("action")] = len(out)
				out = append(out, InChatRecord{At: at, Kind: "sent", Action: str("action"), To: str("chat_to"), State: "sending", Client: str("client")})
			case PlaceChatLater:
				sendAt, _ := f["send_at"].(float64)
				laters[str("action")] = len(out)
				out = append(out, InChatRecord{At: at, Kind: "scheduled", Action: str("action"), To: str("chat_to"), State: "scheduling",
					SendAt: int64(sendAt), Client: str("client")})
			}
		default:
			if i, ok := laters[str("replaces")]; ok && kind == AuditScheduleChanged {
				out[i].State = "changed" // the person gave it a new time in the window
			} else if i, ok := sends[str("action")]; ok {
				out[i].State = auditState[kind]
			} else if i, ok := laters[str("action")]; ok {
				out[i].State = chatLaterState(kind, out[i].State, f)
			}
		}
	}
	slices.Reverse(out)
	if len(out) > 100 {
		out = out[:100]
	}
	m.localTimes(out)
	return out, rows.Err()
}
