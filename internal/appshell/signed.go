package appshell

import "strings"

// The action kinds (internal/approval, action.go). Each page action may
// change exactly one kind.
const (
	kindSend           = "halyard.send.v1"
	kindWiden          = "halyard.policy-widen.v1"
	kindResume         = "halyard.reading-resume.v1"
	kindDisconnect     = "halyard.disconnect.v1"
	kindReadingVisible = "halyard.reading-visible.v1"
	kindCodesShown     = "halyard.codes-shown.v1"
)

// SendDisplay names, for every hashed field of a send, the page field of the
// Draft (docs/APP_UI.md "Shapes") that shows it. A test keeps it complete
// against internal/approval (nothing that is sent may go unshown).
var SendDisplay = map[string]string{
	"sender":          "from",
	"recipient":       "to.jid",
	"text":            "text",
	"file_name":       "file.name",
	"file_mime":       "file.mime",
	"file_size":       "file.size",
	"file_sha256":     "file.sha256",
	"mark_read_upto":  "marks_read", // the newest message the marks reach; the page shows how many that is
	"mark_read_count": "marks_read",
	"mentions":        "mentions",    // each tagged member's name and number (jid in the tooltip)
	"mention_all":     "mention_all", // "notifies everyone in this group"
}

// shownNumber is the phone number of a JID the page shows, "" when the JID
// does not carry one (a LID: the number is not known).
func shownNumber(jid string) string {
	user, server, _ := strings.Cut(jid, "@")
	user, _, _ = strings.Cut(user, ":") // a device suffix
	if server != "s.whatsapp.net" || user == "" {
		return ""
	}
	for _, r := range user {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "+" + user
}
