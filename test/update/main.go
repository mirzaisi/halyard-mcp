//go:build windows

// Command update checks an update of Halyard with the real built programs of
// two commits and made-up data: it builds both, makes a test home of
// realistic shape with the older one, updates it the way the Windows setup
// does, and compares a full inventory before and after (every row of every
// table, every file, the settings as the daemon reports them, and what an
// AI app reads through halyard-mcp). Then the hard cases, each on a fresh
// copy. See README.md in this folder.
//
// Windows only. It never connects to WhatsApp, never reads or starts
// anything of a real install, and runs only programs in its own scratch
// folder, each with its own HALYARD_HOME and pipe. It is not part of the
// normal test run (it needs two builds); run it with
//
//	go run ./test/update -from <older commit>
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	scratch string
	goFlag  string
	logFile *os.File
)

func logf(f string, a ...any) {
	line := fmt.Sprintf(f, a...)
	fmt.Println(line)
	if logFile != nil {
		fmt.Fprintln(logFile, time.Now().Format("15:04:05.000"), line)
	}
}

func main() { os.Exit(run()) }

func run() int {
	from := flag.String("from", "", "the older commit (the installed version)")
	to := flag.String("to", "HEAD", "the newer commit (the update)")
	oldV := flag.String("old-version", "0.1.0", "version written into the older programs")
	newV := flag.String("new-version", "0.1.1", "version written into the newer programs")
	dir := flag.String("scratch", filepath.Join(os.TempDir(), "halyard-update-check"), "scratch folder (made by this check)")
	only := flag.String("cases", "", "comma-separated case ids to run (default: all)")
	keep := flag.Bool("keep", false, "keep the scratch folder and the test keys at the end")
	reuse := flag.Bool("reuse-builds", false, "use the builds already in the scratch folder")
	clean := flag.Bool("clean", false, "only remove the scratch folder and its test keys")
	flag.StringVar(&goFlag, "go", "", "go command (default: toolchain\\go beside the repository)")
	flag.Parse()
	if runtime.GOOS != "windows" {
		fmt.Fprintln(os.Stderr, "update: Windows only (the setup and the pipe are Windows')")
		return 2
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	scratch = abs
	for _, real := range realInstalls() {
		if strings.HasPrefix(strings.ToLower(scratch)+`\`, strings.ToLower(real)+`\`) {
			fmt.Fprintln(os.Stderr, "update: the scratch folder is inside a real install:", real)
			return 2
		}
	}
	if err := prepareScratch(); err != nil {
		fmt.Fprintln(os.Stderr, "update:", err)
		return 2
	}
	if *clean {
		return cleanup()
	}
	if *from == "" {
		fmt.Fprintln(os.Stderr, "update: give -from <older commit>")
		return 2
	}
	logFile, _ = os.OpenFile(filepath.Join(scratch, "logs", "check.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() { <-sig; killAll(); os.Exit(130) }()
	defer killAll()

	repo, err := os.Getwd()
	if err != nil {
		return 2
	}
	if _, err := os.Stat(filepath.Join(repo, "test", "update", "maker")); err != nil {
		fmt.Fprintln(os.Stderr, "update: run it from the repository's top folder")
		return 2
	}
	oldRev, err := revParse(repo, *from)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	newRev, err := revParse(repo, *to)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	logf("update check: %s (%s) -> %s (%s), scratch %s", oldRev[:9], *oldV, newRev[:9], *newV, scratch)
	oldBin, newBin := filepath.Join(scratch, "build", "old"), filepath.Join(scratch, "build", "new")
	if !*reuse || !built(oldBin) || !built(newBin) {
		for _, b := range []struct{ rev, v, name string }{{oldRev, *oldV, "old"}, {newRev, *newV, "new"}} {
			src := filepath.Join(scratch, "src-"+b.name)
			_ = removeTree(src)
			logf("building %s at %s", b.name, b.rev[:9])
			if err := buildTree(repo, b.rev, b.v, src, filepath.Join(scratch, "build", b.name)); err != nil {
				logf("FAIL build: %v", err)
				return 1
			}
		}
	}
	sa, errA := hashFile(filepath.Join(oldBin, "halyard.exe"))
	sb, errB := hashFile(filepath.Join(newBin, "halyard.exe"))
	if errA != nil || errB != nil || sa.Sum != sb.Sum {
		logf("FAIL: the stand-in window of the two builds is missing or differs")
		return 1
	}
	stubSum = sa.Sum
	c := &Check{Old: oldBin, New: newBin, OldRev: oldRev, NewRev: newRev, OldV: *oldV, NewV: *newV}
	code := c.Run(*only)
	if err := c.Report(filepath.Join(scratch, "report.md")); err != nil {
		logf("report: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(scratch, "report.md")); err == nil {
		fmt.Printf("\n%s\n", b)
	}
	logf("report: %s", filepath.Join(scratch, "report.md"))
	killAll()
	if !*keep {
		if cleanup() != 0 && code == 0 {
			code = 1
		}
	}
	return code
}

func built(dir string) bool {
	for _, n := range append(append([]string{}, Programs...), "maker.exe", "halyard-window-not-run.exe") {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			return false
		}
	}
	return true
}

// prepareScratch makes the scratch folder with its mark, or accepts one that
// has the mark; a folder without it is never used (it may be someone's).
func prepareScratch() error {
	markFile := filepath.Join(scratch, scratchMark)
	if fi, err := os.Stat(scratch); err == nil && fi.IsDir() {
		if _, err := os.Stat(markFile); err != nil {
			ents, _ := os.ReadDir(scratch)
			if len(ents) > 0 {
				return fmt.Errorf("%s exists and is not this check's scratch folder; choose another -scratch", scratch)
			}
		}
	}
	for _, d := range []string{"", "logs", "tmp", "build"} {
		if err := os.MkdirAll(filepath.Join(scratch, d), 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(markFile, []byte("scratch folder of halyard test/update; safe to delete\n"), 0o600)
}

// cleanup removes the test keys from the keychain (only the install ids of
// homes in the scratch folder) and then the scratch folder.
func cleanup() int {
	killAll()
	ids := scratchInstallIDs()
	code := 0
	for _, id := range ids {
		if err := deleteKey(id); err != nil {
			logf("keychain: %v", err)
			code = 1
		} else {
			logf("keychain: removed the test key halyard/store-%s", id)
		}
	}
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
	if err := removeScratch(); err != nil {
		fmt.Fprintln(os.Stderr, "update: could not remove the scratch folder:", err)
		return 1
	}
	fmt.Println("scratch folder removed:", scratch)
	return code
}
