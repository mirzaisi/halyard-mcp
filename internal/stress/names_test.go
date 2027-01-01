package stress

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// A name as the person says it, on the daemon's real pipe (reader and
// approval manager, as halyard-mcp forwards the AI's calls):
//
//   - the exact name of a readable chat, person or group, makes the draft in
//     one call (no wa_status, wa_list_chats or wa_chat_context first);
//   - a name that fits several readable chats, or only part of one, is
//     refused with their names and ids, so the next call is right;
//   - a chat that exists but is not allowed is answered exactly like one that
//     does not exist, also in that list: two archives, one with the chat
//     "Alex Hidden" (not allowed) and one without it, give the same answers.
func TestNamesDraftInOneCallAndHideUnreadableChats(t *testing.T) {
	par(t)
	needWindows(t)
	withHidden := namesPipe(t, true)
	without := namesPipe(t, false)

	ask := func(cl *ipc.Client, method string, in any) ipc.Response {
		t.Helper()
		resp, err := cl.Call(context.Background(), method, in)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, to := range []string{"Alex Example", "alex example", "Team Example"} {
		resp := ask(withHidden, tools.DraftCreate, approval.DraftIn{To: to, Text: "I'll be there at 7"})
		want := alice.String()
		if strings.HasPrefix(to, "Team") {
			want = groupA.String()
		}
		if resp.IsError || !strings.Contains(resp.Text, "is waiting for the person") || !strings.Contains(resp.Text, "Recipient: "+want) {
			t.Fatalf("draft to %q in one call: %s", to, resp.Text)
		}
		id := regexp.MustCompile(`Draft (\S+) is waiting`).FindStringSubmatch(resp.Text)[1]
		// the person sends it in the window: at most 3 drafts wait at a time
		var v struct{ Hash, Token string }
		open := ask(withHidden, tools.ActionOpen, map[string]any{"id": id, "place": "window"})
		if open.IsError || json.Unmarshal([]byte(open.Text), &v) != nil {
			t.Fatalf("open: %s", open.Text)
		}
		if r := ask(withHidden, tools.ActionApprove, map[string]any{"id": id, "hash": v.Hash, "token": v.Token, "place": "window"}); r.IsError {
			t.Fatalf("send: %s", r.Text)
		}
	}

	// the same answers with and without the hidden chat
	marker := regexp.MustCompile(`wa-data id="[0-9a-f]+"`)
	norm := func(s string) string { return marker.ReplaceAllString(s, `wa-data id="x"`) }
	calls := []struct {
		method string
		in     any
	}{
		{tools.DraftCreate, approval.DraftIn{To: "Alex Hidden", Text: "hi"}},
		{tools.DraftCreate, approval.DraftIn{To: "Alex", Text: "hi"}},
		{tools.DraftCreate, approval.DraftIn{To: "Example", Text: "hi"}},
		{tools.Read, tools.ReadIn{Chat: "Alex Hidden"}},
		{tools.Read, tools.ReadIn{Chat: "Example"}},
		{tools.ChatContext, tools.ContextIn{Chat: "Alex Hidden"}},
		{tools.Search, tools.SearchIn{Query: "dinner", Chat: "Alex Hidden"}},
	}
	for _, c := range calls {
		a, b := ask(withHidden, c.method, c.in), ask(without, c.method, c.in)
		if !a.IsError || norm(a.Text) != norm(b.Text) {
			t.Errorf("%s %+v: a chat that is not allowed answers differently from one that does not exist:\n%s\n---\n%s", c.method, c.in, a.Text, b.Text)
		}
		if strings.Contains(a.Text, carol.User) {
			t.Errorf("%s %+v: the chat that is not allowed is named: %s", c.method, c.in, a.Text)
		}
	}
	// a part of a name or a name several chats share: names and ids, as
	// WhatsApp content, so the next call is right
	resp := ask(withHidden, tools.DraftCreate, approval.DraftIn{To: "Alex", Text: "hi"})
	if !resp.IsError || !regexp.MustCompile(`<wa-data id="[0-9a-f]+">\n- Alex Example \| `+alice.String()+"\n</wa-data").MatchString(resp.Text) {
		t.Errorf("draft to a part of a name: %s", resp.Text)
	}
	resp = ask(withHidden, tools.Read, tools.ReadIn{Chat: "Example"})
	if !resp.IsError || !strings.Contains(resp.Text, "- Alex Example | "+alice.String()) || !strings.Contains(resp.Text, "- Team Example (group) | "+groupA.String()) {
		t.Errorf("read of a name two chats share: %s", resp.Text)
	}
	// a part of the name of exactly one readable chat reads it, as before
	if resp := ask(withHidden, tools.Read, tools.ReadIn{Chat: "Alex"}); resp.IsError || !strings.Contains(resp.Text, alice.String()) {
		t.Errorf("read by a part of the name: %s", resp.Text)
	}
}

// namesPipe is an archive with the readable chats "Alex Example" (a person)
// and "Team Example" (a group), and, when hidden, the chat "Alex Hidden",
// which is not allowed; the daemon's pipe answers for it.
func namesPipe(t *testing.T, hidden bool) *ipc.Client {
	t.Helper()
	s := newStore(t, "")
	var msgs []*archive.Message
	chats := []string{alice.String(), groupA.String()}
	if hidden {
		chats = append(chats, carol.String())
	}
	for ci, chat := range chats {
		for i := 0; i < 5; i++ {
			sender := chat
			if chat == groupA.String() {
				sender = bob.String()
			}
			msgs = append(msgs, &archive.Message{ChatJID: chat, MsgID: fmt.Sprintf("N%d-%d", ci, i), SenderJID: sender, TS: t0.Add(time.Duration(ci*10+i) * time.Minute),
				Kind: "text", Body: fmt.Sprintf("dinner plan %d", i), Source: "live"})
		}
	}
	s.bulk(msgs)
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(archive.UpsertName(ctx, tx, alice.String(), "Alex Example", "Alex", "", ""))
	must(archive.UpsertChat(ctx, tx, groupA.String(), "Team Example", true, ""))
	if hidden {
		must(archive.UpsertName(ctx, tx, carol.String(), "Alex Hidden", "Alex", "", ""))
	}
	must(tx.Commit())
	s.setPolicy("allowlist", []string{"+15550101", groupA.String()}, nil)
	r := s.reader()
	addr := s.serve(r, s.manager(r, &recSender{}))
	cl, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}
