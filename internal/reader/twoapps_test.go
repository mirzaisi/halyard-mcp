package reader

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// app is one AI app on its own pipe connection, named as halyard-mcp names
// it (mcp.client).
func app(t *testing.T, g *rig, name string) func(method string, in any) ipc.Response {
	t.Helper()
	ctx, done := ipc.WithConn(context.Background())
	t.Cleanup(done)
	call := func(method string, in any) ipc.Response {
		b, _ := json.Marshal(in)
		return g.r.Call(ctx, method, b)
	}
	if r := call(tools.MCPClient, tools.MCPClientIn{Name: name}); r.IsError {
		t.Fatal(r.Text)
	}
	return call
}

func addLive(t *testing.T, g *rig, id, body string, at time.Duration) {
	t.Helper()
	tx, _ := g.db.Begin()
	if _, _, err := archive.InsertMessage(context.Background(), tx, &archive.Message{ChatJID: seed.Alice, MsgID: id, SenderJID: seed.Alice,
		TS: seed.Base.Add(at), Kind: "text", Body: body, Source: "live"}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
}

// Two AI apps used at once.
// A runs wa_overview, a message arrives, B runs wa_overview and sees it;
// A's wa_mark_checked without upto covers only what A's overview showed,
// so A's next overview still shows the message. The mark itself stays
// shared. Before, the default was the last overview of any app, and A was
// told "No new messages".
func TestSecondAppsOverviewDoesNotMoveFirstAppsMark(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	a, b := app(t, g, "App A"), app(t, g, "App B")
	if r := a(tools.Overview, tools.OverviewIn{}); r.IsError {
		t.Fatal(r.Text)
	}
	addLive(t, g, "TWO1", "only app B saw this message", 80*time.Hour)
	if r := b(tools.Overview, tools.OverviewIn{}); !strings.Contains(r.Text, "only app B saw this message") {
		t.Fatalf("B's overview misses the new message:\n%s", r.Text)
	}
	if r := a(tools.MarkChecked, tools.MarkIn{}); r.IsError {
		t.Fatal(r.Text)
	}
	if r := a(tools.Overview, tools.OverviewIn{}); !strings.Contains(r.Text, "only app B saw this message") {
		t.Fatalf("A's mark covered a message only B was shown:\n%s", r.Text)
	}
	// one shared mark: B marking what it saw moves it for both
	if r := b(tools.MarkChecked, tools.MarkIn{}); r.IsError {
		t.Fatal(r.Text)
	}
	if r := a(tools.Overview, tools.OverviewIn{}); strings.Contains(r.Text, "only app B saw this message") {
		t.Fatalf("the mark is not shared:\n%s", r.Text)
	}
}

// new_only is per app: once A has read a chat's new messages, B still gets
// them as new. An app's first new_only read starts from the shared position
// (the one from before this change), not from the start of the chat.
func TestNewOnlyPerApp(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	// the shared position, as an earlier version left it
	g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true})
	a, b := app(t, g, "App A"), app(t, g, "App B")
	addLive(t, g, "NEW1", "a new message for both apps", 80*time.Hour)
	if r := a(tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true}); !strings.Contains(r.Text, "a new message for both apps") || strings.Contains(r.Text, "alice message 1\n") {
		t.Fatalf("A: %s", r.Text)
	}
	if r := a(tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true}); !strings.Contains(r.Text, "No new messages") {
		t.Fatalf("A's second read: %s", r.Text)
	}
	r := b(tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true})
	if !strings.Contains(r.Text, "a new message for both apps") {
		t.Fatalf("B lost the new message to A:\n%s", r.Text)
	}
	if strings.Count(r.Text, "\n#") > 3 {
		t.Fatalf("B started from the start of the chat, not from the shared position:\n%s", r.Text)
	}
	// an app without a name keeps the shared position, which the named
	// apps did not move
	if r := g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true}); !strings.Contains(r.Text, "a new message for both apps") {
		t.Fatalf("the shared position moved with a named app:\n%s", r.Text)
	}
}
