package appshell

// End to end in a clean temporary folder, with the fake WhatsApp client and
// made-up data only: setup (halyard setup registers an AI client), linking
// through the window (the fake's made-up code, then it links), choosing
// chats, an MCP client over stdio running the real halyard-mcp program that
// reads an allowed chat and fails on a denied one, a draft, the signature in
// the window (test authenticator), one fake send, and the same assertion
// replayed and refused.

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/cli"
	"halyard/internal/paths"
	"halyard/internal/setup"
	"halyard/internal/tools"
)

func mcpText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestEndToEndInACleanFolder(t *testing.T) {
	if testing.Short() {
		t.Skip("builds halyard-mcp")
	}
	e := newTestEnv(t)
	sh, ev := newShell(e)
	sh.Setup = testSetup(t, e)

	// 1. Setup without the window: halyard-mcp is built into the install's
	// bin, and `halyard setup --register cursor` points the client at it.
	mcpBin := filepath.Join(e.bin, "halyard-mcp")
	if runtime.GOOS == "windows" {
		mcpBin += ".exe"
	}
	build := exec.Command("go", "build", "-o", mcpBin, "halyard/cmd/halyard-mcp")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build halyard-mcp: %v\n%s", err, out)
	}
	var out bytes.Buffer
	ce := cli.Env{Setup: sh.Setup.Env, Paths: paths.At(e.home, ""), Out: &out, Err: &out,
		Run: func([]string) error { return nil }}
	if code := cli.Main([]string{"setup", "--json", "--register", "cursor"}, ce); code != 0 {
		t.Fatalf("halyard setup: %d %s", code, out.String())
	}
	cursor, _ := setup.ClientByID("cursor")
	if b, _ := os.ReadFile(cursor.Path(sh.Setup.Env)); !strings.Contains(string(b), "halyard-mcp") {
		t.Fatalf("client config: %s", b)
	}

	// 2. Linking through the window: the daemon starts unlinked, the page
	// gets the code's grid, the fake links after a moment.
	t.Setenv(envUnpaired, "1")
	t.Setenv(envLinkAfter, "3000") // longer than the window's one-second poll, so the code is shown
	startDaemon(t, e, sh)
	waitFor(t, "not_linked", func() bool { return get(okData(t, page(t, sh, "state", nil)), "link", "state") == "not_linked" })
	if r := okData(t, page(t, sh, "pairStart", nil)); r["ok"] != true {
		t.Fatalf("pairStart: %v", r)
	}
	waitFor(t, "pair.code", func() bool { return ev.has("pair.code", "") })
	waitFor(t, "pair.success", func() bool { return ev.has("pair.success", "") })
	waitFor(t, "linked state", func() bool {
		return get(okData(t, page(t, sh, "state", nil)), "link", "state") == "connected"
	})
	waitFor(t, "the made-up chats", func() bool {
		r := page(t, sh, "chats", nil)
		return r.OK && len(pageList(t, r)) > 0
	})

	// 3. Choosing chats: one confirmed press in the window.
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen: %v", r)
	}

	// 4. An MCP client over stdio, starting halyard-mcp as the client config
	// says (the data folder comes from HALYARD_HOME, as for a test install).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.Command(mcpBin)
	cmd.Env = append(os.Environ(), "HALYARD_HOME="+e.home, "HALYARD_PIPE=")
	client := mcp.NewClient(&mcp.Implementation{Name: "Example AI", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("MCP over stdio: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.Read, Arguments: map[string]any{"chat": "15550101", "limit": 5}})
	if err != nil || res.IsError || !strings.Contains(mcpText(res), "<wa-data") {
		t.Fatalf("allowed chat: %v %s", err, mcpText(res))
	}
	res, err = sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.Read, Arguments: map[string]any{"chat": "120363000000000002@g.us"}})
	if err != nil || !res.IsError || strings.Contains(mcpText(res), "Secret") {
		t.Fatalf("denied chat: %v %s", err, mcpText(res))
	}

	// 5. A draft from the AI, shown in the window, sent once by a press.
	res, err = sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.DraftMessage, Arguments: map[string]any{"to": "+1 555 0101", "text": "End to end, made up"}})
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, mcpText(res))
	}
	var id string
	waitFor(t, "the draft in the window", func() bool {
		for _, d := range pageList(t, page(t, sh, "drafts", nil)) {
			if d["text"] == "End to end, made up" {
				id, _ = d["id"].(string)
				return d["client"] == "Example AI"
			}
		}
		return false
	})
	d := openDraft(t, sh, id)
	if r := sendRes(t, sh, id, d.Hash); r["ok"] != true {
		t.Fatalf("send: %v", r)
	}
	if n := e.sent(); n != 1 {
		t.Fatalf("sent %d", n)
	}

	// 6. The same press again, straight on the pipe with a value the window
	// never had: refused, nothing sent.
	r := e.pipeCall("action.approve", map[string]any{"id": id, "hash": d.Hash, "token": strings.Repeat("A", 43), "place": "window"})
	if !r.IsError {
		t.Fatalf("replay accepted: %s", r.Text)
	}
	if n := e.sent(); n != 1 {
		t.Fatalf("replay sent: %d", n)
	}
	res, err = sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.DraftStatus, Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("draft status: %v %s", err, mcpText(res))
	}
	// 7. No MCP tool the AI sees can open or press a draft.
	lt, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range lt.Tools {
		if strings.Contains(tl.Name, "approve") || strings.Contains(tl.Name, "open") && tl.Name != tools.OpenMedia || strings.Contains(tl.Name, "send") {
			t.Fatalf("the AI sees a tool %q", tl.Name)
		}
	}
}
