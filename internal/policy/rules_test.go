package policy

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestEncodeIsCanonical(t *testing.T) {
	a, err := Normalize(Rules{Mode: ModeAllowlist, Allow: []string{"+1 555 0102", "15550101", "15550102@s.whatsapp.net", group}, Deny: nil})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Normalize(Rules{Mode: ModeAllowlist, Allow: []string{group, "15550101@s.whatsapp.net", "15550102:4@S.WHATSAPP.NET"}})
	if Encode(a) != Encode(b) || Hash(a) != Hash(b) {
		t.Fatalf("equal lists encode differently:\n%s\n%s", Encode(a), Encode(b))
	}
	want := `{"mode":"allowlist","allow":["120363000000000001@g.us","15550101@s.whatsapp.net","15550102@s.whatsapp.net"],"deny":[]}`
	if Encode(a) != want {
		t.Fatalf("encoding %s", Encode(a))
	}
	got, err := Decode(want)
	if err != nil || Encode(got) != want {
		t.Fatalf("decode: %v %s", err, Encode(got))
	}
}

func TestDecodeRefusesAnythingElse(t *testing.T) {
	for name, s := range map[string]string{
		"not sorted":    `{"mode":"allowlist","allow":["15550102@s.whatsapp.net","15550101@s.whatsapp.net"],"deny":[]}`,
		"phone form":    `{"mode":"allowlist","allow":["+15550101"],"deny":[]}`,
		"duplicate":     `{"mode":"allowlist","allow":["15550101@s.whatsapp.net","15550101@s.whatsapp.net"],"deny":[]}`,
		"unknown key":   `{"mode":"allowlist","allow":[],"deny":[],"paused":false}`,
		"missing deny":  `{"mode":"allowlist","allow":[]}`,
		"null allow":    `{"mode":"allowlist","allow":null,"deny":[]}`,
		"bad mode":      `{"mode":"everything","allow":[],"deny":[]}`,
		"empty mode":    `{"mode":"","allow":[],"deny":[]}`,
		"name":          `{"mode":"allowlist","allow":["Alice Example"],"deny":[]}`,
		"trailing":      `{"mode":"allowlist","allow":[],"deny":[]} {}`,
		"spaces":        `{"mode": "allowlist","allow":[],"deny":[]}`,
		"empty":         ``,
		"garbage":       "\x00\x01\x02",
		"order changed": `{"allow":[],"mode":"allowlist","deny":[]}`,
	} {
		if _, err := Decode(s); err == nil {
			t.Errorf("%s: accepted %q", name, s)
		}
	}
	if _, err := Normalize(Rules{Mode: ModeAllowlist, Allow: make([]string, MaxEntries+1)}); err == nil {
		t.Error("an oversized list was accepted")
	}
}

func TestPausedReadsNothing(t *testing.T) {
	r, _ := Normalize(Rules{Mode: ModeAllExceptDeny, Allow: []string{StatusJID}})
	r.Paused = true
	for _, c := range []Chat{{JIDs: []string{alicePN}}, {JIDs: []string{group}, IsGroup: true}, {JIDs: []string{StatusJID}}} {
		if CanRead(&r, c) {
			t.Fatalf("paused list reads %v", c.JIDs)
		}
	}
	if strings.Contains(Encode(r), "paused") {
		t.Fatal("the pause state is part of the signed list")
	}
}

func mustN(t *testing.T, mode string, allow, deny []string) Rules {
	t.Helper()
	r, err := Normalize(Rules{Mode: mode, Allow: allow, Deny: deny})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNarrowsCases(t *testing.T) {
	al, ex := ModeAllowlist, ModeAllExceptDeny
	cases := []struct {
		name      string
		cur, next Rules
		narrows   bool
	}{
		{"same", mustN(t, al, []string{alicePN}, nil), mustN(t, al, []string{alicePN}, nil), true},
		{"remove allow", mustN(t, al, []string{alicePN, group}, nil), mustN(t, al, []string{alicePN}, nil), true},
		{"add deny", mustN(t, al, []string{group}, nil), mustN(t, al, []string{group}, []string{bobPN}), true},
		{"add allow", mustN(t, al, nil, nil), mustN(t, al, []string{alicePN}, nil), false},
		{"remove deny", mustN(t, al, []string{group}, []string{bobPN}), mustN(t, al, []string{group}, nil), false},
		{"to all_except_deny", mustN(t, al, []string{alicePN}, nil), mustN(t, ex, nil, nil), false},
		{"all_except_deny to allowlist", mustN(t, ex, nil, nil), mustN(t, al, []string{alicePN, group}, nil), true},
		{"all_except_deny to allowlist with LID", mustN(t, ex, nil, nil), mustN(t, al, []string{strLID}, nil), false},
		{"all_except_deny to allowlist with status", mustN(t, ex, nil, nil), mustN(t, al, []string{StatusJID}, nil), false},
		{"all_except_deny add status", mustN(t, ex, nil, nil), mustN(t, ex, []string{StatusJID}, nil), false},
		{"all_except_deny add LID", mustN(t, ex, nil, nil), mustN(t, ex, []string{bobLID}, nil), false},
		{"all_except_deny add phone", mustN(t, ex, nil, nil), mustN(t, ex, []string{alicePN}, nil), true},
		{"all_except_deny remove deny", mustN(t, ex, nil, []string{bobPN}), mustN(t, ex, nil, nil), false},
		{"swap deny", mustN(t, al, []string{group}, []string{bobPN}), mustN(t, al, []string{group}, []string{alicePN}), false},
	}
	for _, c := range cases {
		if got := Narrows(c.cur, c.next); got != c.narrows {
			t.Errorf("%s: Narrows = %v, want %v", c.name, got, c.narrows)
		}
	}
}

// A change Narrows accepts must never make any chat or sender readable that
// was not readable before. Random lists over a small id space, every chat
// shape (phone, LID only, linked, group, status).
func TestNarrowsNeverWidensRandom(t *testing.T) {
	ids := []string{alicePN, bobPN, bobLID, strLID, group, "120363000000000002@g.us", StatusJID, "15550103@s.whatsapp.net"}
	chats := []Chat{{JIDs: []string{alicePN}}, {JIDs: []string{bobPN}}, {JIDs: []string{bobLID}}, {JIDs: []string{bobLID, bobPN}},
		{JIDs: []string{strLID}}, {JIDs: []string{group}, IsGroup: true}, {JIDs: []string{"120363000000000002@g.us"}, IsGroup: true},
		{JIDs: []string{StatusJID}}, {JIDs: []string{"15550103@s.whatsapp.net"}}}
	senders := [][]string{{alicePN}, {bobPN, bobLID}, {strLID}, {"15550103@s.whatsapp.net"}}
	rnd := rand.New(rand.NewPCG(1, 2))
	pick := func() []string {
		var out []string
		for _, id := range ids {
			if rnd.IntN(3) == 0 {
				out = append(out, id)
			}
		}
		return out
	}
	mode := func() string {
		if rnd.IntN(2) == 0 {
			return ModeAllowlist
		}
		return ModeAllExceptDeny
	}
	accepted := 0
	for i := 0; i < 20000; i++ {
		cur := mustN(t, mode(), pick(), pick())
		next := mustN(t, mode(), pick(), pick())
		if !Narrows(cur, next) {
			continue
		}
		accepted++
		for _, c := range chats {
			if CanRead(&next, c) && !CanRead(&cur, c) {
				t.Fatalf("narrowing %s -> %s opened %v", Encode(cur), Encode(next), c.JIDs)
			}
		}
		for _, s := range senders {
			if DeniedSender(&cur, s) && !DeniedSender(&next, s) {
				t.Fatalf("narrowing %s -> %s un-denied %v", Encode(cur), Encode(next), s)
			}
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d random changes were narrowing; the test checks too little", accepted)
	}
}
