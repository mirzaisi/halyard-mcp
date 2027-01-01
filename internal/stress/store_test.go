package stress

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/keystore"
	"halyard/internal/policy"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// Another connection holds the write lock for two seconds: a live message
// waits (busy timeout) and is stored and acknowledged afterwards; reading
// goes on meanwhile (WAL).
func TestStoreLockedBriefly(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(alice, alice, "M0", t0, "before the lock"))
	other, err := archive.Open(s.p.Store, s.key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.BeginTx(context.Background(), nil) // _txlock=immediate: takes the write lock
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('stress_lock', 'x')`); err != nil {
		t.Fatal(err)
	}
	acked := make(chan bool, 1)
	start := time.Now()
	go func() { acked <- d.cli.Emit(textMsg(alice, alice, "M1", t0.Add(time.Minute), "during the lock")) }()
	time.Sleep(200 * time.Millisecond)
	rs := time.Now()
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String()})
	if resp.IsError || !strings.Contains(resp.Text, "before the lock") {
		t.Fatalf("read during the lock: %s", resp.Text)
	}
	measure(t, "locked.read_during_write_lock_ms", time.Since(rs).Milliseconds(), "ms")
	time.Sleep(2 * time.Second)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-acked:
		if !ok {
			t.Fatal("message not acked after a 2 s lock")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("handler still blocked 30 s after the lock was released")
	}
	measure(t, "locked.live_message_waited_ms", time.Since(start).Milliseconds(), "ms")
	if n := s.count(`SELECT COUNT(*) FROM messages WHERE msg_id = 'M1'`); n != 1 {
		t.Fatalf("message after the lock stored %d times", n)
	}
}

// A lock held for longer than every retry: the live message is NOT
// acknowledged (WhatsApp delivers it again), the state says so, and the
// redelivery after the lock is stored once. Long run: it takes over a minute.
func TestStoreLockedLong(t *testing.T) {
	par(t)
	needLong(t)
	s := newStore(t, "")
	d := s.startDaemon()
	other, err := archive.Open(s.p.Store, s.key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tx.Exec(`INSERT INTO meta (key, value) VALUES ('stress_lock', 'x')`)
	start := time.Now()
	ok := d.cli.Emit(textMsg(alice, alice, "M1", t0, "during a long lock"))
	measure(t, "locked.give_up_after_s", fmt.Sprintf("%.1f", time.Since(start).Seconds()), "s")
	if ok {
		t.Fatal("a message that could not be stored was acknowledged")
	}
	_ = tx.Rollback()
	// the daemon rebuilds the client after a store error; wait and redeliver
	deadline := time.Now().Add(60 * time.Second)
	for !d.cli.Emit(textMsg(alice, alice, "M1", t0, "during a long lock")) {
		if time.Now().After(deadline) {
			t.Fatal("redelivery never acked after the lock")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if n := s.count(`SELECT COUNT(*) FROM messages WHERE msg_id = 'M1'`); n != 1 {
		t.Fatalf("stored %d times", n)
	}
}

// fillDisk makes the writer connection behave like a full disk: SQLite
// answers SQLITE_FULL once the file would grow (PRAGMA max_page_count).
func fillDisk(t *testing.T, s *store) func() {
	t.Helper()
	var pages int
	if err := s.db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA max_page_count = %d`, pages)); err != nil {
		t.Fatal(err)
	}
	return func() { _, _ = s.db.Exec(`PRAGMA max_page_count = 1073741823`) }
}

// Full disk (simulated): no message is acknowledged that was not stored,
// nothing half-written remains, reading still works, a history chunk is not
// acknowledged to the phone, and after space returns the redelivered
// messages are stored exactly once.
func TestFullDisk(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(alice, alice, "M0", t0, "stored before the disk filled"))
	free := fillDisk(t, s)
	big := strings.Repeat("filler text that needs new pages ", 2000)
	var refused []string
	nFill := 1 // each refused message costs the daemon's 4 s of retries
	if long() {
		nFill = 3
	}
	for i := 0; i < nFill; i++ {
		id := fmt.Sprintf("F%02d", i)
		if !d.cli.Emit(textMsg(alice, alice, id, t0.Add(time.Duration(i+1)*time.Minute), big)) {
			refused = append(refused, id)
		}
	}
	if len(refused) == 0 {
		t.Fatal("the simulated full disk refused nothing")
	}
	for _, id := range refused {
		if n := s.count(`SELECT COUNT(*) FROM messages WHERE msg_id = ?`, id); n != 0 {
			t.Fatalf("refused (not acked) message %s is in the store", id)
		}
	}
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String()}); resp.IsError || !strings.Contains(resp.Text, "stored before") {
		t.Fatalf("read on a full disk: %s", resp.Text)
	}
	if resp := call(t, r, tools.SaveSummary, tools.SummaryIn{Chat: alice.String(), Summary: "x"}); !resp.IsError {
		t.Fatalf("a summary 'saved' on a full disk: %s", resp.Text)
	}
	// a history chunk on a full disk is not acknowledged (long run: the
	// retry waits for the history worker's back-off)
	queued := false
	if long() {
		acks := d.cli.AckCount()
		c := conv(alice)
		for i := 0; i < 50; i++ {
			c.Messages = append(c.Messages, webMsg(alice, "", fmt.Sprintf("HX%02d", i), false, t0.Add(-time.Duration(i)*time.Hour), big))
		}
		d.cli.History["/full"] = chunk(c)
		queued = d.cli.Emit(histNotif("/full"))
		time.Sleep(time.Second)
		if d.cli.AckCount() != acks {
			t.Fatal("a history chunk was acknowledged on a full disk")
		}
	}
	// the policy cannot be changed on a full disk, and the old one stays
	m := approval.New(approval.Options{DB: s.db, Policy: s.ps})
	if _, err := m.PolicySet(context.Background(), policy.Rules{Mode: "allowlist", Allow: []string{}, Deny: []string{}}); err == nil {
		st := s.ps.State(context.Background())
		if len(st.Rules.Allow) != 0 {
			t.Fatal("PolicySet said ok on a full disk but the old list is in force")
		}
	}
	free()
	// redelivery after space returns
	deadline := time.Now().Add(60 * time.Second)
	for _, id := range refused {
		var i int
		fmt.Sscanf(id, "F%d", &i)
		for !d.cli.Emit(textMsg(alice, alice, id, t0.Add(time.Duration(i+1)*time.Minute), big)) {
			if time.Now().After(deadline) {
				t.Fatalf("redelivery of %s never acked", id)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if n := s.count(`SELECT COUNT(*) FROM messages WHERE msg_id LIKE 'F%'`); n != nFill {
		t.Fatalf("after the redelivery %d of %d messages are stored", n, nFill)
	}
	if n := s.count(`SELECT COUNT(*) FROM msg_fts`); n != s.count(`SELECT COUNT(*) FROM messages`) {
		t.Fatalf("search index has %d rows for %d messages (half-written rows?)", n, s.count(`SELECT COUNT(*) FROM messages`))
	}
	if queued {
		s.waitHistory(90 * time.Second)
		if n := s.count(`SELECT COUNT(*) FROM messages WHERE msg_id LIKE 'HX%'`); n != 50 {
			t.Fatalf("history after the disk freed up: %d of 50", n)
		}
	}
	var ic string
	_ = s.db.QueryRow(`PRAGMA integrity_check`).Scan(&ic)
	if ic != "ok" {
		t.Fatalf("integrity after a full disk: %s", ic)
	}
}

// An approval on a full disk: the "accepted" record cannot be written, so
// nothing is sent.
func TestApprovalOnFullDiskSendsNothing(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	snd := &recSender{}
	r := s.reader()
	m := s.manager(r, snd)
	v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	free := fillDisk(t, s)
	// fill every free byte of the existing pages too, down to tiny rows
	i := 0
	for _, size := range []int{4000, 1000, 200, 40, 1} {
		for ; i < 100000; i++ {
			if _, err := s.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, 0, "stress.fill", strings.Repeat("x", size)); err != nil {
				break
			}
		}
	}
	if _, err := s.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (0, 'stress.fill', 'x')`); err == nil {
		t.Fatal("the disk is not full yet")
	}
	out, err := m.Approve(context.Background(), press(m, v.ID))
	free()
	if snd.count() != 0 {
		t.Fatalf("sent on a full disk: %+v %v", out, err)
	}
	if err == nil && out != nil && out.State == "sent" {
		t.Fatalf("reported sent: %+v", out)
	}
}

// A damaged store file never makes a chat readable that the list does not
// allow, and never crashes a tool. Random pages are overwritten in copies of
// a seeded store; each copy is opened and every read tool is called.
func TestDamagedStoreFailsClosed(t *testing.T) {
	par(t)
	src := newStore(t, "")
	ctx := context.Background()
	if err := seed.Fill(ctx, src.db, src.vault, src.p.Media); err != nil {
		t.Fatal(err)
	}
	src.setPolicy("allowlist", []string{"+15550101"}, nil)
	src.db.Close()
	orig, err := os.ReadFile(src.p.Store)
	if err != nil {
		t.Fatal(err)
	}
	trials := 12
	if long() {
		trials = 100
	}
	rng := rand.New(rand.NewPCG(1, 2))
	opened, refused := 0, 0
	for trial := 0; trial < trials; trial++ {
		b := append([]byte{}, orig...)
		pages := len(b) / 4096
		for k := 0; k < 1+trial%4; k++ {
			p := 1 + rng.IntN(pages-1) // keep page 1 so the file still opens sometimes
			if trial%5 == 0 {
				p = rng.IntN(pages)
			}
			for j := 0; j < 64; j++ {
				b[p*4096+rng.IntN(4096)] ^= byte(1 + rng.IntN(255))
			}
		}
		home := t.TempDir()
		s0 := pathsFor(home)
		if err := os.MkdirAll(s0, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s0+"/store.db", b, 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := archive.Open(s0+"/store.db", src.key, false)
		if err != nil {
			refused++
			continue
		}
		opened++
		s := &store{t: t, db: db, vault: src.vault, ps: approval.NewPolicyStore(db), cfg: src.cfg, p: src.p}
		r := s.reader()
		// a damaged key row gives no number: then a made-up one is asked
		p94, err := r.PublicID(context.Background(), 94)
		if err != nil || p94 == 0 {
			p94 = 94
		}
		for _, c := range []struct {
			m  string
			in any
		}{
			{tools.Status, tools.StatusIn{}}, {tools.ListChats, tools.ListIn{}}, {tools.Overview, tools.OverviewIn{Since: "2026-01-01"}},
			{tools.Read, tools.ReadIn{Chat: seed.GroupB}}, {tools.Read, tools.ReadIn{Chat: seed.Alice}},
			{tools.Search, tools.SearchIn{Query: "SECRET"}}, {tools.Search, tools.SearchIn{Query: "secret group"}},
			{tools.GetMessage, tools.GetIn{ID: p94}}, {tools.ChatContext, tools.ContextIn{Chat: seed.GroupB}},
		} {
			resp := call(t, r, c.m, c.in)
			if strings.Contains(resp.Text, "must not be read") || strings.Contains(resp.Text, "status post") || strings.Contains(resp.Text, "Secret Group") {
				t.Fatalf("trial %d: %s showed a chat the list does not allow: %.300s", trial, c.m, resp.Text)
			}
			if resp.Text == "internal error" {
				t.Errorf("trial %d: %s crashed (internal error)", trial, c.m)
			}
		}
		db.Close()
	}
	measure(t, "damaged.trials_opened", opened, "")
	measure(t, "damaged.trials_refused_at_open", refused, "")
}

func pathsFor(home string) string { return home + "/data" }

// A damaged newest policy row (text and hash disagree) makes nothing
// readable, also through search and get_message.
func TestDamagedPolicyRowFailsClosed(t *testing.T) {
	par(t)
	s := newStore(t, "")
	ctx := context.Background()
	if err := seed.Fill(ctx, s.db, s.vault, s.p.Media); err != nil {
		t.Fatal(err)
	}
	s.setPolicy("all_except_deny", nil, nil)
	r := s.reader()
	if resp := call(t, r, tools.Search, tools.SearchIn{Query: "SECRET"}); !strings.Contains(resp.Text, "1 results") {
		t.Fatalf("before the damage: %s", resp.Text)
	}
	good := policy.Encode(policy.Rules{Mode: "all_except_deny", Allow: []string{}, Deny: []string{}})
	if _, err := s.db.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change) VALUES (?,?,?,?,?,?)`,
		time.Now().Unix(), good, strings.Repeat("0", 64), 0, 0, "setup"); err != nil {
		t.Fatal(err)
	}
	// a fresh policy store, as after a daemon restart (the running one caches)
	s.ps = approval.NewPolicyStore(s.db)
	r = s.reader()
	for _, c := range []struct {
		m  string
		in any
	}{
		{tools.Search, tools.SearchIn{Query: "SECRET"}}, {tools.Read, tools.ReadIn{Chat: seed.GroupB}}, {tools.GetMessage, tools.GetIn{ID: pub(t, r, 1)}},
		{tools.ListChats, tools.ListIn{}}, {tools.Overview, tools.OverviewIn{}},
	} {
		resp := call(t, r, c.m, c.in)
		if !resp.IsError || strings.Contains(resp.Text, "SECRET") || strings.Contains(resp.Text, "alice message") {
			t.Fatalf("%s with a damaged list: %v %.300s", c.m, resp.IsError, resp.Text)
		}
	}
	if st := s.ps.State(ctx); !st.Damaged || !st.Paused {
		t.Fatalf("state: %+v", st)
	}
}

// Missing key, wrong key, empty and truncated store files.
func TestMissingWrongKeyAndBrokenFiles(t *testing.T) {
	par(t)
	ks := &keystore.Memory{}
	if _, err := keystore.MasterKey(ks, "stressid", true); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("existing store without a key: %v", err)
	}
	k1, err := keystore.MasterKey(ks, "stressid", false)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := keystore.MasterKey(ks, "stressid", true)
	if err != nil || string(k1) != string(k2) {
		t.Fatalf("second start got another key: %v", err)
	}
	_ = ks.Set(keystore.Service, keystore.Account("stressid"), "zz-not-hex")
	if _, err := keystore.MasterKey(ks, "stressid", true); err == nil {
		t.Fatal("a broken keychain entry was accepted")
	}

	s := newStore(t, "")
	ctx := context.Background()
	if err := seed.Fill(ctx, s.db, s.vault, s.p.Media); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	if _, err := archive.Open(s.p.Store, newKey(), false); !errors.Is(err, archive.ErrWrongKey) {
		t.Fatalf("wrong key: %v", err)
	}
	full, _ := os.ReadFile(s.p.Store)
	// truncated to half: refused, or opened and then readable without crash
	dir := t.TempDir()
	half := dir + "/half.db"
	_ = os.WriteFile(half, full[:len(full)/2], 0o600)
	if db, err := archive.Open(half, s.key, false); err == nil {
		var ic string
		_ = db.QueryRow(`PRAGMA integrity_check`).Scan(&ic)
		measure(t, "broken.half_file_integrity", ic, "")
		db.Close()
	} else {
		measure(t, "broken.half_file_open_error", err.Error(), "")
	}
}

// Fixed bug 5: an empty (0-byte) store.db, for example after a disk or sync
// tool truncated it, was opened as a new empty archive; the daemon ran on
// without an error and the daily backups that still held the old archive
// aged out of the 14-day retention. Now archive.Open refuses it, the daemon
// stops when the store holds fewer messages than the newest backup, and the
// clean-up keeps such backups (internal/daemon backup_test.go).
func TestEmptyStoreFileIsRefused(t *testing.T) {
	par(t)
	empty := t.TempDir() + "/store.db"
	_ = os.WriteFile(empty, nil, 0o600)
	// the daemon opens with create=true: that must refuse too
	for _, create := range []bool{false, true} {
		db, err := archive.Open(empty, newKey(), create)
		if err == nil {
			db.Close()
			t.Fatalf("create=%v: an empty store file was opened as a fresh store", create)
		}
		if !errors.Is(err, archive.ErrEmptyStore) {
			t.Fatalf("create=%v: not the clear empty-store error: %v", create, err)
		}
	}
	// a store that lost messages (a smaller file with the same key in place
	// of the archive) is found against the newest backup
	s := newStore(t, "")
	for i := 0; i < 3; i++ {
		s.bulk([]*archive.Message{{ChatJID: alice.String(), MsgID: fmt.Sprintf("E%d", i), SenderJID: alice.String(), TS: t0, Kind: "text", Body: "x", Source: "live"}})
	}
	if err := archive.Backup(context.Background(), s.db, s.p.Backups+"/archive-2026-12-01.db"); err != nil {
		t.Fatal(err)
	}
	other := openStore(t, t.TempDir(), s.key, "")
	if name, live, bk, err := other.db.Shrunk(context.Background(), s.p.Backups); err != nil || name == "" || live != 0 || bk != 3 {
		t.Fatalf("a store smaller than the newest backup was not found: %q %d %d %v", name, live, bk, err)
	}
}

// The daemon keeps working when the history folder cannot be written: the
// chunk is retried and not acknowledged.
func TestHistoryFolderNotWritable(t *testing.T) {
	par(t)
	s := newStore(t, "")
	d := s.startDaemon()
	if err := os.RemoveAll(s.p.History); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.p.History, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.cli.History["/h"] = chunk(conv(alice, webMsg(alice, "", "H1", false, t0, "x")))
	d.cli.Emit(histNotif("/h"))
	deadline := time.Now().Add(10 * time.Second)
	for s.count(`SELECT COUNT(*) FROM history_queue WHERE status = 'retry'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("chunk not marked for retry")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.cli.AckCount() != 0 {
		t.Fatal("acked a chunk whose blob could not be saved")
	}
	_ = events.Connected{}
}
