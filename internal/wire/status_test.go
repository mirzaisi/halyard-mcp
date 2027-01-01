package wire

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/seal"
	"halyard/internal/tools"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
)

// wa_status names Allow in Claude's question, and sending without asking,
// only to a client that is offered them (review 103, F4): with both
// switches on, Claude Desktop, an unknown client and an older Claude Code
// get the plain drafts sentence; only a current Claude Code gets both.
// The daemon is wired as Serve wires it, with the fake client and made-up
// numbers; it never connects to WhatsApp.
func TestStatusNamesOnlyWhatTheClientIsOffered(t *testing.T) {
	home := t.TempDir()
	p := paths.At(home, frontAddr(t))
	if err := p.MkdirAll(); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	vault, err := seal.New(key)
	if err != nil {
		t.Fatal(err)
	}
	lg, err := daemon.NewLogger(p.Logs)
	if err != nil {
		t.Fatal(err)
	}
	cli := fake.New(types.NewJID("15550100", types.DefaultUserServer), types.NewJID("10000000000100", types.HiddenUserServer))
	d := daemon.New(p, &config.Cached{Path: p.Config}, db, lg, vault, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	ps := approval.NewPolicyStore(db)
	d.Rules, d.ListSet = ps.Rules, ps.ListSet
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Errorf("daemon did not stop")
		}
		lg.Close()
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if st, _ := d.State(); st == "connecting" || st == "connected" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cli.Emit(&events.Connected{})
	stop, parts, err := Serve(ctx, d, ps, p, Options{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	m, r := parts.Approvals, parts.Reader

	// a readable list that is a list, then both switches on, as the window does
	press := func(v *approval.View) {
		t.Helper()
		o, err := m.Open(ctx, v.ID, approval.PlaceWindow)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := m.Approve(ctx, approval.Press{ID: v.ID, Hash: o.Hash, Token: o.Token, Place: approval.PlaceWindow}); err != nil || out.State != "done" {
			t.Fatalf("press: %+v %v", out, err)
		}
	}
	res, err := m.PolicySet(ctx, policy.Rules{Mode: policy.ModeAllowlist, Allow: []string{"15550101@s.whatsapp.net"}, Deny: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if res.State == "needs_approval" {
		press(res.Pending)
	}
	if _, err := m.InChatSet(ctx, true); err != nil {
		t.Fatal(err)
	}
	if res, err = m.NoAskOnRequest(ctx); err != nil {
		t.Fatal(err)
	}
	press(res.Pending)

	l := i18n.New("en")
	for _, c := range []struct {
		name, version string
		offered       bool
	}{
		{"local-agent-mode-halyard", "1.0.0", false}, // Claude Desktop
		{"Example AI", "3.0.0", false},
		{tools.InChatClient, "2.1.357", false},
		{tools.InChatClient, tools.InChatMinVersion, true},
	} {
		cctx, closeConn := ipc.WithConn(ctx)
		in, _ := json.Marshal(tools.MCPClientIn{Name: c.name, Version: c.version})
		if resp := r.Call(cctx, tools.MCPClient, in); resp.IsError {
			t.Fatalf("%s %s: %s", c.name, c.version, resp.Text)
		}
		if s := m.NoAskGet(cctx); !s.On || s.Offered != c.offered {
			t.Fatalf("%s %s: sending without asking %+v", c.name, c.version, s)
		}
		in, _ = json.Marshal(tools.StatusIn{})
		s := r.Call(cctx, tools.Status, in).Text
		closeConn()
		chat, noask := strings.Contains(s, l.T("status.sending_drafts_chat")), strings.Contains(s, l.T("status.noask"))
		if c.offered && (!chat || !noask) {
			t.Fatalf("%s %s: not named though offered: %s", c.name, c.version, s)
		}
		if !c.offered && (chat || noask || !strings.Contains(s, l.T("status.sending_drafts")) ||
			strings.Contains(s, "Claude's question") || strings.Contains(s, "send_whatsapp_message_without_asking")) {
			t.Fatalf("%s %s: names what it is not offered: %s", c.name, c.version, s)
		}
	}
}
