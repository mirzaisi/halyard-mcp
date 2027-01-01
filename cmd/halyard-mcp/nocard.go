package main

// wa_draft_message for a client that shows no card: Claude Code (also in
// Claude projects, noCardClients), a client that did not announce MCP Apps,
// or one whose card is switched off. Where approval in the chat is offered,
// the answer gives the exact lines for send_whatsapp_message; otherwise, and for a
// draft that cannot be shown safely in a question, the draft waits in
// Halyard's window, which is opened at it (openDraft). Where sending without
// asking is offered too, a text draft's answer names that tool first. A
// draft the person wants later gets schedule_whatsapp_message's three lines
// (to, message, goes_out) where the question can show its moment.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// chatLines is the daemon's lines for Claude's question (approval.ChatLines).
type chatLines struct {
	To      string `json:"to"`
	File    string `json:"file"`
	Why     string `json:"why"`
	Message string `json:"message"`
	// wanted later: the moment for schedule_whatsapp_message's question, or
	// why there is none
	GoesOut string `json:"goes_out"`
	Later   string `json:"later"`
}

// draftWithoutCard makes the draft and words the answer for a client
// without a card.
func (c *conn) draftWithoutCard(ctx context.Context, req *mcp.CallToolRequest, fwd draftCreate) (*mcp.CallToolResult, any, error) {
	fwd.Reply = "json"
	resp, err := c.call(ctx, tools.DraftCreate, fwd)
	if err != nil || resp.IsError {
		return c.result(c.tooMany(resp), err)
	}
	if name, ok := notShownName(resp); ok {
		return c.notShown(ctx, name)
	}
	var d struct {
		draftReply
		Chat  *chatLines `json:"chat"`
		Later bool       `json:"later"` // the person wants it sent later
	}
	if json.Unmarshal([]byte(resp.Text), &d) != nil || d.ID == "" {
		return c.result(ipc.Response{}, errors.New("unexpected answer from halyard-daemon"))
	}
	l := c.lang()
	offered := d.Chat != nil && c.inChatOffered(ctx)
	if offered && d.Chat.Why == "" {
		// approved in Claude's question (meant for the person): the exact lines
		lines := []string{"to: " + d.Chat.To}
		if d.Chat.Message != "" {
			lines = append(lines, "message: "+d.Chat.Message)
		}
		if d.Chat.File != "" {
			lines = append(lines, "file: "+d.Chat.File)
		}
		head, tail := l.T("inchat.draft", d.ID), l.T("inchat.draft_tail")
		if d.Chat.File == "" && c.noAskOffered(ctx) {
			// a text draft, and the person switched on sending without asking
			head, tail = l.T("noask.draft", d.ID), l.T("noask.draft_tail")
		}
		return textResult(false, head+"\n"+dataBlock(lines...)+"\n"+tail), nil, nil
	}
	if offered && d.Chat.Why == "later" && d.Chat.GoesOut != "" { // approval.WhyLater
		// wanted later, with a moment Claude's question can show: scheduled
		// with one press in that question (schedule_whatsapp_message)
		lines := []string{"to: " + d.Chat.To}
		if d.Chat.Message != "" {
			lines = append(lines, "message: "+d.Chat.Message)
		}
		lines = append(lines, "goes_out: "+d.Chat.GoesOut)
		return textResult(false, l.T("chatlater.draft", d.ID)+"\n"+dataBlock(lines...)+"\n"+l.T("chatlater.draft_tail")), nil, nil
	}
	text := d.Text + "\n" + c.windowLine(ctx, d.ID) + " " + l.T("inchat.no_paste")
	switch {
	case offered && d.Chat.Why == "later" && d.Chat.Later == "no_time": // approval.LaterNoTime
		// wanted later with no usable moment: the AI may give one again
		text += " " + l.T("chatlater.window.no_time", d.ID)
	case offered && d.Chat.Why == "later" && d.Chat.Later != "":
		// wanted later, but the question cannot show the moment: the window
		text += " " + l.T("chatlater.window."+d.Chat.Later)
	case offered && d.Later:
		// wanted later, and it cannot be shown in the question: the window,
		// where the person presses Send later
		text += " " + l.T(laterWindowKey(d.Chat.Why))
	case offered:
		text += " " + l.T("inchat.window."+d.Chat.Why)
	case c.mayApproveInChat():
		// Claude Code with the switch off: say that it exists
		text += " " + l.T("inchat.switch")
	}
	return textResult(false, text), nil, nil
}

// tooMany opens Halyard's window at the Approvals page when a draft was
// refused because too many wait (drafts declined in Claude's question still
// wait: a Deny never reaches Halyard), and says so in the answer.
func (c *conn) tooMany(resp ipc.Response) ipc.Response {
	l := c.lang()
	if !resp.IsError || !strings.HasPrefix(resp.Text, l.T("draft.err.too_many", tools.MaxPendingDrafts)) {
		return resp
	}
	if drafts.raise(func() bool { return c.open("approvals") == "opened" }) {
		resp.Text += ". " + l.T("draft.too_many_opened")
	}
	return resp
}

// notShownName is the name of a draft's chat that is not among the chats
// Halyard may show ("" for any other answer): the daemon made no draft.
func notShownName(resp ipc.Response) (string, bool) {
	if resp.IsError {
		return "", false
	}
	var r struct {
		NotShown bool   `json:"not_shown"`
		Name     string `json:"name"`
	}
	if json.Unmarshal([]byte(resp.Text), &r) != nil || !r.NotShown {
		return "", false
	}
	return r.Name, true
}

// notShown answers a draft to a chat named that is not among the chats
// Halyard may show, with one sentence that is the same whether the chat
// exists or not. Where the in-chat tools are offered, the AI asks the person
// with read_these_whatsapp_chats now and drafts again; elsewhere Halyard's window comes
// up at its Chats page (the setting and the 30 seconds of drafts, without
// the keyboard).
func (c *conn) notShown(ctx context.Context, name string) (*mcp.CallToolResult, any, error) {
	l := c.lang()
	switch {
	case c.inChatOffered(ctx):
		return textResult(true, l.T("draft.not_shown.allow", name)), nil, nil
	case drafts.raise(func() bool { return c.openQuiet("chats") == "opened" }):
		return textResult(true, l.T("draft.not_shown.opened", name)), nil, nil
	}
	return textResult(true, l.T("draft.not_shown.window", name)), nil, nil
}
