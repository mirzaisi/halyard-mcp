package reader

// "What your AI read" (docs/APP_UI.md): after a read tool's answer was
// written to the pipe, the daemon adds one ai_reads row per chat the answer
// showed: when, which AI client (the name halyard-mcp gave on its
// connection, untrusted), which tool and how many messages. Only messages
// whose lines survived the output cap count. Names and counts only, never
// message text. The table is append-only, and no MCP tool reads it: only the
// window's pipe method app.ai_reads does.

import (
	"context"
	"database/sql"
	"strings"

	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/config"
	"halyard/internal/ipc"
	"halyard/internal/policy/rule"
	"halyard/internal/tools"
)

// loggedTools are the tools whose answers show message content or a chat's
// summary. wa_list_chats, wa_status, wa_mark_checked and wa_save_summary
// show no message and are not recorded.
var loggedTools = map[string]bool{
	tools.Read: true, tools.Search: true, tools.GetMessage: true, tools.Overview: true,
	tools.ChatContext: true, tools.OpenMedia: true,
}

type toolKey struct{}

// withTool tells the read log which tool an answer belongs to.
func withTool(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, toolKey{}, method)
}

// readLogger returns what records an answer of the calling tool, or nil
// when the call is not a logged tool.
func (r *Reader) readLogger(ctx context.Context) func(perChat map[string]int) {
	tool, _ := ctx.Value(toolKey{}).(string)
	if !loggedTools[tool] || r.DB == nil {
		return nil
	}
	client := r.ClientOf(ctx)
	return func(perChat map[string]int) {
		if len(perChat) == 0 {
			return
		}
		wctx := context.WithoutCancel(ctx)
		tx, err := r.DB.BeginTx(wctx, nil)
		if err != nil {
			return
		}
		defer tx.Rollback()
		if archive.RecordAIReads(wctx, tx, r.now().UnixMilli(), client, tool, perChat) == nil {
			_ = tx.Commit()
		}
	}
}

// chatOf is the canonical id of the chat m belongs to.
func (w *world) chatOf(m *Msg) string {
	if c := w.byJID[m.ChatJID]; c != nil {
		return c.ID
	}
	return m.ChatJID
}

// ---------- the window's page (app.ai_reads) ----------

// AIRead is one recorded answer for one chat.
type AIRead struct {
	At       int64  `json:"at"`     // Unix milliseconds
	Client   string `json:"client"` // "" : not named
	JID      string `json:"jid"`
	Name     string `json:"name"` // "" : no name known
	Kind     string `json:"kind"` // direct | group
	Tool     string `json:"tool"`
	Messages int    `json:"messages"`
}

// AIReadChat sums the reads of one chat.
type AIReadChat struct {
	JID      string   `json:"jid"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Reads    int      `json:"reads"`
	Messages int      `json:"messages"`
	LastAt   int64    `json:"last_at"`
	Clients  []string `json:"clients"`
}

// AIReadClient sums the reads of one AI client.
type AIReadClient struct {
	Client   string `json:"client"`
	Reads    int    `json:"reads"`
	Messages int    `json:"messages"`
	Chats    int    `json:"chats"`
	LastAt   int64  `json:"last_at"`
}

// AIReads is the page's answer; one of Entries, Chats or Clients is set.
type AIReads struct {
	Group   string         `json:"group"` // "" | chat | client
	Total   int            `json:"total"` // recorded answers per chat, in all
	Since   *int64         `json:"since"` // the oldest record, Unix milliseconds
	Entries []AIRead       `json:"entries,omitempty"`
	Chats   []AIReadChat   `json:"chats,omitempty"`
	Clients []AIReadClient `json:"clients,omitempty"`
	More    bool           `json:"more"` // more entries than shown
}

// maxAIReads caps the rows one page answer lists.
const maxAIReads = 500

// appAIReads lists the read log, newest first: every record, or the sums
// per chat or per client, optionally for one chat or one client.
func (r *Reader) appAIReads(ctx context.Context, in tools.AppAIReadsIn) ipc.Response {
	limit := clamp(in.Limit, 200, maxAIReads)
	var conds []string
	var args []any
	if in.JID != "" {
		conds, args = append(conds, "chat = ?"), append(args, rule.Canonical(strings.TrimSpace(in.JID)))
	}
	// clients by the name the window shows (card.ShownName), also for
	// records made before an app got its shown name
	client := card.ShownNameSQL("client")
	if in.Client != nil {
		conds, args = append(conds, client+" = ?"), append(args, *in.Client)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	db := r.DB.Read
	out := AIReads{Group: in.Group}
	var since sql.NullInt64
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(at) FROM ai_reads`+where, args...).Scan(&out.Total, &since)
	if since.Valid {
		v := since.Int64
		out.Since = &v
	}
	names := r.chatNames(ctx)
	describe := func(jid string) (string, string) {
		kind := "direct"
		if strings.HasSuffix(jid, "@g.us") {
			kind = "group"
		}
		return names[jid], kind
	}
	switch in.Group {
	case "":
		rows, err := db.QueryContext(ctx, `SELECT at, `+client+`, chat, tool, messages FROM ai_reads`+where+` ORDER BY id DESC LIMIT ?`, append(args, limit+1)...)
		if err != nil {
			return fail(err)
		}
		defer rows.Close()
		out.Entries = []AIRead{}
		for rows.Next() {
			var e AIRead
			if rows.Scan(&e.At, &e.Client, &e.JID, &e.Tool, &e.Messages) != nil {
				continue
			}
			if len(out.Entries) == limit {
				out.More = true
				break
			}
			e.Name, e.Kind = describe(e.JID)
			out.Entries = append(out.Entries, e)
		}
	case "chat":
		rows, err := db.QueryContext(ctx, `SELECT chat, COUNT(*), SUM(messages), MAX(at) FROM ai_reads`+where+` GROUP BY chat ORDER BY MAX(id) DESC LIMIT ?`, append(args, limit+1)...)
		if err != nil {
			return fail(err)
		}
		out.Chats = []AIReadChat{}
		for rows.Next() {
			var c AIReadChat
			if rows.Scan(&c.JID, &c.Reads, &c.Messages, &c.LastAt) != nil {
				continue
			}
			if len(out.Chats) == limit {
				out.More = true
				break
			}
			c.Name, c.Kind = describe(c.JID)
			out.Chats = append(out.Chats, c)
		}
		rows.Close()
		for i := range out.Chats {
			out.Chats[i].Clients = []string{}
			cr, err := db.QueryContext(ctx, `SELECT `+client+` AS c FROM ai_reads WHERE chat = ? GROUP BY c ORDER BY MAX(id) DESC LIMIT 20`, out.Chats[i].JID)
			if err != nil {
				continue
			}
			for cr.Next() {
				var name string
				if cr.Scan(&name) == nil {
					out.Chats[i].Clients = append(out.Chats[i].Clients, name)
				}
			}
			cr.Close()
		}
	case "client":
		rows, err := db.QueryContext(ctx, `SELECT `+client+` AS c, COUNT(*), SUM(messages), COUNT(DISTINCT chat), MAX(at) FROM ai_reads`+where+` GROUP BY c ORDER BY MAX(id) DESC LIMIT ?`, append(args, limit+1)...)
		if err != nil {
			return fail(err)
		}
		defer rows.Close()
		out.Clients = []AIReadClient{}
		for rows.Next() {
			var c AIReadClient
			if rows.Scan(&c.Client, &c.Reads, &c.Messages, &c.Chats, &c.LastAt) != nil {
				continue
			}
			if len(out.Clients) == limit {
				out.More = true
				break
			}
			out.Clients = append(out.Clients, c)
		}
	default:
		return ipc.Response{IsError: true, Text: "invalid arguments: group must be \"\", \"chat\" or \"client\""}
	}
	return jsonResp(out)
}

// chatNames maps every chat id to the name the window shows ("" for none),
// as app.chats names them.
func (r *Reader) chatNames(ctx context.Context) map[string]string {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		cfg = config.Default()
	}
	rules, _ := r.rules(ctx)
	out := map[string]string{}
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return out
	}
	for _, c := range w.chats {
		name := strings.TrimPrefix(c.Name, "~")
		if c.Name == "" || c.Name == c.ID || c.Name == phoneOf(c.ID) {
			name = ""
		}
		out[c.ID] = name
	}
	return out
}
