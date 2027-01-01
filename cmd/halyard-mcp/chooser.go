package main

// Choosing readable chats on a card (docs/DESIGN.md "Choosing chats on a
// card"). In an AI app that shows Halyard's cards the person ticks the chats
// the AI may read without Halyard's window: on the setup card's step 3, on
// the card wa_choose_chats shows (the setup card's second face), and on the
// Send card when wa_draft_message named a chat that is not readable.
//
// The model never sees the list, a name, a number, an id or a hash of it:
//   - wa_choose_chats's answer is one fixed paragraph, whatever chats exist;
//     the AI's suggest goes only to the card, in result _meta.
//   - The list comes only from the app-only tool halyard_chats_list, in
//     result _meta (card.ChatsMetaKey), with the daemon's one-time value;
//     its text and structuredContent hold an outcome code only.
//   - halyard_chats_allow, the press, answers with a code and the number.
// The card's tools are app-only and listed only for a client that announced
// MCP Apps while the card is on (the gate, card.go); the daemon checks
// everything again (internal/approval/cardchats.go).

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/tools"
)

// chatsListIn is halyard_chats_list's input (sent by the card, never by the model).
type chatsListIn struct {
	Query string   `json:"query,omitempty" jsonschema:"the card's search"`
	Keep  []string `json:"keep,omitempty" jsonschema:"ids of the chats the card has ticked"`
}

// chatsShown is a chosen chat as the card's second step showed it.
type chatsShown struct {
	JID    string `json:"jid" jsonschema:"chat id"`
	Name   string `json:"name" jsonschema:"the name the card showed"`
	Number string `json:"number" jsonschema:"the number the card showed"`
}

// chatsAllowIn is halyard_chats_allow's input.
type chatsAllowIn struct {
	Token  string       `json:"token" jsonschema:"the card's one-time value for the list it showed"`
	Hash   string       `json:"hash" jsonschema:"the hash of the list the card showed"`
	Chosen []chatsShown `json:"chosen" jsonschema:"the chosen chats as the card showed them"`
}

// chatsOut is what the chooser's tools say outside _meta: codes and a count.
type chatsOut struct {
	Outcome string `json:"outcome"`
	Count   int    `json:"count,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
}

// chooseUIMeta links wa_choose_chats to the setup card's page (its second face).
func chooseUIMeta() mcp.Meta { return setupUIMeta() }

// chooserMeta is the card's data for showing the chooser: the face, the AI's
// suggestion (only the search box shows it) and the texts.
func (c *conn) chooserMeta(suggest string) map[string]any {
	l := c.lang()
	return map[string]any{"face": "chats", "suggest": suggest, "texts": card.SetupTexts(l), "chats_texts": card.ChatsTexts(l)}
}

// addChooser registers wa_choose_chats and the chooser's app-only tools.
func addChooser(s *mcp.Server, c *conn) {
	no := false
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no, IdempotentHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: tools.ChooseChats, Title: "Choose chats on a card", Description: tools.ChooseChatsDescription, Annotations: ro, Meta: chooseUIMeta()},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.ChooseChatsIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			// the gate lists and passes it only where the card is on
			res := textResult(false, c.lang().T("mcp.choose_chats"))
			res.Meta = mcp.Meta{card.SetupMetaKey: c.chooserMeta(strings.TrimSpace(in.Suggest))}
			return res, nil, nil
		})
	appMeta := mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolChatsList, Title: "Chats to choose from (card)", Meta: appMeta, Annotations: ro,
		Description: "Called only by Halyard's card to show the person their chats. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in chatsListIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.CardChats, in)
			var m map[string]any
			out := chatsOut{Outcome: "no_answer"}
			if err == nil && !resp.IsError && json.Unmarshal([]byte(resp.Text), &m) == nil {
				out.Outcome, _ = m["outcome"].(string)
			}
			res := &mcp.CallToolResult{IsError: out.Outcome != "list", Content: []mcp.Content{&mcp.TextContent{Text: out.Outcome}}, StructuredContent: out}
			if out.Outcome == "list" {
				// Only here: in result _meta, which MCP Apps hosts do not give the model.
				delete(m, "outcome")
				res.Meta = mcp.Meta{card.ChatsMetaKey: m}
			}
			return res, nil, nil
		})
	ann := &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &no, OpenWorldHint: &no}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolChatsAllow, Title: "Allow reading (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person presses Allow. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in chatsAllowIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.CardAllow, in)
			out := chatsOut{Outcome: "no_answer"}
			if err == nil && (resp.IsError || json.Unmarshal([]byte(resp.Text), &out) != nil || out.Outcome == "") {
				out = chatsOut{Outcome: "failed"}
			}
			return &mcp.CallToolResult{IsError: out.Outcome != "allowed", Content: []mcp.Content{&mcp.TextContent{Text: out.Outcome}}, StructuredContent: out}, nil, nil
		})
}

// notShownCard answers a draft to a chat that is not readable in a chat
// with cards: the Send card shows the chooser, the AI's name only in its
// search box. The text is the same whether the chat exists or not.
func (c *conn) notShownCard(name string) (*mcp.CallToolResult, any, error) {
	l := c.lang()
	res := textResult(false, l.T("draft.not_shown.card", name))
	res.Meta = mcp.Meta{card.MetaKey: map[string]any{"chats": map[string]any{"suggest": name}, "texts": card.Texts(l), "chats_texts": card.ChatsTexts(l)}}
	return res, nil, nil
}

// notReadable reports an answer that says a named chat is not among the
// chats Halyard may show (chats.no_match_q, the same for a chat that does
// not exist).
func notReadable(text string, l interface{ T(string, ...any) string }) bool {
	full := l.T("chats.no_match_q", "\x00")
	q := `"\x00"`
	i := strings.Index(full, q)
	if i < 0 {
		return false
	}
	head, tail := full[:i], full[i+len(q):]
	if len(tail) < len(head) {
		tail = head
	}
	return len(tail) > 20 && strings.Contains(text, tail)
}
