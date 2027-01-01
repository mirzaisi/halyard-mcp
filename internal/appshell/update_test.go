package appshell

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"halyard/internal/ipc"
	"halyard/internal/update"
)

// The window's names for the daemon's update methods and the release page
// are the updater's own (the window does not link the updater, so they are
// written twice; this keeps them equal).
func TestUpdateNamesMatchTheUpdater(t *testing.T) {
	for mine, theirs := range map[string]string{
		updateGet: update.MethodGet, updateCheck: update.MethodCheck, updateSet: update.MethodSet,
		updateLater: update.MethodLater, updateInstall: update.MethodInstall, updateSeen: update.MethodSeen,
		releasePage: update.ReleasePage,
	} {
		if mine != theirs {
			t.Errorf("%q is %q in internal/update", mine, theirs)
		}
	}
}

// The page's update operations reach a real update side (no network: it
// never checks here) through the pipe, and only the view's own fields come
// back.
func TestUpdateOpsThroughThePipe(t *testing.T) {
	svc, err := update.New(update.Options{Dir: t.TempDir(), Current: "0.1.0", OS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	addr := rawPipe(t, func(req ipc.Request) string {
		methods = append(methods, req.Method)
		if req.Method == "ping" {
			return answerText(req.ID, "pong", false)
		}
		resp := svc.Call(context.Background(), req.Method, req.Params)
		if req.Method == updateGet && !resp.IsError {
			// an extra field from the daemon does not reach the page
			resp.Text = strings.Replace(resp.Text, "{", `{"secret":"x",`, 1)
		}
		return answerText(req.ID, resp.Text, resp.IsError)
	})
	sh := &Shell{Pipe: addr}
	defer sh.Close()
	ask := func(raw string) Reply {
		var r Reply
		out := sh.Handle(context.Background(), []byte(raw))
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "secret") {
			t.Fatalf("a field the page does not know passed: %s", out)
		}
		return r
	}
	view := func(r Reply) map[string]any {
		b, _ := json.Marshal(r.Data)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	r := ask(`{"id":1,"op":"update"}`)
	if !r.OK || view(r)["on"] != true || view(r)["current"] != "0.1.0" || view(r)["version"] != "" {
		t.Fatalf("update: %+v", r)
	}
	if r := ask(`{"id":2,"op":"updateSet","params":{"on":false}}`); !r.OK || view(r)["on"] != false || svc.On() {
		t.Fatalf("updateSet: %+v", r)
	}
	for _, bad := range []string{`{"id":3,"op":"updateSet","params":{}}`, `{"id":3,"op":"updateSet","params":{"on":true,"url":"x"}}`} {
		if r := ask(bad); r.OK || r.Error.Code != codeInvalid {
			t.Errorf("%s: %+v", bad, r)
		}
	}
	// nothing to install: an error, nothing started
	if r := ask(`{"id":4,"op":"updateInstall"}`); r.OK {
		t.Fatalf("install with nothing found: %+v", r)
	}
	if r := ask(`{"id":5,"op":"updateLater"}`); !r.OK {
		t.Fatalf("later: %+v", r)
	}
	if r := ask(`{"id":6,"op":"updateSeen"}`); !r.OK {
		t.Fatalf("seen: %+v", r)
	}
	for _, m := range methods {
		if m != "ping" && !update.Handles(m) {
			t.Errorf("the window called %q", m)
		}
	}
}

// A daemon without the update side (an older one) answers "unknown method":
// the page then shows nothing about updates.
func TestUpdateWithAnOlderDaemon(t *testing.T) {
	addr := rawPipe(t, func(req ipc.Request) string { return answerText(req.ID, "unknown method", true) })
	sh := &Shell{Pipe: addr}
	defer sh.Close()
	var r Reply
	if err := json.Unmarshal(sh.Handle(context.Background(), []byte(`{"id":1,"op":"update"}`)), &r); err != nil {
		t.Fatal(err)
	}
	if r.OK || r.Error.Code != codeNotAvailable {
		t.Fatalf("%+v", r)
	}
}
