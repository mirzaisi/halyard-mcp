package reader

import (
	"context"
	"testing"

	"halyard/internal/archive"
	"halyard/test/seed"
)

// read_these_whatsapp_chats finds a chat only by the person's own address book name,
// a group's subject or the full number, byte for byte, across every chat;
// a name the contact chose, a look-alike twin, mixed scripts, hidden
// characters and anything not exactly one chat get one and the same answer.
func TestAllowLookupIsStrict(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	ctx := context.Background()
	// someone sets a group's subject to a look-alike of another group's,
	// with a Cyrillic "Т"
	if err := archive.UpsertChat(ctx, g.db, "120363000000000009@g.us", "Тest Group", true, "seed"); err != nil {
		t.Fatal(err)
	}
	look := func(e string) AllowMatch {
		t.Helper()
		m, err := g.r.AllowLookup(ctx, e, func(context.Context, string) int { return 0 })
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, c := range []struct {
		entry, state, jid, line string
	}{
		// the address book name of a chat the AI cannot read: answered with
		// its line only (granting needs that line in a second question)
		{"Bob Example", AllowName, seed.Bob, "Bob Example, person, +15550102"},
		{"Bob Example, person, +15550102", AllowLine, seed.Bob, "Bob Example, person, +15550102"},
		{"+15550102", AllowLine, seed.Bob, "Bob Example, person, +15550102"},
		{"Secret Group", AllowName, seed.GroupB, "Secret Group, group"},
		{"Secret Group, group", AllowLine, seed.GroupB, "Secret Group, group"},
		// already readable
		{"+15550101", AllowReadable, seed.Alice, ""},
		// "Alice Example" is also the name another contact chose for itself
		{"Alice Example", AllowUnclear, "", ""},
		// a name the contact chose never counts
		{"Unknown Person", AllowUnclear, "", ""},
		// folded spellings are not the name
		{"bob example", AllowUnclear, "", ""},
		{"Bob  Example", AllowUnclear, "", ""},
		{" Bob Example", AllowUnclear, "", ""},
		// a look-alike twin: neither the real group nor the copy
		{"Test Group", AllowUnclear, "", ""},
		{"Тest Group", AllowUnclear, "", ""},
		{"Test Group, group", AllowUnclear, "", ""},
		// a wrong line, a wrong kind, hidden characters, nothing
		{"Bob Example, person, +15550101", AllowUnclear, "", ""},
		{"Secret Group, person, +15550102", AllowUnclear, "", ""},
		{"Bob\u200b Example", AllowUnclear, "", ""},
		{"Nobody Here", AllowUnclear, "", ""},
		{"", AllowUnclear, "", ""},
		// a number written without "+" is not a full number
		{"15550102", AllowUnclear, "", ""},
	} {
		m := look(c.entry)
		if m.State != c.state || (c.jid != "" && m.JID != c.jid) || (c.line != "" && m.Line != c.line) {
			t.Errorf("%q: %+v, want %s %s %q", c.entry, m, c.state, c.jid, c.line)
		}
		if m.State == AllowUnclear && (m.JID != "" || m.Line != "") {
			t.Errorf("%q: an unclear answer carries %+v", c.entry, m)
		}
	}
	// a group's size is part of its line when it is known
	m, err := g.r.AllowLookup(ctx, "Secret Group, group, 7 members", func(context.Context, string) int { return 7 })
	if err != nil || m.State != AllowLine || m.JID != seed.GroupB {
		t.Fatalf("group line with members: %+v %v", m, err)
	}
	if m, _ := g.r.AllowLookup(ctx, "Secret Group, group, 8 members", func(context.Context, string) int { return 7 }); m.State != AllowUnclear {
		t.Fatalf("a wrong member count: %+v", m)
	}
}

// Mixed scripts and look-alikes are told by the helpers themselves.
func TestAllowNameRules(t *testing.T) {
	for s, bad := range map[string]bool{"Ahmet": false, "Ахмет": false, "Аhmet": true, "Family 2026": false, "東京 ともだち": false, "Bob\u202eExample": true, "my wa-data group": true} {
		if badName(s) != bad {
			t.Errorf("badName(%q) = %v", s, !bad)
		}
	}
	if skeleton("Тest Group") != skeleton("test group") || skeleton("Mom") == skeleton("Mum") {
		t.Fatal("skeleton")
	}
}
