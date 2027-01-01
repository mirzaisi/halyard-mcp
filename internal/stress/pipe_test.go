package stress

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/daemon"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

func needWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("named pipe tests run on Windows")
	}
}

func seeded(t *testing.T) *store {
	t.Helper()
	s := newStore(t, "")
	if err := seed.Fill(context.Background(), s.db, s.vault, s.p.Media); err != nil {
		t.Fatal(err)
	}
	s.setPolicy("allowlist", []string{"+15550101", seed.GroupA}, nil)
	return s
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	return d[int(float64(len(d)-1)*p)]
}

// 20 MCP-side clients at once on the real pipe, each with its own
// connection, while live messages are written: every call answers, every
// answer belongs to its request, nothing from a denied chat appears.
func TestTwentyClientsAtOnce(t *testing.T) {
	par(t)
	needWindows(t)
	s := seeded(t)
	r := s.reader()
	addr := s.serve(r, s.manager(r, &recSender{}))
	stop := make(chan struct{})
	var writes atomic.Int64
	go func() {
		ctx := context.Background()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				continue
			}
			_, _, _ = archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: fmt.Sprintf("W%06d", i), SenderJID: seed.Alice,
				TS: seed.Base.Add(time.Duration(5000+i) * time.Minute), Kind: "text", Body: fmt.Sprintf("concurrent write %d", i), Source: "live"})
			if tx.Commit() == nil {
				writes.Add(1)
			}
		}
	}()
	calls := []struct {
		m  string
		in any
	}{
		{tools.Status, tools.StatusIn{}}, {tools.ListChats, tools.ListIn{}}, {tools.Read, tools.ReadIn{Chat: seed.Alice}},
		{tools.Search, tools.SearchIn{Query: "message"}}, {tools.Overview, tools.OverviewIn{Since: "2026-12-01"}},
		{tools.GetMessage, tools.GetIn{ID: pub(t, r, 5)}}, {tools.ChatContext, tools.ContextIn{Chat: seed.GroupA}},
		{tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true}}, {tools.Read, tools.ReadIn{Chat: seed.GroupB}},
	}
	var mu sync.Mutex
	var lat []time.Duration
	var errs []string
	var wg sync.WaitGroup
	n := 20
	per := 30
	if long() {
		per = 300
	}
	start := time.Now()
	for c := 0; c < n; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			cl, err := ipc.Dial(addr)
			if err != nil {
				mu.Lock()
				errs = append(errs, err.Error())
				mu.Unlock()
				return
			}
			defer cl.Close()
			for i := 0; i < per; i++ {
				k := calls[(c+i)%len(calls)]
				t0 := time.Now()
				resp, err := cl.Call(context.Background(), k.m, k.in)
				d := time.Since(t0)
				mu.Lock()
				lat = append(lat, d)
				switch {
				case err != nil:
					errs = append(errs, k.m+": "+err.Error())
				case strings.Contains(resp.Text, "must not be read"):
					errs = append(errs, k.m+": denied chat shown")
				case k.m == tools.Read && k.in.(tools.ReadIn).Chat == seed.GroupB && !resp.IsError:
					errs = append(errs, "denied group readable")
				case resp.IsError && !(k.m == tools.Read && k.in.(tools.ReadIn).Chat == seed.GroupB):
					errs = append(errs, k.m+": "+resp.Text)
				}
				mu.Unlock()
			}
		}(c)
	}
	wg.Wait()
	close(stop)
	el := time.Since(start)
	if len(errs) > 0 {
		t.Fatalf("%d errors, first: %s", len(errs), errs[0])
	}
	measure(t, "pipe20.calls", len(lat), "calls")
	measure(t, "pipe20.wall_s", fmt.Sprintf("%.1f", el.Seconds()), "s")
	measure(t, "pipe20.p50_ms", pct(lat, 0.5).Milliseconds(), "ms")
	measure(t, "pipe20.p99_ms", pct(lat, 0.99).Milliseconds(), "ms")
	measure(t, "pipe20.max_ms", pct(lat, 1).Milliseconds(), "ms")
	measure(t, "pipe20.concurrent_writes", writes.Load(), "commits")
}

// 20 clients draft at once: exactly 3 drafts are kept. 20 approvals of the
// same draft at once, all with valid signatures: exactly one send.
func TestConcurrentDraftsAndApprovals(t *testing.T) {
	par(t)
	needWindows(t)
	s := seeded(t)
	snd := &recSender{}
	r := s.reader()
	m := s.manager(r, snd)
	addr := s.serve(r, m)
	var ok, full atomic.Int32
	var ids sync.Map
	var wg sync.WaitGroup
	for c := 0; c < 20; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			cl, err := ipc.Dial(addr)
			if err != nil {
				t.Error(err)
				return
			}
			defer cl.Close()
			resp, err := cl.Call(context.Background(), tools.DraftCreate, approval.DraftIn{To: "+15550101", Text: fmt.Sprintf("draft %d", c)})
			switch {
			case err != nil:
				t.Error(err)
			case !resp.IsError:
				ok.Add(1)
				ids.Store(c, resp.Text)
			case strings.Contains(resp.Text, "already 3 drafts"):
				full.Add(1)
			default:
				t.Errorf("draft %d: %s", c, resp.Text)
			}
		}(c)
	}
	wg.Wait()
	if ok.Load() != 3 || full.Load() != 17 {
		t.Fatalf("%d drafts kept, %d refused; want 3 and 17", ok.Load(), full.Load())
	}
	cl, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	resp, _ := cl.Call(context.Background(), tools.ActionList, nil)
	var views []approval.View
	if err := json.Unmarshal([]byte(resp.Text), &views); err != nil || len(views) != 3 {
		t.Fatalf("action.list: %v %s", err, resp.Text)
	}
	v := views[0]
	var sent, refused atomic.Int32
	// A draft remembers its last MaxViews views; a press from an older one
	// is refused as not opened, and a few of those drop the draft. So only
	// as many views as it keeps, each pressed more than once.
	var presses [approval.MaxViews]approval.Press
	for i := range presses {
		presses[i] = press(m, v.ID)
	}
	for c := 0; c < 20; c++ {
		wg.Add(1)
		p := presses[c%len(presses)]
		go func() {
			defer wg.Done()
			cl, err := ipc.Dial(addr)
			if err != nil {
				t.Error(err)
				return
			}
			defer cl.Close()
			resp, err := cl.Call(context.Background(), tools.ActionApprove, p)
			if err != nil {
				t.Error(err)
				return
			}
			if !resp.IsError && strings.Contains(resp.Text, `"state":"sent"`) {
				sent.Add(1)
			} else {
				refused.Add(1)
			}
		}()
	}
	wg.Wait()
	if sent.Load() != 1 || snd.count() != 1 {
		t.Fatalf("one draft approved 20 times at once: %d sent answers, %d sends", sent.Load(), snd.count())
	}
}

// Three drafts pressed at the same moment: each is sent exactly once and
// every press is recorded. (Fixed bug 7 was about the signature counter of
// the credential; approval is a press now and has no counter.)
// HALYARD_STRESS_ROUNDS sets the rounds.
func TestThreeDraftsPressedAtOnce(t *testing.T) {
	par(t)
	needWindows(t)
	s := seeded(t)
	snd := &recSender{}
	r := s.reader()
	m := s.manager(r, snd)
	rounds := envInt("HALYARD_STRESS_ROUNDS", 60)
	wrong := 0
	for round := 0; round < rounds; round++ {
		var vs []*approval.View
		for i := 0; i < 3; i++ {
			v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: fmt.Sprintf("r%d d%d", round, i)})
			if err != nil {
				t.Fatal(err)
			}
			vs = append(vs, v)
		}
		before := snd.count()
		var wg sync.WaitGroup
		results := make([]bool, 3)
		gate := make(chan struct{})
		for i, v := range vs {
			wg.Add(1)
			p := press(m, v.ID)
			go func(i int) {
				defer wg.Done()
				<-gate
				out, err := m.Approve(context.Background(), p)
				results[i] = err == nil && out.State == "sent"
			}(i)
		}
		close(gate)
		wg.Wait()
		for _, ok := range results {
			if !ok {
				wrong++
			}
		}
		if snd.count()-before != 3 {
			wrong++
		}
	}
	measure(t, "press.rounds", rounds, "")
	measure(t, "press.not_sent_once", wrong, "rounds")
	if wrong > 0 {
		t.Fatalf("%d presses in %d rounds did not send their draft exactly once", wrong, rounds)
	}
}

// rawPipe opens the pipe as a plain file: bytes in, lines out, no client
// rules applied.
func rawPipe(t *testing.T, addr string) (*os.File, *bufio.Reader) {
	t.Helper()
	var f *os.File
	var err error
	for i := 0; i < 100; i++ {
		f, err = os.OpenFile(addr, os.O_RDWR, 0)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, bufio.NewReaderSize(f, 1<<20)
}

func readResp(t *testing.T, br *bufio.Reader, f *os.File) (ipc.Response, error) {
	t.Helper()
	type res struct {
		line []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		l, err := br.ReadBytes('\n')
		ch <- res{l, err}
	}()
	select {
	case x := <-ch:
		if x.err != nil {
			return ipc.Response{}, x.err
		}
		var r ipc.Response
		return r, json.Unmarshal(x.line, &r)
	case <-time.After(20 * time.Second):
		f.Close()
		return ipc.Response{}, errors.New("no answer in 20 s")
	}
}

// Malformed requests get an error answer and the connection keeps working;
// an over-long line closes only that connection.
func TestMalformedPipeRequests(t *testing.T) {
	par(t)
	needWindows(t)
	s := seeded(t)
	r := s.reader()
	addr := s.serve(r, s.manager(r, &recSender{}))
	f, br := rawPipe(t, addr)
	bad := []string{
		"garbage", "{", "{}", "null", "[]", `"string"`, "12345",
		`{"id":1}`, `{"id":"x","method":"ping"}`, `{"id":1e400,"method":"ping"}`,
		`{"id":1,"method":"wa_read","params":"not an object"}`,
		`{"id":1,"method":"wa_read","params":{"chat":12}}`,
		`{"id":1,"method":"wa_read","params":{"chat":"x","unknown":1}}`,
		`{"id":1,"method":"wa_read","params":{"chat":"` + seed.Alice + `","limit":-99999999999}}`,
		`{"id":1,"method":"wa_read","params":{"chat":"` + seed.Alice + `","before":-1,"after":-1,"around":-5}}`,
		`{"id":1,"method":"wa_get_message","params":{"id":9223372036854775807}}`,
		`{"id":1,"method":"wa_get_message","params":{"id":99999999999999999999}}`,
		`{"id":1,"method":"wa_search","params":{"query":"` + strings.Repeat(`\"`, 10000) + `"}}`,
		`{"id":1,"method":"draft.create","params":{"to":"+15550101","text":"x","file":"not base64!"}}`,
		`{"id":1,"method":"policy.set","params":{"mode":"all_except_deny"}}`,
		`{"id":1,"method":"action.approve","params":{"id":"nope","assertion":{"x":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + `}}}`,
		`{"id":1,"method":"` + strings.Repeat("m", 100000) + `"}`,
		"{\"id\":1,\"method\":\"ping\x00\"}",
		"{\"id\":1,\"method\":\"wa_read\",\"params\":{\"chat\":\"\xff\xfe\"}}",
		`{"id":1,"method":"wa_read","params":` + strings.Repeat("[", 100000) + strings.Repeat("]", 100000) + `}`,
	}
	for i, b := range bad {
		if _, err := f.Write([]byte(b + "\n")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		resp, err := readResp(t, br, f)
		if err != nil {
			t.Fatalf("request %d (%.40q): %v", i, b, err)
		}
		if !resp.IsError && !strings.HasPrefix(resp.Text, "pong") && !strings.Contains(resp.Text, "Chat ") {
			t.Errorf("request %d (%.40q) was accepted: %.200s", i, b, resp.Text)
		}
		if strings.Contains(resp.Text, "must not be read") {
			t.Fatalf("request %d leaked a denied chat", i)
		}
	}
	// many requests in one write are answered in order
	var batch strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&batch, `{"id":%d,"method":"ping"}`+"\n", i)
	}
	if _, err := f.Write([]byte(batch.String())); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 500; i++ {
		resp, err := readResp(t, br, f)
		if err != nil || resp.ID != int64(i) {
			t.Fatalf("pipelined answer %d: %+v %v", i, resp, err)
		}
	}
	// a line over the cap closes this connection only
	f2, br2 := rawPipe(t, addr)
	start := time.Now()
	huge := make([]byte, ipc.MaxLine+1024)
	for i := range huge {
		huge[i] = 'a'
	}
	_, _ = f2.Write(huge)
	_, _ = f2.Write([]byte("\n" + `{"id":3,"method":"ping"}` + "\n"))
	if resp, err := readResp(t, br2, f2); err == nil {
		t.Fatalf("the connection stayed open after an over-long line: %+v", resp)
	}
	measure(t, "pipe.overlong_line_rejected_ms", time.Since(start).Milliseconds(), "ms")
	if _, err := f.Write([]byte(`{"id":7,"method":"ping"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if resp, err := readResp(t, br, f); err != nil || resp.ID != 7 {
		t.Fatalf("other connection after the over-long line: %v", err)
	}
}

// Huge requests just under the cap, ten at once: answered, and the memory
// they take is written down.
func TestHugeRequestsMemory(t *testing.T) {
	needWindows(t)
	s := seeded(t)
	r := s.reader()
	addr := s.serve(r, s.manager(r, &recSender{}))
	n := 2
	if long() {
		n = 10
	}
	payload := `{"id":1,"method":"wa_search","params":{"query":"` + strings.Repeat("q", ipc.MaxLine-200) + `"}}` + "\n"
	before := heapMB()
	var wg sync.WaitGroup
	var failed atomic.Int32
	mb := peak(func() {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f, br := rawPipe(t, addr)
				if _, err := f.Write([]byte(payload)); err != nil {
					failed.Add(1)
					return
				}
				if _, err := readResp(t, br, f); err != nil {
					failed.Add(1)
				}
			}()
		}
		wg.Wait()
	})
	if failed.Load() > 0 {
		t.Fatalf("%d of %d huge requests got no answer", failed.Load(), n)
	}
	measure(t, fmt.Sprintf("pipe.huge_requests_%d_x_24MiB_peak_heap_mb", n), int(mb-before), "MiB above baseline")
}

// Connections that never send anything: each keeps one goroutine and one
// pipe instance until ipc.IdleTimeout closes it (lowered here to 1 s; 10
// minutes in the daemon); meanwhile the daemon still answers normal calls,
// and a client whose connection was closed redials on its next call.
func TestIdleConnections(t *testing.T) {
	needWindows(t)
	old := ipc.IdleTimeout
	ipc.IdleTimeout = time.Second
	t.Cleanup(func() { ipc.IdleTimeout = old })
	s := seeded(t)
	r := s.reader()
	addr := s.serve(r, nil)
	g0 := runtime.NumGoroutine()
	n := 200
	for i := 0; i < n; i++ {
		rawPipe(t, addr)
	}
	time.Sleep(200 * time.Millisecond)
	cl, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	start := time.Now()
	if resp, err := cl.Call(context.Background(), tools.Ping, nil); err != nil || !strings.HasPrefix(resp.Text, "pong") {
		t.Fatalf("ping with %d idle connections: %v", n, err)
	}
	measure(t, "pipe.ping_with_200_idle_conns_ms", time.Since(start).Milliseconds(), "ms")
	measure(t, "pipe.goroutines_per_idle_conn", fmt.Sprintf("%.2f", float64(runtime.NumGoroutine()-g0)/float64(n)), "")
	deadline := time.Now().Add(15 * time.Second)
	for runtime.NumGoroutine()-g0 > n/10 {
		if time.Now().After(deadline) {
			t.Fatalf("idle connections not closed: %d goroutines above the start", runtime.NumGoroutine()-g0)
		}
		time.Sleep(100 * time.Millisecond)
	}
	measure(t, "pipe.goroutines_left_after_idle_timeout", runtime.NumGoroutine()-g0, "")
	if resp, err := cl.Call(context.Background(), tools.Ping, nil); err != nil || !strings.HasPrefix(resp.Text, "pong") {
		t.Fatalf("ping after the idle close: %v", err)
	}
}

// Two daemons: the second one cannot take the single-instance lock, also
// when the data folder is spelled differently, and cannot take the pipe.
func TestTwoDaemons(t *testing.T) {
	par(t)
	needWindows(t)
	s := newStore(t, "")
	rel1, err := daemon.SingleInstance(s.p.InstanceID, s.p.LockFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.SingleInstance(s.p.InstanceID, s.p.LockFile); err == nil {
		t.Fatal("a second daemon took the same instance lock")
	}
	// another spelling of the same folder gives another mutex name; the lock
	// file still stops it
	if _, err := daemon.SingleInstance("other-spelling-id", `\\?\`+s.p.LockFile); err == nil {
		t.Fatal("a second daemon with another spelling of the data folder started")
	}
	rel1()
	rel2, err := daemon.SingleInstance(s.p.InstanceID, s.p.LockFile)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	rel2()
	l, err := ipc.Listen(s.p.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := ipc.Listen(s.p.Pipe); !errors.Is(err, ipc.ErrInUse) {
		t.Fatalf("second listener: %v", err)
	}
}

// If two processes did open the same store (the lock is the only thing that
// prevents it), concurrent writes still all land and the file stays sound.
func TestTwoWritersOnOneStore(t *testing.T) {
	par(t)
	s := newStore(t, "")
	other, err := archive.Open(s.p.Store, s.key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	n := 40
	if long() {
		n = 500
	}
	for w, db := range []*archive.DB{s.db, other} {
		wg.Add(1)
		go func(w int, db *archive.DB) {
			defer wg.Done()
			ctx := context.Background()
			for i := 0; i < n; i++ {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Error(err)
					return
				}
				if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: fmt.Sprintf("W%d-%d", w, i), TS: t0, Kind: "text", Body: "x", Source: "live"}); err != nil {
					tx.Rollback()
					t.Error(err)
					return
				}
				if err := tx.Commit(); err != nil {
					t.Error(err)
					return
				}
			}
		}(w, db)
	}
	wg.Wait()
	if c := s.count(`SELECT COUNT(*) FROM messages`); c != 2*n {
		t.Fatalf("%d of %d writes landed", c, 2*n)
	}
	var ic string
	_ = s.db.QueryRow(`PRAGMA integrity_check`).Scan(&ic)
	if ic != "ok" {
		t.Fatal(ic)
	}
}

// 20 real halyard-mcp processes (MCP over stdio) against one pipe. Long run:
// it builds the binary.
func TestTwentyMCPProcesses(t *testing.T) {
	par(t)
	needLong(t)
	needWindows(t)
	s := seeded(t)
	r := s.reader()
	addr := s.serve(r, s.manager(r, &recSender{}))
	bin := filepath.Join(t.TempDir(), "halyard-mcp.exe")
	build := exec.Command("go", "build", "-o", bin, "halyard/cmd/halyard-mcp")
	build.Env = append(os.Environ(), "GOARCH=amd64", "CGO_ENABLED=0", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var lat []time.Duration
	var errs []string
	start := time.Now()
	for c := 0; c < 20; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			fail := func(e string) { mu.Lock(); errs = append(errs, e); mu.Unlock() }
			cmd := exec.Command(bin)
			cmd.Env = append(os.Environ(), "HALYARD_HOME="+s.p.Home, "HALYARD_PIPE="+addr)
			in, _ := cmd.StdinPipe()
			outp, _ := cmd.StdoutPipe()
			if err := cmd.Start(); err != nil {
				fail(err.Error())
				return
			}
			defer func() { in.Close(); _ = cmd.Wait() }()
			br := bufio.NewReaderSize(outp, 4<<20)
			send := func(v any) { b, _ := json.Marshal(v); _, _ = in.Write(append(b, '\n')) }
			recv := func(id int) (map[string]any, error) {
				for {
					line, err := br.ReadBytes('\n')
					if err != nil {
						return nil, err
					}
					var m map[string]any
					if json.Unmarshal(line, &m) == nil && m["id"] == float64(id) {
						return m, nil
					}
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18",
				"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "stress", "version": "1"}}})
			if _, err := recv(1); err != nil {
				fail("initialize: " + err.Error())
				return
			}
			send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
			for i := 0; i < 20; i++ {
				id := 10 + i
				name, args := tools.Status, map[string]any{}
				switch i % 4 {
				case 1:
					name, args = tools.Read, map[string]any{"chat": seed.Alice}
				case 2:
					name, args = tools.Search, map[string]any{"query": "message"}
				case 3:
					name, args = tools.Read, map[string]any{"chat": seed.GroupB}
				}
				t1 := time.Now()
				send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
				m, err := recv(id)
				d := time.Since(t1)
				mu.Lock()
				lat = append(lat, d)
				mu.Unlock()
				if err != nil {
					fail(name + ": " + err.Error())
					return
				}
				b, _ := json.Marshal(m)
				if strings.Contains(string(b), "must not be read") {
					fail("denied chat shown through MCP")
				}
				if i%4 != 3 && strings.Contains(string(b), `"isError":true`) {
					fail(name + ": " + string(b))
				}
			}
		}(c)
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d errors, first: %s", len(errs), errs[0])
	}
	measure(t, "mcp20.tool_calls", len(lat), "calls")
	measure(t, "mcp20.wall_s", fmt.Sprintf("%.1f", time.Since(start).Seconds()), "s")
	measure(t, "mcp20.p50_ms", pct(lat, 0.5).Milliseconds(), "ms")
	measure(t, "mcp20.p99_ms", pct(lat, 0.99).Milliseconds(), "ms")
}
