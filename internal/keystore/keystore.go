// Package keystore keeps the store's master key in the OS keychain (Windows
// Credential Manager, macOS Keychain, Linux Secret Service) through
// zalando/go-keyring. Only the daemon calls it. If the keychain is not
// available the daemon stops with a clear error; it never falls back to a
// key in a plain file.
//
// Limit (see docs/DESIGN.md "What this does not stop"): on Windows and Linux
// any program running as the same OS user can read this key.
package keystore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

// Service is the keychain service name.
const Service = "halyard"

// Store is a minimal keychain.
type Store interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
}

// ErrNotFound means there is no key under that name.
var ErrNotFound = errors.New("no key in the keychain")

// OS is the real keychain.
type OS struct{}

func (OS) Get(service, user string) (string, error) {
	s, err := keyring.Get(service, user)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return s, err
}

func (OS) Set(service, user, secret string) error { return keyring.Set(service, user, secret) }

// Memory is an in-memory keychain for tests.
type Memory struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *Memory) Get(service, user string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	s, ok := k.m[service+"/"+user]
	if !ok {
		return "", ErrNotFound
	}
	return s, nil
}

func (k *Memory) Set(service, user, secret string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[service+"/"+user] = secret
	return nil
}

// Account is the keychain entry name for one install.
func Account(id string) string { return "store-" + id }

// The two ways the key can be out of reach; main turns them into different
// exit codes (tools.ExitKeychain, tools.ExitKeyMissing) so the window can
// give the right next step.
var (
	// ErrUnavailable: the OS keychain cannot be used at all.
	ErrUnavailable = errors.New("the OS keychain is not available")
	// ErrKeyMissing: the keychain works, but the store's key is not in it,
	// for example when the data folder came from another PC.
	ErrKeyMissing = errors.New("the store's key is missing from this computer's keychain")
)

// Install names one install's key. The keychain entry is named after a
// random install id kept in a small plain file in the data folder (IDFile;
// not secret), written once when the key is created, so a moved, renamed
// or copied data folder still finds its key on the same PC. LegacyID is the
// old name, a hash of the data folder's path; it is looked up only when the
// id file does not exist or names no entry (installs from before the id
// file), and a key found there is copied to the new name.
type Install struct {
	IDFile   string
	LegacyID string
}

// MasterKeyFor returns the 32-byte master key of the install. A new key is
// created only when storeExists is false; an existing store with no key is
// ErrKeyMissing, so a lost keychain entry can never silently produce a
// second, empty store.
func MasterKeyFor(ks Store, in Install, storeExists bool) ([]byte, error) {
	id, err := readID(in.IDFile)
	if err != nil {
		return nil, err
	}
	if id != "" {
		k, err := get(ks, id)
		if err == nil || !errors.Is(err, ErrNotFound) {
			return k, err
		}
	}
	if storeExists && in.LegacyID != "" && in.LegacyID != id {
		k, err := get(ks, in.LegacyID)
		switch {
		case err == nil:
			if id == "" {
				if id, err = newID(in.IDFile); err != nil {
					return nil, err
				}
			}
			if err := keep(ks, id, k); err != nil {
				return nil, err
			}
			return k, nil
		case !errors.Is(err, ErrNotFound):
			return nil, err
		}
	}
	if storeExists {
		name := "store-<none>"
		if id != "" {
			name = Account(id)
		}
		return nil, fmt.Errorf("%w (%s/%s): the data folder may come from another PC, or the entry was removed; refusing to create a new key", ErrKeyMissing, Service, name)
	}
	if id == "" {
		if id, err = newID(in.IDFile); err != nil {
			return nil, err
		}
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := keep(ks, id, k); err != nil {
		return nil, err
	}
	return k, nil
}

// MasterKey is MasterKeyFor with the entry named directly after instanceID
// and no id file (tests and tools that name the entry themselves).
func MasterKey(ks Store, instanceID string, storeExists bool) ([]byte, error) {
	k, err := get(ks, instanceID)
	switch {
	case err == nil:
		return k, nil
	case !errors.Is(err, ErrNotFound):
		return nil, err
	case storeExists:
		return nil, fmt.Errorf("%w (%s/%s); refusing to create a new key", ErrKeyMissing, Service, Account(instanceID))
	}
	k = make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := keep(ks, instanceID, k); err != nil {
		return nil, err
	}
	return k, nil
}

// get reads and checks the key stored under id. A missing entry is
// ErrNotFound; a broken keychain is ErrUnavailable; an entry that is not a
// key is ErrKeyMissing (the key it should hold is not there).
func get(ks Store, id string) ([]byte, error) {
	acct := Account(id)
	s, err := ks.Get(Service, acct)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("%w (%v); the daemon will not start without it", ErrUnavailable, err)
	}
	k, derr := hex.DecodeString(s)
	if derr != nil || len(k) != 32 {
		return nil, fmt.Errorf("%w: keychain entry %s/%s is not a valid key", ErrKeyMissing, Service, acct)
	}
	return k, nil
}

// keep saves k under id and reads it back: a keychain that accepts but does
// not keep would lose data.
func keep(ks Store, id string, k []byte) error {
	acct := Account(id)
	if err := ks.Set(Service, acct, hex.EncodeToString(k)); err != nil {
		return fmt.Errorf("%w: cannot save the key (%v)", ErrUnavailable, err)
	}
	back, err := ks.Get(Service, acct)
	if err != nil || back != hex.EncodeToString(k) {
		return fmt.Errorf("%w: the keychain did not keep the key; refusing to continue", ErrUnavailable)
	}
	return nil
}

// readID reads the install id file; "" when there is none.
func readID(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the install id %s: %w", path, err)
	}
	id := strings.TrimSpace(string(b))
	if !validID(id) {
		return "", fmt.Errorf("the install id file %s is damaged; it must hold 32 hexadecimal characters", path)
	}
	return id, nil
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// newID writes a new random install id. It never overwrites an existing
// file: a file that appeared meanwhile is read instead.
func newID(path string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	if path == "" {
		return id, nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if os.IsExist(err) {
		return readID(path)
	}
	if err != nil {
		return "", fmt.Errorf("write the install id %s: %w", path, err)
	}
	_, werr := f.WriteString(id + "\n")
	serr := f.Sync()
	if cerr := f.Close(); werr == nil && serr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = serr
	}
	if werr != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write the install id %s: %w", path, werr)
	}
	return id, nil
}
