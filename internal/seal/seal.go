// Package seal encrypts the files the daemon keeps next to the store: media,
// history chunks and exported copies. Each file is AES-256-GCM with a random
// nonce, bound to its own file name, so a file cannot be read without the key
// or silently swapped for another sealed file.
//
// Format: "WAMS" | version 0x01 | 12-byte nonce | ciphertext+tag.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const magic = "WAMS\x01"

// ErrNotSealed means the file is not in the sealed format (or is truncated).
var ErrNotSealed = errors.New("not a sealed file")

// Derive returns n bytes of key material for one purpose from the master key.
func Derive(master []byte, purpose string, n int) ([]byte, error) {
	if len(master) < 32 {
		return nil, errors.New("master key too short")
	}
	return hkdf.Key(sha256.New, master, nil, "halyard "+purpose, n)
}

// Vault seals and opens files with one key.
type Vault struct {
	aead cipher.AEAD
}

// New derives the file key from the master key.
func New(master []byte) (*Vault, error) {
	k, err := Derive(master, "files v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

func aad(path string) []byte { return []byte(magic + filepath.Base(path)) }

// Seal encrypts data for the file name name.
func (v *Vault) Seal(name string, data []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(magic)+len(nonce)+len(data)+v.aead.Overhead())
	out = append(out, magic...)
	out = append(out, nonce...)
	return v.aead.Seal(out, nonce, data, aad(name)), nil
}

// Open decrypts what Seal produced for the same file name.
func (v *Vault) Open(name string, b []byte) ([]byte, error) {
	ns := v.aead.NonceSize()
	if len(b) < len(magic)+ns+v.aead.Overhead() || string(b[:len(magic)]) != magic {
		return nil, ErrNotSealed
	}
	nonce := b[len(magic) : len(magic)+ns]
	pt, err := v.aead.Open(nil, nonce, b[len(magic)+ns:], aad(name))
	if err != nil {
		return nil, fmt.Errorf("sealed file %s: %w", filepath.Base(name), err)
	}
	return pt, nil
}

// WriteNew seals data into path. It writes a temporary file, syncs it and
// renames it into place, so a crash never leaves a half-written file under
// the final name.
func (v *Vault) WriteNew(path string, data []byte) error {
	b, err := v.Seal(path, data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".partial"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// Read opens a sealed file.
func (v *Vault) Read(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return v.Open(path, b)
}
