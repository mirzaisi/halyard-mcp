package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/paths"
)

func TestUninstallClientsKeepsArchive(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	p := paths.At(filepath.Join(filepath.Dir(e.Home), "install"), "/tmp/halyard-test-uninstall.sock")
	writeFile(t, p.Store, "made-up encrypted store")

	for _, id := range []string{"cursor", "codex", "zed"} {
		if _, err := Register(e, mustClient(t, id), s, testNow); err != nil {
			t.Fatal(err)
		}
	}
	gemini := mustClient(t, "gemini-cli").Path(e)
	foreign := `{"mcpServers": {"halyard": {"command": "/usr/bin/someone-else"}}}`
	writeFile(t, gemini, foreign)
	claude := mustClient(t, "claude-code").Path(e)
	writeFile(t, claude, "{ broken")

	r := UninstallClients(e, s, p, testNow)
	removed := map[string]bool{}
	for _, res := range r.Removed {
		removed[res.Client] = true
	}
	if len(removed) != 3 || !removed["cursor"] || !removed["codex"] || !removed["zed"] {
		t.Fatalf("removed %+v", r.Removed)
	}
	skipped := map[string]string{}
	for _, sk := range r.Skipped {
		skipped[sk.Client] = sk.Reason
	}
	if skipped["gemini-cli"] != T(ErrNotOurs) || !strings.Contains(skipped["claude-code"], "line 1") {
		t.Fatalf("skipped %+v", r.Skipped)
	}
	if readFile(t, gemini) != foreign || readFile(t, claude) != "{ broken" {
		t.Fatal("uninstall touched a file that is not ours")
	}
	if readFile(t, p.Store) != "made-up encrypted store" || r.ArchiveKept != p.Data || !strings.Contains(r.Note, p.Data) {
		t.Fatalf("archive not kept: %+v", r)
	}
	for _, st := range Scan(e, s) {
		if st.State == StateRegistered {
			t.Fatalf("%s still registered", st.ID)
		}
	}
	// Running it again changes nothing.
	if r2 := UninstallClients(e, s, p, testNow); len(r2.Removed) != 0 {
		t.Fatalf("second uninstall removed %+v", r2.Removed)
	}
}

func TestDeleteArchiveNeedsEverything(t *testing.T) {
	root := t.TempDir()
	p := paths.At(filepath.Join(root, "install"), "/tmp/halyard-test-delete.sock")
	writeFile(t, p.Store, "made-up encrypted store")
	stopped := func() (bool, error) { return false, nil }

	refusals := []struct {
		name    string
		phrase  string
		running func() (bool, error)
		p       paths.Paths
		key     Text
	}{
		{"no phrase", "", stopped, p, ErrConfirmPhrase},
		{"wrong phrase", "yes", stopped, p, ErrConfirmPhrase},
		{"phrase case", strings.ToUpper(DeleteArchivePhrase), stopped, p, ErrConfirmPhrase},
		{"daemon unknown", DeleteArchivePhrase, nil, p, ErrDaemonRunning},
		{"daemon running", DeleteArchivePhrase, func() (bool, error) { return true, nil }, p, ErrDaemonRunning},
		{"daemon check fails", DeleteArchivePhrase, func() (bool, error) { return false, errors.New("x") }, p, ErrDaemonRunning},
		{"not the data folder", DeleteArchivePhrase, stopped, paths.Paths{Home: p.Home, Data: p.Home}, ErrNotArchive},
		{"data elsewhere", DeleteArchivePhrase, stopped, paths.Paths{Home: p.Home, Data: filepath.Join(root, "other", "data")}, ErrNotArchive},
	}
	for _, tc := range refusals {
		if err := DeleteArchive(tc.p, tc.phrase, tc.running); errKey(err) != tc.key {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if readFile(t, p.Store) != "made-up encrypted store" {
			t.Fatalf("%s: archive deleted", tc.name)
		}
	}
	if err := DeleteArchive(p, " "+DeleteArchivePhrase+"\n", stopped); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Data); !os.IsNotExist(err) {
		t.Fatal("data folder still there")
	}
	if _, err := os.Stat(p.Home); err != nil {
		t.Fatal("install folder removed too")
	}
	if err := DeleteArchive(p, DeleteArchivePhrase, stopped); err != nil {
		t.Fatalf("already gone: %v", err)
	}
}

func TestDeleteArchiveRefusesLink(t *testing.T) {
	root := t.TempDir()
	p := paths.At(filepath.Join(root, "install"), "/tmp/halyard-test-link.sock")
	elsewhere := filepath.Join(root, "precious")
	writeFile(t, filepath.Join(elsewhere, "keep.txt"), "made-up")
	os.MkdirAll(p.Home, 0o700)
	if err := os.Symlink(elsewhere, p.Data); err != nil {
		t.Skipf("cannot create links here: %v", err)
	}
	if err := DeleteArchive(p, DeleteArchivePhrase, func() (bool, error) { return false, nil }); errKey(err) != ErrNotArchive {
		t.Fatalf("link: %v", err)
	}
	if readFile(t, filepath.Join(elsewhere, "keep.txt")) != "made-up" {
		t.Fatal("link target touched")
	}
}
