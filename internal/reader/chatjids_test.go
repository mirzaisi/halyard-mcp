package reader

import (
	"context"
	"slices"
	"testing"

	"halyard/test/seed"
)

// One chat under its phone number and its LID gives the same addresses
// whichever form is asked for (sending without asking's limit per chat).
func TestChatJIDsOneChatAnyForm(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	ctx := context.Background()
	for _, jid := range []string{seed.Bob, seed.BobLID} {
		js, err := g.r.ChatJIDs(ctx, jid)
		if err != nil || js[0] != jid || !slices.Contains(js, seed.Bob) || !slices.Contains(js, seed.BobLID) {
			t.Fatalf("%s: %v %v", jid, js, err)
		}
	}
	// a chat with no other form, and one the archive does not know
	for _, jid := range []string{seed.Alice, "15550177@s.whatsapp.net"} {
		if js, err := g.r.ChatJIDs(ctx, jid); err != nil || !slices.Equal(js, []string{jid}) {
			t.Fatalf("%s: %v %v", jid, js, err)
		}
	}
}
