package reader

import (
	"context"
	"fmt"
	"strings"

	"halyard/internal/archive"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
)

// Recipient is the one chat a draft goes to.
type Recipient struct {
	JID           string
	Name          string
	NameSource    string // "address book", "chosen by the contact", "group subject", "none"
	ChatType      string // "person" or "group"
	WrittenBefore bool
	// Number is a person's phone number in international form, also for a
	// recipient known by its private id (LID) when the archive links it; ""
	// when not known. Plain context for the window, never signed.
	Number string
	// Twin: another chat, readable or not, has a name that looks like Name
	// (allow.go hasTwin); approval in the chat then leaves it to the window.
	Twin bool
}

// ResolveRecipient turns the assistant's `to` into exactly one chat JID.
// "me" (any case) is the account's own chat (messages to yourself), from
// the account's own id, readable or not, whatever a contact is called.
// A phone number or JID is taken as written (any chat, readable or not: the
// person sees and approves the recipient). A name is matched only among
// readable chats, exactly (case and accents ignored); several matches or a
// partial match are refused with their names and ids to choose from, and an
// unknown or unreadable name gets the same answer as a missing chat.
func (r *Reader) ResolveRecipient(ctx context.Context, to string) (Recipient, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return Recipient{}, fmt.Errorf("%s", r.lang().T("draft.config_error", err))
	}
	rules, _ := r.rules(ctx) // a broken or missing list resolves no name
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return Recipient{}, err
	}
	l := w.l
	to = strings.TrimSpace(to)
	if to == "" {
		return Recipient{}, fmt.Errorf("%s", l.T("draft.no_recipient"))
	}
	var jid string
	switch {
	case policy.Fold(to) == "me":
		if jid = w.ownJID(); jid == "" {
			return Recipient{}, fmt.Errorf("%s", l.T("draft.no_own"))
		}
	case strings.Contains(to, "@"):
		if err := rule.Valid(to); err != nil {
			return Recipient{}, err
		}
		c := rule.Canonical(to)
		_, server, _ := rule.SplitJID(c)
		if server != "s.whatsapp.net" && server != "g.us" && server != "lid" {
			return Recipient{}, fmt.Errorf("%s", l.T("draft.kind_refused"))
		}
		jid = c
	case rule.IsPhone(to):
		if err := rule.Valid(to); err != nil {
			return Recipient{}, err
		}
		jid = rule.Canonical(to)
	default:
		fq := policy.Fold(strings.TrimPrefix(to, "~"))
		var exact, partial []*Chat
		for _, c := range w.allowedChats() {
			fn := policy.Fold(strings.TrimPrefix(c.Name, "~"))
			if fn == fq {
				exact = append(exact, c)
			} else if fq != "" && strings.Contains(fn, fq) {
				partial = append(partial, c)
			}
		}
		switch {
		case len(exact) == 1:
			jid = exact[0].ID
		case len(exact) > 1 || len(partial) > 0:
			list := exact
			if len(list) == 0 {
				list = partial
			}
			// names and ids, so the next call is right
			return Recipient{}, fmt.Errorf("%s", w.chatChoice("draft.ambiguous", list))
		default:
			return Recipient{}, w.errNoChat(to)
		}
	}
	rc := Recipient{JID: jid, ChatType: "person", NameSource: "none"}
	if strings.HasSuffix(jid, "@g.us") {
		rc.ChatType = "group"
	}
	jids := []string{jid}
	if c := w.byJID[jid]; c != nil {
		jids = c.JIDs
		if c.IsGroup {
			rc.ChatType = "group"
		}
		if c.Name != "" && c.Name != c.ID && c.Name != phoneOf(c.ID) {
			rc.Name = c.Name
			switch {
			case c.IsGroup:
				rc.NameSource = "group subject"
			case strings.HasPrefix(c.Name, "~"):
				rc.NameSource, rc.Name = "chosen by the contact", strings.TrimPrefix(c.Name, "~")
			default:
				rc.NameSource = "address book"
			}
			rc.Twin = w.hasTwin(rc.Name, c)
		}
	}
	if rc.ChatType == "person" {
		rc.Number = numberOf(w, jid)
	}
	var n int
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE from_me = 1 AND chat_jid IN (`+archive.Placeholders(len(jids))+`)`, archive.StrArgs(jids)...).Scan(&n)
	rc.WrittenBefore = n > 0
	return rc, nil
}

// Person is what the archive knows about one group member, for the tags of
// a draft: the shown name ("~" first when the person chose it, "" not
// known) and the phone number ("" not known).
type Person struct {
	Name, Number string
}

// People looks up group members by their ids (a phone-number JID and a LID
// each, either may be ""). It reads names from the archive whatever the
// readable list says: the names are shown to the owner in the window and on
// the card, never to the assistant.
func (r *Reader) People(ctx context.Context, ids [][2]string) ([]Person, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return nil, fmt.Errorf("%s", r.lang().T("draft.config_error", err))
	}
	w, err := loadWorld(ctx, r.DB.Read, cfg, nil, r.now())
	if err != nil {
		return nil, err
	}
	out := make([]Person, len(ids))
	for i, id := range ids {
		pn, lid := id[0], id[1]
		if pn == "" && lid != "" {
			pn = w.lidToPN[lid]
		}
		for _, j := range []string{pn, lid} {
			if n := w.names[j]; j != "" && n != "" && out[i].Name == "" {
				out[i].Name = n
			}
		}
		if pn != "" {
			out[i].Number = numberOf(w, pn)
		}
	}
	return out, nil
}
