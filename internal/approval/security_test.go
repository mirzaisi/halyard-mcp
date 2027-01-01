package approval

// Regression tests for the findings of the independent security reviews.
// Each test failed before its fix. The findings about
// the credential (two credentials at once, the signature counter)
// ended when the credential was removed.

import (
	"testing"
)

// What a view shows for approval uses the one shared rule; the
// characters that were once unflagged are now flagged.
func TestVisibleFlagsHiddenRunes(t *testing.T) {
	var miss []string
	for _, r := range []rune{0x2028, 0x2029, 0x180b, 0x180c, 0x180d, 0x180f, 0x1bca0, 0x1bca3, 0x2800, 0x0600, 0x06dd, 0x110bd, 0x13430, 0x1d173, 0xe0001} {
		if _, h := Visible("a" + string(r) + "b"); !h {
			miss = append(miss, string(rune(r)))
		}
	}
	if len(miss) > 0 {
		t.Errorf("Visible does not flag %d of the characters: %q", len(miss), miss)
	}
	if v, h := Visible("line one\n\tline two"); h || v != "line one\n\tline two" {
		t.Errorf("line breaks and tabs in a text are changed: %q", v)
	}
}

// A daemon that stopped after an approved disconnect was accepted
// records the outcome as unknown (the device may be unlinked), not failed.
func TestCrashDuringDisconnectIsUnknown(t *testing.T) {
	g := newRig(t)
	for _, kind := range []string{AuditCreated, AuditAccepted} {
		if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (1, ?, ?)`, kind, `{"action":"act-disc","kind":"`+string(KindDisconnect)+`","hash":"00"}`); err != nil {
			t.Fatal(err)
		}
	}
	g.restart()
	k := g.auditKinds()
	if k[len(k)-1] != AuditActionUnknown {
		t.Fatalf("after a crash during an approved disconnect the audit says %v", k[len(k)-1])
	}
	g.restart() // a second restart adds nothing
	if k2 := g.auditKinds(); len(k2) != len(k) {
		t.Fatalf("a second restart added %v", k2[len(k):])
	}
}
