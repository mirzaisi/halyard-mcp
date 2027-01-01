package reader

import (
	"encoding/json"
	"strings"
	"testing"

	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

type logRow struct {
	client, chat, tool string
	messages           int
}

func (g *rig) aiReads(t *testing.T) []logRow {
	t.Helper()
	rows, err := g.db.Read.Query(`SELECT client, chat, tool, messages FROM ai_reads ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.client, &r.chat, &r.tool, &r.messages); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// nameClient names the AI client of the test's (connection-less) calls, as
// mcp.client does for a pipe connection.
func (g *rig) nameClient(name string) {
	s := g.r.sess()
	s.mu.Lock()
	s.clients[0] = name
	s.mu.Unlock()
}

// callRecorded runs a call and then, as the pipe does once the answer was
// written, its hooks. It returns the rows the answer added.
func (g *rig) callRecorded(t *testing.T, method string, in any) (ipc.Response, []logRow) {
	t.Helper()
	before := len(g.aiReads(t))
	resp := g.call(t, method, in)
	if n := len(g.aiReads(t)); n != before {
		t.Fatalf("%s: recorded before the answer went out", method)
	}
	if resp.IsError && resp.Record != nil {
		t.Fatalf("%s: an error answer records a read: %s", method, resp.Text)
	}
	if resp.After != nil {
		resp.After()
	}
	if resp.Record != nil {
		resp.Record()
	}
	return resp, g.aiReads(t)[before:]
}

// messageLines counts the message lines (#n hh:mm) in an answer.
func messageLines(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") && strings.Count(line, ":") >= 2 {
			n++
		}
	}
	return n
}

func TestReadLogRecordsWhatAnswersShowed(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	g.nameClient("Test Client")
	resp, rows := g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 7})
	if len(rows) != 1 || rows[0] != (logRow{"Test Client", seed.Alice, tools.Read, messageLines(resp.Text)}) || rows[0].messages != 7 {
		t.Fatalf("wa_read: %+v\n%s", rows, resp.Text)
	}
	if _, rows := g.callRecorded(t, tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.Alice, "A001")}); len(rows) != 1 || rows[0].messages != 1 || rows[0].chat != seed.Alice || rows[0].tool != tools.GetMessage {
		t.Fatalf("wa_get_message: %+v", rows)
	}
	if _, rows := g.callRecorded(t, tools.ChatContext, tools.ContextIn{Chat: seed.Alice}); len(rows) != 1 || rows[0].messages != 0 || rows[0].tool != tools.ChatContext {
		t.Fatalf("wa_chat_context: %+v", rows)
	}
	resp, rows = g.callRecorded(t, tools.Search, tools.SearchIn{Query: "message"})
	total := 0
	for _, r := range rows {
		if r.chat != seed.Alice && r.chat != seed.GroupA || r.tool != tools.Search {
			t.Fatalf("wa_search recorded %+v", r)
		}
		total += r.messages
	}
	if total == 0 || total != messageLines(resp.Text) {
		t.Fatalf("wa_search: %d recorded, %d shown\n%s", total, messageLines(resp.Text), resp.Text)
	}
	if _, rows := g.callRecorded(t, tools.Overview, tools.OverviewIn{Since: "30d"}); len(rows) == 0 || rows[0].tool != tools.Overview {
		t.Fatalf("wa_overview: %+v", rows)
	}
	// nothing new is still a read of that chat, with 0 messages
	_, _ = g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true})
	if _, rows := g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true}); len(rows) != 1 || rows[0].messages != 0 {
		t.Fatalf("wa_read with nothing new: %+v", rows)
	}
}

// Answers that show no message, error answers and denied chats record
// nothing.
func TestReadLogSkipsWhatShowsNoMessage(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	for _, c := range []struct {
		method string
		in     any
	}{
		{tools.ListChats, tools.ListIn{}},
		{tools.Status, tools.StatusIn{}},
		{tools.MarkChecked, tools.MarkIn{}},
		{tools.Read, tools.ReadIn{Chat: seed.GroupB}},           // denied
		{tools.Read, tools.ReadIn{Chat: seed.Bob}},              // denied
		{tools.Read, tools.ReadIn{Chat: seed.Alice, Before: 1}}, // an error
		{tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.GroupB, "S1")}},
		{tools.Search, tools.SearchIn{Query: "nothingmatchesthis"}},
		{tools.AppChats, tools.AppIn{}},
		{tools.AppAIReads, tools.AppAIReadsIn{}},
	} {
		if _, rows := g.callRecorded(t, c.method, c.in); len(rows) != 0 {
			t.Errorf("%s %+v recorded %+v", c.method, c.in, rows)
		}
	}
}

// Only lines that survived the output cap count.
func TestReadLogCountsOnlySurvivingLines(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	g.cfg.Limits.MaxOutputChars = 1200
	resp, rows := g.callRecorded(t, tools.Search, tools.SearchIn{Query: "message", Limit: 50})
	total := 0
	for _, r := range rows {
		total += r.messages
	}
	if total != messageLines(resp.Text) || total == 0 {
		t.Fatalf("recorded %d, shown %d\n%s", total, messageLines(resp.Text), resp.Text)
	}
}

// No AI tool shows the log: a client name and the counts recorded there never
// appear in any tool answer, and the window's method is not an MCP tool.
func TestReadLogIsNotSeenByTheAI(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	g.nameClient("Zebra Unseen Client")
	_, _ = g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.Alice})
	g.nameClient("")
	for _, d := range tools.Defs {
		if d.Name == tools.AppAIReads || strings.HasPrefix(d.Name, "app.") {
			t.Fatalf("%s is an MCP tool", d.Name)
		}
	}
	for _, c := range []struct {
		method string
		in     any
	}{
		{tools.Status, tools.StatusIn{}}, {tools.Overview, tools.OverviewIn{Since: "30d"}}, {tools.ListChats, tools.ListIn{}},
		{tools.Read, tools.ReadIn{Chat: seed.Alice}}, {tools.Search, tools.SearchIn{Query: "zebra"}}, {tools.Search, tools.SearchIn{Query: "client"}},
		{tools.ChatContext, tools.ContextIn{Chat: seed.Alice}},
	} {
		if resp := g.call(t, c.method, c.in); strings.Contains(resp.Text, "Zebra") {
			t.Errorf("%s shows the read log:\n%s", c.method, resp.Text)
		}
	}
}

// The window's page: newest first, per chat, per client, for one chat or
// one client; names and counts, never message text.
func TestAppAIReads(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	g.nameClient("Client One")
	_, _ = g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.Alice, Limit: 3})
	_, _ = g.callRecorded(t, tools.Read, tools.ReadIn{Chat: seed.GroupA, Limit: 2})
	g.nameClient("Client Two")
	_, _ = g.callRecorded(t, tools.GetMessage, tools.GetIn{ID: g.rid(t, seed.Alice, "A001")})
	get := func(in tools.AppAIReadsIn) AIReads {
		t.Helper()
		resp := g.call(t, tools.AppAIReads, in)
		if resp.IsError {
			t.Fatal(resp.Text)
		}
		if strings.Contains(resp.Text, "alice message") || strings.Contains(resp.Text, "group message") {
			t.Fatalf("message text in the log: %s", resp.Text)
		}
		var out AIReads
		if err := json.Unmarshal([]byte(resp.Text), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := get(tools.AppAIReadsIn{})
	if all.Total != 3 || len(all.Entries) != 3 || all.Since == nil {
		t.Fatalf("all: %+v", all)
	}
	e := all.Entries
	if e[0].Client != "Client Two" || e[0].Tool != tools.GetMessage || e[0].Messages != 1 || e[0].JID != seed.Alice || e[0].Name != "Alice Example" ||
		e[1].JID != seed.GroupA || e[1].Kind != "group" || e[1].Messages != 2 || e[2].Messages != 3 {
		t.Fatalf("entries: %+v", e)
	}
	byChat := get(tools.AppAIReadsIn{Group: "chat"})
	if len(byChat.Chats) != 2 || byChat.Chats[0].JID != seed.Alice || byChat.Chats[0].Reads != 2 || byChat.Chats[0].Messages != 4 ||
		len(byChat.Chats[0].Clients) != 2 || byChat.Chats[0].Clients[0] != "Client Two" {
		t.Fatalf("by chat: %+v", byChat.Chats)
	}
	byClient := get(tools.AppAIReadsIn{Group: "client"})
	if len(byClient.Clients) != 2 || byClient.Clients[0].Client != "Client Two" || byClient.Clients[1].Chats != 2 || byClient.Clients[1].Messages != 5 {
		t.Fatalf("by client: %+v", byClient.Clients)
	}
	one := "Client One"
	if f := get(tools.AppAIReadsIn{Client: &one}); f.Total != 2 || len(f.Entries) != 2 {
		t.Fatalf("one client: %+v", f)
	}
	if f := get(tools.AppAIReadsIn{JID: seed.GroupA}); f.Total != 1 || f.Entries[0].JID != seed.GroupA {
		t.Fatalf("one chat: %+v", f)
	}
	if resp := g.call(t, tools.AppAIReads, tools.AppAIReadsIn{Group: "other"}); !resp.IsError {
		t.Fatal("unknown group accepted")
	}
}
