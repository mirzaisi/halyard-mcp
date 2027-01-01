package stress

// wa_overview on a large archive (job fixes-4a, review-4 M1). Off in the
// normal run: set HALYARD_OVERVIEW_BENCH=1. It builds a made-up archive: 6
// quiet person chats of 300 messages each first, then the window
// benchmark's archive after them (340,000 messages in 366 chats by default,
// window_speed_test.go), and times the reader's wa_overview, warm, in the
// cases the AI chat meets, each "since the last check" and with since=24h:
//
//   - quiet: only the 6 quiet chats are readable and checked; every message
//     after the mark (the 340,000) is in a hidden chat
//   - busy: the benchmark's readable chats (about 146,000 messages) are
//     checked (the mark stops at their newest message, about 49,000 hidden
//     ones follow), then 60 new messages arrive in 20 of them
//   - busy, checked at the top: the same after another check, so only the
//     next 60 new messages follow the mark
//
// The table goes to the test log. Knobs: HALYARD_OVERVIEW_BENCH_MESSAGES
// (340000), _CHATS (366), _ROUNDS (10). Everything is removed afterwards.

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/tools"
)

func TestOverviewSpeed(t *testing.T) {
	if os.Getenv("HALYARD_OVERVIEW_BENCH") != "1" {
		t.Skip("overview speed benchmark: set HALYARD_OVERVIEW_BENCH=1")
	}
	total := envInt("HALYARD_OVERVIEW_BENCH_MESSAGES", 340000)
	nChats := envInt("HALYARD_OVERVIEW_BENCH_CHATS", 366)
	rounds := envInt("HALYARD_OVERVIEW_BENCH_ROUNDS", 10)

	s := newStore(t, "")
	corp := newBigCorpus(nChats, total)
	start := time.Now()
	quiet := fillQuietChats(t, s, 6, 300)
	corp.fill(t, s)
	notes := []string{fmt.Sprintf("archive: %d quiet messages in %d chats, then %d messages in %d chats, built in %.0f s",
		6*300, len(quiet), total, nChats, time.Since(start).Seconds())}
	r := s.reader()

	ok := func(method string, in any) string {
		t.Helper()
		resp := call(t, r, method, in)
		if resp.IsError {
			t.Fatalf("%s: %s", method, resp.Text)
		}
		return resp.Text
	}
	type row struct {
		name  string
		ms    []float64
		chars int
	}
	var table []row
	measure := func(name string, in tools.OverviewIn) string {
		rw := row{name: name}
		var text string
		for i := 0; i < rounds+1; i++ {
			t1 := time.Now()
			text = ok(tools.Overview, in)
			if i > 0 { // the first call warms the cache
				rw.ms = append(rw.ms, float64(time.Since(t1).Microseconds())/1000)
			}
		}
		rw.chars = len([]rune(text))
		table = append(table, rw)
		return text
	}
	busy := func(name, prefix string) {
		t.Helper()
		fresh := freshInReadable(t, s, corp, 20, 3, prefix)
		got := measure(name+": since the last check (60 new in 20 readable chats)", tools.OverviewIn{})
		if !strings.Contains(got, fmt.Sprintf(" %d new messages", fresh)) {
			t.Fatalf("%s: the %d new messages are not all shown: %.400s", name, fresh, got)
		}
		measure(name+": since=24h", tools.OverviewIn{Since: "24h"})
	}

	// quiet: the 6 quiet chats are readable and checked
	var allowQuiet []string
	for _, j := range quiet {
		u, _, _ := strings.Cut(j, "@")
		allowQuiet = append(allowQuiet, "+"+u)
	}
	s.setPolicy("allowlist", allowQuiet, nil)
	ok(tools.Overview, tools.OverviewIn{})
	ok(tools.MarkChecked, tools.MarkIn{})
	if got := measure("quiet: since the last check (all 340,000 after the mark are hidden)", tools.OverviewIn{}); !strings.Contains(got, "No new messages") {
		t.Fatalf("quiet: something new was shown: %.400s", got)
	}
	measure("quiet: since=24h", tools.OverviewIn{Since: "24h"})

	// busy: the benchmark's readable chats, checked, then new messages in 20
	s.setPolicy("allowlist", corp.allow, corp.deny)
	ok(tools.Overview, tools.OverviewIn{})
	ok(tools.MarkChecked, tools.MarkIn{})
	busy("busy", "F")
	ok(tools.MarkChecked, tools.MarkIn{})
	busy("busy, checked at the top", "G")

	var sb strings.Builder
	for _, n := range notes {
		sb.WriteString("- " + n + "\n")
	}
	sb.WriteString("\n| wa_overview | p50 ms | max ms | characters |\n|---|---|---|---|\n")
	for _, rw := range table {
		c := append([]float64{}, rw.ms...)
		sort.Float64s(c)
		fmt.Fprintf(&sb, "| %s | %.1f | %.1f | %d |\n", rw.name, p50(rw.ms), c[len(c)-1], rw.chars)
	}
	t.Log("\n" + sb.String())
}

// fillQuietChats writes n person chats of k old messages each (numbers
// +1 555 0003xxx) and returns their JIDs.
func fillQuietChats(t *testing.T, s *store, n, k int) []string {
	t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var jids []string
	base := time.Date(2020, 3, 1, 9, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		jid := fmt.Sprintf("1555%07d@s.whatsapp.net", 3000+i)
		jids = append(jids, jid)
		if err := archive.UpsertChat(ctx, tx, jid, "", false, ""); err != nil {
			t.Fatal(err)
		}
		if err := archive.UpsertName(ctx, tx, jid, fmt.Sprintf("Quiet %d Example", i), fmt.Sprintf("Quiet %d", i), "", ""); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < k; j++ {
			m := &archive.Message{ChatJID: jid, MsgID: fmt.Sprintf("Q%02d%05d", i, j), SenderJID: jid, FromMe: j%3 == 0,
				TS: base.Add(time.Duration(i*k+j) * time.Hour), Kind: "text", Body: fmt.Sprintf("quiet line %d %s", j, words2[j%len(words2)]),
				Source: "history", Raw: make([]byte, 120)}
			if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return jids
}

// freshInReadable writes k new person messages in each of the first n
// readable person chats of the corpus, as the live connection does (message
// ids start with prefix), and
// returns how many it wrote.
func freshInReadable(t *testing.T, s *store, c *bigCorpus, n, k int, prefix string) int {
	t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	wrote, chats := 0, 0
	for i := 0; i < len(c.chats) && chats < n; i += 3 {
		ch := c.chats[i]
		if ch.group {
			continue
		}
		chats++
		for j := 0; j < k; j++ {
			m := &archive.Message{ChatJID: ch.jid, MsgID: fmt.Sprintf("%s%03d%02d", prefix, i, j), SenderJID: ch.jid,
				TS: time.Now().Add(-time.Duration(k-j) * time.Minute), Kind: "text", Body: "new " + words2[(i+j)%len(words2)],
				Source: "live", Raw: make([]byte, 120)}
			if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
				t.Fatal(err)
			}
			wrote++
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return wrote
}
