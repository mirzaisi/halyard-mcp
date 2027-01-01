package main

// Only in the card browser test's build of halyard-mcp: test/card/run.mjs
// builds it with `go build -overlay test/card/overlay.json`, which adds this
// file to cmd/halyard-mcp as cardtest.go. It lives in a testdata folder, so
// no package of the repository holds it: the go tool, go vet and
// internal/guard skip it, and a release build can never contain it. The
// test must never read or write the person's real folders, nor open a file
// dialog on the screen:
//   - files come from HALYARD_TEST_FILES, a folder the test made in its
//     temporary folder (unset: from no folder);
//   - the file dialog is a fake that answers with the file named in
//     HALYARD_TEST_PICK: a path, or "cancel" (unset or empty: cancelled);
//   - the setup card's "Open Halyard" starts no window: it writes the page
//     as a line to the file HALYARD_TEST_OPEN, and fails while the file
//     HALYARD_TEST_OPEN.fail exists (unset: it fails).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"halyard/internal/draft"
)

func init() {
	cardTest = func(c *conn, o *draft.Options) {
		o.Roots, o.Unchecked = nil, nil
		if d := os.Getenv("HALYARD_TEST_FILES"); d != "" {
			o.Roots = []string{d}
			// the test's temporary folder lies in AppData on Windows
			o.Unchecked = []string{filepath.Dir(d)}
		}
		c.pick = testPicker{}
		c.opener = testOpener{}
	}
}

type testOpener struct{}

func (testOpener) Open(page string) error {
	f := os.Getenv("HALYARD_TEST_OPEN")
	if f == "" {
		return errors.New("no test file for the window")
	}
	if _, err := os.Stat(f + ".fail"); err == nil {
		return errors.New("the window could not start (test)")
	}
	w, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = w.WriteString(page + "\n")
	return err
}

type testPicker struct{}

func (testPicker) Pick(ctx context.Context, title string) (string, bool, error) {
	f := os.Getenv("HALYARD_TEST_PICK")
	if f == "" {
		return "", false, nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", false, err
	}
	p := strings.TrimSpace(string(b))
	if p == "" || p == "cancel" {
		return "", false, nil
	}
	return p, true, nil
}
