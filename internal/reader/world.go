package reader

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/i18n"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
)

// Chat is one conversation as the user sees it. A direct chat can be stored
// under two JIDs (phone number and LID); they are merged here.
type Chat struct {
	ID      string   // canonical JID (phone-number form when known)
	JIDs    []string // every JID whose messages belong to this chat
	Name    string   // display name; "~" marks a name the contact chose
	IsGroup bool
	Allowed bool
	// Own: the account's own chat (messages to yourself), known from the
	// account's own ids (paired_as, paired_lid), never from a name
	Own bool
}

// world is a snapshot of chats, names and links with the policy applied.
type world struct {
	shown   func(refs []archive.ReadRef) // Reader.Shown
	cfg     *config.Config
	rules   *policy.Rules // the readable-chat list from the store (never nil)
	l       i18n.L
	loc     *time.Location
	chats   []*Chat
	byJID   map[string]*Chat
	names   map[string]string // jid -> display name
	lidToPN map[string]string
	pnToLID map[string][]string
	self    []string        // the owner's own JIDs (phone and LID)
	denied  map[string]bool // JIDs of denied people
	// unverified: a phone deny entry exists, so a sender known only by a LID
	// with no known phone number could be a denied person and is hidden,
	// unless that LID is itself an allow entry
	unverified bool
	allowLID   map[string]bool
	full       bool    // full read: no truncation
	lastShown  int     // received messages the last tracked answer showed in full (app.reads)
	pid        *pubIDs // message numbers for the assistant
	now        time.Time
	// lineLimit caps one whole message line while fitPage shortens a page
	// that would not fit (0: no such cap)
	lineLimit int
	// hide: one-time codes and card numbers in message-derived text are
	// replaced by codeMark and cardMark (hide.go)
	hide               bool
	codeMark, cardMark string
	// logRead records what an answer showed, after it went out (readlog.go);
	// nil: nothing is recorded
	logRead func(perChat map[string]int)
	// aboutChat is the one chat the answer is about (wa_read,
	// wa_get_message, wa_chat_context): it is recorded also when no message
	// of it was shown; "" for answers over several chats
	aboutChat string
}

func displayName(full, first, business, push string) string {
	for _, s := range []string{full, business, first, push} {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func phoneOf(jid string) string {
	if u, s, ok := rule.SplitJID(jid); ok && s == "s.whatsapp.net" {
		return "+" + u
	}
	return ""
}

// loadWorld applies rules (the store's list). nil rules show nothing.
func loadWorld(ctx context.Context, db *sql.DB, cfg *config.Config, rules *policy.Rules, now time.Time) (*world, error) {
	if rules == nil {
		e := policy.Empty()
		e.Paused = true
		rules = &e
	}
	w := &world{cfg: cfg, rules: rules, l: i18n.New(cfg.Language), loc: cfg.Location(), byJID: map[string]*Chat{}, names: map[string]string{},
		lidToPN: map[string]string{}, pnToLID: map[string][]string{}, denied: map[string]bool{}, allowLID: map[string]bool{}, now: now}
	for _, k := range []string{"paired_as", "paired_lid"} {
		if v := archive.GetMeta(ctx, db, k); v != "" {
			w.self = append(w.self, v)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT lid, pn FROM jid_links`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var lid, pn string
		if rows.Scan(&lid, &pn) == nil {
			w.lidToPN[lid] = pn
			w.pnToLID[pn] = append(w.pnToLID[pn], lid)
		}
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT jid, COALESCE(full_name,''), COALESCE(first_name,''), COALESCE(business_name,''), COALESCE(push_name,'') FROM names`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var jid, full, first, bus, push string
		if rows.Scan(&jid, &full, &first, &bus, &push) == nil {
			if n := displayName(full, first, "", ""); n != "" {
				w.names[jid] = n
			} else if n := displayName("", "", bus, push); n != "" {
				w.names[jid] = "~" + n // chosen by the contact, not the owner
			}
		}
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `SELECT jid, COALESCE(name,''), is_group FROM chats`)
	if err != nil {
		return nil, err
	}
	type crow struct {
		jid, name string
		group     bool
	}
	var crows []crow
	for rows.Next() {
		var c crow
		var g int
		if rows.Scan(&c.jid, &c.name, &g) == nil {
			c.group = g == 1
			crows = append(crows, c)
		}
	}
	rows.Close()

	for _, c := range crows {
		canon := c.jid
		if pn, ok := w.lidToPN[c.jid]; ok {
			canon = pn
		}
		ch := w.byJID[canon]
		if ch == nil {
			ch = &Chat{ID: canon, JIDs: []string{canon}, IsGroup: c.group || strings.HasSuffix(canon, "@g.us")}
			ch.JIDs = append(ch.JIDs, w.pnToLID[canon]...)
			for _, j := range ch.JIDs {
				w.byJID[j] = ch
			}
			w.chats = append(w.chats, ch)
		}
		if c.jid != canon && !contains(ch.JIDs, c.jid) {
			ch.JIDs = append(ch.JIDs, c.jid)
			w.byJID[c.jid] = ch
		}
		if c.name != "" && ch.Name == "" {
			ch.Name = c.name
		}
	}
	for _, ch := range w.chats {
		if ch.Name == "" {
			for _, j := range ch.JIDs {
				if n := w.names[j]; n != "" {
					ch.Name = n
					break
				}
			}
		}
		if ch.Name == "" {
			if p := phoneOf(ch.ID); p != "" {
				ch.Name = p
			} else {
				ch.Name = ch.ID
			}
		}
		ch.Allowed = policy.CanRead(rules, policy.Chat{JIDs: ch.JIDs, IsGroup: ch.IsGroup})
		ch.Own = !ch.IsGroup && slices.ContainsFunc(ch.JIDs, w.isSelf)
	}
	// every known JID of a denied person (deny entries are phones or JIDs)
	for pn, lids := range w.pnToLID {
		if policy.DeniedSender(rules, append([]string{pn}, lids...)) {
			w.denied[pn] = true
			for _, l := range lids {
				w.denied[l] = true
			}
		}
	}
	// deny entries as stored JIDs (lowercase server, no device suffix), plus
	// the linked forms of each, so any spelling validation accepts works
	for _, e := range rules.Deny {
		c := rule.Canonical(e)
		if c == "" {
			continue
		}
		w.denied[c] = true
		if pn, ok := w.lidToPN[c]; ok {
			w.denied[pn] = true
		}
		for _, l := range w.pnToLID[c] {
			w.denied[l] = true
		}
	}
	for _, e := range rules.Deny {
		if _, server, ok := rule.SplitJID(rule.Canonical(e)); ok && server == "s.whatsapp.net" {
			w.unverified = true
		}
	}
	for _, e := range rules.Allow {
		if c := rule.Canonical(e); strings.HasSuffix(c, "@lid") {
			w.allowLID[c] = true
		}
	}
	sort.SliceStable(w.chats, func(i, j int) bool {
		if w.chats[i].Name != w.chats[j].Name {
			return w.chats[i].Name < w.chats[j].Name
		}
		return w.chats[i].ID < w.chats[j].ID
	})
	return w, nil
}

func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

func (w *world) allowedChats() []*Chat {
	var out []*Chat
	for _, c := range w.chats {
		if c.Allowed {
			out = append(out, c)
		}
	}
	return out
}

// allowedJIDs returns every JID of every readable chat.
func (w *world) allowedJIDs() []string {
	var out []string
	for _, c := range w.allowedChats() {
		out = append(out, c.JIDs...)
	}
	return out
}

// senderFilter returns an SQL condition that hides messages of denied
// people and of unverified senders, and placeholder
// lines whose real message is archived. Own messages are never hidden.
func (w *world) senderFilter() (string, []any) {
	f, fa := w.deniedFilter()
	if u, ua := w.unverifiedExpr(); u != "" {
		f, fa = f+" AND (m.from_me = 1 OR NOT "+u+")", append(fa, ua...)
	}
	// a placeholder line gives way to its real message
	f += " AND NOT " + archive.SupersededPlaceholder
	g, ga := w.goneFilter()
	return f + g, append(fa, ga...)
}

// goneFilter hides disappearing messages whose timer has ended, when the
// config says so (disappearing_messages: hide_after_timer);
// otherwise "" and the line carries a note instead (format.go).
func (w *world) goneFilter() (string, []any) {
	if w.cfg == nil || w.cfg.Disappearing != config.DisappearingHide {
		return "", nil
	}
	return " AND NOT " + archive.DisappearedCond, []any{w.now.Unix()}
}

// deniedFilter is the part of senderFilter for denied people.
func (w *world) deniedFilter() (string, []any) {
	if len(w.denied) == 0 {
		return "", nil
	}
	var ids []string
	for j := range w.denied {
		// rows archived before intake mapped hosted JIDs
		ids = append(append(ids, j), rule.HostedForms(j)...)
	}
	sort.Strings(ids)
	return " AND (m.from_me = 1 OR COALESCE(m.sender_jid,'') NOT IN (" + archive.Placeholders(len(ids)) + "))", archive.StrArgs(ids)
}

// unverifiedExpr is true for a message whose sender is known only by a LID
// that has no known phone number and is not itself allowed. "" when no phone
// deny entry exists.
func (w *world) unverifiedExpr() (string, []any) {
	if !w.unverified {
		return "", nil
	}
	var allow []string
	for j := range w.allowLID {
		allow = append(allow, j)
	}
	sort.Strings(allow)
	e := "(COALESCE(m.sender_jid,'') LIKE '%@lid' OR COALESCE(m.sender_jid,'') LIKE '%@hosted.lid') AND REPLACE(m.sender_jid, '@hosted.lid', '@lid') NOT IN (SELECT lid FROM jid_links)"
	if len(allow) > 0 {
		e += " AND REPLACE(m.sender_jid, '@hosted.lid', '@lid') NOT IN (" + archive.Placeholders(len(allow)) + ")"
	}
	return "(" + e + ")", archive.StrArgs(allow)
}

// chatCond is "m.chat_jid IN (...)" for the chats plus the sender filter.
func (w *world) chatCond(jids []string) (string, []any) {
	f, fa := w.senderFilter()
	return "m.chat_jid IN (" + archive.Placeholders(len(jids)) + ")" + f, append(archive.StrArgs(jids), fa...)
}

// unverifiedCond selects the messages of the chats that only the
// unverified-sender rule hides; "" when that rule is off. Used to say how
// many were hidden, never who sent them.
func (w *world) unverifiedCond(jids []string) (string, []any) {
	u, ua := w.unverifiedExpr()
	if u == "" {
		return "", nil
	}
	f, fa := w.deniedFilter()
	return "m.chat_jid IN (" + archive.Placeholders(len(jids)) + ")" + f + " AND m.from_me = 0 AND " + u,
		append(append(archive.StrArgs(jids), fa...), ua...)
}

// hiddenUnverified counts the messages of these chats hidden because their
// sender's phone number is not known.
func (r *Reader) hiddenUnverified(ctx context.Context, w *world, jids []string) int {
	cond, args := w.unverifiedCond(jids)
	if cond == "" {
		return 0
	}
	var n int
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages m WHERE `+cond, args...).Scan(&n)
	return n
}

// isUnverified is unverifiedExpr for one JID.
func (w *world) isUnverified(j string) bool {
	if !w.unverified {
		return false
	}
	user, server, ok := rule.SplitJID(strings.TrimSpace(j))
	if !ok || server != "lid" {
		return false
	}
	c := strings.ToLower(user) + "@lid"
	_, linked := w.lidToPN[c]
	return !linked && !w.allowLID[c]
}

// senderName resolves a display name for a sender.
func (w *world) senderName(jid, pushName string, fromMe bool) string {
	if fromMe {
		return w.l.T("note.me")
	}
	if n := w.names[jid]; n != "" {
		return n
	}
	if pn, ok := w.lidToPN[jid]; ok {
		if n := w.names[pn]; n != "" {
			return n
		}
		if pushName == "" {
			return phoneOf(pn)
		}
	}
	if pushName != "" {
		return "~" + strings.TrimPrefix(pushName, "~")
	}
	if p := phoneOf(jid); p != "" {
		return p
	}
	return "?"
}

// errNotFound is returned for chats that do not exist AND for chats that are
// not readable, with the same text, so denied chats leak nothing.
func (w *world) errNoChat(q string) error {
	n := clean(q, 80)
	return &policy.NotShown{Name: n, Msg: w.l.T("chats.no_match_q", n)}
}

// pickLimit is how many readable chats a refusal lists at most.
const pickLimit = 8

// chatChoice is a refusal of a name that fits several readable chats (or,
// for a draft, does not fit one exactly): key's text, whose last verb is the
// list ("... one of these ids: %s"), then each chat's name and id, one per
// line, as WhatsApp content between the markers. With the names the next
// call can be right without a wa_list_chats first. The chats are readable
// ones only, so a chat that is not allowed adds nothing to the list.
func (w *world) chatChoice(key string, cs []*Chat) string {
	o := newOut()
	o.Head(strings.TrimSpace(w.l.T(key, "")))
	for i, c := range cs {
		if i == pickLimit {
			o.Data("…")
			break
		}
		kind := ""
		if c.IsGroup {
			kind = w.l.T("chats.group_suffix")
		}
		o.Data("- " + w.chatName(c, 80) + kind + " | " + c.ID)
	}
	return o.String(0, "")
}

// findChat resolves the `chat` argument among READABLE chats only.
func (w *world) findChat(q string) (*Chat, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, fmt.Errorf("%s", w.l.T("chats.none_given"))
	}
	allowed := w.allowedChats()
	for _, c := range allowed {
		for _, j := range c.JIDs {
			if strings.EqualFold(j, q) {
				return c, nil
			}
		}
	}
	if rule.IsPhone(q) {
		for _, c := range allowed {
			if rule.Match(q, c.JIDs) {
				return c, nil
			}
		}
	}
	fq := policy.Fold(strings.TrimPrefix(q, "~"))
	var exact, subs []*Chat
	for _, c := range allowed {
		fn := policy.Fold(strings.TrimPrefix(c.Name, "~"))
		if fn == fq {
			exact = append(exact, c)
		}
		if fq != "" && strings.Contains(fn, fq) {
			subs = append(subs, c)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		subs = exact
	}
	if len(subs) == 1 {
		return subs[0], nil
	}
	if len(subs) > 1 {
		return nil, fmt.Errorf("%s", w.chatChoice("chats.ambiguous", subs))
	}
	return nil, w.errNoChat(q)
}

// canon maps a JID to its chat's canonical id (LID and phone forms merge).
func (w *world) canon(j string) string {
	if c := w.byJID[j]; c != nil {
		return c.ID
	}
	if pn, ok := w.lidToPN[j]; ok {
		return pn
	}
	return j
}

// ownJID is the account's own chat id: its phone-number id, else its
// private id (LID); "" when Halyard was never linked.
func (w *world) ownJID() string {
	for _, j := range w.self {
		if strings.HasSuffix(j, "@s.whatsapp.net") {
			return j
		}
	}
	if len(w.self) > 0 {
		return w.self[0]
	}
	return ""
}

// chatName is a chat's name as answers for the assistant show it: for the
// account's own chat, with "your own chat (messages to yourself)".
func (w *world) chatName(c *Chat, max int) string {
	if c.Own {
		return w.l.T("chats.own", clean(c.Name, max))
	}
	return clean(c.Name, max)
}

// sameUser reports whether two JIDs are the same person (LID or phone form).
func (w *world) sameUser(a, b string) bool {
	n := func(j string) string {
		if pn, ok := w.lidToPN[j]; ok {
			return pn
		}
		return j
	}
	return n(a) == n(b)
}

func (w *world) isSelf(j string) bool {
	for _, s := range w.self {
		if w.sameUser(j, s) {
			return true
		}
	}
	return false
}

// isDenied reports whether a JID (any case, with or without a device
// suffix) belongs to a denied person.
func (w *world) isDenied(j string) bool {
	user, server, ok := rule.SplitJID(strings.TrimSpace(j))
	if !ok {
		return false
	}
	return w.denied[strings.ToLower(user)+"@"+server]
}

// pub is the number the assistant sees for a row id; rid maps it back
// (0: no such number).
func (w *world) pub(rid int64) int64 { return w.pid.Pub(rid) }
func (w *world) rid(pub int64) int64 { return w.pid.RID(pub) }

// hidesActor reports whether events by this person (edits, deletions,
// reactions, votes, any other kind) must be left out of every answer. An
// empty actor is the message's own sender (byAuthor).
func (w *world) hidesActor(j string) bool {
	return j != "" && w.hidesSender(j)
}

// hidesSender reports whether messages from this JID are hidden: a denied
// person, or an unverified sender.
func (w *world) hidesSender(j string) bool {
	return w.isDenied(j) || w.isUnverified(j)
}

// unmatchedDeny lists the deny entries that match no known chat, contact,
// linked id or message sender. Such an entry is often a typo; it still
// applies if a matching chat appears later. Owner output only: the list of
// denied numbers is never shown to the assistant.
// senders are the stored message senders (Reader.senders).
func (w *world) unmatchedDeny(senders map[string]bool) []string {
	if len(w.rules.Deny) == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, c := range w.chats {
		for _, j := range c.JIDs {
			known[j] = true
		}
	}
	for j := range w.names {
		known[j] = true
	}
	for lid, pn := range w.lidToPN {
		known[lid], known[pn] = true, true
	}
	for j := range senders {
		if u, s, ok := rule.SplitJID(j); ok {
			known[strings.ToLower(u)+"@"+s] = true
		}
	}
	var out []string
	for _, e := range w.rules.Deny {
		if c := rule.Canonical(e); c != "" && !known[c] {
			out = append(out, strings.TrimSpace(e))
		}
	}
	return out
}
