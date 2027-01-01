package main

// The Send card (internal/card, docs/DESIGN.md "Approval"). For a client that
// announced MCP Apps, wa_draft_message links the card page, and its result
// carries the card's data in _meta, the one-time value included; the card's
// Send and Not now call app-only tools that this program forwards to the
// daemon as presses with place "card". The daemon checks every press.
//
// Three rules keep the one-time value away from the model:
//  1. The card's tools exist only for a request whose client announced the
//     extension and while the card is switched on. For any other client
//     they are not listed and a call is refused as an unknown tool.
//  2. The value travels only in the draft result's _meta, never in its
//     text or structuredContent (which hosts give the model), and never in
//     a log or an error of this program.
//  3. For MCP Apps clients the card's tools are app-only (visibility
//     ["app"]): the spec says hosts must keep them from the model. A host
//     that broke both 2 and 3 could let a model press; that trust stays
//     with the host (docs/THREAT_MODEL.md).

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// announcesUI reports whether this request's client announced MCP Apps with
// the card's MIME type. For protocol 2026-07-28 the SDK reads the request's
// own _meta; for older versions, the session's initialize capabilities.
func announcesUI(caps *mcp.ClientCapabilities) bool {
	if caps == nil || caps.Extensions == nil {
		return false
	}
	v, ok := caps.Extensions[card.Extension]
	if !ok {
		return false
	}
	settings, _ := v.(map[string]any)
	types, _ := settings["mimeTypes"].([]any)
	for _, t := range types {
		if s, _ := t.(string); s == card.MIME {
			return true
		}
	}
	return false
}

func requestCaps(req mcp.Request) *mcp.ClientCapabilities {
	switch r := req.(type) {
	case *mcp.ListToolsRequest:
		return r.ClientCapabilities()
	case *mcp.CallToolRequest:
		return r.ClientCapabilities()
	}
	return nil
}

// cardOn asks the daemon whether the card is on for this program's AI
// client (the daemon knows its name: c.call names it on every connection).
// When the daemon does not answer (it is not running yet, or restarts), it
// is what the daemon said last, or before that the default for the client
// (card.DefaultFor), so the setup card can say that Halyard is not running.
// A draft needs the daemon anyway, and the daemon refuses every press while
// the card is off. A daemon that answers with an error: no card.
func (c *conn) cardOn(ctx context.Context) bool {
	resp, err := c.call(ctx, tools.CardGet, struct{}{})
	// a daemon still opening its store cannot say yet: as when it is down
	if err != nil || resp.IsError && c.starting(ctx) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.cardLast != nil {
			return *c.cardLast
		}
		return card.DefaultFor(c.client)
	}
	var s struct {
		On bool `json:"on"`
	}
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &s) != nil {
		return false
	}
	c.mu.Lock()
	c.cardLast = &s.On
	c.mu.Unlock()
	return s.On
}

// noCardClients are AI clients that announce MCP Apps but where no card was
// seen working: Claude Code, also in Claude projects (tried 28 Dec: the card
// was offered and never shown; a card there cannot press). They never get
// the draft card or the setup card, whatever the switch says; part a and b
// of approval in the chat apply there. One line to open it again later.
var noCardClients = []string{tools.InChatClient}

// showsCard reports whether req's client may be shown a card at all: it
// announced MCP Apps and is not one of noCardClients.
func (c *conn) showsCard(req mcp.Request) bool {
	if !announcesUI(requestCaps(req)) {
		return false
	}
	c.mu.Lock()
	name := c.client
	c.mu.Unlock()
	return !slices.Contains(noCardClients, name)
}

// withCard reports whether req may get a card: its client can show one and
// the card is on.
func (c *conn) withCard(ctx context.Context, req mcp.Request) bool {
	return c.showsCard(req) && c.cardOn(ctx)
}

// gate hides the cards' tools, and the draft tool's link to the card page
// and wa_status's to the setup card, from requests that may not get a card;
// wa_status's link also while Halyard is ready (no setup card then). It refuses calls to them from a
// client that did not announce MCP Apps. A card already shown in an MCP
// Apps client while the card was switched off reaches the daemon, which
// refuses it, so the card can say that it is switched off.
func (c *conn) gate(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		// the daemon decides per AI client whether the card is on (card.Checked)
		c.setClient(req)
		switch method {
		case "initialize", "server/discover":
			// a copy that does not offer the in-chat tools points the AI at
			// the one that does, where a session has both (the Claude app's
			// copy of "halyard" next to Claude Code's "halyard-code"); the
			// older handshake and the newer one both carry the instructions
			res, err := next(ctx, method, req)
			if err != nil {
				return res, err
			}
			c.setClient(req)
			if c.inChatOffered(ctx) {
				return res, nil
			}
			switch r := res.(type) {
			case *mcp.InitializeResult:
				if r != nil {
					out := *r
					out.Instructions += tools.InstructionsElsewhere
					return &out, nil
				}
			case *mcp.DiscoverResult:
				if r != nil {
					out := *r
					out.Instructions += tools.InstructionsElsewhere
					return &out, nil
				}
			}
			return res, nil
		case "tools/call":
			if r, ok := req.(*mcp.CallToolRequest); ok {
				if card.AppOnly(r.Params.Name) && !c.showsCard(req) || inChatTool(r.Params.Name) && !c.inChatOffered(ctx) ||
					r.Params.Name == tools.SendNoAsk && !c.noAskOffered(ctx) ||
					r.Params.Name == tools.ChooseChats && !c.withCard(ctx, req) {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown tool %q", r.Params.Name)}
				}
			}
		case "tools/list":
			res, err := next(ctx, method, req)
			if err != nil {
				return res, err
			}
			ui := c.showsCard(req)
			on := ui && c.cardOn(ctx)
			ready := on && c.setup(ctx).Ready
			if ui {
				// from now on, a change of the switch or of the setup tells this client
				c.listedCard(on, ready, req.GetSession())
			}
			chat := c.inChatOffered(ctx)
			noask := c.noAskOffered(ctx)
			if c.mayApproveInChat() {
				// and a change of the in-chat switch, or of sending without
				// asking, tells it too
				c.listedChat(chat, noask, req.GetSession())
			}
			lr, ok := res.(*mcp.ListToolsResult)
			if !ok {
				return res, err
			}
			out := *lr
			out.Tools = nil
			for _, t := range lr.Tools {
				if !on && (card.AppOnly(t.Name) || t.Name == tools.ChooseChats) || !chat && inChatTool(t.Name) || !noask && t.Name == tools.SendNoAsk {
					continue
				}
				// no card for this client: no link to the pages; ready: no setup card
				if (!on && t.Name == tools.DraftMessage) || (t.Name == tools.Status && !(on && !ready)) {
					cp := *t
					cp.Meta = nil
					t = &cp
				}
				if chat && t.Name == tools.DraftMessage {
					cp := *t
					cp.Description += tools.DraftMessageInChat
					t = &cp
				}
				if noask && t.Name == tools.DraftMessage {
					cp := *t
					cp.Description += tools.DraftMessageNoAsk
					t = &cp
				}
				out.Tools = append(out.Tools, t)
			}
			return &out, nil
		}
		return next(ctx, method, req)
	}
}

// ---------- telling the AI app that the switch changed ----------
//
// An AI app reads the tool list when it starts, and a switch in Halyard's
// window changes what that list should hold for it: wa_draft_message's link
// to the card page and the card's own tools; so does the setup: wa_status
// links the setup card only while Halyard is not ready. So once an app that
// can show the card has listed the tools, halyard-mcp asks the daemon every
// cardPoll whether the card is on for it (and, while it is, whether Halyard
// is ready), and when that differs from what the app's last list got, it
// sends notifications/tools/list_changed. A host that honours it shows no
// setup card for wa_status once Halyard is ready; one that does not shows
// the card's compact "Ready" line. An app that
// honours it lists the tools again and shows the card without being
// reopened; one that does not shows it after it is opened again.
//
// The go-sdk sends that notification to every session, on either protocol,
// when a tool is added or replaced (Server.AddTool); ServerSession's
// NotifyToolListChanged reaches only sessions on protocol 2026-07-28 that
// listen for it. So the change replaces wa_draft_message with itself, the
// one tool whose listed form depends on the switch (cardWatch.relist).

// cardPoll is how often halyard-mcp asks the daemon whether the card is on,
// once an app that can show it has listed the tools. Tests lower it.
var cardPoll = 3 * time.Second

// cardWatch is what the watch needs (one per halyard-mcp: one AI app).
type cardWatch struct {
	mu      sync.Mutex
	listed  *bool  // whether the card was on in the app's last tools/list; nil: no such list yet
	chat    *bool  // whether the in-chat tools were in it (Claude Code only); nil: not watched
	noask   bool   // with chat: whether send_whatsapp_message_without_asking was in it
	ready   bool   // whether Halyard was ready then (no setup card linked)
	started bool   // the watch runs
	relist  func() // makes the server send notifications/tools/list_changed
}

// listedCard notes what an app that can show the card got in tools/list,
// and starts the watch for the session's life the first time.
func (c *conn) listedCard(on, ready bool, s mcp.Session) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	c.w.listed, c.w.ready = &on, ready
	c.startWatchLocked(s)
}

// listedChat notes whether the in-chat tools and the tool that sends without
// asking were in the app's tools/list, and starts the watch the first time.
func (c *conn) listedChat(offered, noask bool, s mcp.Session) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	c.w.chat, c.w.noask = &offered, noask
	c.startWatchLocked(s)
}

// startWatchLocked starts the watch for the session's life (c.w.mu held).
func (c *conn) startWatchLocked(s mcp.Session) {
	ss, _ := s.(*mcp.ServerSession)
	if c.w.started || ss == nil {
		return
	}
	c.w.started = true
	done := make(chan struct{})
	go func() { _ = ss.Wait(); close(done) }()
	go c.watchCard(done)
}

// watchCard asks the daemon every cardPoll until done and tells the app
// when the card's state differs from its last list (once per change).
func (c *conn) watchCard(done <-chan struct{}) {
	t := time.NewTicker(cardPoll)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c.w.mu.Lock()
		card, chat := c.w.listed != nil, c.w.chat != nil
		c.w.mu.Unlock()
		on, ready, offered, noask := false, false, false, false
		if card {
			on = c.cardOn(ctx)
			ready = on && c.setup(ctx).Ready
		}
		if chat {
			offered = c.inChatOffered(ctx)
			noask = c.noAskOffered(ctx)
		}
		cancel()
		c.w.mu.Lock()
		changed := c.w.listed != nil && (*c.w.listed != on || (on && c.w.ready != ready))
		if changed {
			c.w.listed, c.w.ready = &on, ready
		}
		if c.w.chat != nil && (*c.w.chat != offered || c.w.noask != noask) {
			c.w.chat, c.w.noask, changed = &offered, noask, true
		}
		relist := c.w.relist
		c.w.mu.Unlock()
		if changed && relist != nil {
			relist()
		}
	}
}

// draftUIMeta links wa_draft_message to the card page (both spellings the
// MCP Apps specification names).
func draftUIMeta() mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"resourceUri": card.URI}, "ui/resourceUri": card.URI}
}

// draftReply is draft.create's answer with reply "json".
type draftReply struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	CardText string `json:"card_text"`
}

// view is what action.open gives a view (the fields the card shows).
type view struct {
	ID              string `json:"id"`
	Hash            string `json:"hash"`
	Token           string `json:"token"`
	Expires         int64  `json:"expires"`
	Revision        int    `json:"revision"`
	Replaces        string `json:"replaces"`
	Recipient       string `json:"recipient"`
	Name            string `json:"name"`
	NameSource      string `json:"name_source"`
	ChatType        string `json:"chat_type"`
	Readable        *bool  `json:"readable"`
	RecipientNumber string `json:"recipient_number"`
	FirstSend       bool   `json:"first_send"`
	MarkReadCount   int    `json:"mark_read_count"`
	Text            string `json:"text"`
	HasHidden       bool   `json:"has_hidden_characters"`
	ManyJoiners     bool   `json:"many_joiners"`
	FileName        string `json:"file_name"`
	FileMIME        string `json:"file_mime"`
	FileSize        int64  `json:"file_size"`
	FileSHA256      string `json:"file_sha256"`
	Own             bool   `json:"own"` // the account's own chat (messages to yourself)
	// tags and audio (approval.View)
	Mentions     []viewMention `json:"mentions"`
	MentionAll   bool          `json:"mention_all"`
	GroupMembers int           `json:"group_members"`
	PlainAt      []string      `json:"plain_at"`
	AudioSeconds int           `json:"audio_seconds"`
	Voice        bool          `json:"voice"`
	// the person's own changes (approval.View)
	ShownText       string        `json:"shown_text"`
	Editable        bool          `json:"editable"`
	EditedBy        string        `json:"edited_by"`
	Edited          bool          `json:"edited"`
	AIRevision      int           `json:"ai_revision"`
	DroppedMentions []viewMention `json:"dropped_mentions"`
	DroppedAll      bool          `json:"dropped_all"`
	// the person wants it later, and the AI's suggested moment (only fills
	// the card's picker, named as the AI's suggestion; later.go)
	Later   bool        `json:"later"`
	Suggest *resolvedAt `json:"suggest"`
}

type viewMention struct {
	JID        string `json:"jid"`
	At         string `json:"at"`
	Name       string `json:"name"`
	NameSource string `json:"name_source"`
	Number     string `json:"number"`
}

// cardDraft makes the draft and, when it can be opened for a card, the
// result that carries the card's data in _meta. Without a card (the open
// failed, or the card was switched off meanwhile) the assistant is told that
// the draft waits in Halyard's window.
func (c *conn) cardDraft(ctx context.Context, fwd draftCreate) (*mcp.CallToolResult, any, error) {
	fwd.Reply = "json"
	resp, err := c.call(ctx, tools.DraftCreate, fwd)
	if err != nil || resp.IsError {
		return c.result(c.tooMany(resp), err)
	}
	if name, ok := notShownName(resp); ok {
		// the Send card shows the chooser instead (chooser.go)
		return c.notShownCard(name)
	}
	var d draftReply
	if json.Unmarshal([]byte(resp.Text), &d) != nil || d.ID == "" {
		return c.result(ipc.Response{}, errors.New("unexpected answer from halyard-daemon"))
	}
	texts := card.Texts(c.lang())
	text := func(s string) []mcp.Content { return []mcp.Content{&mcp.TextContent{Text: s}} }
	or, err := c.call(ctx, tools.ActionOpen, map[string]string{"id": d.ID, "place": "card"})
	var v view
	if err != nil || or.IsError || json.Unmarshal([]byte(or.Text), &v) != nil || v.Token == "" || v.Hash == "" {
		// the card shows that the draft waits in the window
		return &mcp.CallToolResult{Content: text(d.Text), Meta: mcp.Meta{card.MetaKey: map[string]any{"off": true, "texts": texts}}}, nil, nil
	}
	// Only here: in result _meta, which MCP Apps hosts do not give the model.
	return &mcp.CallToolResult{Content: text(d.CardText), Meta: mcp.Meta{card.MetaKey: c.cardMeta(ctx, v, texts)}}, nil, nil
}

// mentionMaps is a list of tagged members as the card reads them.
func mentionMaps(vs []viewMention) []map[string]string {
	ms := make([]map[string]string, 0, len(vs))
	for _, mt := range vs {
		ms = append(ms, map[string]string{"jid": mt.JID, "at": mt.At, "name": mt.Name, "name_source": mt.NameSource, "number": mt.Number})
	}
	return ms
}

// cardMeta is the card's data for a draft opened for it, the one-time
// value included. It goes only into a result's _meta.
func (c *conn) cardMeta(ctx context.Context, v view, texts map[string]string) map[string]any {
	// What the window warns about, the card shows too:
	// a group, a name the contact chose, a number not known (to_number is
	// then empty: the card never shows an id in its place), a changed draft,
	// a chat the AI cannot read (readable null: not known).
	m := map[string]any{
		"draft_id": v.ID, "hash": v.Hash, "token": v.Token, "expires": v.Expires, "revision": v.Revision, "replaces": v.Replaces,
		"to": v.Recipient, "to_name": v.Name, "name_source": v.NameSource, "to_number": v.RecipientNumber, "chat_type": v.ChatType,
		"readable": v.Readable, "own": v.Own, "text": v.Text, "has_hidden": v.HasHidden, "many_joiners": v.ManyJoiners, "first_send": v.FirstSend, "mark_read_count": v.MarkReadCount,
		"texts": texts,
		// the person's own changes: the text as the reader sees it (what the
		// card edits), whether it may be edited, who changed it last, and the
		// AI's tags it no longer notifies
		"shown_text": v.ShownText, "editable": v.Editable, "edited": v.Edited, "edited_by": v.EditedBy, "ai_revision": v.AIRevision,
	}
	// who the message notifies, the way the window shows it; a card that
	// cannot show a tagged person fully leaves Send to the window
	if len(v.Mentions) > 0 || v.MentionAll {
		m["mentions"], m["mention_all"], m["group_members"] = mentionMaps(v.Mentions), v.MentionAll, v.GroupMembers
	}
	if len(v.DroppedMentions) > 0 || v.DroppedAll {
		m["dropped_mentions"], m["dropped_all"] = mentionMaps(v.DroppedMentions), v.DroppedAll
	}
	if len(v.PlainAt) > 0 {
		m["plain_at"] = v.PlainAt
	}
	if v.Later {
		m["later"] = true
		if v.Suggest != nil {
			m["suggest"] = map[string]any{"at": v.Suggest.At, "local": v.Suggest.Local}
		}
	}
	if v.FileSHA256 != "" {
		f := map[string]any{"name": v.FileName, "mime": v.FileMIME, "size": v.FileSize, "sha256": v.FileSHA256}
		if v.AudioSeconds > 0 {
			f["seconds"], f["voice"] = v.AudioSeconds, v.Voice
		}
		if p := c.preview(ctx, v); p != "" {
			f["preview"] = p
		}
		m["file"] = f
	}
	return m
}

// preview is the picture a card shows for an image draft, made from the
// frozen bytes the daemon holds (action.file) after their size and SHA-256
// were checked against the draft: a small JPEG for JPEG, PNG and GIF
// (draft.Preview), a WebP's own bytes while they are at most
// card.PreviewMax. "" when there is none: the card then shows name, type
// and size, and Send stays on.
func (c *conn) preview(ctx context.Context, v view) string {
	webp := v.FileMIME == "image/webp"
	if !card.PreviewMIME[v.FileMIME] || v.FileSize <= 0 || v.FileSize > draft.MaxFileBytes || (webp && v.FileSize > card.PreviewMax) {
		return ""
	}
	fr, err := c.call(ctx, tools.ActionFile, map[string]string{"id": v.ID})
	if err != nil || fr.IsError {
		return ""
	}
	var b struct {
		File []byte `json:"file"`
	}
	if json.Unmarshal([]byte(fr.Text), &b) != nil || int64(len(b.File)) != v.FileSize {
		return ""
	}
	if sum := sha256.Sum256(b.File); hex.EncodeToString(sum[:]) != v.FileSHA256 {
		return ""
	}
	if webp {
		return "data:image/webp;base64," + base64.StdEncoding.EncodeToString(b.File)
	}
	jpg, ok := draft.Preview(b.File)
	if !ok {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpg)
}

// Inputs of the card's tools (sent by the card page, never by the model).
type cardShown struct {
	Recipient  string   `json:"recipient" jsonschema:"recipient id the card showed"`
	Name       string   `json:"name" jsonschema:"recipient name the card showed"`
	Text       string   `json:"text" jsonschema:"exact text the card showed"`
	FileSHA256 string   `json:"file_sha256" jsonschema:"SHA-256 of the file the card showed, empty without a file"`
	Mentions   []string `json:"mentions,omitempty" jsonschema:"ids of the tagged members the card showed, in its order"`
	MentionAll bool     `json:"mention_all,omitempty" jsonschema:"whether the card showed that everyone in the group is notified"`
}

type cardPressIn struct {
	DraftID string     `json:"draft_id" jsonschema:"draft id"`
	Hash    string     `json:"hash" jsonschema:"hash of the draft the card showed"`
	Token   string     `json:"token" jsonschema:"the card's one-time value"`
	Shown   *cardShown `json:"shown,omitempty" jsonschema:"what the card showed (Send only)"`
}

type cardStateIn struct {
	DraftID string `json:"draft_id" jsonschema:"draft id"`
	Hash    string `json:"hash,omitempty" jsonschema:"hash of the draft the card showed"`
	Token   string `json:"token,omitempty" jsonschema:"the card's one-time value"`
}

type cardEditIn struct {
	DraftID string  `json:"draft_id" jsonschema:"draft id"`
	Hash    string  `json:"hash" jsonschema:"hash of the draft the card showed"`
	Token   string  `json:"token" jsonschema:"the card's one-time value"`
	Text    *string `json:"text,omitempty" jsonschema:"the whole text the person typed, as the card shows it"`
	Restore string  `json:"restore,omitempty" jsonschema:"ai: the AI's text (Undo); a draft id: that earlier text (Escape)"`
}

// editAnswer is the daemon's answer to draft.edit.
type editAnswer struct {
	Outcome string `json:"outcome"`
	View    *view  `json:"view"`
	Notice  bool   `json:"notice"`
	Detail  string `json:"detail"`
	Char    string `json:"char"`
	State   string `json:"state"`
	Place   string `json:"place"`
}

// editOut is what the edit tool's structuredContent says: codes only. The
// text and the new value travel only in _meta.
type editOut struct {
	Outcome string `json:"outcome"`
	Notice  bool   `json:"notice,omitempty"`
	Char    string `json:"char,omitempty"`
	State   string `json:"state,omitempty"`
	Place   string `json:"place,omitempty"`
}

type cardChooseIn struct {
	PickID string `json:"pick_id" jsonschema:"the card's choice id"`
	Start  bool   `json:"start,omitempty" jsonschema:"true: open the file window; false: ask how it ended"`
}

// cardAnswer is the daemon's answer to a card press.
type cardAnswer struct {
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	State   string `json:"state,omitempty"`
	Place   string `json:"place,omitempty"`
}

// pressResult turns the daemon's answer into the card tool's result. The
// value is not in it: the daemon never puts one in an answer.
func (c *conn) pressResult(resp ipc.Response, err error) (*mcp.CallToolResult, any, error) {
	l := c.lang()
	var a cardAnswer
	switch {
	case err != nil:
		// no daemon: nothing was pressed; the card may try again
		a = cardAnswer{Outcome: "no_answer"}
	case resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome == "":
		a = cardAnswer{Outcome: "refused", Detail: resp.Text}
	}
	msg := l.T("card.st." + a.Outcome)
	switch a.Outcome {
	case "declined":
		msg = l.T("card.st.declined")
	case "no_answer":
		msg = l.T("card.no_answer")
	case "refused", "wrong_place", "declined_before":
		msg = a.Detail
	}
	if msg == "card.st."+a.Outcome || msg == "" {
		msg = a.Outcome
	}
	ok := a.Outcome == "sent" || a.Outcome == "declined"
	return &mcp.CallToolResult{IsError: !ok, Content: []mcp.Content{&mcp.TextContent{Text: msg}}, StructuredContent: a}, nil, nil
}

// editResult turns the daemon's answer to a change into the edit tool's
// result: codes in structuredContent, the new revision (with its value) only
// in _meta.
func (c *conn) editResult(resp ipc.Response, err error) (*mcp.CallToolResult, any, error) {
	var a editAnswer
	switch {
	case err != nil:
		a = editAnswer{Outcome: "no_answer"}
	case resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome == "":
		a = editAnswer{Outcome: "refused"}
	}
	out := editOut{Outcome: a.Outcome, Notice: a.Notice, Char: a.Char, State: a.State, Place: a.Place}
	ok := a.Outcome == "edited" || a.Outcome == "unchanged" || a.Outcome == "changed_elsewhere"
	res := &mcp.CallToolResult{IsError: !ok, Content: []mcp.Content{&mcp.TextContent{Text: a.Outcome}}, StructuredContent: out}
	if a.View != nil {
		res.Meta = mcp.Meta{card.MetaKey: c.cardMeta(context.Background(), *a.View, card.Texts(c.lang()))}
	}
	return res, nil, nil
}

// addCard registers the card page and the card's app-only tools. The gate
// keeps them from every request that may not get a card.
func addCard(s *mcp.Server, c *conn) {
	no := false
	appMeta := mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}}
	ann := &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &no, OpenWorldHint: &no}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolSend, Title: "Send (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person presses Send. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardPressIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			p := map[string]any{"id": in.DraftID, "hash": in.Hash, "token": in.Token, "place": "card"}
			if in.Shown != nil {
				p["shown"] = map[string]any{"recipient": in.Shown.Recipient, "name": in.Shown.Name, "text": in.Shown.Text, "file_sha256": in.Shown.FileSHA256,
					"mentions": in.Shown.Mentions, "mention_all": in.Shown.MentionAll}
			}
			return c.pressResult(c.call(ctx, tools.ActionApprove, p))
		})
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolDismiss, Title: "Not now (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person presses Not now. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardPressIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			return c.pressResult(c.call(ctx, tools.ActionDecline, map[string]string{"id": in.DraftID, "hash": in.Hash, "token": in.Token, "place": "card"}))
		})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no, IdempotentHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolState, Title: "Draft state (card)", Meta: appMeta, Annotations: ro,
		Description: "Called only by Halyard's card to show a draft's current state. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardStateIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			resp, err := c.call(ctx, tools.CardState, map[string]string{"id": in.DraftID, "hash": in.Hash, "token": in.Token})
			var st struct {
				State   string `json:"state"`
				Place   string `json:"place,omitempty"`
				Expires int64  `json:"expires,omitempty"`
				Current string `json:"current,omitempty"`
				Changed bool   `json:"changed_by_person,omitempty"`
				View    *view  `json:"view,omitempty"`
				Went    *view  `json:"went,omitempty"`
				// scheduled with Send later (later.go): the stored message
				// that stands for it now and its moment, no text
				Schedule string     `json:"schedule,omitempty"`
				SendAt   int64      `json:"send_at,omitempty"`
				Local    *localTime `json:"local,omitempty"`
				// how it goes out ("whatsapp": WhatsApp sends it by itself;
				// "clock": Halyard's clock) and why it is in its state
				// (schedule.state's reason code, e.g. wa_refused, take_back)
				Way    string `json:"way,omitempty"`
				Reason string `json:"reason,omitempty"`
			}
			if err != nil || resp.IsError || json.Unmarshal([]byte(resp.Text), &st) != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: c.lang().T("card.no_answer")}}}, nil, nil
			}
			res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: st.State}}}
			if st.View != nil && st.View.Token != "" {
				// the person changed the draft in another view: the newest
				// revision, opened for this card, only in _meta
				res.Meta = mcp.Meta{card.MetaKey: c.cardMeta(ctx, *st.View, card.Texts(c.lang()))}
			}
			if st.Went != nil {
				// the person changed the text before it went out: what went
				// out, for this card only, in _meta (never for the model)
				w := map[string]any{"text": st.Went.Text, "mention_all": st.Went.MentionAll}
				if len(st.Went.Mentions) > 0 {
					w["mentions"] = mentionMaps(st.Went.Mentions)
				}
				res.Meta = mcp.Meta{card.WentKey: w}
			}
			st.View, st.Went = nil, nil
			if st.Schedule != "" {
				var way string
				st.Local, st.Reason, way = c.scheduleOf(ctx, st.Schedule)
				if st.Way == "" {
					st.Way = way
				}
			}
			res.StructuredContent = st
			return res, nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolEdit, Title: "Change the text (card)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person changes the draft's text. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardEditIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			p := map[string]any{"id": in.DraftID, "hash": in.Hash, "token": in.Token, "place": "card"}
			if in.Text != nil {
				p["text"] = *in.Text
			}
			if in.Restore != "" {
				p["restore"] = in.Restore
			}
			return c.editResult(c.call(ctx, tools.DraftEdit, p))
		})
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolChoose, Title: "Choose file (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person presses Choose file. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardChooseIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			return c.choose(ctx, in.PickID, in.Start), nil, nil
		})
	addLater(s, c, appMeta, ann)
	s.AddResource(&mcp.Resource{URI: card.URI, Name: "Halyard draft card", MIMEType: card.MIME, Description: "Card with Not now and Send for one draft"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
				URI: card.URI, MIMEType: card.MIME, Text: card.Page,
				// No csp: hosts must then apply their restrictive default (no network).
				Meta: mcp.Meta{"ui": map[string]any{"prefersBorder": true}},
			}}}, nil
		})
}
