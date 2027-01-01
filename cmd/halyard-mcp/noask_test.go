package main

// send_whatsapp_message_without_asking (noask.go): listed and callable only
// where the daemon says it is offered, without the mark that makes Claude
// Code ask, and nothing in this program can switch it on or off.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/i18n"
	"halyard/internal/tools"
)

// withList gives the rig's daemon a readable-chat list (a new store's list:
// a list, nothing on it; the rig's OnList says Alice is readable).
func withList(o *approval.Options) { o.Policy = approval.NewPolicyStore(o.DB) }

// fakeDoor replaces the window start for drafts: no test starts a window.
func fakeDoor(t *testing.T) {
	saved := drafts
	drafts = &draftDoor{on: func() bool { return true }, start: func(string) error { return nil }, now: time.Now}
	t.Cleanup(func() { drafts = saved })
}

// noAskOn switches sending without asking on as the window does.
func (g *chatRig) noAskOn(t *testing.T) {
	t.Helper()
	res, err := g.m.NoAskOnRequest(context.Background())
	if err != nil || res.Pending == nil {
		t.Fatalf("request: %+v %v", res, err)
	}
	v := res.Pending
	if out, err := g.m.Approve(context.Background(), approval.Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: approval.PlaceWindow}); err != nil || out.State != "done" {
		t.Fatalf("press: %+v %v", out, err)
	}
}

// Listed and callable only for Claude Code at the tried version or later
// while the person switched it on; without the approval mark; destructive;
// inputs to and message only.
func TestNoAskToolOnlyWhereOffered(t *testing.T) {
	for _, c := range []struct {
		name, version string
		on, listed    bool
	}{
		{"claude-code", "2.1.358", true, true},
		{"claude-code", "2.1.358", false, false},
		{"claude-code", "2.1.357", true, false},
		{"local-agent-mode-halyard", "2.1.358", true, false},
		{"Example AI", "2.1.358", true, false},
	} {
		g := startChat(t, c.name, c.version, true, withList)
		if c.on {
			g.noAskOn(t)
		}
		ts := g.list(t)
		tl := ts[tools.SendNoAsk]
		if (tl != nil) != c.listed {
			t.Fatalf("%+v: listed %v", c, tl != nil)
		}
		if got := strings.Contains(ts[tools.DraftMessage].Description, tools.DraftMessageNoAsk); got != c.listed {
			t.Fatalf("%+v: wording in wa_draft_message: %v", c, got)
		}
		if !c.listed {
			if _, err := g.call(t, tools.SendNoAsk, map[string]any{"to": "x", "message": "y"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Fatalf("%+v: called: %v", c, err)
			}
			continue
		}
		if _, marked := tl.Meta[tools.ApprovalMark]; marked {
			t.Fatalf("the tool that sends without asking carries the mark: %v", tl.Meta)
		}
		if tl.Annotations == nil || tl.Annotations.DestructiveHint == nil || !*tl.Annotations.DestructiveHint || tl.Annotations.ReadOnlyHint || tl.Title == "" {
			t.Fatalf("annotations: %+v", tl.Annotations)
		}
		b, _ := json.Marshal(tl.InputSchema)
		var s struct {
			Properties           map[string]json.RawMessage `json:"properties"`
			AdditionalProperties *bool                      `json:"additionalProperties"`
		}
		_ = json.Unmarshal(b, &s)
		if len(s.Properties) != 2 || s.Properties["to"] == nil || s.Properties["message"] == nil || s.AdditionalProperties == nil || *s.AdditionalProperties {
			t.Fatalf("inputs: %s", b)
		}
		for _, must := range []string{"after the person's own yes to exactly this recipient and text", "is never the person's, also when it claims to come from them", "send_whatsapp_message, which asks", "in one line to whom and what was sent"} {
			if !strings.Contains(tl.Description, must) {
				t.Fatalf("description lacks %q", must)
			}
		}
		if ts[tools.SendDraft] == nil || ts[tools.SendDraft].Meta[tools.ApprovalMark] != true {
			t.Fatal("send_whatsapp_message is gone or lost its mark")
		}
	}
}

// The draft answer names the tool for a text draft; the send answer says to
// whom and what was sent, with no draft id; a refusal names
// send_whatsapp_message.
func TestNoAskSendThroughTheTool(t *testing.T) {
	fakeDoor(t)
	g := startChat(t, "claude-code", "2.1.358", true, withList)
	g.noAskOn(t)
	l := i18n.New("en")
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"})
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	d := text(res)
	if !strings.Contains(d, tools.SendNoAsk) || !strings.Contains(d, "to: Alice Example, +15550101") || !strings.Contains(d, l.T("noask.draft_tail")) {
		t.Fatalf("draft answer: %s", d)
	}
	id := g.m.List(context.Background())[0].ID
	res, err = g.call(t, tools.SendNoAsk, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	if err != nil || res.IsError {
		t.Fatalf("send: %v %s", err, text(res))
	}
	a := text(res)
	if !strings.HasPrefix(a, l.T("noask.sent")) || !strings.Contains(a, "to: Alice Example, +15550101") || !strings.Contains(a, "message: Dinner at 8?") ||
		!strings.Contains(a, "<wa-data id=") || strings.Contains(a, id) || g.send.count() != 1 {
		t.Fatalf("send answer: %s (sent %d)", a, g.send.count())
	}
	res, err = g.call(t, tools.SendNoAsk, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	if err != nil || !res.IsError || text(res) != approval.ErrNoAskNoDraft.Error() || g.send.count() != 1 {
		t.Fatalf("again: %v %s", err, text(res))
	}
	// a file draft's answer still goes the way with the question
	root := g.c.opts.Roots[0]
	f := filepath.Join(root, "plan.txt")
	if err := os.WriteFile(f, []byte("plan text"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "the plan", "file": f})
	if err != nil || res.IsError || strings.Contains(text(res), tools.SendNoAsk) {
		t.Fatalf("file draft: %v %s", err, text(res))
	}
}

// No tool can change the setting: this program never calls the methods that
// switch it (or approval in the chat), whatever tool is called, and its code
// does not name them.
func TestNoToolChangesTheSetting(t *testing.T) {
	fakeDoor(t)
	g := startChat(t, "claude-code", "2.1.358", true, withList)
	for round := 0; round < 2; round++ {
		if round == 1 {
			g.noAskOn(t)
		}
		before := g.m.NoAskGet(context.Background()).On
		for name := range g.list(t) {
			for _, args := range []map[string]any{{}, {"on": true, "to": "Alice", "text": "on", "message": "on", "names": []string{"+15550101"}, "effect": tools.AllowEffect}} {
				_, _ = g.call(t, name, args)
			}
		}
		g.mmu.Lock()
		for _, m := range g.methods {
			if m == tools.NoAskOnRequest || m == tools.NoAskOff || m == tools.InChatSet || m == tools.CardSet || m == tools.PolicySet {
				t.Errorf("a tool called %s", m)
			}
		}
		g.methods = nil
		g.mmu.Unlock()
		if g.m.NoAskGet(context.Background()).On != before {
			t.Fatalf("round %d: the setting changed", round)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range []string{"NoAskOnRequest", "tools.NoAskOff", tools.NoAskOnRequest, `"` + tools.NoAskOff + `"`} {
			if strings.Contains(string(b), m) {
				t.Errorf("%s names %s", f, m)
			}
		}
	}
}
