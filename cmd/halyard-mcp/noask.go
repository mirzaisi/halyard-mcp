package main

// Sending without asking (internal/approval/noask.go, docs/DESIGN.md): one
// tool without tools.ApprovalMark, so Claude Code asks nothing before a call.
// Claude Code asks before every call of a tool with the mark, and the mark is
// fixed per tool, so this is a second tool next to send_whatsapp_message.
// It is listed and callable only when the daemon says it is offered to this
// connection (the person switched it on in the window and the client is
// Claude Code new enough); the daemon checks everything again on every call,
// so this program decides nothing. Nothing here can switch it on or off.

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// noAskOffered asks the daemon whether send_whatsapp_message_without_asking
// is offered to this connection now. A daemon that does not answer: no.
func (c *conn) noAskOffered(ctx context.Context) bool {
	if !c.mayApproveInChat() {
		return false
	}
	resp, err := c.call(ctx, tools.NoAskGet, struct{}{})
	if err != nil || resp.IsError {
		return false
	}
	var s struct {
		Offered bool `json:"offered"`
	}
	return json.Unmarshal([]byte(resp.Text), &s) == nil && s.Offered
}

// addNoAsk registers the tool. The gate hides it from every request it is
// not offered to and refuses its calls there.
func addNoAsk(s *mcp.Server, c *conn) {
	t := true
	d := tools.NoAskDef
	title := c.lang().T("noask.title")
	mcp.AddTool(s, &mcp.Tool{Name: d.Name, Title: title, Description: d.Description,
		Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: false, DestructiveHint: &t, OpenWorldHint: &t, IdempotentHint: false}},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.SendNoAskIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.NoAskSend, map[string]string{"to": in.To, "message": in.Message})
			if err != nil {
				return c.result(resp, err)
			}
			return c.noAskAnswer(resp), nil, nil
		})
}

// noAskOut is the daemon's answer to noask.send.
type noAskOut struct {
	Outcome *struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"outcome"`
	Error   string `json:"error"`
	To      string `json:"to"`
	Message string `json:"message"`
}

// noAskAnswer words the daemon's answer for the AI: after a send, to whom and
// what was sent (between the data markers: the to line holds names other
// people chose), and no draft id.
func (c *conn) noAskAnswer(resp ipc.Response) *mcp.CallToolResult {
	l := c.lang()
	var a noAskOut
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil {
		return textResult(true, resp.Text)
	}
	switch {
	case a.Outcome != nil && a.Outcome.State == "sent":
		return textResult(false, l.T("noask.sent")+"\n"+dataBlock("to: "+a.To, "message: "+a.Message))
	case a.Outcome != nil:
		return textResult(true, l.T("noask.not_sent", a.Outcome.Detail))
	}
	return textResult(true, a.Error)
}
