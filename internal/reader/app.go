package reader

// Pipe methods for the app window (docs/APP_UI.md, "Backend contract"). They
// answer JSON and are never MCP tools: halyard-mcp forwards only the tool
// names in tools.Defs. They show the owner what the app shows anyway (chat
// names and ids, counts); owner.chats gives the same list as text. None of
// them changes anything except mcp.client, which only names the AI client
// of the calling pipe connection.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"halyard/internal/card"
	"halyard/internal/config"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
	"halyard/internal/tools"
)

// AppMethods are the window's methods (JSON answers).
var AppMethods = map[string]handler{
	tools.AppChats:   bind((*Reader).appChats),
	tools.AppStats:   bind((*Reader).appStats),
	tools.AppHistory: bind((*Reader).appHistory),
	tools.AppLink:    bind((*Reader).appLink),
	tools.AppReads:   bind((*Reader).appReads),
	tools.AppAIReads: bind((*Reader).appAIReads),
	tools.MCPClient:  bind((*Reader).mcpClient),
}

// session is per-process state the window asks about: the AI client named on
// each pipe connection and the last tool read of each chat.
type session struct {
	mu      sync.Mutex
	clients map[uint64]string
	// versions: the AI client's version from MCP initialize, per connection
	versions map[uint64]string
	reads    map[string]ChatRead // chat id -> last read through the tools
	today    map[string]int      // day (YYYY-MM-DD, local) -> reads that day
}

// ChatRead is the last time an MCP client read a chat with wa_read.
type ChatRead struct {
	At     int64  `json:"at"` // Unix milliseconds
	Count  int    `json:"count"`
	Client string `json:"client"`
}

func (r *Reader) sess() *session {
	r.sessOnce.Do(func() {
		r.session = &session{clients: map[uint64]string{}, versions: map[uint64]string{}, reads: map[string]ChatRead{}, today: map[string]int{}}
	})
	return r.session
}

// maxClientName caps the client name halyard-mcp reports.
const maxClientName = 120

// mcpClient names the AI client of this pipe connection (halyard-mcp sends
// the name the client gave in MCP initialize). It is untrusted text, shown
// by the window with hidden characters made visible, and it decides nothing.
func (r *Reader) mcpClient(ctx context.Context, in tools.MCPClientIn) ipc.Response {
	id := ipc.ConnID(ctx)
	if id == 0 {
		return ipc.Response{IsError: true, Text: "no connection"}
	}
	name := strings.TrimSpace(in.Name)
	if rs := []rune(name); len(rs) > maxClientName {
		name = string(rs[:maxClientName])
	}
	version := strings.TrimSpace(in.Version)
	if len(version) > 40 {
		version = "" // no real version is that long: not readable
	}
	s := r.sess()
	s.mu.Lock()
	_, known := s.clients[id]
	s.clients[id] = name
	s.versions[id] = version
	s.mu.Unlock()
	if !known {
		ipc.OnClose(ctx, func() {
			s.mu.Lock()
			delete(s.clients, id)
			delete(s.versions, id)
			s.mu.Unlock()
		})
	}
	return ipc.Response{Text: "{}"}
}

// ClientOf is the AI client named on the calling connection, "" when none.
func (r *Reader) ClientOf(ctx context.Context) string {
	id := ipc.ConnID(ctx)
	s := r.sess()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[id]
}

// ClientInfoOf is the AI client's name and version named on the calling
// connection ("" when not named). Untrusted: any pipe client can claim any
// name (docs/THREAT_MODEL.md, approval in the chat).
func (r *Reader) ClientInfoOf(ctx context.Context) (name, version string) {
	id := ipc.ConnID(ctx)
	s := r.sess()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[id], s.versions[id]
}

// noteRead records a wa_read of chat c that showed n received messages.
func (r *Reader) noteRead(ctx context.Context, chatID string, n int) {
	s := r.sess()
	now := r.now()
	client := card.ShownName(r.ClientOf(ctx)) // as the window shows it
	s.mu.Lock()
	s.reads[chatID] = ChatRead{At: now.UnixMilli(), Count: n, Client: client}
	day := now.Format("2006-01-02")
	if len(s.today) > 7 {
		s.today = map[string]int{}
	}
	s.today[day]++
	s.mu.Unlock()
}

func jsonResp(v any) ipc.Response {
	b, err := json.Marshal(v)
	if err != nil {
		return ipc.Response{IsError: true, Text: "internal error"}
	}
	return ipc.Response{Text: string(b)}
}

// AppChat is one chat for the window's lists.
type AppChat struct {
	JID        string `json:"jid"`
	Kind       string `json:"kind"` // direct | group
	Name       string `json:"name"`
	NameSource string `json:"name_source"` // contacts | self | group | none
	Number     string `json:"number"`      // "" when not known
	Members    *int   `json:"members"`     // not known yet: null
	Readable   bool   `json:"readable"`    // in the list in force (the pause aside)
	LastAt     *int64 `json:"last_at"`     // Unix milliseconds
	Messages   int    `json:"messages"`
	// for the chooser card only (AppChats), never in the window's answer:
	// Window, not readable and the allow list cannot change that (denied);
	// Twin, another chat's name looks the same
	Window bool `json:"-"`
	Twin   bool `json:"-"`
}

// appChats lists every chat with at least one archived message (the
// window's chat lists and the setup step). Readable is the list in force
// without the pause, so the person sees what resuming would show.
func (r *Reader) appChats(ctx context.Context, _ tools.AppIn) ipc.Response {
	out, err := r.AppChats(ctx)
	if err != nil {
		return fail(err)
	}
	return jsonResp(out)
}

// AppChats is the window's chat list (appChats), newest first, with the
// chooser card's Window and Twin.
func (r *Reader) AppChats(ctx context.Context) ([]AppChat, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		cfg = config.Default()
	}
	rules, rerr := r.rules(ctx)
	if rerr == nil && rules.Paused {
		cp := *rules
		cp.Paused = false
		rules = &cp
	}
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return nil, err
	}
	tot, err := r.totals(ctx)
	if err != nil {
		return nil, err
	}
	// look-alike names, counted once over every chat (folded as hasTwin does)
	seen := map[string]int{}
	for _, c := range w.chats {
		if n := strings.TrimPrefix(c.Name, "~"); n != "" && n != c.ID && n != phoneOf(c.ID) {
			seen[skeleton(n)]++
		}
	}
	out := []AppChat{}
	for _, c := range w.chats {
		n, last := tot.chat(c.JIDs)
		if n == 0 || strings.HasSuffix(c.ID, "@broadcast") || strings.HasSuffix(c.ID, "@newsletter") {
			continue
		}
		a := AppChat{JID: c.ID, Kind: "direct", Name: strings.TrimPrefix(c.Name, "~"), NameSource: "contacts", Readable: rerr == nil && c.Allowed, Messages: n}
		switch {
		case c.IsGroup:
			a.Kind, a.NameSource = "group", "group"
		case strings.HasPrefix(c.Name, "~"):
			a.NameSource = "self"
		}
		if c.Name == "" || c.Name == c.ID || c.Name == phoneOf(c.ID) {
			a.Name, a.NameSource = "", "none"
		}
		if !c.IsGroup {
			a.Number = numberOf(w, c.ID)
		}
		ms := last * 1000
		a.LastAt = &ms
		if !a.Readable {
			a.Window = rerr != nil || w.rules.Mode != policy.ModeAllowlist || w.isDenied(c.ID) ||
				policy.Denied(w.rules, policy.Chat{JIDs: c.JIDs, IsGroup: c.IsGroup})
		}
		a.Twin = a.Name != "" && seen[skeleton(a.Name)] > 1
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := int64(0), int64(0)
		if out[i].LastAt != nil {
			li = *out[i].LastAt
		}
		if out[j].LastAt != nil {
			lj = *out[j].LastAt
		}
		return li > lj
	})
	return out, nil
}

// numberOf is the international phone number of a person chat, "" when only
// a private id (LID) is known.
func numberOf(w *world, jid string) string {
	user, server, _ := rule.SplitJID(jid)
	switch server {
	case "s.whatsapp.net":
		return "+" + user
	case "lid":
		if pn, ok := w.lidToPN[jid]; ok {
			if u, _, _ := rule.SplitJID(pn); u != "" {
				return "+" + u
			}
		}
	}
	return ""
}

// Readable says whether the chat jid is readable for the AI under the list in
// force, the pause included (the approval screen's "can the AI read it").
func (r *Reader) Readable(ctx context.Context, jid string) (bool, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return false, err
	}
	rules, err := r.rules(ctx)
	if err != nil {
		return false, err
	}
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return false, err
	}
	if c := w.byJID[rule.Canonical(jid)]; c != nil {
		return c.Allowed, nil
	}
	return false, nil
}

// ChatJIDs is every address the archive knows for jid's chat (its phone
// number form and its private ids, LID), so that a limit per chat counts one
// chat once whichever form was given. jid's own canonical form is always in
// it.
func (r *Reader) ChatJIDs(ctx context.Context, jid string) ([]string, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return nil, fmt.Errorf("config: %v", err)
	}
	rules, _ := r.rules(ctx) // readability does not matter here
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return nil, err
	}
	c := rule.Canonical(jid)
	all := []string{c}
	if ch := w.byJID[c]; ch != nil {
		all = append(all, ch.JIDs...)
	}
	if pn, ok := w.lidToPN[c]; ok {
		all = append(all, pn)
		all = append(all, w.pnToLID[pn]...)
	}
	all = append(all, w.pnToLID[c]...)
	var out []string
	for _, j := range all {
		if !slices.Contains(out, j) {
			out = append(out, j)
		}
	}
	return out, nil
}

// AppStats is the Home screen's local statistics, counted on this computer.
type AppStats struct {
	Messages   int    `json:"messages"`
	Chats      int    `json:"chats"`
	Readable   int    `json:"readable"`
	ReadsToday int    `json:"reads_today"` // wa_read calls today since the daemon started
	Approved7d int    `json:"approved_7d"`
	Declined7d int    `json:"declined_7d"`
	Expired7d  int    `json:"expired_7d"`
	Unknown7d  int    `json:"unknown_7d"`
	StoreBytes int64  `json:"store_bytes"`
	Since      *int64 `json:"since"` // the oldest archived message, Unix milliseconds
}

func (r *Reader) appStats(ctx context.Context, _ tools.AppIn) ipc.Response {
	var st AppStats
	db := r.DB.Read
	if tot, err := r.totals(ctx); err == nil {
		st.Messages, st.Chats = tot.n, len(tot.byChat)
		if o, ok := tot.oldest(); ok {
			ms := o * 1000
			st.Since = &ms
		}
	}
	if cfg, err := r.Cfg(); err == nil && cfg != nil {
		if rules, err := r.rules(ctx); err == nil && !rules.Paused {
			if w, err := loadWorld(ctx, db, cfg, rules, r.now()); err == nil {
				st.Readable = len(w.allowedChats())
			}
		}
	}
	// the week's outcomes in one pass over the audit rows of the week
	week := r.now().Add(-7 * 24 * time.Hour).Unix()
	_ = db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(kind = 'send.sent'), 0),
		COALESCE(SUM(kind = 'action.declined' AND detail LIKE '%halyard.send.v1%'), 0),
		COALESCE(SUM(kind = 'action.expired' AND detail LIKE '%halyard.send.v1%'), 0),
		COALESCE(SUM(kind = 'send.unknown'), 0)
		FROM audit WHERE at >= ? AND kind IN ('send.sent', 'action.declined', 'action.expired', 'send.unknown')`, week).
		Scan(&st.Approved7d, &st.Declined7d, &st.Expired7d, &st.Unknown7d)
	if r.Store != "" {
		if fi, err := os.Stat(r.Store); err == nil {
			st.StoreBytes = fi.Size()
		}
	}
	s := r.sess()
	s.mu.Lock()
	st.ReadsToday = s.today[r.now().Format("2006-01-02")]
	s.mu.Unlock()
	return jsonResp(st)
}

// historyQuiet is how long after the last stored chunk the history counts as
// complete: the phone sends chunks one after another, with short gaps.
const historyQuiet = time.Minute

// AppHistory is the history step's progress: the phone's history chunks
// waiting in the queue and what is archived so far. "done" needs messages,
// nothing waiting and a quiet minute, so a link that brought nothing yet is
// never called complete.
type AppHistory struct {
	State    string `json:"state"` // loading | done
	Pct      int    `json:"pct"`
	Messages int    `json:"messages"`
	Chats    int    `json:"chats"`
	OldestAt *int64 `json:"oldest_at"`
}

func (r *Reader) appHistory(ctx context.Context, _ tools.AppIn) ipc.Response {
	db := r.DB.Read
	var h AppHistory
	var total, waiting int
	var last int64
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN status IN ('pending','retry') THEN 1 ELSE 0 END), 0), COALESCE(MAX(done_at), 0) FROM history_queue`).Scan(&total, &waiting, &last)
	if tot, err := r.totals(ctx); err == nil {
		h.Messages, h.Chats = tot.n, len(tot.byChat)
		if o, ok := tot.oldest(); ok {
			ms := o * 1000
			h.OldestAt = &ms
		}
	}
	h.State, h.Pct = "done", 100
	if waiting > 0 || h.Messages == 0 || time.Since(time.Unix(last, 0)) < historyQuiet {
		h.State, h.Pct = "loading", 0
		if total > 0 {
			h.Pct = min((total-waiting)*100/total, 99)
		}
	}
	return jsonResp(h)
}

// AppLink is what the window shows about the linked phone.
type AppLink struct {
	Number        string `json:"number"`      // the linked account, "" when not linked
	DeviceName    string `json:"device_name"` // the name this computer links as
	LastMessageAt *int64 `json:"last_message_at"`
}

func (r *Reader) appLink(ctx context.Context, _ tools.AppIn) ipc.Response {
	var l AppLink
	if r.Account != nil {
		if u, _, _ := rule.SplitJID(r.Account()); u != "" {
			l.Number = "+" + u
		}
	}
	if cfg, err := r.Cfg(); err == nil && cfg != nil {
		l.DeviceName = cfg.DeviceName
	}
	var last sql.NullInt64
	// the newest received message: from the newest end of the ts index, not a
	// count over every row
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT ts FROM messages WHERE from_me = 0 ORDER BY ts DESC LIMIT 1`).Scan(&last)
	if last.Valid {
		ms := last.Int64 * 1000
		l.LastMessageAt = &ms
	}
	return jsonResp(l)
}

// appReads answers the setup step's test read: the last wa_read of the chat,
// or {} when there was none.
func (r *Reader) appReads(ctx context.Context, in tools.AppReadsIn) ipc.Response {
	id := rule.Canonical(strings.TrimSpace(in.JID)) // the window passes the chat id app.chats gave
	s := r.sess()
	s.mu.Lock()
	cr, ok := s.reads[id]
	s.mu.Unlock()
	if !ok {
		return ipc.Response{Text: "{}"}
	}
	return jsonResp(cr)
}
