package stress

// The window's speed on a large archive (job window-speed). Off in the normal
// run: set HALYARD_WINDOW_BENCH=1. It builds a made-up archive of the size
// of a long-used install (340,000 messages in 366 chats by default) in a
// temporary folder, runs the real daemon wiring (internal/wire) on the fake
// client and the window's native half (internal/appshell) on the real pipe,
// and times
//
//   - every pipe method a screen waits for, each on its own connection, and
//   - every page operation and every screen (the state, then the screen's
//     operations at once, as app/ui/app.js asks for them) through the shell,
//
// cold (the first call after the store was opened), warm, and while a
// history load writes and another program keeps the disk busy. The table
// goes to the test log and, with HALYARD_WINDOW_BENCH_OUT=<file>, to a
// markdown file. Everything is removed afterwards.
//
// Knobs: HALYARD_WINDOW_BENCH_MESSAGES (340000), _CHATS (366), _LOAD
// (messages the history load brings, 60000), _ROUNDS (warm rounds, 30),
// _DISKHOG (0 switches the busy-disk writer off).

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
	"halyard/internal/appshell"
	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/internal/waclient/fake"
	"halyard/internal/wire"
)

func TestWindowSpeed(t *testing.T) {
	if os.Getenv("HALYARD_WINDOW_BENCH") != "1" {
		t.Skip("window speed benchmark: set HALYARD_WINDOW_BENCH=1")
	}
	needWindows(t)
	total := envInt("HALYARD_WINDOW_BENCH_MESSAGES", 340000)
	nChats := envInt("HALYARD_WINDOW_BENCH_CHATS", 366)
	loadN := envInt("HALYARD_WINDOW_BENCH_LOAD", 60000)
	rounds := envInt("HALYARD_WINDOW_BENCH_ROUNDS", 30)
	hog := os.Getenv("HALYARD_WINDOW_BENCH_DISKHOG") != "0"

	home, key := t.TempDir(), newKey()
	corp := newBigCorpus(nChats, total)

	// 1. the archive, written the fast way and closed again
	start := time.Now()
	{
		s := openStore(t, home, key, "")
		corp.fill(t, s)
		s.db.Close()
	}
	b := &benchResult{rows: map[string]*benchRow{}}
	b.note("archive", fmt.Sprintf("%d messages in %d chats, built in %.0f s", total, nChats, time.Since(start).Seconds()))
	b.note("store", storeSizes(home))

	// 2. opened again: the daemon, the pipe and the window's shell
	start = time.Now()
	s := openStore(t, home, key, "")
	b.note("open", fmt.Sprintf("store opened in %d ms", time.Since(start).Milliseconds()))
	s.setPolicy("allowlist", corp.allow, corp.deny)
	chunks := corp.historyChunks(loadN)
	d := s.startDaemonWith(func(c *fake.Client) {
		for i, hs := range chunks {
			c.History[fmt.Sprintf("/load%03d", i)] = hs
		}
	})
	stop, _, err := wire.Serve(context.Background(), d.d, s.ps, s.p, wire.Options{Version: "bench"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	sh := &appshell.Shell{Pipe: s.pipe, Version: "bench", NoAutostart: true}
	t.Cleanup(sh.Close)
	// two drafts wait, so action.list asks whether their chats are readable
	for _, to := range []string{"+15550101", "+15550102"} {
		cl, err := ipc.Dial(s.pipe)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := cl.Call(context.Background(), tools.DraftCreate, approval.DraftIn{To: to, Text: "bench draft"})
		cl.Close()
		if err != nil || resp.IsError {
			t.Fatalf("draft to %s: %v %s", to, err, resp.Text)
		}
	}

	pm := newPipeMethods(t, s.pipe)
	defer pm.close()

	// 3. cold: the first call of each, in the order of a first look at Home
	for _, m := range pm.list {
		b.add("cold", "pipe "+m.name, pm.time(m))
	}
	for _, sc := range screens {
		b.add("cold", "screen "+sc.name, timeScreen(t, sh, sc))
	}
	for _, op := range shellOps {
		b.add("cold", "op "+op.row(), timeOp(t, sh, op))
	}

	// the window as it runs: the watch loop (state and drafts every 2 s)
	if _, e := shellCall(sh, "watch", nil); e != nil {
		t.Fatal(e)
	}
	// 4. warm and idle
	for i := 0; i < rounds; i++ {
		for _, m := range pm.list {
			b.add("warm", "pipe "+m.name, pm.time(m))
		}
		for _, sc := range screens {
			b.add("warm", "screen "+sc.name, timeScreen(t, sh, sc))
		}
		for _, op := range shellOps {
			b.add("warm", "op "+op.row(), timeOp(t, sh, op))
		}
	}

	// 5. while the history load writes, the disk is busy and Home polls the
	// history every 3 s, as the page does
	stopHog := func() {}
	if hog {
		stopHog = diskHog(t)
	}
	homePoll := every(3*time.Second, func() { _, _ = shellCall(sh, "history", nil) })
	loadStart := time.Now()
	for i := range chunks {
		d.cli.Emit(histNotif(fmt.Sprintf("/load%03d", i)))
	}
	waiting := func() int {
		var n int
		_ = s.db.Read.QueryRow(`SELECT COUNT(*) FROM history_queue WHERE status != 'done'`).Scan(&n)
		return n
	}
	deadline := time.Now().Add(30 * time.Minute)
	for loadRounds := 0; waiting() > 0 || loadRounds < 3; loadRounds++ {
		if time.Now().After(deadline) {
			t.Fatal("the history load did not end in 30 minutes")
		}
		for _, m := range pm.list {
			b.add("load", "pipe "+m.name, pm.time(m))
		}
		for _, sc := range screens {
			b.add("load", "screen "+sc.name, timeScreen(t, sh, sc))
		}
		for _, op := range shellOps {
			b.add("load", "op "+op.row(), timeOp(t, sh, op))
		}
		if waiting() == 0 && loadRounds >= 3 {
			break
		}
	}
	loadTook := time.Since(loadStart)
	homePoll()
	stopHog()
	var stored int
	_ = s.db.Read.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&stored)
	b.note("load", fmt.Sprintf("history load of %d messages in %d chunks took %.0f s (archive now %d messages)", loadN, len(chunks), loadTook.Seconds(), stored))
	b.note("store after", storeSizes(home))
	b.write(t)
}

// ---------- the made-up archive ----------

type bigChat struct {
	jid, lid string // lid: the chat is also archived under this private id
	group    bool
	weight   float64
}

type bigCorpus struct {
	chats   []bigChat
	total   int
	members []string // group senders
	allow   []string
	deny    []string
}

// newBigCorpus spreads total messages over n chats the way a real archive
// looks: a few chats with most of the messages, many with a few. About a
// third are groups; a quarter of the person chats are also archived under a
// private id (LID) linked to the phone number. Numbers are +1 555 01xx and
// made-up wider ranges of the same form; LIDs are invented.
func newBigCorpus(n, total int) *bigCorpus {
	c := &bigCorpus{total: total}
	groups := n / 3
	for i := 0; i < n; i++ {
		ch := bigChat{weight: 1 / math.Pow(float64(i+1), 0.9)}
		if i >= 2 && i%3 == 2 && len(c.chats)-countPeople(c.chats) < groups {
			ch.jid, ch.group = fmt.Sprintf("1203630000%08d@g.us", i), true
		} else {
			ch.jid = fmt.Sprintf("1555%07d@s.whatsapp.net", 100+i) // 15550101 is the first
			if i%4 == 1 {
				ch.lid = fmt.Sprintf("10000000%06d@lid", i)
			}
		}
		c.chats = append(c.chats, ch)
	}
	c.chats[0].jid = alice.String()
	c.chats[1].jid = bob.String()
	for i := 0; i < 400; i++ {
		c.members = append(c.members, fmt.Sprintf("1555%07d@s.whatsapp.net", 2000+i))
	}
	for i := 0; i < len(c.chats) && len(c.allow) < 60; i += 3 {
		u, _, _ := strings.Cut(c.chats[i].jid, "@")
		if c.chats[i].group {
			c.allow = append(c.allow, c.chats[i].jid)
		} else {
			c.allow = append(c.allow, "+"+u)
		}
	}
	c.allow = append(c.allow, "+15550102")
	c.deny = []string{"+15552000107"}
	return c
}

func countPeople(cs []bigChat) int {
	n := 0
	for _, c := range cs {
		if !c.group {
			n++
		}
	}
	return n
}

var words2 = strings.Fields("meeting dinner tomorrow invoice train photo birthday coffee office weekend school football " +
	"doctor holiday flight market garden concert project deadline report weather traffic recipe music movie")

// fill writes the archive in transactions of 5,000 messages, with names,
// links, chats, the AI read log and raw bytes of a realistic size (the
// archive keeps each message's raw protobuf).
func (c *bigCorpus) fill(t *testing.T, s *store) {
	t.Helper()
	ctx := context.Background()
	sum := 0.0
	for _, ch := range c.chats {
		sum += ch.weight
	}
	rng := mrand.New(mrand.NewPCG(1, 2))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	commit := func() {
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if tx, err = s.db.BeginTx(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i, ch := range c.chats {
		name := ""
		if ch.group {
			name = fmt.Sprintf("Group %d", i)
		}
		if err := archive.UpsertChat(ctx, tx, ch.jid, name, ch.group, ""); err != nil {
			t.Fatal(err)
		}
		if ch.lid != "" {
			if err := archive.UpsertChat(ctx, tx, ch.lid, "", false, ""); err != nil {
				t.Fatal(err)
			}
			if err := archive.LinkJIDs(ctx, tx, ch.lid, ch.jid); err != nil {
				t.Fatal(err)
			}
		}
		if !ch.group && i%5 != 4 {
			if err := archive.UpsertName(ctx, tx, ch.jid, fmt.Sprintf("Person %d Example", i), fmt.Sprintf("Person %d", i), "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, m := range c.members {
		if err := archive.UpsertName(ctx, tx, m, "", "", fmt.Sprintf("member %d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	raw := make([]byte, 120)
	n := 0
	start := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	span := t0.Sub(start)
	for ci, ch := range c.chats {
		k := int(float64(c.total) * ch.weight / sum)
		if ci == 0 {
			k += c.total - c.sumShares(sum)
		}
		for j := 0; j < k; j++ {
			chat := ch.jid
			if ch.lid != "" && j%3 == 0 {
				chat = ch.lid
			}
			sender := chat
			fromMe := rng.IntN(3) == 0
			if ch.group {
				sender = c.members[rng.IntN(len(c.members))]
			}
			ts := start.Add(time.Duration(float64(span) * float64(j+1) / float64(k+1)))
			body := words2[rng.IntN(len(words2))] + " " + words2[rng.IntN(len(words2))] + fmt.Sprintf(" %d ", n) + words2[rng.IntN(len(words2))] + " and some more words to make it a usual line"
			_, _ = rand.Read(raw)
			m := &archive.Message{ChatJID: chat, MsgID: fmt.Sprintf("B%08d", n), SenderJID: sender, FromMe: fromMe, TS: ts, Kind: "text",
				Body: body, Source: "history", Raw: append([]byte{}, raw...)}
			if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
				t.Fatal(err)
			}
			n++
			if n%5000 == 0 {
				commit()
			}
		}
	}
	// the AI's read log: 20,000 answers over the readable chats
	for i := 0; i < 20000; i++ {
		ch := c.chats[(i*3)%len(c.chats)]
		if err := archive.RecordAIReads(ctx, tx, t0.Add(time.Duration(i)*time.Minute).Unix(), []string{"Claude", "ChatGPT", ""}[i%3], tools.Read, map[string]int{ch.jid: 1 + i%20}); err != nil {
			t.Fatal(err)
		}
		if i%5000 == 4999 {
			commit()
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func (c *bigCorpus) sumShares(sum float64) int {
	n := 0
	for _, ch := range c.chats {
		n += int(float64(c.total) * ch.weight / sum)
	}
	return n
}

// historyChunks is a history load of n new messages, in chunks of about
// 2,000 over 20 chats each, newer than everything archived.
func (c *bigCorpus) historyChunks(n int) []*waHistorySync.HistorySync {
	var out []*waHistorySync.HistorySync
	rng := mrand.New(mrand.NewPCG(3, 4))
	i := 0
	for i < n {
		var convs []*waHistorySync.Conversation
		for k := 0; k < 20 && i < n; k++ {
			ch := c.chats[rng.IntN(len(c.chats))]
			jid, _ := types.ParseJID(ch.jid)
			cv := conv(jid)
			for j := 0; j < 100 && i < n; j++ {
				part := ""
				if ch.group {
					part = c.members[rng.IntN(len(c.members))]
				}
				cv.Messages = append(cv.Messages, webMsg(jid, part, fmt.Sprintf("L%08d", i), rng.IntN(3) == 0, t0.Add(time.Duration(i)*time.Second),
					"history load "+words2[rng.IntN(len(words2))]+" "+words2[rng.IntN(len(words2))]))
				i++
			}
			convs = append(convs, cv)
		}
		out = append(out, chunk(convs...))
	}
	return out
}

func storeSizes(home string) string {
	var parts []string
	for _, suf := range []string{"", "-wal"} {
		matches, _ := filepath.Glob(filepath.Join(home, "*", "*.db"+suf))
		more, _ := filepath.Glob(filepath.Join(home, "*.db"+suf))
		for _, m := range append(matches, more...) {
			if fi, err := os.Stat(m); err == nil {
				parts = append(parts, fmt.Sprintf("%s %d MB", filepath.Base(m), fi.Size()>>20))
			}
		}
	}
	return strings.Join(parts, ", ")
}

// ---------- what is timed ----------

type pipeMethod struct {
	name   string
	params any
}

type pipeMethods struct {
	t    *testing.T
	cl   *ipc.Client
	list []pipeMethod
}

// newPipeMethods: the daemon methods the window's screens wait for
// (internal/appshell), and owner.chats (halyard-mcp chats).
func newPipeMethods(t *testing.T, addr string) *pipeMethods {
	cl, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	client := "Claude"
	return &pipeMethods{t: t, cl: cl, list: []pipeMethod{
		{"ping", nil}, {"owner.state", nil}, {"app.link", nil}, {tools.OwnerConfig, nil}, {"policy.get", nil},
		{"reading.privacy_get", nil}, {"hiding.get", nil}, {tools.ActionList, nil},
		{tools.AppStats, nil}, {tools.AppHistory, nil}, {tools.AppAIReads + " client", tools.AppAIReadsIn{Group: "client"}},
		{tools.AppAIReads + " chat", tools.AppAIReadsIn{Group: "chat"}}, {tools.AppAIReads + " one client", tools.AppAIReadsIn{Client: &client}},
		{tools.AppChats, nil}, {tools.CardGet, nil}, {tools.OwnerChats, nil},
	}}
}

func (p *pipeMethods) time(m pipeMethod) time.Duration {
	method, _, _ := strings.Cut(m.name, " ")
	params := m.params
	if params == nil {
		params = struct{}{}
	}
	start := time.Now()
	resp, err := p.cl.Call(context.Background(), method, params)
	el := time.Since(start)
	if err != nil || resp.IsError {
		p.t.Errorf("%s: %v %.200s", m.name, err, resp.Text)
	}
	return el
}

func (p *pipeMethods) close() { p.cl.Close() }

type shellOp struct {
	name   string
	params map[string]any
	label  string // the row's name when name alone is ambiguous
}

func (o shellOp) row() string {
	if o.label != "" {
		return o.label
	}
	return o.name
}

var shellOps = []shellOp{
	{"state", nil, ""}, {"drafts", nil, ""}, {"stats", nil, ""}, {"history", nil, ""}, {"chats", nil, ""},
	{"aiReads", map[string]any{"group": "client"}, "aiReads client"}, {"aiReads", nil, "aiReads all"}, {"card", nil, ""},
}

// screens are what app/ui/app.js waits for before it draws each screen: the
// state, then these at once.
type screen struct {
	name string
	ops  []shellOp
}

var screens = []screen{
	{"home", []shellOp{{"drafts", nil, ""}, {"stats", nil, ""}, {"aiReads", map[string]any{"group": "client"}, ""}, {"history", nil, ""}}},
	{"approvals", []shellOp{{"drafts", nil, ""}}},
	{"chats", []shellOp{{"chats", nil, ""}}},
	{"reads", []shellOp{{"aiReads", nil, ""}}},
	{"settings", []shellOp{{"card", nil, ""}}},
}

var benchSeq atomic.Int64

func shellCall(sh *appshell.Shell, op string, params map[string]any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	req, _ := json.Marshal(map[string]any{"id": benchSeq.Add(1), "op": op, "params": params})
	out := sh.Handle(context.Background(), req)
	var r struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error any             `json:"error"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, fmt.Errorf("%s: %v", op, r.Error)
	}
	return r.Data, nil
}

func timeOp(t *testing.T, sh *appshell.Shell, op shellOp) time.Duration {
	start := time.Now()
	if _, err := shellCall(sh, op.name, op.params); err != nil {
		t.Error(err)
	}
	return time.Since(start)
}

func timeScreen(t *testing.T, sh *appshell.Shell, sc screen) time.Duration {
	start := time.Now()
	if _, err := shellCall(sh, "state", nil); err != nil {
		t.Error(err)
	}
	var wg sync.WaitGroup
	for _, op := range sc.ops {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := shellCall(sh, op.name, op.params); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	return time.Since(start)
}

// every runs f every d until the returned stop is called.
func every(d time.Duration, f func()) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tk := time.NewTicker(d)
		defer tk.Stop()
		for {
			select {
			case <-done:
				return
			case <-tk.C:
				f()
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// diskHog keeps the disk busy as another program would: 1 MiB writes with a
// flush to disk each, over a 128 MiB file in the temporary folder.
func diskHog(t *testing.T) (stop func()) {
	f, err := os.CreateTemp(t.TempDir(), "hog")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1<<20)
	_, _ = rand.Read(buf)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			_, _ = f.WriteAt(buf, int64(i%128)<<20)
			_ = f.Sync()
		}
	}()
	return func() { close(done); wg.Wait(); f.Close() }
}

// ---------- the table ----------

type benchRow struct {
	name string
	vals map[string][]time.Duration
}

type benchResult struct {
	mu    sync.Mutex
	order []string
	rows  map[string]*benchRow
	notes []string
}

func (b *benchResult) note(k, v string) { b.notes = append(b.notes, k+": "+v) }

func (b *benchResult) add(scn, name string, d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.rows[name]
	if r == nil {
		r = &benchRow{name: name, vals: map[string][]time.Duration{}}
		b.rows[name] = r
		b.order = append(b.order, name)
	}
	r.vals[scn] = append(r.vals[scn], d)
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f", float64(d.Microseconds())/1000) }

func pctOf(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	c := append([]time.Duration{}, d...)
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	return c[int(float64(len(c)-1)*p+0.5)]
}

func (b *benchResult) write(t *testing.T) {
	var sb strings.Builder
	for _, n := range b.notes {
		sb.WriteString("- " + n + "\n")
	}
	sb.WriteString("\n| what (ms) | cold | warm p50 | warm p95 | load p50 | load p95 | load max | load n |\n|---|---|---|---|---|---|---|---|\n")
	for _, name := range b.order {
		r := b.rows[name]
		cold := "-"
		if v := r.vals["cold"]; len(v) > 0 {
			cold = ms(v[0])
		}
		l := r.vals["load"]
		mx := time.Duration(0)
		for _, v := range l {
			mx = max(mx, v)
		}
		fmt.Fprintf(&sb, "| %s | %s | %s | %s | %s | %s | %s | %d |\n", name, cold, ms(pctOf(r.vals["warm"], 0.5)), ms(pctOf(r.vals["warm"], 0.95)),
			ms(pctOf(l, 0.5)), ms(pctOf(l, 0.95)), ms(mx), len(l))
	}
	t.Log("\n" + sb.String())
	if out := os.Getenv("HALYARD_WINDOW_BENCH_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(sb.String()), 0o600); err != nil {
			t.Error(err)
		}
	}
}
