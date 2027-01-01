package front

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidDraftID(t *testing.T) {
	good := strings.Repeat("0a", 16)
	if !ValidDraftID(good) {
		t.Fatalf("%q refused", good)
	}
	for _, bad := range []string{"", good[:31], good + "0", strings.ToUpper(good), strings.Repeat("g", 32),
		"../" + good[3:], good[:31] + "\n", good[:30] + "%2", "screen=settings&id=0123456789abcdef0"} {
		if ValidDraftID(bad) {
			t.Errorf("%q accepted", bad)
		}
		if _, ok := DraftURL(bad); ok {
			t.Errorf("DraftURL(%q) accepted", bad)
		}
	}
	u, ok := DraftURL(good)
	if !ok || u != "/#screen=approval&id="+good {
		t.Fatalf("DraftURL = %q, %v", u, ok)
	}
}

func TestDraftFromArgs(t *testing.T) {
	id := strings.Repeat("7f", 16)
	if got, ok := DraftFromArgs([]string{"--page=chats", DraftArg + id}); !ok || got != id {
		t.Fatalf("got %q, %v", got, ok)
	}
	for _, args := range [][]string{nil, {"--page=start"}, {DraftArg}, {DraftArg + "x" + id[1:]}, {"--draft", id}, {"-" + DraftArg + id}} {
		if _, ok := DraftFromArgs(args); ok {
			t.Errorf("%q accepted", args)
		}
	}
	// only the first --draft counts: a second one cannot replace a refused first one
	if _, ok := DraftFromArgs([]string{DraftArg + "bad", DraftArg + id}); ok {
		t.Error("a later --draft replaced a refused one")
	}
}

func TestSetting(t *testing.T) {
	dir := t.TempDir()
	if !On(dir) {
		t.Fatal("off with no file: the setting is on by default")
	}
	if err := Set(dir, false); err != nil {
		t.Fatal(err)
	}
	if On(dir) {
		t.Fatal("still on after Set(false)")
	}
	if err := Set(dir, true); err != nil {
		t.Fatal(err)
	}
	if !On(dir) {
		t.Fatal("off after Set(true)")
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	for _, body := range []string{"", "{", "[]", `{"open_window":"no"}`, `{}`, strings.Repeat(" ", 5000) + `{"open_window":false}`} {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !On(dir) {
			t.Errorf("%.20q reads as off: anything unclear is the default, on", body)
		}
	}
	if Set("", true) == nil {
		t.Error("Set with no data folder")
	}
}
