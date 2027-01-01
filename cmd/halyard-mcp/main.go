// halyard-mcp is the MCP server (stdio) for the WhatsApp archive, plus a few owner
// commands:
//
//	halyard-mcp            run the MCP server on stdio (what the assistant starts)
//	halyard-mcp status     print connection and archive status
//	halyard-mcp pair       fallback when the app cannot be used: in a terminal a person uses, show the QR code
//	halyard-mcp chats      list chat names and ids with their read permission (owner tool)
//
// It holds no key and never opens the store: every call goes over the local
// pipe to halyard-daemon, which applies the policy. It never connects to WhatsApp.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/config"
	"halyard/internal/draft"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/tools"
)

var version = "dev"

func main() {
	p := paths.Resolve()
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	c := &conn{addr: p.Pipe, config: p.Config}
	var err error
	switch cmd {
	case "", "serve":
		o := draftOptions(p)
		if cardTest != nil {
			cardTest(c, &o)
		}
		err = serve(c, o)
	case "status":
		err = printCall(c, tools.Status, tools.StatusIn{})
	case "pair":
		err = pair(c, os.Stdin, os.Stdout)
	case "chats":
		// for the person at a console only; not on the usage line
		err = chats(c, os.Stdin, os.Stdout, len(os.Args) > 2 && os.Args[2] == "--all")
	case "version":
		fmt.Println(version)
	default:
		fmt.Fprintln(os.Stderr, "usage: halyard-mcp [serve|status|version]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// What the assistant sees when the daemon cannot be asked (in English; the
// answer follows the language set, keys mcp.*). A daemon that is starting
// answers by itself, with its own sentence.
var (
	// nothing listens on the pipe
	errNoDaemon = errors.New("Halyard's background program is not running: ask the person to open the Halyard app, which starts it, then try again")
	// the pipe takes the call, but neither it nor a ping is answered
	errNotAnswering = errors.New("Halyard's background program is running but does not answer: ask the person to open the Halyard app and press Restart Halyard, then try again")
	// the call ran out of time while a ping is answered: busy, not stopped
	errSlow = errors.New("Halyard is running but busy and did not answer in time: try again in a moment")
)

// ownErrors are halyard-mcp's own answers and their keys.
var ownErrors = map[error]string{errNoDaemon: "mcp.no_daemon", errNotAnswering: "mcp.not_answering", errSlow: "mcp.slow"}

// pingWait bounds the ping that tells a busy daemon from one that does not
// answer.
var pingWait = 3 * time.Second

// whyFailed tells, after a call failed on a pipe that was there, a busy
// daemon (a ping is answered: errSlow) from one that does not answer.
func (c *conn) whyFailed(ctx context.Context) error {
	cl, err := ipc.Dial(c.addr)
	if err != nil {
		return dialFailed(err)
	}
	defer cl.Close()
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pingWait)
	defer cancel()
	if r, err := cl.Call(pctx, tools.Ping, struct{}{}); err == nil && !r.IsError {
		return errSlow
	}
	return errNotAnswering
}

// dialFailed is the answer for a dial that failed: a pipe that is there but
// takes no connection (ipc.ErrBusy) is a daemon that runs but does not
// answer, as the window says; anything else, no daemon.
func dialFailed(err error) error {
	if errors.Is(err, ipc.ErrBusy) {
		return errNotAnswering
	}
	return errNoDaemon
}

// conn dials the daemon lazily and redials after it restarts.
type conn struct {
	addr string
	mu   sync.Mutex
	c    *ipc.Client
	// client is the AI client's name from MCP initialize; named is the
	// pipe connection it was last given to (mcp.client), so the window can
	// say which client drafted or read. Untrusted text; it decides nothing.
	client  string
	version string // the client's version from MCP initialize (approval in the chat)
	named   *ipc.Client
	// config is the path of config.json, read only for the language of
	// this program's own answers (the daemon words everything else).
	// Empty: English.
	config string
	// w tells the AI app when the card's switch changed (card.go)
	w cardWatch
	// pick opens the system's file dialog for a card's "Choose file"
	// (pick.go; the daemon holds the choices) (nil: the real one; tests set
	// a fake); opts are the folder rules for files (set by newServer).
	pick picker
	opts draft.Options
	// dlg is the open dialog's own pipe connection (pick.go, dialPick), nil
	// while no dialog of this process is shown; guarded by mu
	dlg *ipc.Client
	// opener opens Halyard's window for the setup card's button
	// (setupopen.go; nil: the real one; tests set a fake), og keeps it to
	// one window start per openGap
	opener opener
	og     openGuard
	// cardLast is the card switch as the daemon last gave it, used while the
	// daemon does not answer (card.go, cardOn)
	cardLast *bool
}

// lang is the language set for Halyard, read when an answer needs it, so a
// change in config.json applies without a restart.
func (c *conn) lang() i18n.L {
	if c.config == "" {
		return i18n.New("en")
	}
	return i18n.New(config.LanguageOf(c.config))
}

// setClient takes the AI client's name from the MCP session.
func (c *conn) setClient(req mcp.Request) {
	if req == nil {
		return
	}
	ss, _ := req.GetSession().(*mcp.ServerSession)
	if ss == nil {
		return
	}
	ip := ss.InitializeParams()
	if ip == nil || ip.ClientInfo == nil {
		return
	}
	c.mu.Lock()
	c.client, c.version = ip.ClientInfo.Name, ip.ClientInfo.Version
	c.mu.Unlock()
}

func (c *conn) call(ctx context.Context, method string, in any) (ipc.Response, error) {
	c.mu.Lock()
	if c.c == nil {
		cl, err := ipc.Dial(c.addr)
		if err != nil {
			c.mu.Unlock()
			return ipc.Response{}, dialFailed(err)
		}
		c.c = cl
	}
	cl := c.c
	name, version := "", ""
	if c.client != "" && c.named != cl {
		name, version, c.named = c.client, c.version, cl
	}
	c.mu.Unlock()
	if name != "" {
		// also first on every connection the pipe client redials by itself
		// (the daemon restarted), or drafts made then show no client
		hello := tools.MCPClientIn{Name: name, Version: version}
		_ = cl.SetHello(tools.MCPClient, hello)
		_, _ = cl.Call(ctx, tools.MCPClient, hello)
	}
	resp, err := cl.Call(ctx, method, in)
	if errors.Is(err, ipc.ErrRequestTooLarge) {
		return ipc.Response{}, err // nothing was sent; the connection is fine
	}
	if err != nil {
		c.mu.Lock()
		if c.c == cl {
			c.c.Close()
			c.c = nil
		}
		c.mu.Unlock()
		return ipc.Response{}, c.whyFailed(ctx)
	}
	return resp, nil
}

func def(name string) tools.Def {
	for _, d := range tools.Defs {
		if d.Name == name {
			return d
		}
	}
	panic("unknown tool " + name)
}

func add[In any](s *mcp.Server, c *conn, name string) {
	addAs[In](s, c, name, name)
}

func (c *conn) result(resp ipc.Response, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		msg := err.Error()
		for e, key := range ownErrors {
			if errors.Is(err, e) {
				msg = c.lang().T(key)
			}
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}, nil, nil
	}
	return &mcp.CallToolResult{IsError: resp.IsError, Content: []mcp.Content{&mcp.TextContent{Text: resp.Text}}}, nil, nil
}

// draftCreate is the pipe input of draft.create (same JSON as the daemon's).
type draftCreate struct {
	To       string `json:"to"`
	Text     string `json:"text,omitempty"`
	FileName string `json:"file_name,omitempty"`
	FilePath string `json:"file_path,omitempty"`
	File     []byte `json:"file,omitempty"`
	Replaces string `json:"replaces,omitempty"`
	Reply    string `json:"reply,omitempty"` // "json": the draft id and both texts (for a card)
	// the tags, as the assistant gave them; the daemon checks them
	Tags        []string `json:"tags,omitempty"`
	TagEveryone bool     `json:"tag_everyone,omitempty"`
	// the person wants it later: the AI's suggestion only fills a picker
	SuggestedTime string `json:"suggested_time,omitempty"`
}

// draftMessageIn is the input of wa_draft_message: tools.DraftIn and the id
// of a waiting draft this one replaces (a changed draft is a new one that
// needs its own press on Send; the old one ends).
type draftMessageIn struct {
	tools.DraftIn
	Replaces string `json:"replaces,omitempty" jsonschema:"Id of a waiting draft this one replaces (to change a draft): the old one ends and this one waits for its own press on Send"`
	// ChooseFile: the person chooses the file on the card (pick.go)
	ChooseFile bool `json:"choose_file,omitempty" jsonschema:"true: no file given; the card in the chat lets the person choose the file in their system's file window (only where the chat shows Halyard's card)"`
	// SuggestedTime: the person asked for the message at a later time
	SuggestedTime string `json:"suggested_time,omitempty" jsonschema:"Only when the person wants the message sent at a later time: the day and time they named, as YYYY-MM-DD HH:MM in this computer's time zone (2 minutes to 14 days ahead). It schedules nothing by itself: it fills the time picker of the card and of Halyard's window as a suggestion, and the person presses Send later themselves; where schedule_whatsapp_message is offered, it is the time that tool's question shows. A time that is past or out of range is ignored."`
}

// addDraft registers wa_draft_message. The file is opened here, with the
// user's own rights, under the path rules of internal/draft; only its bytes
// go to the daemon. Nothing is sent: the daemon keeps a draft that the
// person sends with a press on Send, or declines, in a view (the window or
// a chat card). No text or structuredContent here carries the draft's
// one-time value; for a chat that shows the card it is in result _meta only
// (card.go).
func addDraft(s *mcp.Server, c *conn, o draft.Options) {
	d := def(tools.DraftMessage)
	f := false
	ann := &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &f, OpenWorldHint: &f, IdempotentHint: false}
	draftMessage := draftHandler(c, o)
	mcp.AddTool(s, &mcp.Tool{Name: d.Name, Description: d.Description, Annotations: ann, Meta: draftUIMeta()},
		func(ctx context.Context, req *mcp.CallToolRequest, in draftMessageIn) (*mcp.CallToolResult, any, error) {
			res, out, err := draftMessage(ctx, req, in)
			return c.hint(ctx, req, res), out, err
		})
}

// draftHandler is wa_draft_message's work for addDraft.
func draftHandler(c *conn, o draft.Options) func(context.Context, *mcp.CallToolRequest, draftMessageIn) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, in draftMessageIn) (*mcp.CallToolResult, any, error) {
		c.setClient(req)
		fwd := draftCreate{To: in.To, Text: in.Text, Replaces: strings.TrimSpace(in.Replaces), Tags: in.Tags, TagEveryone: in.TagEveryone,
			SuggestedTime: strings.TrimSpace(in.SuggestedTime)}
		file := strings.TrimSpace(in.File)
		if in.ChooseFile {
			l := c.lang()
			if file != "" {
				return c.result(ipc.Response{}, errors.New(l.T("mcp.choose_both")))
			}
			if !c.withCard(ctx, req) {
				return c.result(ipc.Response{}, errors.New(l.T("mcp.choose_no_card")))
			}
			return c.chooseCard(ctx, fwd)
		}
		if file != "" {
			path := file
			if draft.BareName(file) {
				// a name the AI saw (a file attached in the chat): looked up in the allowed folders
				p, msg := c.findFile(ctx, file, o)
				if msg != "" {
					return c.result(ipc.Response{}, errors.New(msg))
				}
				path = p
			}
			name, data, err := draft.ReadForDraft(path, o)
			if err != nil {
				l := c.lang()
				why, ok := draft.Message(l, err)
				if !ok {
					why = err.Error()
				}
				return c.result(ipc.Response{}, errors.New(l.T("mcp.file_refused", why)))
			}
			fwd.FileName, fwd.FilePath, fwd.File = name, path, data
		}
		if c.withCard(ctx, req) {
			return c.cardDraft(ctx, fwd)
		}
		return c.draftWithoutCard(ctx, req, fwd)
	}
}

func addAs[In any](s *mcp.Server, c *conn, name, method string) {
	d := def(name)
	f := false
	ann := &mcp.ToolAnnotations{ReadOnlyHint: d.ReadOnly, DestructiveHint: &f, OpenWorldHint: &f, IdempotentHint: d.Idempotent}
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: d.Description, Annotations: ann},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			res, out, err := c.result(c.call(ctx, method, in))
			return c.hint(ctx, req, res), out, err
		})
}

// registerTools adds every read tool, the two draft tools, the two in-chat
// tools (inchat.go) and the tool that sends without asking (noask.go), the
// last three listed and callable only where offered. The
// cards' app-only tools exist only for a client that shows the card
// (card.go, setup.go).
func registerTools(s *mcp.Server, c *conn, o draft.Options) {
	addStatus(s, c)
	add[tools.OverviewIn](s, c, tools.Overview)
	add[tools.ListIn](s, c, tools.ListChats)
	add[tools.ReadIn](s, c, tools.Read)
	add[tools.SearchIn](s, c, tools.Search)
	add[tools.GetIn](s, c, tools.GetMessage)
	add[tools.ContextIn](s, c, tools.ChatContext)
	add[tools.SummaryIn](s, c, tools.SaveSummary)
	add[tools.MarkIn](s, c, tools.MarkChecked)
	add[tools.OpenMediaIn](s, c, tools.OpenMedia)
	addDraft(s, c, o)
	addAs[tools.DraftStatusIn](s, c, tools.DraftStatus, tools.DraftStatusMethod)
	addInChat(s, c)
	addNoAsk(s, c)
}

func newServer(c *conn, o draft.Options) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "whatsapp", Title: "Halyard", Version: version}, &mcp.ServerOptions{Instructions: tools.Instructions})
	s.AddReceivingMiddleware(c.gate)
	c.opts = o
	registerTools(s, c, o)
	addCard(s, c)
	addSetup(s, c)
	addChooser(s, c)
	c.w.mu.Lock()
	// replacing the tool makes the SDK send notifications/tools/list_changed
	c.w.relist = func() { addDraft(s, c, o) }
	c.w.mu.Unlock()
	return s
}

// cardTest is set only in the card browser test's build of this program
// (`go build -overlay test/card/overlay.json` adds test/card/testdata/
// cardtest.go; test/card/run.mjs), never in a release: it takes files from
// a test folder instead of the person's own, and fakes the file dialog.
var cardTest func(c *conn, o *draft.Options)

// draftOptions: files may come from the user's folders, never from this
// tool's own install or data folder.
func draftOptions(p paths.Paths) draft.Options {
	return draft.Options{Roots: draft.DefaultRoots(), Forbidden: []string{p.Home, p.Data}}
}

func serve(c *conn, o draft.Options) error {
	return newServer(c, o).Run(context.Background(), &mcp.StdioTransport{})
}

func printCall(c *conn, method string, in any) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, err := c.call(ctx, method, in)
	if err != nil {
		return err
	}
	fmt.Println(resp.Text)
	if resp.IsError {
		return errors.New("the daemon reported an error")
	}
	return nil
}
