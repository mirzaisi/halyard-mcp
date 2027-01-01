package appshell

// The real halyard-mcp program over stdio, against the test daemon: the tool
// that sends without asking is not listed by default, is listed once the
// person switched it on in the window (the client is told that the list
// changed), and is gone again once it is switched off, all in one session.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/tools"
)

func TestNoAskToolOverStdio(t *testing.T) {
	if testing.Short() {
		t.Skip("builds halyard-mcp")
	}
	e := newTestEnv(t)
	sh, _ := newShell(e)
	mcpBin := filepath.Join(e.bin, "halyard-mcp")
	if runtime.GOOS == "windows" {
		mcpBin += ".exe"
	}
	build := exec.Command("go", "build", "-p", "2", "-o", mcpBin, "halyard/cmd/halyard-mcp")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build halyard-mcp: %v\n%s", err, out)
	}
	startDaemon(t, e, sh)
	waitFor(t, "the daemon", func() bool { return get(okData(t, page(t, sh, "state", nil)), "daemon", "state") == "running" })
	if get(okData(t, page(t, sh, "state", nil)), "noask", "on") != false {
		t.Fatal("on by default")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var mu sync.Mutex
	changed := 0
	cmd := exec.Command(mcpBin)
	cmd.Env = append(os.Environ(), "HALYARD_HOME="+e.home, "HALYARD_PIPE=")
	client := mcp.NewClient(&mcp.Implementation{Name: tools.InChatClient, Version: tools.InChatMinVersion}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { mu.Lock(); changed++; mu.Unlock() }})
	sess, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("MCP over stdio: %v", err)
	}
	defer sess.Close()
	listed := func() (*mcp.Tool, *mcp.Tool) {
		t.Helper()
		lr, err := sess.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var noask, draftTool *mcp.Tool
		for _, tl := range lr.Tools {
			switch tl.Name {
			case tools.SendNoAsk:
				noask = tl
			case tools.DraftMessage:
				draftTool = tl
			}
		}
		return noask, draftTool
	}
	told := func() int { mu.Lock(); defer mu.Unlock(); return changed }
	unknown := func(when string) {
		t.Helper()
		if _, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.SendNoAsk, Arguments: map[string]any{"to": "x", "message": "y"}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("%s: called: %v", when, err)
		}
	}

	// off
	if tl, d := listed(); tl != nil || d == nil || strings.Contains(d.Description, tools.DraftMessageNoAsk) {
		t.Fatalf("off: listed %v", tl != nil)
	}
	unknown("off")

	// on: the window asked about the risk, then pressed the daemon's action
	if r := confirmRes(t, sh, "noask.on", map[string]any{}); r["ok"] != true {
		t.Fatalf("switch on: %v", r)
	}
	if get(okData(t, page(t, sh, "state", nil)), "noask", "on") != true {
		t.Fatal("not on after the press")
	}
	waitFor(t, "the tool list change after switching on", func() bool { return told() >= 1 })
	tl, d := listed()
	if tl == nil || !strings.Contains(d.Description, tools.DraftMessageNoAsk) {
		t.Fatal("on: not listed")
	}
	if _, marked := tl.Meta[tools.ApprovalMark]; marked || tl.Annotations == nil || tl.Annotations.DestructiveHint == nil || !*tl.Annotations.DestructiveHint {
		t.Fatalf("on: listing %+v %+v", tl.Meta, tl.Annotations)
	}

	// off again, at once, for this running session
	n := told()
	if r := confirmRes(t, sh, "noask.off", map[string]any{}); r["ok"] != true {
		t.Fatalf("switch off: %v", r)
	}
	unknown("right after switching off")
	waitFor(t, "the tool list change after switching off", func() bool { return told() > n })
	if tl, _ := listed(); tl != nil {
		t.Fatal("off again: still listed")
	}
}
