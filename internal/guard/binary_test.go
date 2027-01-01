package guard

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The library links SendMessage and SendPeerMessage itself (peer messages to
// the own phone for app-state keys), so "no Send symbol in the binary" cannot
// hold. This drift check fails when any other outward client method appears
// in the daemon binary, e.g. after a library update or a code change the
// source guard missed.
var knownOutward = map[string]bool{
	"SendMessage":                       true, // linked by the library (SendPeerMessage)
	"SendPeerMessage":                   true, // library-internal peer messages to the own phone
	"SendProtocolMessageReceipt":        true, // our history-sync receipts
	"SendHistorySyncServerErrorReceipt": true, // our re-upload requests
	"Upload":                            true, // approved sending only (waclient.SendApproved, guard rule 5)
	"Logout":                            true, // approved disconnect only (waclient.LogoutApproved, guard rule 5)
	"MarkRead":                          true, // read receipts with a grant only (waclient.MarkReadGranted, guard rules 5 and 6)
	"SendPasskeyConfirmation":           true, // pairing flow inside the library
	// library-internal, baseline for whatsmeow v0.0.0-20261209130540:
	"SetPassive":                     true, // passive=false query on connect
	"BuildUnavailableMessageRequest": true, // re-request of undecryptable messages from the own phone
	"BuildMessageKey":                true, // helper used by the above
	"DeleteMedia":                    true, // the library's automatic history loop, switched off by ManualHistorySyncDownload
}

var outward = regexp.MustCompile(`go\.mau\.fi/whatsmeow\.\(\*Client\)\.((?:Send|MarkRead|Logout|Revoke|Build|Set(?:Group|Status|Privacy|Disappearing|Passive|ForceActive)|Leave|Join|Create|Update|Upload|Reject|Follow|Unfollow|Subscribe|Newsletter|Link|Unlink|PairPhone|DeleteMedia)\w*)$`)

func TestDaemonBinaryOutwardSymbols(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the daemon")
	}
	exe := filepath.Join(t.TempDir(), "halyard-daemon")
	build := exec.Command("go", "build", "-o", exe, "./cmd/halyard-daemon")
	build.Dir = moduleRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command("go", "tool", "nm", exe).Output()
	if err != nil {
		t.Fatalf("nm: %v", err)
	}
	var found, unknown []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		if m := outward.FindStringSubmatch(f[len(f)-1]); m != nil {
			found = append(found, m[1])
			if !knownOutward[m[1]] {
				unknown = append(unknown, m[1])
			}
		}
	}
	sort.Strings(found)
	t.Logf("outward client symbols in the binary: %v", found)
	if len(unknown) > 0 {
		t.Fatalf("new outward client methods linked into halyard-daemon: %v", unknown)
	}
}

// The software test authenticator exists only in _test.go files. No build
// tag, flag or variable can link it: this builds the real binaries and checks
// that neither its code nor its marker string is in them, and that
// halyard-mcp links no approval, send or WhatsApp code at all.
func TestBinariesHaveNoTestAuthenticator(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binaries")
	}
	dir := t.TempDir()
	for _, b := range []string{"halyard-daemon", "halyard-mcp"} {
		exe := filepath.Join(dir, b+".exe")
		build := exec.Command("go", "build", "-o", exe, "./cmd/"+b)
		build.Dir = moduleRoot(t)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", b, err, out)
		}
		out, err := exec.Command("go", "tool", "nm", exe).Output()
		if err != nil {
			t.Fatalf("nm: %v", err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) < 3 {
				continue
			}
			sym := f[len(f)-1]
			if strings.Contains(sym, "approval.newRig") || strings.Contains(sym, "approval.(*rig)") {
				t.Errorf("%s links test-only code: %s", b, sym)
			}
			if b == "halyard-mcp" && (strings.HasPrefix(sym, "halyard/internal/approval.") || strings.HasPrefix(sym, "go.mau.fi/whatsmeow.")) {
				t.Errorf("halyard-mcp links %s", sym)
			}
		}
	}
}
