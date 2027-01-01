package main

// `halyard-mcp pair` is the fallback when the app window cannot be used. It
// opens a pairing session on its own pipe connection and shows the QR codes
// in this terminal only. The daemon gives the codes only to the
// connection that opened the session, writes no file and opens no browser.
//
// It refuses to run unless both stdin and stdout are a real terminal and the
// person types LINK first: with output redirected to a file or
// captured by a program, as an AI client's shell tool does, no session is
// opened and no code is shown. No text shown to an AI names this command.
// What it cannot tell: a program that drives a pseudo console (ConPTY, a
// pty) looks like a terminal; the window is the way to link.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
	"rsc.io/qr"

	"halyard/internal/tools"
)

// errNotConsole: stdin or stdout is not a terminal.
var errNotConsole = errors.New("pair shows a secret code and runs only in a terminal a person is using (not redirected, not captured by another program); link this computer in the Halyard app instead")

// isTerminal is swapped by the tests.
var isTerminal = func(f *os.File) bool { return f != nil && term.IsTerminal(int(f.Fd())) }

// pairStatus mirrors daemon.PairStatus.
type pairStatus struct {
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Code    string `json:"code,omitempty"`
	CodeTTL int64  `json:"code_expires,omitempty"`
	Until   int64  `json:"until,omitempty"`
}

func pairCall(c *conn, method string) (pairStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := c.call(ctx, method, struct{}{})
	if err != nil {
		return pairStatus{}, err
	}
	if resp.IsError {
		return pairStatus{}, errors.New(resp.Text)
	}
	var st pairStatus
	if err := json.Unmarshal([]byte(resp.Text), &st); err != nil {
		return pairStatus{}, errors.New("unexpected answer from the daemon")
	}
	return st, nil
}

func pair(c *conn, in, out *os.File) error {
	// Checked before the daemon is asked, so a refused run opens no session.
	if !isTerminal(in) || !isTerminal(out) {
		return errNotConsole
	}
	fmt.Fprintln(out, "This shows a code that links a device to your WhatsApp account. Type LINK and press Enter to show it:")
	line, _ := bufio.NewReader(in).ReadString('\n')
	if strings.TrimSpace(line) != "LINK" {
		return errors.New("not confirmed; nothing was shown")
	}
	st, err := pairCall(c, tools.PairBegin)
	if err != nil {
		return err
	}
	enableTerminalColors()
	fmt.Fprintf(out, "Pairing is open until %s. On the phone: WhatsApp > the three-dot menu (Android) or Settings (iPhone) > Linked devices > Link a device, then scan the code below.\n",
		time.Unix(st.Until, 0).Format("15:04"))
	fmt.Fprintln(out, "The code links a device to your WhatsApp account: show it to nobody and do not copy it anywhere.")
	shown := ""
	for {
		switch st.State {
		case "paired":
			fmt.Fprintln(out, "Linked. Older messages keep arriving in the background.")
			return nil
		case "closed", "failed":
			return fmt.Errorf("pairing ended: %s; open the Halyard app to try again", st.Reason)
		}
		if st.Code != "" && st.Code != shown {
			if err := printQR(out, st.Code); err != nil {
				return err
			}
			shown = st.Code
			fmt.Fprintln(out, "A new code appears here by itself when this one expires.")
		}
		time.Sleep(2 * time.Second)
		if st, err = pairCall(c, tools.PairStatus); err != nil {
			return err
		}
	}
}

// printQR draws the code with two characters per module and a quiet zone,
// dark modules black on white, so a phone can scan it on dark and light
// terminals alike.
func printQR(w io.Writer, code string) error {
	q, err := qr.Encode(code, qr.L)
	if err != nil {
		return err
	}
	const quiet = 2
	const white, black, reset = "\x1b[47m  ", "\x1b[40m  ", "\x1b[0m"
	var b strings.Builder
	for y := -quiet; y < q.Size+quiet; y++ {
		for x := -quiet; x < q.Size+quiet; x++ {
			if x >= 0 && y >= 0 && x < q.Size && y < q.Size && q.Black(x, y) {
				b.WriteString(black)
			} else {
				b.WriteString(white)
			}
		}
		b.WriteString(reset + "\n")
	}
	_, err = io.WriteString(w, b.String())
	return err
}
