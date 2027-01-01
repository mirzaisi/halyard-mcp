package appshell

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/ipc"
)

// listState is the state the window's list of drafts gives id, "" when the
// list does not hold it.
func listState(t *testing.T, sh *Shell, id string) string {
	t.Helper()
	for _, d := range pageList(t, page(t, sh, "drafts", nil)) {
		if d["id"] == id {
			s, _ := d["state"].(string)
			return s
		}
	}
	return ""
}

// cardOpen opens a draft as the Send card in the AI chat does.
func cardOpen(t *testing.T, e *testEnv, id string) view {
	t.Helper()
	var cv view
	if err := json.Unmarshal([]byte(e.pipeCall("action.open", map[string]string{"id": id, "place": "card"}).Text), &cv); err != nil {
		t.Fatal(err)
	}
	return cv
}

// A draft the window shows ends in another view, or by a restart: the
// window names the outcome the daemon recorded, never "nothing was sent" for
// a draft that went out (review-5 M1). Real daemon, fake WhatsApp client.
func TestDraftEndedElsewhereSaysWhatHappened(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen: %v", r)
	}
	if r := e.pipeCall("card.set", map[string]bool{"on": true}); r.IsError {
		t.Fatal(r.Text)
	}

	// sent on the card
	sent := e.draft("Sent on the card")
	openDraft(t, sh, sent) // the one-draft screen shows it
	cv := cardOpen(t, e, sent)
	r := e.pipeCall("action.approve", map[string]any{"id": cv.ID, "hash": cv.Hash, "token": cv.Token, "place": "card",
		"shown": map[string]any{"recipient": cv.Recipient, "name": cv.Name, "text": cv.Text, "file_sha256": cv.FileSHA256}})
	if r.IsError || !strings.Contains(r.Text, "sent") || e.sent() != 1 {
		t.Fatalf("card press: %s (sent %d)", r.Text, e.sent())
	}
	if st := listState(t, sh, sent); st != "sent" {
		t.Fatalf("the list says %q for a draft sent on the card", st)
	}
	if d := openDraft(t, sh, sent); d.State != "sent" {
		t.Fatalf("opened by id: %q", d.State)
	}

	// declined on the card
	declined := e.draft("Declined on the card")
	page(t, sh, "drafts", nil)
	cv = cardOpen(t, e, declined)
	if r := e.pipeCall("action.decline", map[string]string{"id": cv.ID, "hash": cv.Hash, "token": cv.Token, "place": "card"}); r.IsError {
		t.Fatal(r.Text)
	}
	if st := listState(t, sh, declined); st != "declined" {
		t.Fatalf("declined on the card: %q", st)
	}

	// replaced by the AI
	old := e.draft("The AI's first try")
	page(t, sh, "drafts", nil)
	if r := e.pipeCall("draft.create", map[string]any{"to": "+15550101", "text": "The AI's second try", "replaces": old}); r.IsError {
		t.Fatal(r.Text)
	}
	if st := listState(t, sh, old); st != "replaced" {
		t.Fatalf("replaced by the AI: %q", st)
	}

	// changed on the card: it waits on as the newer revision, no outcome
	changed := e.draft("Changed on the card")
	page(t, sh, "drafts", nil)
	cv = cardOpen(t, e, changed)
	if r := e.pipeCall("draft.edit", map[string]any{"id": cv.ID, "hash": cv.Hash, "token": cv.Token, "place": "card", "text": "the card's text"}); r.IsError {
		t.Fatal(r.Text)
	}
	if st := listState(t, sh, changed); st != "" {
		t.Fatalf("changed on the card: %q, want no outcome", st)
	}
	if d := openDraft(t, sh, changed); d.State != "pending" || d.ID == changed || d.Text != "the card's text" {
		t.Fatalf("opened by id after the card's change: %+v", d)
	}
	// a real restart: the waiting drafts (this one, the AI's second try and
	// the card's revision) are dropped, and the daemon recorded so
	gone := e.draft("Waiting at the restart")
	page(t, sh, "drafts", nil)
	e.stopDaemon()
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("restart: %v", r)
	}
	if st := listState(t, sh, gone); st != "gone" {
		t.Fatalf("after a restart: %q", st)
	}
	// what the window learned before stays, and nothing says "untold"
	for _, d := range pageList(t, page(t, sh, "drafts", nil)) {
		if d["state"] == "untold" {
			t.Fatalf("untold after the daemon answered: %v", d["id"])
		}
	}
	if st := listState(t, sh, sent); st != "sent" {
		t.Fatalf("the sent draft after the restart: %q", st)
	}
}

// The daemon's record decides; where it has none, or does not answer, the
// window says the outcome is not known ("untold") and asks again. Answers
// as the real daemon gives them (draft.status with reply "json",
// action.open's error texts).
func TestDraftEndedOutcomeFromTheRecord(t *testing.T) {
	type rec struct {
		status string // draft.status state, "" no answer (old daemon)
		open   string // action.open error text
	}
	var mu sync.Mutex
	listed := true
	now := map[string]rec{}
	ids := []string{"exp", "unk", "none", "chat", "slow", "wait"}
	addr := rawPipe(t, func(r ipc.Request) string {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "action.list":
			if !listed {
				return answerText(r.ID, "[]", false)
			}
			var vs []view
			for _, id := range ids {
				vs = append(vs, view{ID: id, Kind: kindSend, Hash: strings.Repeat("ab", 32), Expires: time.Now().Add(time.Hour).Unix(), Recipient: "15550101@s.whatsapp.net", Text: "made-up " + id})
			}
			b, _ := json.Marshal(vs)
			return answerText(r.ID, string(b), false)
		case "draft.status":
			var in struct {
				IDs   []string `json:"ids"`
				Reply string   `json:"reply"`
			}
			_ = json.Unmarshal(r.Params, &in)
			if len(in.IDs) != 1 || in.Reply != "json" {
				return answerText(r.ID, "invalid arguments", true)
			}
			st := now[in.IDs[0]].status
			if st == "" {
				return answerText(r.ID, "invalid arguments: unknown field", true)
			}
			b, _ := json.Marshal([]draftStatus{{ID: in.IDs[0], State: st}})
			return answerText(r.ID, string(b), false)
		case "action.open":
			var in map[string]string
			_ = json.Unmarshal(r.Params, &in)
			return answerText(r.ID, now[in["id"]].open, true)
		}
		return answerText(r.ID, "[]", false)
	})
	const noSuch = "not sent: this draft no longer exists (it ended, or Halyard restarted)"
	now["exp"] = rec{"expired", "not sent: this draft expired"}
	now["unk"] = rec{"unknown", "not sent again: Send was already pressed for this draft; it is sent once"}
	now["none"] = rec{"unknown id", noSuch}
	now["chat"] = rec{"dropped", "not sent: this chat was taken off the readable list after the draft was made"}
	now["slow"] = rec{"", noSuch}
	now["wait"] = rec{"approved, sending", "not sent again: Send was already pressed for this draft; it is sent once"}
	ev := &events{}
	sh := &Shell{Pipe: addr, Emit: ev.add}
	t.Cleanup(sh.Close)
	page(t, sh, "drafts", nil)
	mu.Lock()
	listed = false
	mu.Unlock()
	want := map[string]string{"exp": "expired", "unk": "unknown", "none": "untold", "chat": "chat_removed", "slow": "untold", "wait": "elsewhere"}
	for id, w := range want {
		if st := listState(t, sh, id); st != w {
			t.Errorf("%s: %q, want %q", id, st, w)
		}
	}
	// the daemon answers at last, and the send elsewhere ends: asked again,
	// and the page hears of it
	mu.Lock()
	now["slow"] = rec{"sent", noSuch}
	now["wait"] = rec{"sent", noSuch}
	mu.Unlock()
	page(t, sh, "drafts", nil)
	for id, w := range map[string]string{"slow": "sent", "wait": "sent", "none": "untold", "exp": "expired"} {
		if st := listState(t, sh, id); st != w {
			t.Errorf("asked again, %s: %q, want %q", id, st, w)
		}
	}
	if !ev.has("draft.outcome", "slow") || !ev.has("draft.outcome", "wait") || ev.has("draft.outcome", "exp") {
		t.Fatalf("draft.outcome events: %v", ev.all)
	}
	// a final answer is not asked again
	mu.Lock()
	now["none"] = rec{"sent", noSuch}
	mu.Unlock()
	if st := listState(t, sh, "none"); st != "untold" {
		t.Fatalf("a record-less draft asked again: %q", st)
	}
}
