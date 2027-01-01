// halyard-trial starts the app window for a trial run in a new temporary
// data folder, with made-up chats and the fake WhatsApp client: nothing
// connects to WhatsApp and nothing is sent anywhere. The daemon runs in this
// process (internal/trial, wired exactly as halyard-daemon is), and sending
// is recorded by the fake. It builds the window (-tags production) and halyard-mcp into the
// folder's bin and opens it; closing the window ends the trial.
//
// From the repository root, on Windows:
//
//	set GOTOOLCHAIN=local& set GOARCH=amd64& set CGO_ENABLED=0
//	<go> run ./cmd/halyard-trial
//
// Flags: -linked starts as a linked computer (skips the pairing step);
// -link-after sets how long the made-up pairing code stays before the fake
// links by itself (default 20s). The code on screen is made up: do not scan
// it with a phone.
//
// It is a development tool and never part of a release.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"halyard/internal/paths"
	"halyard/internal/trial"
)

func main() {
	linked := flag.Bool("linked", false, "start as a linked computer (no pairing step)")
	linkAfter := flag.Duration("link-after", 20*time.Second, "how long the made-up code is shown before the fake links")
	flag.Parse()

	home, err := os.MkdirTemp("", "halyard-trial-")
	if err != nil {
		fail(err)
	}
	// The window and this daemon find each other through the folder.
	if err := os.Setenv("HALYARD_HOME", home); err != nil {
		fail(err)
	}
	_ = os.Unsetenv("HALYARD_PIPE")
	p := paths.Resolve()
	if err := p.MkdirAll(); err != nil {
		fail(err)
	}
	win := filepath.Join(p.Bin, "halyard.exe")
	if runtime.GOOS != "windows" {
		win = filepath.Join(p.Bin, "halyard")
	}
	fmt.Println("Trial folder (made-up data, delete it when done):", home)
	mcpExe := filepath.Join(p.Bin, "halyard-mcp.exe")
	if runtime.GOOS != "windows" {
		mcpExe = filepath.Join(p.Bin, "halyard-mcp")
	}
	fmt.Println("Building the window and halyard-mcp...")
	tags, link := "production,purego", "-X main.version=dev"
	if runtime.GOOS == "windows" {
		tags, link = "production", "-H windowsgui "+link
	}
	for _, b := range [][]string{
		{"build", "-tags", tags, "-trimpath", "-ldflags", link, "-o", win, "./app/window"},
		{"build", "-trimpath", "-ldflags", "-X main.version=dev", "-o", mcpExe, "./cmd/halyard-mcp"},
	} {
		build := exec.Command(goExe(), b...)
		build.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0")
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		if err := build.Run(); err != nil {
			fail(fmt.Errorf("building (run this from the repository root): %w", err))
		}
	}
	// The window's AI-client step (Register, Unregister, the client list)
	// edits the config files under the person's home folder. In the trial
	// that home is a made-up one inside the trial folder, so the real AI
	// apps of the person trying it are never changed.
	person := filepath.Join(home, "person")
	for _, d := range []string{filepath.Join(person, "AppData", "Roaming"), filepath.Join(person, "AppData", "Local"), filepath.Join(person, ".config")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fail(err)
		}
	}

	stop := filepath.Join(home, "stop")
	done := make(chan int, 1)
	go func() {
		done <- trial.Run(trial.Options{Paths: p, Version: "dev", Unpaired: !*linked, LinkAfter: *linkAfter, StopFile: stop})
	}()
	time.Sleep(time.Second) // the pipe is up
	if !*linked {
		fmt.Printf("The pairing code in the window is made up: do not scan it. The fake links by itself after %s.\n", *linkAfter)
	}
	fmt.Println("Sending goes to the fake client only. Close the window to end the trial.")
	fmt.Println("The window's AI-client step changes only made-up configs in", person, "- your real AI apps stay as they are.")
	fmt.Println("To try a real AI app against the trial, add this entry to it by hand (and remove it after the trial):")
	fmt.Println(trialSnippet(mcpExe, home))
	w := exec.Command(win)
	w.Env = sandboxEnv(os.Environ(), person)
	if err := w.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "the window ended with:", err)
	}
	_ = os.WriteFile(stop, nil, 0o600)
	select {
	case code := <-done:
		if code != 0 {
			fmt.Fprintln(os.Stderr, "the trial daemon ended with exit code", code)
		}
	case <-time.After(10 * time.Second):
	}
	fmt.Println("Trial ended. Its folder stays for you to look at or delete:", home)
}

// homeVars are the variables internal/setup reads to find the person's home
// and the AI apps' config folders (setup.FromOS, os.UserHomeDir).
var homeVars = []string{"USERPROFILE", "HOME", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "CODEX_HOME", "COPILOT_HOME"}

// sandboxEnv is env with every home and config folder variable pointing
// into person, and marked as a trial. Windows compares variable names without case.
func sandboxEnv(env []string, person string) []string {
	set := map[string]string{
		"USERPROFILE":     person,
		"HOME":            person,
		"APPDATA":         filepath.Join(person, "AppData", "Roaming"),
		"LOCALAPPDATA":    filepath.Join(person, "AppData", "Local"),
		"XDG_CONFIG_HOME": filepath.Join(person, ".config"),
		"CODEX_HOME":      filepath.Join(person, ".codex"),
		"COPILOT_HOME":    filepath.Join(person, ".copilot"),
	}
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := set[strings.ToUpper(name)]; ok {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, paths.TrialEnv+"=1") // the window leaves start at sign-in alone
	for _, k := range homeVars {
		out = append(out, k+"="+set[k])
	}
	return out
}

// trialSnippet is an MCP entry that reaches the trial daemon: the trial's
// halyard-mcp with HALYARD_HOME set to the trial folder.
func trialSnippet(mcpExe, home string) string {
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"halyard-trial": map[string]any{
		"command": mcpExe, "env": map[string]string{"HALYARD_HOME": home}}}}, "", "  ")
	return string(b)
}

// goExe is the go command of the toolchain running this program.
func goExe() string {
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	if g := filepath.Join(runtime.GOROOT(), "bin", name); fileExists(g) {
		return g
	}
	return "go"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func fail(err error) {
	fmt.Fprintln(os.Stderr, "halyard-trial:", err)
	os.Exit(1)
}
