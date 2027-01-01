package appshell

import (
	"encoding/json"
	"testing"
)

func watchState(state, device string, lastMsg, seen any, paused bool) map[string]any {
	return map[string]any{
		"daemon":  map[string]any{"state": "running", "version": "1.0.0"},
		"link":    map[string]any{"state": state, "device_name": device, "last_message_at": lastMsg, "phone_seen_at": seen},
		"reading": map[string]any{"paused": paused},
	}
}

// The watch loop's key leaves the link's two times out and keeps everything
// else (review-4 m4): a message arriving changes nothing the page redraws
// for, so it must not make a state event; any other change must.
func TestWatchKey(t *testing.T) {
	base := watchKey(watchState("connected", "Halyard", 1000.0, 900.0, false))
	if k := watchKey(watchState("connected", "Halyard", 2000.0, 1900.0, false)); k != base {
		t.Fatalf("only the link's times changed, but the key did:\n%s\n%s", base, k)
	}
	if k := watchKey(watchState("connected", "Halyard", nil, nil, false)); k != base {
		t.Fatalf("times gone, but the key changed:\n%s\n%s", base, k)
	}
	for name, st := range map[string]map[string]any{
		"link state":  watchState("phone_offline", "Halyard", 1000.0, 900.0, false),
		"device name": watchState("connected", "Desktop", 1000.0, 900.0, false),
		"paused":      watchState("connected", "Halyard", 1000.0, 900.0, true),
	} {
		if watchKey(st) == base {
			t.Fatalf("%s changed, but the key did not", name)
		}
	}

	// the state the page gets is not changed by the comparison
	st := watchState("connected", "Halyard", 1000.0, 900.0, false)
	watchKey(st)
	lk := st["link"].(map[string]any)
	if lk["last_message_at"] != 1000.0 || lk["phone_seen_at"] != 900.0 {
		t.Fatalf("watchKey changed the state itself: %v", lk)
	}

	// a state without a link (daemon not running) is compared whole
	off := map[string]any{"daemon": map[string]any{"state": "stopped"}}
	b, _ := json.Marshal(off)
	if watchKey(off) != string(b) {
		t.Fatalf("a state without a link: %s", watchKey(off))
	}
	if watchKey(off) == base {
		t.Fatal("a stopped daemon has the key of a running one")
	}
}
