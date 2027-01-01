package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/update"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	if inRepository(dir) {
		t.Skip("the temp folder is inside a repository")
	}
	var out bytes.Buffer
	if err := run([]string{"keygen", "-out", dir}, &out); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, KeyFile)
	secret, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), strings.TrimSpace(string(secret))) {
		t.Fatal("keygen printed the private key")
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	pub := lines[len(lines)-1]
	if _, err := update.ParseKey(pub); err != nil {
		t.Fatalf("printed public key %q: %v", pub, err)
	}
	// a second keygen never overwrites the key
	if err := run([]string{"keygen", "-out", dir}, &out); err == nil {
		t.Fatal("keygen overwrote a key")
	}

	setup := filepath.Join(t.TempDir(), "Halyard-Setup-0.2.0.exe")
	if err := os.WriteFile(setup, []byte("MZ a made-up setup"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"sign", "-key", keyFile, "-version", "0.2.0", setup}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), strings.TrimSpace(string(secret))) {
		t.Fatal("sign printed the private key")
	}
	sig, err := os.ReadFile(setup + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	// what Halyard itself checks
	pk, _ := update.ParseKey(pub)
	sum := sha256.Sum256([]byte("MZ a made-up setup"))
	if !update.Verify(pk, "0.2.0", "Halyard-Setup-0.2.0.exe", sum[:], sig) {
		t.Fatal("Halyard does not accept the signature")
	}
	if err := run([]string{"verify", "-pub", pub, "-version", "0.2.0", setup}, &out); err != nil {
		t.Fatal(err)
	}
	// a changed file, or another version's name, does not check
	if err := os.WriteFile(setup, []byte("MZ changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "-pub", pub, "-version", "0.2.0", setup}, &out); err == nil {
		t.Fatal("a changed file checks")
	}
	if err := run([]string{"sign", "-key", keyFile, "-version", "0.2.1", setup}, &out); err == nil {
		t.Fatal("signed a file under another version's name")
	}
	if err := run([]string{"sign", "-key", keyFile, "-version", "0.2.0-rc1", setup}, &out); err == nil {
		t.Fatal("signed a pre-release")
	}
}

func TestKeygenRefusesARepository(t *testing.T) {
	// this test runs inside the repository: its folder is refused
	wd, _ := os.Getwd()
	if !inRepository(wd) {
		t.Skip("not run inside a repository")
	}
	var out bytes.Buffer
	if err := run([]string{"keygen", "-out", filepath.Join(wd, "testkey")}, &out); err == nil {
		t.Fatal("keygen wrote a key inside the repository")
	}
	if _, err := os.Stat(filepath.Join(wd, "testkey")); err == nil {
		t.Fatal("a key folder was made inside the repository")
	}
}
