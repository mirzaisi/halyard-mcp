// Command sign makes Halyard's release signing key and signs a release's
// Windows setup, so a running Halyard can check that an update is really
// Halyard's before it starts it (internal/update).
//
//	go run ./packaging/release/sign keygen -out <folder outside the repository>
//	go run ./packaging/release/sign sign -key <key file> -version 0.2.0 Halyard-Setup-0.2.0.exe
//	go run ./packaging/release/sign verify -pub <64 hex digits> -version 0.2.0 Halyard-Setup-0.2.0.exe
//
// keygen writes the private key to <folder>/halyard-release.key (readable
// by the owner only: mode 0600, and on Windows a protected ACL with the
// current user alone) and prints only the public key, which goes into
// internal/update.ReleaseKey. The private key is never printed, never
// logged and never written inside a git repository. sign writes
// <file>.sig next to the file: one line of base64, an ed25519 signature
// over the version, the file name and the file's SHA-256.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"halyard/internal/update"
)

// KeyFile is the private key's file name.
const KeyFile = "halyard-release.key"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: sign keygen -out <folder> | sign -key <file> -version <v> <setup> | verify -pub <hex> -version <v> <setup>")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("out", "", "folder for the private key (outside any repository)")
	keyPath := fs.String("key", "", "the private key file")
	pubHex := fs.String("pub", "", "public key, 64 hex digits")
	ver := fs.String("version", "", "release version, e.g. 0.2.0")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "keygen":
		return keygen(*dir, out)
	case "sign":
		return sign(*keyPath, *ver, fs.Args(), out)
	case "verify":
		return verify(*pubHex, *ver, fs.Args(), out)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// inRepository reports whether dir is inside a git working tree.
func inRepository(dir string) bool {
	d, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(d)
		if up == d {
			return false
		}
		d = up
	}
}

func keygen(dir string, out io.Writer) error {
	if dir == "" {
		return errors.New("keygen needs -out <folder>")
	}
	if inRepository(dir) {
		return errors.New("refusing to write the private key inside a git repository: choose a folder outside it")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, KeyFile)
	f, err := createOwnerOnly(p)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("not written: a key is already there: %w", err)
	}
	if err != nil {
		return fmt.Errorf("not written: %w", err)
	}
	_, werr := f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	fmt.Fprintf(out, "private key written to %s (keep it secret; it is not printed)\n", p)
	fmt.Fprintf(out, "public key (internal/update.ReleaseKey):\n%s\n", hex.EncodeToString(pub))
	return nil
}

func readKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("the key file cannot be read")
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("the key file is not a Halyard release key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// setupFile checks the one file argument against the version.
func setupFile(ver string, files []string) (string, []byte, error) {
	if !update.IsRelease(ver) {
		return "", nil, errors.New("-version must be a release version like 0.2.0")
	}
	if len(files) != 1 {
		return "", nil, errors.New("name exactly one setup file")
	}
	if filepath.Base(files[0]) != update.SetupName(ver) {
		return "", nil, fmt.Errorf("the file must be named %s", update.SetupName(ver))
	}
	f, err := os.Open(files[0])
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", nil, err
	}
	return files[0], h.Sum(nil), nil
}

func sign(keyPath, ver string, files []string, out io.Writer) error {
	if keyPath == "" {
		return errors.New("sign needs -key <file>")
	}
	priv, err := readKey(keyPath)
	if err != nil {
		return err
	}
	path, sum, err := setupFile(ver, files)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	sig := update.Sign(priv, ver, name, sum)
	if !update.Verify(priv.Public().(ed25519.PublicKey), ver, name, sum, sig) {
		return errors.New("the new signature does not check")
	}
	if err := os.WriteFile(path+update.SigSuffix, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s%s (sha256 %s, public key %s)\n", name, update.SigSuffix, hex.EncodeToString(sum), hex.EncodeToString(priv.Public().(ed25519.PublicKey)))
	return nil
}

func verify(pubHex, ver string, files []string, out io.Writer) error {
	if pubHex == "" {
		pubHex = update.ReleaseKey
	}
	pub, err := update.ParseKey(pubHex)
	if err != nil {
		return errors.New("verify needs -pub <64 hex digits> while internal/update.ReleaseKey is empty")
	}
	path, sum, err := setupFile(ver, files)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(path + update.SigSuffix)
	if err != nil {
		return err
	}
	if !update.Verify(pub, ver, filepath.Base(path), sum, sig) {
		return errors.New("the signature does NOT check: do not publish this release")
	}
	fmt.Fprintf(out, "ok: %s is signed by %s\n", filepath.Base(path), hex.EncodeToString(pub))
	return nil
}
