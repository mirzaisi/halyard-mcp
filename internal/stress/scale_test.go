package stress

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/archive"
	"halyard/internal/tools"
)

// Live messages through the daemon's handler, one commit each (the archive
// writes with synchronous=FULL before the message is acknowledged).
func TestLiveMessageRate(t *testing.T) {
	par(t)
	n := 200
	if long() {
		n = 2000
	}
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	start := time.Now()
	for i := 0; i < n; i++ {
		if !d.cli.Emit(textMsg(alice, alice, fmt.Sprintf("R%06d", i), t0.Add(time.Duration(i)*time.Second), "rate test message")) {
			t.Fatal("not acked")
		}
	}
	el := time.Since(start)
	if got := s.count(`SELECT COUNT(*) FROM messages`); got != n {
		t.Fatalf("stored %d of %d", got, n)
	}
	measure(t, "live.emit_per_message_ms", fmt.Sprintf("%.2f", float64(el.Microseconds())/float64(n)/1000), "ms")
	measure(t, "live.messages_per_second", int(float64(n)/el.Seconds()), "msg/s")
}

// chatFor spreads messages over chats: one big chat with share of them, the
// rest over people and groups.
type corpus struct {
	total, big int
	chats      []string
}

func makeCorpus(total, big int) *corpus {
	c := &corpus{total: total, big: big}
	// 97 phone chats (+1 555 0102-0198; 0101 is the big chat) and 100 groups
	for i := 2; i < 99; i++ {
		c.chats = append(c.chats, fmt.Sprintf("155501%02d@s.whatsapp.net", i))
	}
	for i := 0; i < 100; i++ {
		c.chats = append(c.chats, fmt.Sprintf("1203630000000%05d@g.us", i+10))
	}
	return c
}

var words = []string{"meeting", "dinner", "tomorrow", "invoice", "train", "photo", "birthday", "coffee", "office", "weekend"}

func (c *corpus) messages() []*archive.Message {
	out := make([]*archive.Message, 0, c.total)
	for i := 0; i < c.total; i++ {
		chat := alice.String()
		if i >= c.big {
			chat = c.chats[i%len(c.chats)]
		}
		sender := chat
		if strings.HasSuffix(chat, "@g.us") {
			sender = fmt.Sprintf("155501%02d@s.whatsapp.net", i%100)
		}
		body := fmt.Sprintf("message %d about %s and %s", i, words[i%len(words)], words[(i/7)%len(words)])
		if i == c.total/2 {
			body = "the unique needle word quokka is here"
		}
		out = append(out, &archive.Message{ChatJID: chat, MsgID: fmt.Sprintf("S%07d", i), SenderJID: sender, FromMe: i%4 == 0,
			TS: t0.Add(time.Duration(i) * 10 * time.Second), Kind: "text", Body: body, Source: "history"})
	}
	return out
}

// 100,000 messages with one chat of 50,000 (20,000 and 10,000 in the normal
// run): insert time, store size, and the time and memory of each read tool.
func TestHundredThousandMessages(t *testing.T) {
	par(t)
	total, big := 20000, 10000
	if long() {
		total, big = 100000, 50000
	}
	s := newStore(t, "")
	c := makeCorpus(total, big)
	msgs := c.messages()
	start := time.Now()
	s.bulk(msgs)
	ins := time.Since(start)
	measure(t, fmt.Sprintf("scale%d.bulk_insert_s", total), fmt.Sprintf("%.1f", ins.Seconds()), "s")
	msgs = nil
	s.setPolicy("all_except_deny", nil, []string{"+15550199"})
	r := s.reader()

	type tc struct {
		name, method string
		in           any
		want         string
	}
	cases := []tc{
		{"status", tools.Status, tools.StatusIn{}, "Readable:"},
		{"list_chats", tools.ListChats, tools.ListIn{Limit: 100}, "readable chats"},
		{"overview_all_new", tools.Overview, tools.OverviewIn{Since: "2026-11-01"}, "new messages in"},
		{"read_latest_big", tools.Read, tools.ReadIn{Chat: alice.String()}, "messages"},
		{"read_full_page_big", tools.Read, tools.ReadIn{Chat: alice.String(), FromStart: true, Full: true}, "Reading from the start"},
		{"search_common", tools.Search, tools.SearchIn{Query: "dinner"}, "results"},
		{"search_rare", tools.Search, tools.SearchIn{Query: "quokka"}, "1 results"},
		{"search_big_chat", tools.Search, tools.SearchIn{Query: "invoice train", Chat: alice.String()}, "results"},
		{"chat_context_big", tools.ChatContext, tools.ContextIn{Chat: alice.String()}, "messages in total"},
		{"get_message", tools.GetMessage, tools.GetIn{ID: pub(t, r, int64(total/2))}, "Message #"},
	}
	for _, k := range cases {
		var resp string
		var isErr bool
		start := time.Now()
		mb := peak(func() {
			x := call(t, r, k.method, k.in)
			resp, isErr = x.Text, x.IsError
		})
		el := time.Since(start)
		if isErr || !strings.Contains(resp, k.want) {
			t.Errorf("%s: %v %.400s", k.name, isErr, resp)
		}
		if n := len([]rune(resp)); n > 80000 {
			t.Errorf("%s: answer of %d characters is over max_output_chars", k.name, n)
		}
		measure(t, fmt.Sprintf("scale%d.%s_ms", total, k.name), el.Milliseconds(), "ms")
		measure(t, fmt.Sprintf("scale%d.%s_peak_heap_mb", total, k.name), int(mb), "MiB")
		measure(t, fmt.Sprintf("scale%d.%s_chars", total, k.name), len([]rune(resp)), "chars")
	}
	// paging through the whole big chat with full=true reaches the end and
	// shows every message exactly once
	start = time.Now()
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), FromStart: true, Full: true})
	shown := strings.Count(resp.Text, "\n#")
	pages := 1
	for strings.Contains(resp.Text, "after=") && pages < 2000 {
		i := strings.LastIndex(resp.Text, "after=")
		var after int64
		fmt.Sscanf(resp.Text[i+len("after="):], "%d", &after)
		resp = call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), After: after, Full: true})
		shown += strings.Count(resp.Text, "\n#")
		pages++
	}
	if shown != big || !strings.Contains(resp.Text, "where you left off was updated") {
		t.Errorf("full read showed %d of %d in %d pages; last: %.300s", shown, big, pages, resp.Text)
	}
	measure(t, fmt.Sprintf("scale%d.full_read_big_chat_s", total), fmt.Sprintf("%.1f", time.Since(start).Seconds()), "s")
	measure(t, fmt.Sprintf("scale%d.full_read_big_chat_pages", total), pages, "pages")
	var size int64
	_ = s.db.QueryRow(`SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&size)
	measure(t, fmt.Sprintf("scale%d.store_mb", total), size>>20, "MiB")
	measure(t, fmt.Sprintf("scale%d.heap_after_mb", total), int(heapMB()), "MiB")
	_ = types.GroupServer
}
