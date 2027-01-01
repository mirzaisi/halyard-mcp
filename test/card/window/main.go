// The card browser test's window: Halyard's window code (internal/appshell)
// without its WebView, on the card trial daemon's pipe. It reads one page
// message per line on stdin, for example
//
//	{"id":1,"op":"setCard","params":{"on":false}}
//
// and writes the window's reply to it on one line of stdout, exactly as the
// page gets it. test/card/run.mjs (case "settings-switch") switches the Send
// card with it the way Settings does, then looks at the card in the chat.
//
// Usage: window -pipe <the daemon's pipe>
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"

	"halyard/internal/appshell"
)

func main() {
	pipe := flag.String("pipe", "", "the card trial daemon's pipe")
	flag.Parse()
	if *pipe == "" {
		fmt.Fprintln(os.Stderr, "usage: window -pipe <the daemon's pipe>")
		os.Exit(2)
	}
	sh := &appshell.Shell{Pipe: *pipe, Version: "card-test"}
	defer sh.Close()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, appshell.MaxMessage), appshell.MaxMessage)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		out.Write(sh.Handle(context.Background(), in.Bytes()))
		out.WriteByte('\n')
		if err := out.Flush(); err != nil {
			return
		}
	}
}
