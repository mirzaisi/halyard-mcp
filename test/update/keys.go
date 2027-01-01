//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zalando/go-keyring"

	"halyard/internal/keystore"
)

// scratchMark marks the scratch folder (maker.ScratchMark is the same name).
const scratchMark = ".halyard-update-scratch"

// scratchInstallIDs are the install ids of every test home in the scratch
// folder: the names of the keychain entries this check made. A copy of a
// home shares its id, so each appears once.
func scratchInstallIDs() []string {
	seen := map[string]bool{}
	_ = filepath.WalkDir(scratch, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "install-id" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		id := strings.TrimSpace(string(b))
		if len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" {
			seen[id] = true
		}
		return nil
	})
	// homes removed meanwhile (a new test home each run) are in the ledger
	if b, err := os.ReadFile(filepath.Join(scratch, keyLedger)); err == nil {
		for _, l := range strings.Fields(string(b)) {
			if id := strings.TrimSpace(l); len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" {
				seen[id] = true
			}
		}
	}
	var out []string
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// deleteKey removes one test key (Windows Credential Manager entry
// halyard/store-<id>); a key that is not there is fine.
func deleteKey(id string) error {
	err := keyring.Delete(keystore.Service, keystore.Account(id))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete %s: %w", keystore.Account(id), err)
	}
	return nil
}

// removeScratch deletes the scratch folder, only when it carries the mark.
func removeScratch() error {
	if _, err := os.Stat(filepath.Join(scratch, scratchMark)); err != nil {
		return fmt.Errorf("%s has no %s mark; not removed", scratch, scratchMark)
	}
	var err error
	for i := 0; i < 40; i++ {
		if err = os.RemoveAll(scratch); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// keyLedger lists, one per line, every install id whose key this check
// made, so cleanup finds the keys of homes that were removed since.
const keyLedger = "test-keys.txt"

// recordKey adds the home's install id to the ledger.
func recordKey(h *Home) {
	b, err := os.ReadFile(h.P.InstallIDFile)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(scratch, keyLedger), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		logf("keychain ledger: %v", err)
		return
	}
	defer f.Close()
	fmt.Fprintln(f, strings.TrimSpace(string(b)))
}

// ledgerIDs adds ids to the ledger.
func ledgerIDs(ids []string) {
	if len(ids) == 0 {
		return
	}
	f, err := os.OpenFile(filepath.Join(scratch, keyLedger), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		logf("keychain ledger: %v", err)
		return
	}
	defer f.Close()
	for _, id := range ids {
		fmt.Fprintln(f, id)
	}
}
