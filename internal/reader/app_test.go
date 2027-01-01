package reader

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"halyard/internal/tools"
	"halyard/test/seed"
)

// The window's methods list chats with their readability and counts, never
// message text, and are not MCP tools.
func TestAppMethodsForTheWindow(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	for _, d := range tools.Defs {
		if AppMethods[d.Name] != nil {
			t.Fatalf("%s is both an MCP tool and a window method", d.Name)
		}
	}
	for m := range AppMethods {
		for _, bad := range []string{"send", "approve", "delete", "widen", "resume", "policy", "credential", "pair", "logout", "mark"} {
			if strings.Contains(strings.ToLower(m), bad) {
				t.Fatalf("window method %q", m)
			}
		}
	}

	resp := g.call(t, tools.AppChats, tools.AppIn{})
	if resp.IsError || strings.Contains(resp.Text, "SECRET") || strings.Contains(resp.Text, "must not be read") {
		t.Fatalf("app.chats: %.300s", resp.Text)
	}
	var chats []AppChat
	if err := json.Unmarshal([]byte(resp.Text), &chats); err != nil {
		t.Fatal(err)
	}
	by := map[string]AppChat{}
	for _, c := range chats {
		by[c.JID] = c
		if strings.HasSuffix(c.JID, "@broadcast") {
			t.Fatalf("status listed: %+v", c)
		}
	}
	if a := by[seed.Alice]; !a.Readable || a.Number != "+15550101" || a.Kind != "direct" || a.Messages == 0 || a.LastAt == nil {
		t.Fatalf("Alice %+v", a)
	}
	if s := by[seed.GroupB]; s.Readable || s.Kind != "group" || s.NameSource != "group" || s.Members != nil {
		t.Fatalf("Secret Group %+v", s)
	}
	if b := by[seed.Bob]; b.Readable {
		t.Fatalf("denied Bob readable: %+v", b)
	}

	var st AppStats
	if r := g.call(t, tools.AppStats, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &st) != nil {
		t.Fatalf("app.stats: %s", r.Text)
	}
	if st.Messages == 0 || st.Readable != 2 || st.Since == nil {
		t.Fatalf("stats %+v", st)
	}
	var h AppHistory
	if r := g.call(t, tools.AppHistory, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &h) != nil || h.State != "done" || h.Pct != 100 {
		t.Fatalf("app.history: %s", r.Text)
	}

	// "done" needs messages, nothing waiting and a quiet minute after the last chunk
	hist := func() AppHistory {
		t.Helper()
		var x AppHistory
		if r := g.call(t, tools.AppHistory, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &x) != nil {
			t.Fatalf("app.history: %s", r.Text)
		}
		return x
	}
	if _, err := g.r.DB.Exec(`INSERT INTO history_queue (notif_msg_id, notification, received_at) VALUES ('n', x'00', 1)`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		status, want string
		ago          time.Duration
	}{{"done", "loading", 5 * time.Second}, {"done", "done", 2 * time.Minute}, {"pending", "loading", 2 * time.Minute}, {"retry", "loading", 2 * time.Minute}} {
		if _, err := g.r.DB.Exec(`UPDATE history_queue SET status = ?, done_at = ?`, c.status, time.Now().Add(-c.ago).Unix()); err != nil {
			t.Fatal(err)
		}
		if x := hist(); x.State != c.want || (x.Pct == 100) != (c.want == "done") {
			t.Errorf("history %s %s ago: %+v, want %s", c.status, c.ago, x, c.want)
		}
	}

	// readability for the approval screen
	ctx := context.Background()
	for jid, want := range map[string]bool{seed.Alice: true, seed.GroupA: true, seed.GroupB: false, seed.Bob: false, "15550177@s.whatsapp.net": false} {
		if got, err := g.r.Readable(ctx, jid); err != nil || got != want {
			t.Errorf("Readable(%s) = %v %v, want %v", jid, got, err, want)
		}
	}

	// the test read: nothing until a wa_read of the chat answered
	if r := g.call(t, tools.AppReads, tools.AppReadsIn{JID: seed.Alice}); r.Text != "{}" {
		t.Fatalf("before a read: %s", r.Text)
	}
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.GroupB}); !r.IsError {
		t.Fatal("denied chat read")
	}
	if r := g.call(t, tools.AppReads, tools.AppReadsIn{JID: seed.GroupB}); r.Text != "{}" {
		t.Fatalf("a refused read counts: %s", r.Text)
	}
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: "+1 555 0101", Limit: 5}); r.IsError {
		t.Fatal(r.Text)
	}
	var cr ChatRead
	if r := g.call(t, tools.AppReads, tools.AppReadsIn{JID: seed.Alice}); json.Unmarshal([]byte(r.Text), &cr) != nil || cr.At == 0 || cr.Count == 0 {
		t.Fatalf("after a read: %s", r.Text)
	}
	// a client name needs a pipe connection
	if r := g.call(t, tools.MCPClient, tools.MCPClientIn{Name: "Example AI"}); !r.IsError {
		t.Fatal("mcp.client without a connection")
	}
}

// The chooser card's flags: a denied chat is changed only in the window
// (Window), one that is merely not on the list can be chosen, and the
// window's own answer carries neither flag.
func TestAppChatsForTheChooserCard(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	chats, err := g.r.AppChats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]AppChat{}
	for _, c := range chats {
		by[c.JID] = c
	}
	// a stranger chose the push name "Alice Example": the card shows numbers
	if a := by[seed.Alice]; !a.Readable || a.Window || !a.Twin {
		t.Fatalf("Alice %+v", a)
	}
	if x := by[seed.Stranger]; x.Readable || x.Window || x.NameSource != "self" || !x.Twin {
		t.Fatalf("the stranger %+v", x)
	}
	if b := by[seed.Bob]; b.Readable || !b.Window {
		t.Fatalf("denied Bob can be chosen on a card: %+v", b)
	}
	if s := by[seed.GroupB]; s.Readable || s.Window {
		t.Fatalf("Secret Group cannot be chosen: %+v", s)
	}
	resp := g.call(t, tools.AppChats, tools.AppIn{})
	if strings.Contains(resp.Text, "window") || strings.Contains(resp.Text, "twin") {
		t.Fatalf("app.chats carries the card's flags: %.200s", resp.Text)
	}
}
