package stress

// The daemon killed at random moments. A child copy of this test binary
// (TestChild, started with HALYARD_STRESS_CHILD) writes through the real
// daemon loop or approves and sends; the parent kills it without warning
// (TerminateProcess on Windows), then opens the store and checks it.

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/waclient/fake"
)

const chunkSize = 20

// TestChild is the child process. It does nothing in a normal run.
func TestChild(t *testing.T) {
	role := os.Getenv("HALYARD_STRESS_CHILD")
	if role == "" {
		t.Skip("child process only")
	}
	home := os.Getenv("HALYARD_STRESS_HOME")
	key, _ := hex.DecodeString(os.Getenv("HALYARD_STRESS_KEY"))
	var from int
	fmt.Sscanf(os.Getenv("HALYARD_STRESS_FROM"), "%d", &from)
	s := openStore(t, home, key, "")
	switch role {
	case "writer", "drain":
		childWriter(t, s, from, role == "drain")
	case "sender":
		childSender(t, s, home)
	}
}

func histChunkFor(i int) string { return fmt.Sprintf("/h%07d", i) }

func childWriter(t *testing.T, s *store, from int, drain bool) {
	if s.ps.State(context.Background()).Version == 0 {
		s.setPolicy("allowlist", []string{"+15550101"}, nil)
	}
	d := s.startDaemonWith(func(cli *fake.Client) {
		for i := from - from%25; i < from+5000; i += 25 {
			c := conv(alice)
			for j := 0; j < chunkSize; j++ {
				c.Messages = append(c.Messages, webMsg(alice, "", fmt.Sprintf("H%07d-%02d", i, j), j%2 == 0, t0.Add(-time.Duration(i*chunkSize+j)*time.Second), "history text"))
			}
			cli.History[histChunkFor(i)] = chunk(c)
		}
	})
	if drain {
		s.waitHistory(5 * time.Minute)
		fmt.Println("DRAINED")
		return
	}
	for i := from; i < from+5000; i++ {
		id := fmt.Sprintf("K%07d", i)
		if d.cli.Emit(textMsg(alice, alice, id, t0.Add(time.Duration(i)*time.Second), "crash test message "+id)) {
			fmt.Println("ACK " + id)
		}
		if i%7 == 6 {
			d.cli.Emit(editMsg(alice, alice, "E"+id, id, t0.Add(time.Duration(i)*time.Second+time.Millisecond), "edited "+id))
		}
		if i%25 == 0 && d.cli.Emit(histNotif(histChunkFor(i))) {
			fmt.Println("QUEUED " + histChunkFor(i))
		}
	}
}

// fileSender logs every send to a file (synced) before answering, like a
// message leaving the computer.
type fileSender struct {
	path string
	rng  *rand.Rand
	mu   sync.Mutex
}

func (f *fileSender) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	time.Sleep(time.Duration(f.rng.IntN(30)) * time.Millisecond)
	lf, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return approval.Receipt{}, err
	}
	fmt.Fprintf(lf, "SENT %s\n", pl.Text)
	lf.Sync()
	lf.Close()
	time.Sleep(time.Duration(f.rng.IntN(30)) * time.Millisecond)
	return approval.Receipt{MsgID: "3EB0CRASH" + strings.TrimPrefix(pl.Text, "crash send "), TS: time.Now()}, nil
}

func childSender(t *testing.T, s *store, home string) {
	ctx := context.Background()
	if s.count(`SELECT COUNT(*) FROM read_policy`) == 0 {
		s.setPolicy("allowlist", []string{"+15550101"}, nil)
	}
	r := s.reader()
	snd := &fileSender{path: filepath.Join(home, "sends.log"), rng: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 7))}
	m := approval.New(approval.Options{
		DB: s.db, Sender: func() approval.Sender { return snd }, Account: func() string { return ownPN.String() }, Policy: s.ps,
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			rc, err := r.ResolveRecipient(ctx, to)
			return approval.Recipient{JID: rc.JID, ChatType: rc.ChatType}, err
		},
	})
	if err := m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100000; i++ {
		text := fmt.Sprintf("crash send %d-%d", time.Now().UnixNano(), i)
		v, err := m.CreateDraft(ctx, approval.DraftIn{To: "+15550101", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("DRAFT %s %s\n", v.ID, text)
		out, err := m.Approve(ctx, press(m, v.ID))
		if err != nil {
			fmt.Printf("ERR %s %v\n", v.ID, err)
			continue
		}
		fmt.Printf("OUT %s %s\n", v.ID, out.State)
	}
}

type childRun struct {
	cmd   *exec.Cmd
	lines chan string
	done  chan struct{}
}

func startChild(t *testing.T, role, home string, key []byte, from int) *childRun {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestChild$", "-test.count=1", "-test.timeout=20m")
	cmd.Env = append(os.Environ(), "HALYARD_STRESS_CHILD="+role, "HALYARD_STRESS_HOME="+home,
		"HALYARD_STRESS_KEY="+hex.EncodeToString(key), fmt.Sprintf("HALYARD_STRESS_FROM=%d", from))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &childRun{cmd: cmd, lines: make(chan string, 1<<16), done: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
		_ = cmd.Wait()
		close(c.done)
	}()
	return c
}

// kill ends the child abruptly and returns everything it printed.
func (c *childRun) kill() []string {
	_ = c.cmd.Process.Kill()
	<-c.done
	var out []string
	for l := range c.lines {
		out = append(out, l)
	}
	return out
}

// waitLines waits until the child printed n lines starting with prefix.
func (c *childRun) collect(prefix string, n int, max time.Duration, keep *[]string) bool {
	deadline := time.After(max)
	got := 0
	for {
		select {
		case l, ok := <-c.lines:
			if !ok {
				return false
			}
			*keep = append(*keep, l)
			if strings.HasPrefix(l, prefix) {
				got++
				if got >= n {
					return true
				}
			}
		case <-deadline:
			return false
		}
	}
}

func openForCheck(t *testing.T, home string, key []byte) *archive.DB {
	t.Helper()
	db, err := archive.Open(filepath.Join(home, "data", "store.db"), key, false)
	if err != nil {
		t.Fatalf("store does not open after a kill: %v", err)
	}
	return db
}

// Killed while writing live messages, edits and history: after every kill
// the store opens, is sound, holds every acknowledged message, has no
// half-written row, and no history chunk is marked stored without its
// messages. A last run then finishes every queued chunk.
func TestKilledDuringWrites(t *testing.T) {
	par(t)
	if os.Getenv("HALYARD_STRESS_CHILD") != "" {
		t.Skip()
	}
	kills := 3
	if long() {
		kills = 25
	}
	home := t.TempDir()
	key := newKey()
	rng := rand.New(rand.NewPCG(3, 4))
	acked := map[string]bool{}
	queued := map[string]bool{}
	from := 0
	for k := 0; k < kills; k++ {
		c := startChild(t, "writer", home, key, from)
		var lines []string
		if !c.collect("ACK ", 5, 60*time.Second, &lines) {
			c.kill()
			t.Fatalf("kill %d: child did not start writing: %v", k, lines)
		}
		time.Sleep(time.Duration(rng.IntN(1500)) * time.Millisecond)
		lines = append(lines, c.kill()...)
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "ACK "):
				acked[strings.TrimPrefix(l, "ACK ")] = true
			case strings.HasPrefix(l, "QUEUED "):
				queued[strings.TrimPrefix(l, "QUEUED ")] = true
			}
		}
		db := openForCheck(t, home, key)
		var ic string
		_ = db.QueryRow(`PRAGMA integrity_check`).Scan(&ic)
		if ic != "ok" {
			db.Close()
			t.Fatalf("kill %d: integrity %s", k, ic)
		}
		have := map[string]bool{}
		rows, _ := db.Query(`SELECT msg_id FROM messages WHERE msg_id LIKE 'K%'`)
		maxID := 0
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			have[id] = true
			var n int
			fmt.Sscanf(id, "K%d", &n)
			maxID = max(maxID, n)
		}
		rows.Close()
		for id := range acked {
			if !have[id] {
				db.Close()
				t.Fatalf("kill %d: acknowledged message %s is lost", k, id)
			}
		}
		var nm, nf int
		_ = db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&nm)
		_ = db.QueryRow(`SELECT COUNT(*) FROM msg_fts WHERE rowid > 0`).Scan(&nf)
		if nm != nf {
			db.Close()
			t.Fatalf("kill %d: %d messages but %d search rows", k, nm, nf)
		}
		// a chunk marked stored or done has all its messages
		hrows, _ := db.Query(`SELECT notif_msg_id FROM history_queue WHERE status IN ('stored','done')`)
		var done []string
		for hrows.Next() {
			var n string
			_ = hrows.Scan(&n)
			done = append(done, strings.TrimPrefix(n, "N-"))
		}
		hrows.Close()
		for _, p := range done {
			var i, n int
			fmt.Sscanf(p, "/h%d", &i)
			_ = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE msg_id LIKE ?`, fmt.Sprintf("H%07d-%%", i)).Scan(&n)
			if n != chunkSize {
				db.Close()
				t.Fatalf("kill %d: chunk %s is marked stored with %d of %d messages", k, p, n, chunkSize)
			}
		}
		for p := range queued {
			var n int
			_ = db.QueryRow(`SELECT COUNT(*) FROM history_queue WHERE notif_msg_id = ?`, "N-"+p).Scan(&n)
			if n == 0 {
				db.Close()
				t.Fatalf("kill %d: queued chunk %s is not in the queue", k, p)
			}
		}
		db.Close()
		from = maxID + 1
	}
	// a normal run processes every chunk that was queued
	c := startChild(t, "drain", home, key, from)
	var lines []string
	if !c.collect("DRAINED", 1, 5*time.Minute, &lines) {
		c.kill()
		t.Fatalf("queued history not processed after the kills")
	}
	c.kill()
	db := openForCheck(t, home, key)
	defer db.Close()
	var pending, hist int
	_ = db.QueryRow(`SELECT COUNT(*) FROM history_queue WHERE status != 'done'`).Scan(&pending)
	_ = db.QueryRow(`SELECT COUNT(DISTINCT substr(msg_id, 1, 8)) FROM messages WHERE msg_id LIKE 'H%'`).Scan(&hist)
	if pending != 0 || hist < len(queued) {
		t.Fatalf("after the drain: %d chunks pending, %d of %d queued chunks stored", pending, hist, len(queued))
	}
	measure(t, "kill.writes.kills", kills, "")
	measure(t, "kill.writes.acked_messages_checked", len(acked), "")
	measure(t, "kill.writes.history_chunks_checked", len(queued), "")
}

// Killed while approving and sending: after Recover every action has
// exactly one outcome; a message that left is "sent" or "unknown", never
// "not sent" or "dropped"; nothing left without an "accepted" record; no
// message left twice; and an action open at the kill can never be approved
// again. (An action that was pending at the kill is gone with the process;
// a new run cannot find it, which the audit shows as "dropped".)
func TestKilledDuringApprovedSend(t *testing.T) {
	par(t)
	if os.Getenv("HALYARD_STRESS_CHILD") != "" {
		t.Skip()
	}
	kills := 4
	if long() {
		kills = 30
	}
	runSendKills(t, kills)
}

// Fixed bug 4: the archive copy of a sent message was written in its own
// transaction after "send.sent"; a crash between the two lost it for good
// (WhatsApp does not echo the device's own message back). Now both are one
// transaction. The bug showed in about 1 kill of 10, so a proof needs many
// kills: HALYARD_STRESS_KILLS sets the number (300 for the proof run).
func TestKilledSendKeepsArchiveCopy(t *testing.T) {
	par(t)
	if os.Getenv("HALYARD_STRESS_CHILD") != "" {
		t.Skip()
	}
	kills := envInt("HALYARD_STRESS_KILLS", 40)
	if n := runSendKills(t, kills); n > 0 {
		t.Fatalf("%d sent messages are missing from the archive after %d kills", n, kills)
	}
}

// runSendKills kills a sending child kills times, checks the audit after each
// kill and returns how many messages recorded as sent are not archived.
func runSendKills(t *testing.T, kills int) int {
	t.Helper()
	home := t.TempDir()
	key := newKey()
	rng := rand.New(rand.NewPCG(5, 6))
	textOf := map[string]string{} // action id -> text
	missingArchive := map[string]bool{}
	for k := 0; k < kills; k++ {
		c := startChild(t, "sender", home, key, 0)
		var lines []string
		if !c.collect("DRAFT ", 2, 60*time.Second, &lines) {
			c.kill()
			t.Fatalf("kill %d: child did not start: %v", k, lines)
		}
		time.Sleep(time.Duration(rng.IntN(400)) * time.Millisecond)
		lines = append(lines, c.kill()...)
		for _, l := range lines {
			if f := strings.Fields(l); len(f) >= 3 && f[0] == "DRAFT" {
				textOf[f[1]] = strings.Join(f[2:], " ")
			}
		}
		// the next daemon start (Recover) closes the audit trail
		db := openForCheck(t, home, key)
		m := approval.New(approval.Options{DB: db})
		if err := m.Recover(context.Background()); err != nil {
			t.Fatal(err)
		}
		sentTexts := map[string]int{}
		if b, err := os.ReadFile(filepath.Join(home, "sends.log")); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				if t := strings.TrimPrefix(l, "SENT "); t != l {
					sentTexts[t]++
				}
			}
		}
		type st struct {
			kinds    []string
			terminal int
		}
		acts := map[string]*st{}
		rows, _ := db.Query(`SELECT kind, detail FROM audit WHERE kind NOT IN ('approval.refused','drafts.paused') ORDER BY id`)
		for rows.Next() {
			var kind, detail string
			_ = rows.Scan(&kind, &detail)
			var f map[string]any
			if json.Unmarshal([]byte(detail), &f) != nil {
				continue
			}
			id, _ := f["action"].(string)
			if id == "" {
				continue
			}
			if acts[id] == nil {
				acts[id] = &st{}
			}
			acts[id].kinds = append(acts[id].kinds, kind)
			switch kind {
			case approval.AuditDeclined, approval.AuditExpired, approval.AuditDropped, approval.AuditSent, approval.AuditNotSent, approval.AuditUnknown, approval.AuditDone, approval.AuditFailed:
				acts[id].terminal++
			}
		}
		rows.Close()
		for id, a := range acts {
			if a.terminal != 1 {
				db.Close()
				t.Fatalf("kill %d: action %s has %d outcomes: %v", k, id, a.terminal, a.kinds)
			}
			last := a.kinds[len(a.kinds)-1]
			accepted := false
			for _, x := range a.kinds {
				accepted = accepted || x == approval.AuditAccepted
			}
			text := textOf[id]
			n := sentTexts[text]
			if text != "" && n > 1 {
				db.Close()
				t.Fatalf("kill %d: action %s left %d times", k, id, n)
			}
			if n == 1 && last != approval.AuditSent && last != approval.AuditUnknown {
				db.Close()
				t.Fatalf("kill %d: action %s left the computer but its outcome is %s (%v)", k, id, last, a.kinds)
			}
			if n == 1 && !accepted {
				db.Close()
				t.Fatalf("kill %d: action %s left without an accepted record", k, id)
			}
			if last == approval.AuditSent && text != "" && n == 0 {
				db.Close()
				t.Fatalf("kill %d: action %s is recorded sent but never left", k, id)
			}
			if last == approval.AuditSent {
				var c int
				_ = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE source = 'sent' AND body = ?`, text).Scan(&c)
				if c == 0 {
					missingArchive[id] = true
				}
			}
		}
		db.Close()
	}
	measure(t, "kill.send.kills", kills, "")
	measure(t, "kill.send.actions_checked", len(textOf), "")
	measure(t, "kill.send.sent_but_not_in_archive", len(missingArchive), "")
	return len(missingArchive)
}

// Without any kill, an approved and sent message is kept in the archive
// (source "sent").
func TestSentMessageIsArchived(t *testing.T) {
	par(t)
	s := seeded(t)
	r := s.reader()
	m := s.manager(r, &recSender{})
	for i := 0; i < 5; i++ {
		v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: fmt.Sprintf("archived send %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if out, err := m.Approve(context.Background(), press(m, v.ID)); err != nil || out.State != "sent" {
			t.Fatalf("approve: %+v %v", out, err)
		}
	}
	if n := s.count(`SELECT COUNT(*) FROM messages WHERE source = 'sent'`); n != 5 {
		t.Fatalf("%d of 5 sent messages are in the archive", n)
	}
}
