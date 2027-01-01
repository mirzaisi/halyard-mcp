package stress

// Using Halyard from an AI chat (job chat-speed). Off in the normal run: set
// HALYARD_CHAT_BENCH=1. It builds the window benchmark's made-up archive
// (340,000 messages in 366 chats by default, window_speed_test.go), runs the
// real daemon wiring on the fake client, builds the real halyard-mcp and
// talks to it over stdio as an AI app does (the go-sdk client), and measures
// for four everyday requests
//
//   - "tell Alex I'll be there at 7"
//   - the same to a group, tagging one member
//   - "what did I miss in Alex's chat?"
//   - "what did I miss?"
//
// the calls each needs, as the server's instructions suggest them and as
// the shortest correct sequence, with each call's time and the size of its
// answer in characters (what the model has to read). It also gives the size
// of the instructions and of tools/list, the cost of starting halyard-mcp,
// a tools/list round trip (stdio without the daemon's work) and, for an app
// that shows the Send card, the draft call and the card page's size.
//
// The table goes to the test log and, with HALYARD_CHAT_BENCH_OUT=<file>, to
// a markdown file. Knobs: HALYARD_CHAT_BENCH_MESSAGES (340000), _CHATS (366),
// _ROUNDS (10). Everything is removed afterwards.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.mau.fi/whatsmeow/types"

	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
	"halyard/internal/wire"
)

// the made-up names the requests use
const (
	benchAlex  = "Alex Example"
	benchGroup = "Group 5"
	benchSam   = "Sam Example"
	benchText  = "I'll be there at 7"
)

type chatStep struct {
	tool string
	args map[string]any
}

type chatTask struct {
	name    string
	present []chatStep // what the present instructions and descriptions lead to
	short   []chatStep // the shortest correct sequence
	fresh   bool       // new messages arrive before each run
}

type callStat struct {
	ms    []float64
	chars int
	err   bool
	text  string
}

func TestChatSpeed(t *testing.T) {
	if os.Getenv("HALYARD_CHAT_BENCH") != "1" {
		t.Skip("chat speed benchmark: set HALYARD_CHAT_BENCH=1")
	}
	needWindows(t)
	total := envInt("HALYARD_CHAT_BENCH_MESSAGES", 340000)
	nChats := envInt("HALYARD_CHAT_BENCH_CHATS", 366)
	rounds := envInt("HALYARD_CHAT_BENCH_ROUNDS", 10)
	ctx := context.Background()

	home, key := t.TempDir(), newKey()
	corp := newBigCorpus(nChats, total)
	alexJID, groupJID := corp.chats[3].jid, corp.chats[5].jid
	member := func(i int) string { return corp.members[i] }
	var notes []string
	start := time.Now()
	{
		s := openStore(t, home, key, "")
		corp.fill(t, s)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Alex: an address-book name; Sam: a group member with one
		if err := archive.UpsertName(ctx, tx, alexJID, benchAlex, "Alex", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := archive.UpsertName(ctx, tx, member(7), benchSam, "Sam", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		s.db.Close()
	}
	notes = append(notes, fmt.Sprintf("archive: %d messages in %d chats, built in %.0f s", total, nChats, time.Since(start).Seconds()))

	s := openStore(t, home, key, "")
	s.setPolicy("allowlist", append(append([]string{}, corp.allow...), groupJID), corp.deny)
	d := s.startDaemonWith(func(c *fake.Client) {
		c.Members = map[string][]waclient.Participant{}
		for i := 0; i < 40; i++ {
			j, _ := types.ParseJID(member(i))
			c.Members[groupJID] = append(c.Members[groupJID], waclient.Participant{JID: j, PN: j})
		}
	})
	stop, _, err := wire.Serve(ctx, d.d, s.ps, s.p, wire.Options{Version: "bench"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	pipe, err := ipc.Dial(s.pipe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	pipeCall := func(method string, in any) string {
		resp, err := pipe.Call(ctx, method, in)
		if err != nil || resp.IsError {
			t.Fatalf("%s: %v %.300s", method, err, resp.Text)
		}
		return resp.Text
	}

	bin := filepath.Join(t.TempDir(), "halyard-mcp.exe")
	build := exec.Command("go", "build", "-p", "2", "-o", bin, "halyard/cmd/halyard-mcp")
	build.Env = append(os.Environ(), "GOARCH=amd64", "CGO_ENABLED=0", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}

	// one AI app session: the real program over stdio
	connect := func(ui bool) (*mcp.ClientSession, time.Duration) {
		cmd := exec.Command(bin)
		cmd.Env = append(os.Environ(), "HALYARD_HOME="+s.p.Home, "HALYARD_PIPE="+s.pipe)
		caps := &mcp.ClientCapabilities{}
		if ui {
			caps.AddExtension(card.Extension, map[string]any{"mimeTypes": []string{card.MIME}})
		}
		t1 := time.Now()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "Claude", Version: "1"}, &mcp.ClientOptions{Capabilities: caps}).
			Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		el := time.Since(t1)
		t.Cleanup(func() { cs.Close() })
		return cs, el
	}

	draftID := regexp.MustCompile(`Draft (\S+) is waiting`)
	// approve every waiting draft as the person would in the window, so the
	// limit of 3 waiting drafts never refuses a measured call
	clearDrafts := func(text string) {
		for _, m := range draftID.FindAllStringSubmatch(text, -1) {
			var v struct{ Hash, Token string }
			if err := json.Unmarshal([]byte(pipeCall(tools.ActionOpen, map[string]any{"id": m[1], "place": "window"})), &v); err != nil {
				t.Fatal(err)
			}
			pipeCall(tools.ActionApprove, map[string]any{"id": m[1], "hash": v.Hash, "token": v.Token, "place": "window"})
		}
	}
	// new messages: 12 in Alex's chat and 3 in each of 10 other readable chats
	seq := 0
	freshMessages := func() {
		before := s.count(`SELECT COUNT(*) FROM messages`)
		alex, _ := types.ParseJID(alexJID)
		n := 0
		emit := func(chat types.JID) {
			seq++
			d.cli.Emit(textMsg(chat, chat, fmt.Sprintf("N%07d", seq), time.Now(), fmt.Sprintf("new message %d about the %s", seq, words2[seq%len(words2)])))
			n++
		}
		for i := 0; i < 12; i++ {
			emit(alex)
		}
		for k := 0; k < 10; k++ {
			j, _ := types.ParseJID(corp.chats[6+3*k].jid)
			if corp.chats[6+3*k].group {
				continue
			}
			for i := 0; i < 3; i++ {
				emit(j)
			}
		}
		deadline := time.Now().Add(time.Minute)
		for s.count(`SELECT COUNT(*) FROM messages`) < before+n {
			if time.Now().After(deadline) {
				t.Fatal("new messages were not stored")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	tagText := "@" + benchSam + " " + benchText
	tasks := []chatTask{
		{name: "tell Alex I'll be there at 7 (name as the person says it: Alex)",
			present: []chatStep{{tools.Status, nil}, {tools.ListChats, map[string]any{"query": "Alex"}}, {tools.DraftMessage, map[string]any{"to": alexJID, "text": benchText}}},
			short:   []chatStep{{tools.DraftMessage, map[string]any{"to": "Alex", "text": benchText}}, {tools.DraftMessage, map[string]any{"to": alexJID, "text": benchText}}}},
		{name: "tell Alex Example I'll be there at 7 (full name)",
			present: []chatStep{{tools.Status, nil}, {tools.ListChats, map[string]any{"query": benchAlex}}, {tools.DraftMessage, map[string]any{"to": alexJID, "text": benchText}}},
			short:   []chatStep{{tools.DraftMessage, map[string]any{"to": benchAlex, "text": benchText}}}},
		{name: "the same to a group, tagging Sam",
			present: []chatStep{{tools.Status, nil}, {tools.ListChats, map[string]any{"query": benchGroup}}, {tools.DraftMessage, map[string]any{"to": groupJID, "text": tagText, "tags": []string{benchSam}}}},
			short:   []chatStep{{tools.DraftMessage, map[string]any{"to": benchGroup, "text": tagText, "tags": []string{benchSam}}}}},
		{name: "what did I miss in Alex's chat?", fresh: true,
			present: []chatStep{{tools.Status, nil}, {tools.ChatContext, map[string]any{"chat": benchAlex}}, {tools.Read, map[string]any{"chat": benchAlex, "new_only": true}}},
			short:   []chatStep{{tools.Read, map[string]any{"chat": benchAlex, "new_only": true}}}},
		{name: "what did I miss?", fresh: true,
			present: []chatStep{{tools.Status, nil}, {tools.Overview, nil}, {tools.MarkChecked, nil}},
			short:   []chatStep{{tools.Overview, nil}, {tools.MarkChecked, nil}}},
	}

	cs, initTook := connect(false)
	instr := cs.InitializeResult().Instructions
	lt, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tl, _ := json.Marshal(lt.Tools)
	var descr int
	for _, tool := range lt.Tools {
		descr += utf8.RuneCountInString(tool.Description)
	}
	notes = append(notes,
		fmt.Sprintf("instructions: %d characters", utf8.RuneCountInString(instr)),
		fmt.Sprintf("tools/list: %d tools, %d characters of JSON (descriptions alone %d)", len(lt.Tools), utf8.RuneCountInString(string(tl)), descr),
		fmt.Sprintf("halyard-mcp start and MCP initialize: %.0f ms", float64(initTook.Microseconds())/1000))

	callOnce := func(cs *mcp.ClientSession, st chatStep) (float64, string, bool) {
		args := st.args
		if args == nil {
			args = map[string]any{}
		}
		t1 := time.Now()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: st.tool, Arguments: args})
		el := float64(time.Since(t1).Microseconds()) / 1000
		if err != nil {
			t.Fatalf("%s: %v", st.tool, err)
		}
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		clearDrafts(b.String())
		return el, b.String(), res.IsError
	}

	// cold: the first call of a new session goes first
	cold := map[string]float64{}
	{
		c2, _ := connect(false)
		for _, st := range []chatStep{{tools.Status, nil}, {tools.Read, map[string]any{"chat": benchAlex, "new_only": true}}} {
			el, _, _ := callOnce(c2, st)
			cold[st.tool] = el
		}
	}

	// the stdio round trip alone: tools/list asks nothing of the daemon for
	// an app without the card (ping is not in the newest protocol)
	var pings []float64
	for i := 0; i < rounds*3; i++ {
		t1 := time.Now()
		if _, err := cs.ListTools(ctx, nil); err != nil {
			t.Fatal(err)
		}
		pings = append(pings, float64(time.Since(t1).Microseconds())/1000)
	}
	notes = append(notes, fmt.Sprintf("tools/list round trip (stdio, no daemon work): p50 %.1f ms", p50(pings)))

	type seqStat struct{ steps []*callStat }
	res := map[string]*seqStat{}
	run := func(task chatTask, kind string, steps []chatStep) {
		k := task.name + "|" + kind
		ss := res[k]
		if ss == nil {
			ss = &seqStat{}
			for range steps {
				ss.steps = append(ss.steps, &callStat{})
			}
			res[k] = ss
		}
		if task.fresh {
			freshMessages()
		}
		for i, st := range steps {
			el, text, isErr := callOnce(cs, st)
			c := ss.steps[i]
			c.ms = append(c.ms, el)
			c.chars, c.err, c.text = utf8.RuneCountInString(text), isErr, text
		}
	}
	// a first read of Alex's chat and a first overview, so "what did I
	// miss" starts from a point where the person left off
	callOnce(cs, chatStep{tools.Read, map[string]any{"chat": benchAlex, "new_only": true}})
	callOnce(cs, chatStep{tools.Overview, nil})
	callOnce(cs, chatStep{tools.MarkChecked, nil})
	for r := 0; r < rounds; r++ {
		for _, task := range tasks {
			run(task, "present", task.present)
			run(task, "short", task.short)
		}
	}

	// an app that shows the Send card
	ui, _ := connect(true)
	pipeCall(tools.CardSet, map[string]any{"on": true})
	var cardDraft, cardRead []float64
	var cardChars, pageChars int
	for r := 0; r < rounds; r++ {
		el, text, isErr := callOnce(ui, chatStep{tools.DraftMessage, map[string]any{"to": benchAlex, "text": benchText}})
		if isErr {
			t.Fatalf("card draft: %s", text)
		}
		cardDraft, cardChars = append(cardDraft, el), utf8.RuneCountInString(text)
		t1 := time.Now()
		rr, err := ui.ReadResource(ctx, &mcp.ReadResourceParams{URI: card.URI})
		if err != nil {
			t.Fatal(err)
		}
		cardRead = append(cardRead, float64(time.Since(t1).Microseconds())/1000)
		for _, c := range rr.Contents {
			pageChars = utf8.RuneCountInString(c.Text)
		}
	}
	notes = append(notes, fmt.Sprintf("Send card app: wa_draft_message p50 %.1f ms, %d characters for the model; card page resources/read p50 %.1f ms, %d characters (read by the app, not the model)",
		p50(cardDraft), cardChars, p50(cardRead), pageChars))

	// the table
	var sb strings.Builder
	for _, n := range notes {
		sb.WriteString("- " + n + "\n")
	}
	fmt.Fprintf(&sb, "- cold (first call of a new halyard-mcp session): wa_status %.1f ms, wa_read new_only %.1f ms\n", cold[tools.Status], cold[tools.Read])
	sb.WriteString("\n| request | sequence | calls | characters to read | Halyard ms (p50 sum) | steps (ms p50 / characters) |\n|---|---|---|---|---|---|\n")
	for _, task := range tasks {
		for _, kind := range []string{"present", "short"} {
			ss := res[task.name+"|"+kind]
			steps := task.present
			if kind == "short" {
				steps = task.short
			}
			var parts []string
			chars, sum := 0, 0.0
			for i, st := range steps {
				c := ss.steps[i]
				chars += c.chars
				sum += p50(c.ms)
				e := ""
				if c.err {
					e = " (error)"
				}
				parts = append(parts, fmt.Sprintf("%s %.1f / %d%s", st.tool, p50(c.ms), c.chars, e))
			}
			fmt.Fprintf(&sb, "| %s | %s | %d | %d | %.1f | %s |\n", task.name, kind, len(steps), chars, sum, strings.Join(parts, "; "))
		}
	}
	sb.WriteString("\nLast answers:\n")
	for _, task := range tasks {
		for _, kind := range []string{"present", "short"} {
			for i, c := range res[task.name+"|"+kind].steps {
				fmt.Fprintf(&sb, "\n#### %s, %s, step %d\n```\n%s\n```\n", task.name, kind, i+1, c.text)
			}
		}
	}
	t.Log("\n" + sb.String())
	if out := os.Getenv("HALYARD_CHAT_BENCH_OUT"); out != "" {
		pretty, _ := json.MarshalIndent(lt.Tools, "", " ")
		full := sb.String() + "\n## instructions\n```\n" + instr + "\n```\n\n## tools/list\n```json\n" + string(pretty) + "\n```\n"
		if err := os.WriteFile(out, []byte(full), 0o600); err != nil {
			t.Error(err)
		}
	}
}

func p50(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64{}, v...)
	sort.Float64s(c)
	return c[len(c)/2]
}
