package appshell

// The real halyard-mcp program over stdio, against the test daemon, for the
// two client names a Claude Code session or a Claude project thread on this
// PC brings: "claude-code" (Claude Code's own entry, "halyard-code") and
// "local-agent-mode-halyard" (the Claude app's own copy of its "halyard"
// entry, seen 28 Dec 2026). Only the first gets the two in-chat tools; the
// second is told to use the first one's tools.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/tools"
)

func TestInChatToolsOverStdioPerClient(t *testing.T) {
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
	// approval in the chat is on by default: nobody switched it on here
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, c := range []struct {
		name    string
		offered bool
	}{{"claude-code", true}, {"local-agent-mode-halyard", false}} {
		cmd := exec.Command(mcpBin)
		cmd.Env = append(os.Environ(), "HALYARD_HOME="+e.home, "HALYARD_PIPE=")
		sess, err := mcp.NewClient(&mcp.Implementation{Name: c.name, Version: "2.1.358"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatalf("%s: MCP over stdio: %v", c.name, err)
		}
		lr, err := sess.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		names := map[string]*mcp.Tool{}
		for _, tl := range lr.Tools {
			names[tl.Name] = tl
		}
		for _, n := range []string{tools.SendDraft, tools.AllowChats} {
			if (names[n] != nil) != c.offered {
				t.Fatalf("%s: %s listed %v", c.name, n, names[n] != nil)
			}
			if c.offered && names[n].Meta[tools.ApprovalMark] != true {
				t.Fatalf("%s: %s without the mark", c.name, n)
			}
		}
		if names[tools.DraftMessage] == nil || names[tools.Read] == nil {
			t.Fatalf("%s: tools %v", c.name, lr.Tools)
		}
		in := sess.InitializeResult().Instructions
		if !strings.HasPrefix(in, tools.Instructions) || strings.Contains(in, tools.InstructionsElsewhere) == c.offered {
			t.Fatalf("%s: instructions end %q", c.name, in[len(in)-120:])
		}
		if !c.offered {
			if _, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tools.SendDraft, Arguments: map[string]any{}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Fatalf("%s: send tool called: %v", c.name, err)
			}
		}
		sess.Close()
	}
}
