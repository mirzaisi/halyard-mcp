package seal

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTripAndTamper(t *testing.T) {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	v, err := New(k)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "12.sealed")
	if err := v.WriteNew(p, []byte("voice data")); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if bytes.Contains(raw, []byte("voice data")) {
		t.Fatal("plaintext on disk")
	}
	if b, err := v.Read(p); err != nil || string(b) != "voice data" {
		t.Fatalf("read: %v", err)
	}
	// swapping a sealed file under another name fails
	q := filepath.Join(dir, "13.sealed")
	_ = os.WriteFile(q, raw, 0o600)
	if _, err := v.Read(q); err == nil {
		t.Fatal("file accepted under another name")
	}
	raw[len(raw)-1] ^= 1
	_ = os.WriteFile(p, raw, 0o600)
	if _, err := v.Read(p); err == nil {
		t.Fatal("tampered file accepted")
	}
	other := make([]byte, 32)
	_, _ = rand.Read(other)
	v2, _ := New(other)
	_ = v.WriteNew(p, []byte("x"))
	if _, err := v2.Read(p); err == nil {
		t.Fatal("opened with another key")
	}
	if _, err := v.Open("x", []byte("plain")); err != ErrNotSealed {
		t.Fatal("plain bytes not refused")
	}
}
