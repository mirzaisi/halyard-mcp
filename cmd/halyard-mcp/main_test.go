package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/draft"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/reader"
	"halyard/internal/seal"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// End to end, in one process and without WhatsApp: an MCP client talks to
// halyard-mcp's server, which forwards over the owner-only pipe to the reader,
// which reads the encrypted store.
func TestMCPOverPipeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(dir, "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, _ := seal.New(k)
	if err := seed.Fill(context.Background(), db, v, filepath.Join(dir, "media")); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte(`{"read_policy":{"allow":["15550101"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := policy.FromLegacy(cfg.Legacy) // the store's list, as the daemon would hand it over
	if err != nil {
		t.Fatal(err)
	}
	r := &reader.Reader{DB: db, Files: v, OpenDir: filepath.Join(dir, "open"), Cfg: func() (*config.Config, error) { return cfg, nil },
		Rules: func(context.Context) (*policy.Rules, error) { return rules, nil },
		State: func() (string, string) { return "connected", "" }}
	var addr string
	if runtime.GOOS == "windows" {
		addr = fmt.Sprintf(`\\.\pipe\halyard-e2e-%d`, time.Now().UnixNano())
	} else {
		sd, err := os.MkdirTemp("", "e2e") // unix socket paths must stay short (macOS)
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(sd)
		addr = filepath.Join(sd, "d.sock")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{addr: addr}
	// before the daemon runs: a clear error, no crash
	docs := filepath.Join(dir, "Documents")
	_ = os.MkdirAll(docs, 0o700)
	srv := newServer(c, draft.Options{Roots: []string{docs}, Forbidden: []string{dir + string(filepath.Separator) + "home"}})
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_status", Arguments: map[string]any{}})
	if err != nil || !res.IsError || !strings.Contains(text(res), "not running") {
		t.Fatalf("status without daemon: %v %s", err, text(res))
	}

	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	var drafted []json.RawMessage
	go func() {
		_ = ipc.Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			if method == tools.DraftCreate {
				drafted = append(drafted, params)
				return ipc.Response{Text: `{"id":"d1","text":"draft stub","card_text":"draft stub"}`}
			}
			return r.Call(ctx, method, params)
		})
	}()

	tl, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tl.Tools {
		names = append(names, tool.Name)
		for _, bad := range []string{"send", "approve", "delete"} {
			if strings.Contains(tool.Name, bad) {
				t.Fatalf("tool %s", tool.Name)
			}
		}
	}
	if len(names) != 12 {
		t.Fatalf("tools: %v", names)
	}
	// a draft's file is read here, under the path rules, and only its bytes
	// are forwarded; a refused path never reaches the daemon
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_draft_message", Arguments: map[string]any{"to": "+1 555 0101", "text": "hi", "file": filepath.Join(dir, "store.db")}})
	if !res.IsError || !strings.Contains(text(res), "file refused") || len(drafted) != 0 {
		t.Fatalf("draft with a file outside the roots: %s (%d forwarded)", text(res), len(drafted))
	}
	_ = os.WriteFile(filepath.Join(docs, "note.txt"), []byte("hello file"), 0o600)
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_draft_message", Arguments: map[string]any{"to": "+1 555 0101", "text": "hi", "file": filepath.Join(docs, "note.txt")}})
	if res.IsError || len(drafted) != 1 {
		t.Fatalf("draft: %s", text(res))
	}
	var fwd struct {
		To, Text, FileName string `json:"-"`
		File               []byte `json:"file"`
		Name               string `json:"file_name"`
	}
	_ = json.Unmarshal(drafted[0], &fwd)
	if string(fwd.File) != "hello file" || fwd.Name != "note.txt" {
		t.Fatalf("forwarded %s", drafted[0])
	}
	// a changed draft names the one it replaces; the schema offers it
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_draft_message", Arguments: map[string]any{"to": "+1 555 0101", "text": "hi again", "replaces": "d0123"}})
	if res.IsError || len(drafted) != 2 || !strings.Contains(string(drafted[1]), `"replaces":"d0123"`) {
		t.Fatalf("revision: %s (%d forwarded)", text(res), len(drafted))
	}
	for _, tool := range tl.Tools {
		if tool.Name == "wa_draft_message" {
			sc, _ := json.Marshal(tool.InputSchema)
			if !strings.Contains(string(sc), `"replaces"`) || !strings.Contains(string(sc), `"to"`) {
				t.Fatalf("draft schema: %s", sc)
			}
		}
	}
	res, err = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_read", Arguments: map[string]any{"chat": "+1 555 0101", "limit": 5}})
	if err != nil || res.IsError || !strings.Contains(text(res), "alice message 79") || !strings.Contains(text(res), "<wa-data id=") {
		t.Fatalf("read: %v %s", err, text(res))
	}
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_read", Arguments: map[string]any{"chat": "120363000000000002@g.us"}})
	if !res.IsError || strings.Contains(text(res), "SECRET") {
		t.Fatalf("denied group: %s", text(res))
	}
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_status", Arguments: map[string]any{}})
	if res.IsError || !strings.Contains(text(res), "Readable: 1 chats") {
		t.Fatalf("status: %s", text(res))
	}
}

// The AI client's name (MCP initialize) is told to the daemon on every pipe
// connection before anything else, also after the pipe client redialled by
// itself because the daemon restarted: before, the name went only to the
// first connection, so every draft made after a daemon restart showed no
// client in the window.
func TestClientNameSurvivesDaemonRestart(t *testing.T) {
	var addr string
	if runtime.GOOS == "windows" {
		addr = fmt.Sprintf(`\\.\pipe\halyard-name-%d`, time.Now().UnixNano())
	} else {
		sd, err := os.MkdirTemp("", "nm")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(sd)
		addr = filepath.Join(sd, "d.sock")
	}
	type seen struct {
		names  map[uint64]string
		drafts []string // the client name of the connection each draft came on
	}
	serve := func(ctx context.Context, s *seen, mu *sync.Mutex) {
		l, err := ipc.Listen(addr)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_ = ipc.Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
				mu.Lock()
				defer mu.Unlock()
				switch method {
				case tools.MCPClient:
					var in tools.MCPClientIn
					_ = json.Unmarshal(params, &in)
					s.names[ipc.ConnID(ctx)] = in.Name
					return ipc.Response{Text: "{}"}
				case tools.DraftCreate:
					s.drafts = append(s.drafts, s.names[ipc.ConnID(ctx)])
					return ipc.Response{Text: `{"id":"d1","text":"draft stub","card_text":"draft stub"}`}
				}
				return ipc.Response{Text: "ok"}
			})
		}()
	}
	var mu sync.Mutex
	first := &seen{names: map[uint64]string{}}
	ctx1, stop1 := context.WithCancel(context.Background())
	serve(ctx1, first, &mu)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{addr: addr}
	srv := newServer(c, draft.Options{})
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "Example AI", Version: "0"}, nil)
	sess, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	draftOnce := func() {
		t.Helper()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "wa_draft_message", Arguments: map[string]any{"to": "+1 555 0101", "text": "hi"}})
		if err != nil || res.IsError {
			t.Fatalf("draft: %v %s", err, text(res))
		}
	}
	draftOnce()
	// the daemon restarts on the same pipe name
	stop1()
	time.Sleep(300 * time.Millisecond)
	second := &seen{names: map[uint64]string{}}
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	serve(ctx2, second, &mu)
	draftOnce()
	draftOnce()
	mu.Lock()
	defer mu.Unlock()
	if len(first.drafts) != 1 || first.drafts[0] != "Example AI" {
		t.Fatalf("before the restart: %q", first.drafts)
	}
	if len(second.drafts) != 2 {
		t.Fatalf("after the restart %d drafts arrived", len(second.drafts))
	}
	for i, n := range second.drafts {
		if n != "Example AI" {
			t.Errorf("draft %d after the daemon restart came on a connection named %q", i+1, n)
		}
	}
}

func text(r *mcp.CallToolResult) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// halyard-mcp's own answers (daemon not running, file refused) follow the
// language in config.json; without one they stay English.
func TestOwnAnswersInTheConfigLanguage(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfg, []byte(`{"language":"de"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &conn{addr: filepath.Join(dir, "no-daemon"), config: cfg}
	res, _, _ := c.result(c.call(context.Background(), tools.Status, tools.StatusIn{}))
	if !res.IsError || text(res) != i18n.New("de").T("mcp.no_daemon") {
		t.Fatalf("german: %s", text(res))
	}
	c = &conn{addr: filepath.Join(dir, "no-daemon")}
	res, _, _ = c.result(c.call(context.Background(), tools.Status, tools.StatusIn{}))
	if text(res) != errNoDaemon.Error() {
		t.Fatalf("english: %s", text(res))
	}
}
