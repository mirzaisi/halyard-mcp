package keystore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/paths"
)

type broken struct{}

func (broken) Get(string, string) (string, error) { return "", errors.New("dbus: no session bus") }
func (broken) Set(string, string, string) error   { return errors.New("dbus: no session bus") }

type forgetful struct{}

func (forgetful) Get(string, string) (string, error) { return "", ErrNotFound }
func (forgetful) Set(string, string, string) error   { return nil }

func TestMasterKey(t *testing.T) {
	ks := &Memory{}
	if _, err := MasterKey(ks, "test1", true); err == nil {
		t.Fatal("created a new key for an existing store")
	}
	k1, err := MasterKey(ks, "test1", false)
	if err != nil || len(k1) != 32 {
		t.Fatal(err)
	}
	k2, err := MasterKey(ks, "test1", true)
	if err != nil || string(k1) != string(k2) {
		t.Fatal("key not stable")
	}
	k3, _ := MasterKey(ks, "test2", false)
	if string(k3) == string(k1) {
		t.Fatal("two installs share a key")
	}
	if _, err := MasterKey(broken{}, "t", false); err == nil {
		t.Fatal("no error without a keychain")
	}
	if _, err := MasterKey(forgetful{}, "t", false); err == nil {
		t.Fatal("a keychain that does not keep the key was accepted")
	}
	_ = ks.Set(Service, Account("bad"), "zz")
	if _, err := MasterKey(ks, "bad", true); err == nil {
		t.Fatal("bad key accepted")
	}
}

// install is the keystore.Install of a data folder, as cmd/halyard-daemon
// builds it.
func install(home string) Install {
	p := paths.At(home, "")
	return Install{IDFile: p.InstallIDFile, LegacyID: p.InstanceID}
}

func moveDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// A moved or renamed data folder (same PC, same keychain)
// still finds its key, because the entry is named after the install id in
// the data folder, not after the folder's path. Before, the second path
// asked for another entry and the daemon refused to start.
func TestMovedDataFolderKeepsItsKey(t *testing.T) {
	ks := &Memory{}
	root := t.TempDir()
	a, b := filepath.Join(root, "Halyard"), filepath.Join(root, "other drive", "Halyard moved")
	if err := os.MkdirAll(filepath.Join(a, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	k1, err := MasterKeyFor(ks, install(a), false)
	if err != nil {
		t.Fatal(err)
	}
	if paths.At(a, "").InstanceID == paths.At(b, "").InstanceID {
		t.Fatal("the two paths share a path hash; the test proves nothing")
	}
	moveDir(t, a, b)
	// the old lookup, by the path hash, fails here
	if _, err := MasterKey(ks, paths.At(b, "").InstanceID, true); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("the old lookup found the key; the test proves nothing: %v", err)
	}
	k2, err := MasterKeyFor(ks, install(b), true)
	if err != nil {
		t.Fatalf("the moved folder lost its key: %v", err)
	}
	if string(k1) != string(k2) {
		t.Fatal("the moved folder got another key")
	}
	// a copy on a PC whose keychain does not have the key: key missing,
	// not "keychain unavailable", and no new key is made
	if _, err := MasterKeyFor(&Memory{}, install(b), true); !errors.Is(err, ErrKeyMissing) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("another PC: %v", err)
	}
	if _, err := MasterKeyFor(broken{}, install(b), true); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrKeyMissing) {
		t.Fatalf("no keychain: %v", err)
	}
}

// An install from before the id file: its key is under the path hash. It is
// found there, copied to a new id written to the data folder, and from then
// on the folder can move.
func TestOldInstallMovesToInstallID(t *testing.T) {
	ks := &Memory{}
	root := t.TempDir()
	a, b := filepath.Join(root, "old"), filepath.Join(root, "new")
	if err := os.MkdirAll(filepath.Join(a, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := MasterKey(ks, paths.At(a, "").InstanceID, false) // as the old daemon made it
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(install(a).IDFile); !os.IsNotExist(err) {
		t.Fatal("an id file before the upgrade")
	}
	k, err := MasterKeyFor(ks, install(a), true)
	if err != nil || string(k) != string(old) {
		t.Fatalf("the old entry was not found: %v", err)
	}
	if _, err := os.Stat(install(a).IDFile); err != nil {
		t.Fatalf("no id file written: %v", err)
	}
	moveDir(t, a, b)
	if k, err := MasterKeyFor(ks, install(b), true); err != nil || string(k) != string(old) {
		t.Fatalf("after the upgrade the folder cannot move: %v", err)
	}
}

// A damaged id file stops the daemon with a clear error, never a new key.
func TestDamagedInstallID(t *testing.T) {
	home := t.TempDir()
	in := install(home)
	_ = os.MkdirAll(filepath.Dir(in.IDFile), 0o700)
	_ = os.WriteFile(in.IDFile, []byte("not an id"), 0o600)
	if _, err := MasterKeyFor(&Memory{}, in, false); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged id file: %v", err)
	}
}
