package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"halyard/internal/appshell"
	"halyard/internal/paths"
	"halyard/internal/setup"
)

// The trial window's AI-client step must never change the real AI-app
// configs of the person trying it. Under the environment the trial gives the
// window, the setup the window builds (appshell.SetupFor, setup.FromOS)
// finds every client config inside the trial folder, and Register writes
// there and only there.
func TestTrialWindowSetupStaysInTheTrialFolder(t *testing.T) {
	home := t.TempDir()
	person := filepath.Join(home, "person")
	env := sandboxEnv(append(os.Environ(), "userprofile=C:\\somewhere\\else"), person)
	seen := map[string]int{}
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		for _, k := range homeVars {
			if strings.EqualFold(name, k) {
				seen[k]++
				if val != "" && !strings.HasPrefix(val, person) {
					t.Fatalf("%s=%s is outside the trial folder", name, val)
				}
			}
		}
	}
	if !slices.Contains(env, paths.TrialEnv+"=1") {
		t.Fatal("the window is not told that this is a trial: it would offer the real start at sign-in")
	}
	for _, k := range homeVars {
		if seen[k] != 1 {
			t.Fatalf("%s set %d times", k, seen[k])
		}
		_, v, _ := strings.Cut(env[len(env)-len(homeVars)+indexOf(k)], "=")
		t.Setenv(k, v)
	}

	su, err := appshell.SetupFor(filepath.Join(home, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if su.Env.Home != person {
		t.Fatalf("home %q, want %q", su.Env.Home, person)
	}
	for _, c := range setup.Clients() {
		p := c.Path(su.Env)
		if p != "" && !strings.HasPrefix(p, person) {
			t.Errorf("%s config %s is outside the trial folder", c.ID, p)
		}
	}
	c, _ := setup.ClientByID("cursor")
	if err := os.MkdirAll(filepath.Dir(c.Path(su.Env)), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := setup.Register(su.Env, c, su.Server, time.Now())
	if err != nil || !res.Changed || !strings.HasPrefix(res.Path, person) {
		t.Fatalf("register: %+v %v", res, err)
	}

	// The snippet printed for a real AI app reaches the trial daemon.
	var sn map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(trialSnippet(filepath.Join(home, "bin", "halyard-mcp.exe"), home)), &sn); err != nil {
		t.Fatal(err)
	}
	e := sn["mcpServers"]["halyard-trial"]
	if e["command"] != filepath.Join(home, "bin", "halyard-mcp.exe") || e["env"].(map[string]any)["HALYARD_HOME"] != home {
		t.Fatalf("snippet %v", e)
	}
}

func indexOf(k string) int {
	for i, v := range homeVars {
		if v == k {
			return i
		}
	}
	return -1
}
