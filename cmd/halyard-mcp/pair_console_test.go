package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// fakePairDaemon answers pair.begin and pair.status like the daemon, with a
// made-up code, and records which methods were called.
func fakePairDaemon(t *testing.T) (addr string, calls func() []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		addr = fmt.Sprintf(`\\.\pipe\halyard-pairtest-%d`, time.Now().UnixNano())
	} else {
		sd, err := os.MkdirTemp("", "pt")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sd) })
		addr = filepath.Join(sd, "d.sock")
	}
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var mu sync.Mutex
	var got []string
	go func() {
		_ = ipc.Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			mu.Lock()
			got = append(got, method)
			mu.Unlock()
			b, _ := json.Marshal(pairStatus{State: "paired", Code: "2@MADEUPPAIRCODE,test", Until: time.Now().Add(time.Minute).Unix()})
			if method == tools.PairBegin {
				b, _ = json.Marshal(pairStatus{State: "open", Code: "2@MADEUPPAIRCODE,test", Until: time.Now().Add(time.Minute).Unix()})
			}
			return ipc.Response{Text: string(b)}
		})
	}()
	return addr, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

func pipeFiles(t *testing.T, input string) (in, out *os.File, read func() string) {
	t.Helper()
	ir, iw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.WriteString(iw, input); _ = iw.Close() }()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&buf, or); close(done) }()
	t.Cleanup(func() { _ = ir.Close(); _ = or.Close() })
	return ir, ow, func() string { _ = ow.Close(); <-done; return buf.String() }
}

// With stdout or stdin redirected (a file, or an AI client's shell
// tool capturing the output) pair opens no session and writes no code.
func TestPairRefusesWithoutAConsole(t *testing.T) {
	addr, calls := fakePairDaemon(t)
	in, out, read := pipeFiles(t, "LINK\n")
	err := pair(&conn{addr: addr}, in, out)
	text := read()
	if err != errNotConsole {
		t.Fatalf("err %v", err)
	}
	if text != "" || len(calls()) != 0 {
		t.Fatalf("wrote %q, daemon calls %v", text, calls())
	}
	// redirected to a file: the same
	f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in2, _, _ := pipeFiles(t, "LINK\n")
	if err := pair(&conn{addr: addr}, in2, f); err != errNotConsole {
		t.Fatalf("file: %v", err)
	}
	if b, _ := os.ReadFile(f.Name()); len(b) != 0 || len(calls()) != 0 {
		t.Fatalf("file holds %q, daemon calls %v", b, calls())
	}
	if strings.Contains(errNotConsole.Error(), "MADEUP") {
		t.Fatal("error holds the code")
	}
}

// At a terminal, nothing happens until the person types LINK; then the code
// is drawn as blocks only, never as text.
func TestPairNeedsTheTypedConfirmation(t *testing.T) {
	old := isTerminal
	isTerminal = func(*os.File) bool { return true }
	t.Cleanup(func() { isTerminal = old })
	addr, calls := fakePairDaemon(t)

	in, out, read := pipeFiles(t, "yes\n")
	if err := pair(&conn{addr: addr}, in, out); err == nil {
		t.Fatal("ran without LINK")
	}
	if text := read(); strings.Contains(text, "MADEUP") || strings.Contains(text, "\x1b[40m") || len(calls()) != 0 {
		t.Fatalf("not confirmed, but: %q %v", text, calls())
	}

	in, out, read = pipeFiles(t, "LINK\n")
	if err := pair(&conn{addr: addr}, in, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	if strings.Contains(text, "MADEUP") || !strings.Contains(text, "\x1b[40m") || !strings.Contains(text, "Linked.") {
		t.Fatalf("confirmed run printed %q", text)
	}
	if c := calls(); len(c) == 0 || c[0] != tools.PairBegin {
		t.Fatalf("calls %v", c)
	}
}

// No text an AI can be shown names the command: the MCP tool descriptions
// and the daemon's state details (wa_status). The usage line does not
// either, since an AI that runs halyard-mcp wrongly reads it.
func TestNoAITextNamesThePairCommand(t *testing.T) {
	root := filepath.Join("..", "..")
	var bad []string
	_ = filepath.Walk(filepath.Join(root, "internal"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for i, line := range strings.Split(string(b), "\n") {
			code := line
			if j := strings.Index(code, "//"); j >= 0 {
				code = code[:j] // comments are not shown to anyone
			}
			if strings.Contains(code, "halyard-mcp pair") {
				bad = append(bad, fmt.Sprintf("%s:%d", p, i+1))
			}
		}
		return nil
	})
	src, _ := os.ReadFile("main.go")
	for i, line := range strings.Split(string(src), "\n") {
		if strings.Contains(line, "usage:") && strings.Contains(line, "pair") {
			bad = append(bad, fmt.Sprintf("main.go:%d", i+1))
		}
	}
	if len(bad) > 0 {
		t.Fatalf("texts naming the CLI pairing: %v", bad)
	}
}
