//go:build windows

package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// exportTree writes the files of commit rev into dir (git archive, read
// here as a tar stream: no worktree is added to the repository).
func exportTree(repo, rev, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command("git", "archive", "--format=tar", rev)
	cmd.Dir = repo
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	finished := false
	defer func() {
		if !finished { // an error on the way: git must not wait on the pipe for ever
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	tr := tar.NewReader(out)
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("git archive %s: %v %s", rev, err, stderr.String())
		}
		name := filepath.Clean(filepath.FromSlash(hd.Name))
		if strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
			return fmt.Errorf("bad path in archive: %s", hd.Name)
		}
		p := filepath.Join(dir, name)
		switch hd.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
	// the tar end blocks and padding: git blocks on a full pipe if they are
	// not read, and would never end
	_, _ = io.Copy(io.Discard, out)
	finished = true
	return cmd.Wait()
}

func revParse(repo, rev string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--verify", rev+"^{commit}")
	cmd.Dir = repo
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse %s: %v", rev, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// goTool is the go command: -go, else toolchain\go beside the repository
// (this project's layout), else the one running this program.
func goTool(repo string) string {
	if goFlag != "" {
		return goFlag
	}
	for d, i := repo, 0; i < 4; i++ {
		p := filepath.Join(d, "toolchain", "go", "bin", "go.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		d = filepath.Dir(d)
	}
	return filepath.Join(runtime.GOROOT(), "bin", "go.exe")
}

func buildEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOTOOLCHAIN", "GOAMD64", "GOPROXY":
			continue
		}
		if strings.HasPrefix(strings.ToUpper(k), "HALYARD_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64", "GOTOOLCHAIN=local", "GOFLAGS=-p=2", "GOPROXY=off")
}

type program struct {
	out, pkg, tags string
	gui            bool
}

// The window is built as the release builds it, to prove it builds, but
// kept under another name and never run: halyard-mcp starts "halyard.exe"
// from its own folder when a draft waits in the window, and no window may
// open on the screen during the check. In its place bin\ gets
// packaging/installtest/stubapp as halyard.exe, which only writes down how
// it was started (logs\window-starts.txt) and ends.
var releasePrograms = []program{
	{"halyard-window-not-run.exe", "./app/window", "production", true},
	{"halyard-daemon.exe", "./cmd/halyard-daemon", "", true},
	{"halyard-mcp.exe", "./cmd/halyard-mcp", "", false},
}

// stubWindow builds the stand-in window of this checkout once per run and
// puts the same file into out (both builds get it byte for byte).
func stubWindow(repo, out string) error {
	stub := filepath.Join(scratch, "build", "stub", "halyard.exe")
	if !stubBuilt {
		cmd := exec.Command(goTool(repo), "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -H windowsgui", "-o", stub, "./packaging/installtest/stubapp")
		cmd.Dir = repo
		cmd.Env = buildEnv()
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("build the stand-in window: %v\n%s", err, b)
		}
		stubBuilt = true
	}
	return copyFile(stub, filepath.Join(out, "halyard.exe"))
}

var stubBuilt bool

// buildTree exports rev, adds this check's data maker to it, and builds the
// three programs (as packaging/release does, without the icon), the maker
// and the stand-in window into out.
func buildTree(repo, rev, version, src, out string) error {
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	if err := stubWindow(repo, out); err != nil {
		return err
	}
	if err := exportTree(repo, rev, src); err != nil {
		return err
	}
	// the maker of this checkout, so an older commit gets the same one
	if err := copyDir(filepath.Join(repo, "test", "update", "maker"), filepath.Join(src, "test", "update", "maker")); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	all := append([]program{}, releasePrograms...)
	all = append(all, program{"maker.exe", "./test/update/maker", "", false})
	for _, p := range all {
		ld := "-s -w -X main.version=" + version
		if p.gui {
			ld += " -H windowsgui"
		}
		args := []string{"build", "-trimpath"}
		if p.tags != "" {
			args = append(args, "-tags", p.tags)
		}
		args = append(args, "-ldflags", ld, "-o", filepath.Join(out, p.out), p.pkg)
		cmd := exec.Command(goTool(repo), args...)
		cmd.Dir = src
		cmd.Env = buildEnv()
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("build %s at %s: %v\n%s", p.pkg, rev, err, b)
		}
		logf("  built %s (%s)", p.out, rev[:9])
	}
	return nil
}

func copyDir(from, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	ents, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
