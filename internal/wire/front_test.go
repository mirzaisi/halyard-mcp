package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

func frontAddr(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\halyard-test-front-%d`, time.Now().UnixNano())
	}
	dir, err := os.MkdirTemp("", "fr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

// Before the store is open the pipe answers: ping, the phase ("starting",
// opening the saved chats) and one plain sentence for anything else. Once
// ready, every call goes to the real handler and the phase says so.
func TestFrontAnswersWhileStarting(t *testing.T) {
	addr := frontAddr(t)
	f, err := Open(addr, FrontOptions{Version: "1.2.3", Starting: func() string { return "made-up starting sentence" }})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	call := func(method string) ipc.Response {
		t.Helper()
		r, err := c.Call(ctx, method, struct{}{})
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return r
	}
	if r := call(tools.Ping); r.IsError || r.Text != "pong 1.2.3" {
		t.Fatalf("ping while starting: %+v", r)
	}
	var ph tools.Phase
	if r := call(tools.DaemonPhase); r.IsError || json.Unmarshal([]byte(r.Text), &ph) != nil || ph != (tools.Phase{Phase: tools.PhaseStarting, Doing: tools.DoingStore}) {
		t.Fatalf("phase while starting: %+v", r)
	}
	for _, m := range []string{tools.OwnerState, tools.Status, "anything"} {
		if r := call(m); !r.IsError || r.Text != "made-up starting sentence" {
			t.Fatalf("%s while starting: %+v", m, r)
		}
	}
	f.Ready(func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
		return ipc.Response{Text: "real " + method}
	})
	if r := call(tools.OwnerState); r.IsError || r.Text != "real "+tools.OwnerState {
		t.Fatalf("owner.state when ready: %+v", r)
	}
	if r := call(tools.DaemonPhase); json.Unmarshal([]byte(r.Text), &ph) != nil || ph.Phase != tools.PhaseReady {
		t.Fatalf("phase when ready: %+v", r)
	}
}

// ipc.Quick holds the methods a starting daemon answers itself.
func TestQuickMethodsAreTheFrontOnes(t *testing.T) {
	if len(ipc.Quick) != 2 || !ipc.Quick[tools.Ping] || !ipc.Quick[tools.DaemonPhase] {
		t.Fatalf("ipc.Quick = %v", ipc.Quick)
	}
}
