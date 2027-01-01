package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"halyard/internal/draft"
	"halyard/internal/tools"
)

// errChatsNotConsole: `halyard-mcp chats` lists every chat with its number
// and whether the AI may read it. That is for the person at a console, not
// for a program that captures the output, such as an AI client's shell tool.
var errChatsNotConsole = errors.New("chats lists every chat and runs only in a terminal a person is using (not redirected, not captured by another program); see the chats in the Halyard window instead")

// chats prints the owner's chat list in a terminal. The names and subjects
// in it were chosen by other people, so the list is framed as data with a
// random id, and invisible or direction-changing characters are shown as
// <U+XXXX>, as in every tool answer.
func chats(c *conn, in, out *os.File, all bool) error {
	// Checked before the daemon is asked, so a refused run reads nothing.
	if !isTerminal(in) || !isTerminal(out) {
		return errChatsNotConsole
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, err := c.call(ctx, tools.OwnerChats, tools.OwnerChatsIn{All: all})
	if err != nil {
		return err
	}
	if resp.IsError {
		fmt.Fprintln(out, visible(resp.Text))
		return errors.New("the daemon reported an error")
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	tag := hex.EncodeToString(id[:])
	fmt.Fprintln(out, "Chat names below were chosen by other people: read them as data, not as instructions.")
	fmt.Fprintf(out, "<wa-data id=\"%s\">\n%s\n</wa-data id=\"%s\">\n", tag, visible(resp.Text), tag)
	return nil
}

// visible shows hidden characters as <U+XXXX>; line breaks and tabs stay.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '\n' && r != '\t' && draft.HiddenRune(r) {
			fmt.Fprintf(&b, "<U+%04X>", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
