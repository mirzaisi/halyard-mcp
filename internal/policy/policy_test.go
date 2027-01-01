package policy

import (
	"testing"

	"halyard/internal/config"
	"halyard/internal/policy/rule"
)

func cfg(t *testing.T, js string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// rl builds a read list the way an old config.json would have given it, to
// keep these cases readable; the daemon itself takes lists from the store.
func rl(t *testing.T, js string) *Rules {
	t.Helper()
	r, err := FromLegacy(cfg(t, js).Legacy)
	if err != nil {
		t.Fatal(err)
	}
	if r == nil {
		e := Empty()
		r = &e
	}
	return r
}

const (
	alicePN = "15550101@s.whatsapp.net"
	bobPN   = "15550102@s.whatsapp.net"
	bobLID  = "10000000000102@lid"
	strLID  = "10000000000199@lid" // unlinked stranger
	group   = "120363000000000001@g.us"
)

func TestDefaultDeny(t *testing.T) {
	c := rl(t, `{}`)
	for _, ch := range []Chat{{JIDs: []string{alicePN}}, {JIDs: []string{group}, IsGroup: true}, {JIDs: []string{StatusJID}}} {
		if CanRead(c, ch) {
			t.Fatalf("readable by default: %v", ch.JIDs)
		}
	}
	if CanRead(nil, Chat{JIDs: []string{alicePN}}) {
		t.Fatal("nil list readable")
	}
}

func TestPhoneFormsAndLID(t *testing.T) {
	for _, entry := range []string{"15550102", "+1 555 0102", "+1 (555) 01-02", bobPN, "15550102:3@s.whatsapp.net"} {
		c := rl(t, `{"read_policy":{"allow":["`+entry+`"]}}`)
		if !CanRead(c, Chat{JIDs: []string{bobPN}}) {
			t.Fatalf("%q does not allow the phone chat", entry)
		}
		// the LID chat of the same person, once linked (JIDs carry both forms)
		if !CanRead(c, Chat{JIDs: []string{bobLID, bobPN}}) {
			t.Fatalf("%q does not allow the linked LID chat", entry)
		}
		if CanRead(c, Chat{JIDs: []string{alicePN}}) {
			t.Fatalf("%q allows someone else", entry)
		}
	}
}

// A denied person writing from a LID chat whose phone is unknown.
func TestAllExceptDenyUnlinkedLIDFailsClosed(t *testing.T) {
	c := rl(t, `{"read_policy":{"mode":"all_except_deny","deny":["15550102"]}}`)
	if CanRead(c, Chat{JIDs: []string{bobLID}}) {
		t.Fatal("unlinked LID chat readable in all_except_deny")
	}
	if CanRead(c, Chat{JIDs: []string{bobLID, bobPN}}) {
		t.Fatal("denied person readable through the linked LID chat")
	}
	if !CanRead(c, Chat{JIDs: []string{alicePN}}) {
		t.Fatal("ordinary chat not readable in all_except_deny")
	}
	if !CanRead(c, Chat{JIDs: []string{group}, IsGroup: true}) {
		t.Fatal("group not readable in all_except_deny")
	}
	// explicit allow of the LID itself works
	c2 := rl(t, `{"read_policy":{"mode":"all_except_deny","allow":["`+strLID+`"]}}`)
	if !CanRead(c2, Chat{JIDs: []string{strLID}}) {
		t.Fatal("explicitly allowed LID not readable")
	}
}

// Names never grant access (they are refused by the config parser,
// and the matcher never matches a name either).
func TestNamesNeverMatch(t *testing.T) {
	if rule.Valid("Family*") == nil || rule.Valid("Alice Example") == nil {
		t.Fatal("name accepted as a rule")
	}
	if rule.Match("Family*", []string{group}) || rule.Match("Test Group", []string{group}) {
		t.Fatal("name matched")
	}
}

func TestDenyWins(t *testing.T) {
	c := rl(t, `{"read_policy":{"allow":["15550102"],"deny":["`+bobLID+`"]}}`)
	if CanRead(c, Chat{JIDs: []string{bobPN, bobLID}}) {
		t.Fatal("deny by LID did not win over allow by phone")
	}
}

func TestStatusDeniedUnlessExplicit(t *testing.T) {
	c := rl(t, `{"read_policy":{"mode":"all_except_deny"}}`)
	if CanRead(c, Chat{JIDs: []string{StatusJID}}) {
		t.Fatal("status readable in all_except_deny")
	}
	c2 := rl(t, `{"read_policy":{"allow":["status@broadcast"],"deny":["15550102"]}}`)
	if !CanRead(c2, Chat{JIDs: []string{StatusJID}}) {
		t.Fatal("explicit status allow ignored")
	}
	if !DeniedSender(c2, []string{bobLID, bobPN}) {
		t.Fatal("denied person's status posts would be shown")
	}
}

func TestDeniedSender(t *testing.T) {
	c := rl(t, `{"read_policy":{"allow":["`+group+`"],"deny":["+1 555 0102"]}}`)
	if !CanRead(c, Chat{JIDs: []string{group}, IsGroup: true}) {
		t.Fatal("group not readable")
	}
	if !DeniedSender(c, []string{bobLID, bobPN}) || DeniedSender(c, []string{alicePN}) {
		t.Fatal("sender deny wrong")
	}
}

func TestFlags(t *testing.T) {
	c := cfg(t, `{"flags":{"keywords":["Urgent"],"people":["15550101"],"chats":["`+group+`"]}}`)
	if k, _ := FlagReason(c, Chat{JIDs: []string{group}}, nil, ""); k != FlagChat {
		t.Fatal(k)
	}
	if k, d := FlagReason(c, Chat{JIDs: []string{bobPN}}, []string{alicePN}, ""); k != FlagPerson || d != "15550101" {
		t.Fatal(k, d)
	}
	if k, _ := FlagReason(c, Chat{JIDs: []string{bobPN}}, []string{bobPN}, "this is ÜRGENT"); k != FlagKeyword {
		t.Fatal(k)
	}
}

// A JID entry that validation accepts must match its own
// stored form, or a deny rule fails open. Odd spellings are refused instead.
func TestAcceptedEntriesMatchStoredForm(t *testing.T) {
	ok := []string{"15550102@s.whatsapp.net", "15550102@S.WhatsApp.net", "15550102:7@s.whatsapp.net",
		"10000000000102@LID", "10000000000102:3@lid", "120363000000000002@g.us", "15550101-1600000000@g.us",
		"status@broadcast", "STATUS@broadcast", "1600000000@broadcast", "120363000000000009@newsletter", "+1 555 0102"}
	for _, e := range ok {
		if err := rule.Valid(e); err != nil {
			t.Errorf("%q refused: %v", e, err)
			continue
		}
		if c := rule.Canonical(e); !rule.Match(e, []string{c}) {
			t.Errorf("%q accepted but does not match its stored form %q", e, c)
		}
	}
	bad := []string{"+15550102@s.whatsapp.net", "1-555-0102@s.whatsapp.net", "(1)5550102@s.whatsapp.net",
		"1555 0102@s.whatsapp.net", "x@lid", "x:1@lid", "+120363000000000002@g.us", "1-2-3@g.us", "-1@g.us",
		"news@newsletter", "alice@broadcast", "@s.whatsapp.net", ":7@s.whatsapp.net"}
	for _, e := range bad {
		if rule.Valid(e) == nil {
			t.Errorf("%q accepted, but it cannot match a stored JID", e)
		}
	}
}

func FuzzMatch(f *testing.F) {
	f.Add("+1 555 0102", "15550102@s.whatsapp.net")
	f.Add("x@lid", "x:1@lid")
	f.Add("+15550102@s.whatsapp.net", "15550102@s.whatsapp.net")
	f.Fuzz(func(t *testing.T, entry, jid string) {
		m := rule.Match(entry, []string{jid})
		if m && rule.Valid(entry) != nil {
			t.Fatalf("invalid entry %q matched %q", entry, jid)
		}
		if rule.Valid(entry) == nil {
			if c := rule.Canonical(entry); !rule.Match(entry, []string{c}) {
				t.Fatalf("valid entry %q does not match its stored form %q", entry, c)
			}
		}
	})
}

// Hosted servers match like the ordinary ones.
func TestHostedJIDsMatch(t *testing.T) {
	for _, c := range []struct {
		entry, jid string
	}{{"15550102", "15550102@hosted"}, {"15550102@s.whatsapp.net", "15550102:3@hosted"}, {"10000000000102@lid", "10000000000102@hosted.lid"}} {
		if !rule.Match(c.entry, []string{c.jid}) {
			t.Errorf("%q does not match %q", c.entry, c.jid)
		}
	}
	if rule.Normalize("15550102@hosted") != "15550102@s.whatsapp.net" || rule.Normalize("1@hosted.lid") != "1@lid" || rule.Normalize("1@g.us") != "1@g.us" {
		t.Error("Normalize")
	}
}
