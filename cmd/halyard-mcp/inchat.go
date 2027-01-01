package main

// Approval in the chat (internal/approval/inchat.go, chatlater.go,
// docs/DESIGN.md): three tools with tools.ApprovalMark, which makes Claude Code ask the person
// before every call with the call's whole input. They are listed and
// callable only when the daemon says they are offered to this connection
// (the switch is on and the client is Claude Code new enough); the daemon
// checks everything again on every call, so this program decides nothing.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// inChatTool reports whether name is one of the in-chat tools.
func inChatTool(name string) bool {
	for _, d := range tools.InChatDefs {
		if d.Name == name {
			return true
		}
	}
	return false
}

// mayApproveInChat reports whether this session's client is the one the
// tools are made for (its name and version from MCP initialize).
func (c *conn) mayApproveInChat() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return tools.ClientMayApproveInChat(c.client, c.version)
}

// inChatOffered asks the daemon whether the in-chat tools are offered to
// this connection now. A daemon that does not answer: no.
func (c *conn) inChatOffered(ctx context.Context) bool {
	if !c.mayApproveInChat() {
		return false
	}
	resp, err := c.call(ctx, tools.InChatGet, struct{}{})
	if err != nil || resp.IsError {
		return false
	}
	var s struct {
		Offered bool `json:"offered"`
	}
	return json.Unmarshal([]byte(resp.Text), &s) == nil && s.Offered
}

// inChatDef is the definition of an in-chat tool.
func inChatDef(name string) tools.InChatDef {
	for _, d := range tools.InChatDefs {
		if d.Name == name {
			return d
		}
	}
	panic("unknown tool " + name)
}

// inChatDefsIn are the three tools with what the person reads in Claude's
// question in the language set for Halyard: the titles and the effect
// sentence (the daemon takes it in that language or in English).
func inChatDefsIn(l i18n.L) (send, allow, later tools.InChatDef) {
	send, allow, later = inChatDef(tools.SendDraft), inChatDef(tools.AllowChats), inChatDef(tools.ScheduleDraft)
	send.Title, allow.Title, later.Title = l.T("inchat.title.send"), l.T("inchat.title.allow"), l.T("inchat.title.schedule")
	allow.Description = strings.Replace(allow.Description, tools.AllowEffect, l.T("inchat.effect"), 1)
	return send, allow, later
}

// addInChat registers the three tools. The gate hides them from every request
// they are not offered to and refuses their calls there.
func addInChat(s *mcp.Server, c *conn) {
	t, f := true, false
	mark := mcp.Meta{tools.ApprovalMark: true}
	send, allow, later := inChatDefsIn(c.lang())
	mcp.AddTool(s, &mcp.Tool{Name: send.Name, Title: send.Title, Description: send.Description, Meta: mark,
		Annotations: &mcp.ToolAnnotations{Title: send.Title, ReadOnlyHint: false, DestructiveHint: &t, OpenWorldHint: &t, IdempotentHint: false}},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.SendDraftIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.InChatSend, map[string]string{"to": in.To, "message": in.Message, "file": in.File})
			if err != nil {
				return c.result(resp, err)
			}
			return c.sendAnswer(ctx, resp), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: allow.Name, Title: allow.Title, Description: allow.Description, Meta: mark,
		Annotations: &mcp.ToolAnnotations{Title: allow.Title, ReadOnlyHint: false, DestructiveHint: &f, OpenWorldHint: &f, IdempotentHint: true}},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.AllowChatsIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.InChatAllow, map[string]any{"names": in.Names, "effect": in.Effect})
			if err != nil {
				return c.result(resp, err)
			}
			return c.allowAnswer(ctx, resp), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: later.Name, Title: later.Title, Description: later.Description, Meta: mark,
		Annotations: &mcp.ToolAnnotations{Title: later.Title, ReadOnlyHint: false, DestructiveHint: &t, OpenWorldHint: &t, IdempotentHint: false}},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.ScheduleDraftIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.InChatSchedule, map[string]string{"to": in.To, "message": in.Message, "goes_out": in.GoesOut})
			if err != nil {
				return c.result(resp, err)
			}
			return c.scheduleAnswer(ctx, resp), nil, nil
		})
}

func textResult(isErr bool, s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: isErr, Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// dataBlock puts lines that hold names other people chose between the
// answers' data markers, with a new random id.
func dataBlock(lines ...string) string {
	var id [6]byte
	_, _ = rand.Read(id[:])
	tag := hex.EncodeToString(id[:])
	return "<wa-data id=\"" + tag + "\">\n" + strings.Join(lines, "\n") + "\n</wa-data id=\"" + tag + "\">"
}

// sendOut is the daemon's answer to inchat.send.
type sendOut struct {
	Outcome *struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
		Way    string `json:"way"` // a message sent later: "whatsapp" or "clock"
	} `json:"outcome"`
	Error string `json:"error"`
	Why   string `json:"why"`
	Right *struct {
		To      string `json:"to"`
		File    string `json:"file"`
		GoesOut string `json:"goes_out"`
	} `json:"right"`
	Message *string `json:"message"`
	Draft   string  `json:"draft"`
}

// sendAnswer words the daemon's answer to send_whatsapp_message for the AI. The
// daemon found the draft by what the question showed, and names it; the
// answer names it only where the AI needs the id again (to replace it).
func (c *conn) sendAnswer(ctx context.Context, resp ipc.Response) *mcp.CallToolResult {
	l := c.lang()
	var a sendOut
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil {
		return textResult(true, resp.Text)
	}
	id := a.Draft
	switch {
	case a.Outcome != nil && a.Outcome.State == "sent":
		// no draft id after a send: the person can unfold the answer, and the
		// id tells them nothing (wa_draft_message's answer keeps it)
		return textResult(false, l.T("inchat.sent"))
	case a.Outcome != nil:
		return textResult(true, l.T("inchat.not_sent", a.Outcome.Detail))
	case a.Why == "later" && a.Right != nil && a.Right.GoesOut != "" && a.Message != nil: // approval.WhyLater
		// the person wants it later: schedule_whatsapp_message with its lines
		return textResult(true, l.T("inchat.later.use_tool")+"\n"+dataBlock("to: "+a.Right.To, "message: "+*a.Message, "goes_out: "+a.Right.GoesOut))
	case a.Right != nil && a.Message != nil:
		lines := []string{"to: " + a.Right.To, "message: " + *a.Message}
		if a.Right.File != "" {
			lines = append(lines, "file: "+a.Right.File)
		}
		return textResult(true, l.T("inchat.differs", id)+"\n"+dataBlock(lines...))
	case a.Why == "before_switch": // approval.WhyBeforeSwitch
		// it can be approved in the chat once made again: no window
		return textResult(true, l.T("inchat.before_switch", id, id))
	case a.Why != "":
		return textResult(true, l.T("inchat.window."+a.Why)+" "+c.windowLine(ctx, id))
	}
	return textResult(true, a.Error)
}

// scheduleOut is the daemon's answer to inchat.schedule.
type scheduleOut struct {
	sendOut
	To      string `json:"to"`
	GoesOut string `json:"goes_out"`
}

// scheduleAnswer words the daemon's answer to schedule_whatsapp_message for
// the AI: after the press, what was scheduled for when (the to line holds
// names other people chose: between the data markers), what the computer
// needs then, and that the person changes or cancels it in Halyard's window.
func (c *conn) scheduleAnswer(ctx context.Context, resp ipc.Response) *mcp.CallToolResult {
	l := c.lang()
	var a scheduleOut
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil {
		return textResult(true, resp.Text)
	}
	id := a.Draft
	switch {
	case a.Outcome != nil && a.Outcome.State == "scheduled" && a.Outcome.Way == "whatsapp":
		// handed to WhatsApp's own scheduling: the computer can be off then
		return textResult(false, l.T("chatlater.scheduled_whatsapp", a.GoesOut)+"\n"+dataBlock("to: "+a.To, "goes_out: "+a.GoesOut)+"\n"+l.T("chatlater.scheduled_tail_whatsapp"))
	case a.Outcome != nil && a.Outcome.State == "scheduled":
		return textResult(false, l.T("chatlater.scheduled", a.GoesOut)+"\n"+dataBlock("to: "+a.To, "goes_out: "+a.GoesOut)+"\n"+l.T("chatlater.scheduled_tail"))
	case a.Outcome != nil && a.Error != "":
		// WhatsApp did not clearly take it: a whole sentence in the
		// person's language (approval.Manager.handOverErr)
		return textResult(true, a.Error)
	case a.Outcome != nil:
		return textResult(true, l.T("chatlater.not_scheduled", a.Outcome.Detail))
	case a.Right != nil && a.Message != nil:
		return textResult(true, l.T("chatlater.differs", id)+"\n"+dataBlock("to: "+a.Right.To, "message: "+*a.Message, "goes_out: "+a.Right.GoesOut))
	case a.Why == "before_switch": // approval.WhyBeforeSwitch
		return textResult(true, l.T("chatlater.before_switch", id, id))
	case a.Why == "no_time": // approval.LaterNoTime: the AI can give a time again
		return textResult(true, l.T("chatlater.window.no_time", id))
	case a.Why != "":
		return textResult(true, l.T(laterWindowKey(a.Why))+" "+c.windowLine(ctx, id))
	}
	return textResult(true, a.Error)
}

// laterWindowKey is the sentence for a draft the person wants later that
// waits in Halyard's window for why (approval.Why*, approval.Later*): it
// names Send later, not Send.
func laterWindowKey(why string) string {
	switch why {
	case "clock_change", "file", "edited", "text", "tag_everyone", "name", "not_readable", "no_number":
		return "chatlater.window." + why
	}
	return "inchat.window." + why
}

// windowLine opens Halyard's window at the draft and says whether it opened.
func (c *conn) windowLine(ctx context.Context, id string) string {
	l := c.lang()
	if openDraft(ctx, id) {
		return l.T("inchat.opened")
	}
	return l.T("inchat.waits")
}

// allowOut is the daemon's answer to inchat.allow.
type allowOut struct {
	Entries []struct {
		Entry string `json:"entry"`
		State string `json:"state"`
		Line  string `json:"line"`
	} `json:"entries"`
	Paused bool   `json:"paused"`
	Error  string `json:"error"`
}

// allowAnswer words the daemon's answer to read_these_whatsapp_chats for the AI: the
// lines (names other people may have chosen) between the data markers.
func (c *conn) allowAnswer(ctx context.Context, resp ipc.Response) *mcp.CallToolResult {
	l := c.lang()
	var a allowOut
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil {
		return textResult(true, resp.Text)
	}
	if a.Error != "" {
		return textResult(true, a.Error)
	}
	var lines []string
	granted, unclear := 0, 0
	for _, e := range a.Entries {
		switch e.State {
		case "allowed":
			granted++
			lines = append(lines, l.T("inchat.allow.allowed", e.Line))
		case "readable":
			lines = append(lines, l.T("inchat.allow.readable", e.Line))
		case "call_with_line":
			lines = append(lines, l.T("inchat.allow.line", e.Entry, e.Line))
		default:
			unclear++
			lines = append(lines, l.T("inchat.allow.unclear", e.Entry))
		}
	}
	head := l.T("inchat.allow.head")
	if a.Paused && granted > 0 {
		head += " " + l.T("inchat.allow.paused")
	}
	tail := ""
	if unclear > 0 {
		tail = "\n" + l.T("inchat.allow.unclear_tail") + " " + c.chatsLine(ctx)
	}
	return textResult(granted == 0 && unclear > 0, head+"\n"+dataBlock(lines...)+tail)
}

// chatsLine opens Halyard's window at the Chats page and says so.
func (c *conn) chatsLine(_ context.Context) string {
	l := c.lang()
	if c.open("chats") == "opened" {
		return l.T("inchat.chats_opened")
	}
	return l.T("inchat.chats_open")
}
