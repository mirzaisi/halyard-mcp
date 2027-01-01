package appshell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/setup"
	"halyard/internal/tools"
)

// testSetup is a made-up home folder for the AI-client operations.
func testSetup(t *testing.T, e *testEnv) *Setup {
	t.Helper()
	home := filepath.Join(e.home, "person")
	env := setup.Env{OS: runtime.GOOS, Home: home, AppData: filepath.Join(home, "AppData", "Roaming"),
		LocalAppData: filepath.Join(home, "AppData", "Local"), XDGConfigHome: filepath.Join(home, ".config"), UID: os.Getuid()}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &Setup{Env: env, Server: setup.Server{Name: setup.DefaultServerName, Command: filepath.Join(e.bin, "halyard-mcp.exe")}}
}

func pageList(t *testing.T, r Reply) []map[string]any {
	t.Helper()
	if !r.OK {
		t.Fatalf("not ok: %v", r.Error)
	}
	var out []map[string]any
	if err := json.Unmarshal(r.Data.(json.RawMessage), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// aiConn is one pipe connection as halyard-mcp keeps it: it names its AI
// client (mcp.client) and then calls tools.
type aiConn struct {
	t *testing.T
	c *ipc.Client
}

func newAIConn(t *testing.T, e *testEnv, client string) *aiConn {
	t.Helper()
	c, err := ipc.Dial(e.pipe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	a := &aiConn{t: t, c: c}
	if r := a.call(tools.MCPClient, tools.MCPClientIn{Name: client}); r.IsError {
		t.Fatalf("mcp.client: %s", r.Text)
	}
	return a
}

func (a *aiConn) call(method string, in any) ipc.Response {
	a.t.Helper()
	r, err := a.c.Call(context.Background(), method, in)
	if err != nil {
		a.t.Fatalf("%s: %v", method, err)
	}
	return r
}

// The window's lists and the setup step against the real test daemon
// (internal/trial, wired as the daemon is): chats with their readability,
// statistics, history, the linked account, the AI clients through
// internal/setup, the test read, and a draft's plain context (client,
// readability, number).
func TestWindowListsAndSetupAgainstRealDaemon(t *testing.T) {
	e := newTestEnv(t)
	sh, ev := newShell(e)
	sh.Setup = testSetup(t, e)
	startDaemon(t, e, sh)
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen in the first run: %v", r)
	}

	chats := pageList(t, page(t, sh, "chats", nil))
	byJID := map[string]map[string]any{}
	for _, c := range chats {
		byJID[c["jid"].(string)] = c
		if strings.HasSuffix(c["jid"].(string), "@broadcast") {
			t.Errorf("status listed as a chat: %v", c)
		}
	}
	alice, secret := byJID["15550101@s.whatsapp.net"], byJID["120363000000000002@g.us"]
	if alice == nil || alice["readable"] != true || alice["number"] != "+15550101" || alice["kind"] != "direct" || alice["messages"].(float64) < 1 {
		t.Fatalf("Alice: %v (chats %d)", alice, len(chats))
	}
	if secret == nil || secret["readable"] != false || secret["kind"] != "group" || secret["members"] != nil {
		t.Fatalf("secret group: %v", secret)
	}

	st := okData(t, page(t, sh, "stats", nil))
	if st["messages"].(float64) < 1 || st["readable"] != float64(1) || st["store_bytes"].(float64) <= 0 {
		t.Fatalf("stats %v", st)
	}
	if h := okData(t, page(t, sh, "history", nil)); h["state"] != "done" || h["pct"] != float64(100) || h["messages"].(float64) < 1 {
		t.Fatalf("history %v", h)
	}
	state := okData(t, page(t, sh, "state", nil))
	if get(state, "account", "number") != "+15550100" || get(state, "link", "device_name") != "Halyard" || get(state, "link", "last_message_at") == nil {
		t.Fatalf("link and account: %v %v", state["link"], state["account"])
	}

	// AI clients: listed, registered, the snippet names halyard-mcp, removed.
	cl := pageList(t, page(t, sh, "clients", nil))
	var cursor map[string]any
	for _, c := range cl {
		if c["id"] == "cursor" {
			cursor = c
		}
	}
	if cursor == nil || cursor["registered"] != false {
		t.Fatalf("clients %v", cl)
	}
	if r := okData(t, page(t, sh, "register", map[string]string{"id": "cursor"})); r["ok"] != true {
		t.Fatalf("register %v", r)
	}
	for _, c := range pageList(t, page(t, sh, "clients", nil)) {
		if c["id"] == "cursor" && c["registered"] != true {
			t.Fatalf("not registered: %v", c)
		}
	}
	if sn := okData(t, page(t, sh, "snippet", nil)); !strings.Contains(sn["text"].(string), "halyard-mcp") {
		t.Fatalf("snippet %v", sn)
	}
	if r := okData(t, page(t, sh, "unregister", map[string]string{"id": "cursor"})); r["ok"] != true {
		t.Fatalf("unregister %v", r)
	}
	if r := page(t, sh, "register", map[string]string{"id": "no-such-client"}); r.OK || r.Error.Code != codeInvalid {
		t.Fatalf("unknown client: %+v", r)
	}

	// The test read: the window waits, an AI client reads the chat, the page
	// gets one client.read event with the client's name and the count.
	if r := okData(t, page(t, sh, "testRead", map[string]string{"jid": "15550101@s.whatsapp.net"})); r["ok"] != true {
		t.Fatalf("testRead %v", r)
	}
	ai := newAIConn(t, e, "Example AI")
	if r := ai.call(tools.Read, tools.ReadIn{Chat: "15550101", Limit: 5}); r.IsError {
		t.Fatalf("read: %s", r.Text)
	}
	var read Event
	waitFor(t, "client.read", func() bool {
		ev.mu.Lock()
		defer ev.mu.Unlock()
		for _, x := range ev.all {
			if x["type"] == "client.read" {
				read = x
				return true
			}
		}
		return false
	})
	if read["jid"] != "15550101@s.whatsapp.net" || read["client"] != "Example AI" || read["count"].(int) < 1 {
		t.Fatalf("client.read %v", read)
	}
	// a denied chat cannot be read, and gives no event either
	if r := ai.call(tools.Read, tools.ReadIn{Chat: "120363000000000002@g.us"}); !r.IsError {
		t.Fatalf("denied chat read: %s", r.Text)
	}

	// A draft from that client: the approval screen gets its name, whether
	// the AI can read the chat, and the number.
	for _, c := range []struct {
		to       string
		readable bool
	}{{"+15550101", true}, {"120363000000000002@g.us", false}} {
		if r := ai.call(tools.DraftCreate, map[string]any{"to": c.to, "text": "context " + c.to}); r.IsError {
			t.Fatalf("draft to %s: %s", c.to, r.Text)
		}
		var found *Draft
		for _, raw := range pageList(t, page(t, sh, "drafts", nil)) {
			b, _ := json.Marshal(raw)
			var d Draft
			_ = json.Unmarshal(b, &d)
			if d.Text == "context "+c.to {
				found = &d
			}
		}
		if found == nil || found.Client != "Example AI" || found.To.Readable == nil || *found.To.Readable != c.readable {
			t.Fatalf("draft to %s: %+v", c.to, found)
		}
		if c.readable && found.To.Number != "+15550101" {
			t.Fatalf("number %q", found.To.Number)
		}
	}
}

// The config snippet the window shows names the halyard-mcp next to the
// window, in Halyard\bin as README.md says, by its full path.
func TestSnippetNamesTheInstalledMCP(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Halyard")
	window := filepath.Join(home, "bin", "halyard.exe")
	p := paths.At(filepath.Dir(filepath.Dir(window)), "") // what paths.Resolve does with the window's own path
	su, err := SetupFor(p.Bin)
	if err != nil {
		t.Skip("no user folders here:", err)
	}
	sh := &Shell{Pipe: `\.\pipe\halyard-appshell-test-none-setup`, Setup: su}
	t.Cleanup(sh.Close)
	sn := okData(t, page(t, sh, "snippet", nil))
	var cfg struct {
		MCPServers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(sn["text"].(string)), &cfg); err != nil {
		t.Fatalf("snippet is not JSON: %v\n%s", err, sn["text"])
	}
	want := filepath.Join(home, "bin", "halyard-mcp")
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if got := cfg.MCPServers["halyard"].Command; got != want {
		t.Fatalf("snippet command %q, want %q", got, want)
	}
}
