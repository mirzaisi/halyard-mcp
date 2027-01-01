package main

// The setup card (internal/card, docs/DESIGN.md "The setup card"). While
// Halyard is not ready to use, wa_status in an AI app that shows Halyard's
// cards shows a small card: Halyard's three steps (running, phone linked,
// chats chosen), the next one in plain words, and "Open Halyard", which
// opens Halyard's window at the page for that step. The card follows by
// itself (halyard_setup_state) and shows one compact "Ready" line at the end.
//
// The setup's state is worked out here, on every ask, from pipe methods the
// daemon already has (owner.state, owner.config, policy.get), so either
// halyard-mcp process of an AI app answers the same. Only codes leave this
// program: a step number and a reason. The readable list's entries are
// counted, never passed on: no chat, name or number reaches the card or the
// model. The card shows no code to scan, lists no chat, changes no setting.
// The card's switch applies as to the Send card: its tools are app-only,
// listed only for a client that announced MCP Apps while the card is on, and
// refused otherwise.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/tools"
)

// setupState is where setup stands: ready, or the next step (1 running,
// 2 phone linked, 3 chats chosen) and why it is not done (card.SetupWhy).
// Page is the window's page for it (card.WindowURL); it stays here.
type setupState struct {
	Ready bool   `json:"ready"`
	Step  int    `json:"step"`
	Why   string `json:"why,omitempty"`
	Page  string `json:"-"`
}

func needs(step int, why, page string) setupState {
	return setupState{Step: step, Why: why, Page: page}
}

// setup asks the daemon where setup stands.
func (c *conn) setup(ctx context.Context) setupState {
	resp, err := c.call(ctx, tools.OwnerState, struct{}{})
	if err != nil {
		return notAsked(err)
	}
	st := ""
	if !resp.IsError {
		st = strings.TrimSpace(resp.Text)
	} else if c.starting(ctx) {
		// the daemon answers, but is still opening the saved chats
		return needs(1, "daemon_starting", "start")
	}
	switch st {
	case tools.StateStarting:
		return needs(2, "starting", "start")
	case tools.StateNeedsPairing, tools.StatePairing:
		return needs(2, "not_linked", "link")
	case tools.StateLoggedOut:
		return needs(2, "logged_out", "link")
	case tools.StateLocked, tools.StateBanned:
		return needs(2, "blocked", "start")
	case tools.StateConnected, tools.StateConnecting, tools.StateReconnecting, "syncing_history", tools.StateTempBanned, tools.StateOutdated,
		tools.StateStreamReplaced, tools.StateConnectFailure, tools.StateConnectStopped, tools.StateStopped:
		// linked: the archive can be read even while WhatsApp is not
		// connected; wa_status says why it is not
	default: // store_error, or a word this program does not know
		return needs(1, "problem", "start")
	}
	pr, err := c.call(ctx, tools.PolicyGet, struct{}{})
	if err != nil {
		return notAsked(err)
	}
	var p struct {
		Rules struct {
			Mode  string            `json:"mode"`
			Allow []json.RawMessage `json:"allow"` // counted only
		} `json:"rules"`
		Paused  bool `json:"paused"`
		Damaged bool `json:"damaged"`
	}
	switch {
	case pr.IsError || json.Unmarshal([]byte(pr.Text), &p) != nil || p.Damaged:
		return needs(3, "list_broken", "chats")
	case p.Rules.Mode != "all_except_deny" && len(p.Rules.Allow) == 0:
		return needs(3, "no_chats", "chats")
	case p.Paused:
		return needs(3, "paused", "settings")
	}
	cr, err := c.call(ctx, tools.OwnerConfig, struct{}{})
	if err != nil {
		return notAsked(err)
	}
	var cs struct {
		State string `json:"state"`
	}
	if !cr.IsError && json.Unmarshal([]byte(cr.Text), &cs) == nil && cs.State == tools.ConfigBroken {
		return needs(3, "config_broken", "start") // the window's banner says where
	}
	return setupState{Ready: true, Page: "start"}
}

// notAsked is step 1 when the daemon could not be asked: not running (the
// window starts it), not answering (the window restarts it), or busy (a
// ping is answered; never called "not running").
func notAsked(err error) setupState {
	switch {
	case errors.Is(err, errNotAnswering):
		return needs(1, "not_answering", "start")
	case errors.Is(err, errSlow):
		return needs(1, "problem", "start")
	}
	return needs(1, "not_running", "start")
}

// starting reports a daemon that is still opening its store
// (tools.DaemonPhase); an older daemon without the method is not.
func (c *conn) starting(ctx context.Context) bool {
	r, err := c.call(ctx, tools.DaemonPhase, struct{}{})
	var p tools.Phase
	return err == nil && !r.IsError && json.Unmarshal([]byte(r.Text), &p) == nil && p.Phase == tools.PhaseStarting
}

// setupUIMeta links wa_status to the setup card's page.
func setupUIMeta() mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"resourceUri": card.SetupURI}, "ui/resourceUri": card.SetupURI}
}

// addStatus registers wa_status. Its text is the daemon's, as before; for a
// client that shows the card, the result also carries the setup card's data
// in _meta, and while Halyard is not ready the model is told that the card
// shows the person the next step.
func addStatus(s *mcp.Server, c *conn) {
	d := def(tools.Status)
	f := false
	ann := &mcp.ToolAnnotations{ReadOnlyHint: d.ReadOnly, DestructiveHint: &f, OpenWorldHint: &f, IdempotentHint: d.Idempotent}
	mcp.AddTool(s, &mcp.Tool{Name: d.Name, Description: d.Description, Annotations: ann, Meta: setupUIMeta()},
		func(ctx context.Context, req *mcp.CallToolRequest, in tools.StatusIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			res, _, _ := c.result(c.call(ctx, tools.Status, in))
			if !c.withCard(ctx, req) {
				return res, nil, nil
			}
			l := c.lang()
			st := c.setup(ctx)
			// the chooser's texts too: step 3 offers it (chooser.go)
			m := map[string]any{"ready": st.Ready, "step": st.Step, "why": st.Why, "texts": card.SetupTexts(l), "chats_texts": card.ChatsTexts(l)}
			res.Meta = mcp.Meta{card.SetupMetaKey: m}
			if !st.Ready {
				// the status itself was given: Halyard is not running is an answer here, not a failure
				res.IsError = false
				appendText(res, l.T("mcp.setup_card"))
			}
			return res, nil, nil
		})
}

// appendText adds a paragraph to a result's text.
func appendText(res *mcp.CallToolResult, s string) {
	for _, ct := range res.Content {
		if t, ok := ct.(*mcp.TextContent); ok {
			t.Text = strings.TrimRight(t.Text, "\n") + "\n\n" + s
			return
		}
	}
	res.Content = append(res.Content, &mcp.TextContent{Text: s})
}

// hint tells the AI, in one sentence, to call wa_status when a tool could
// not work because a setup step is missing (an error, or an answer that no
// chat is readable) and the chat shows Halyard's cards. Halyard is asked
// only then, so answers that worked cost nothing more.
func (c *conn) hint(ctx context.Context, req mcp.Request, res *mcp.CallToolResult) *mcp.CallToolResult {
	if res == nil {
		return res
	}
	l := c.lang()
	if notReadable(resultText(res), l) {
		// a named chat the AI may not read (the same answer whether it
		// exists): in a chat with cards the person may choose it on one,
		// once setup is done; before that the setup card comes first
		if !c.withCard(ctx, req) {
			return res
		}
		if c.setup(ctx).Ready {
			appendText(res, l.T("mcp.choose_chats_hint"))
		} else {
			appendText(res, l.T("mcp.setup_hint"))
		}
		return res
	}
	if !res.IsError && !strings.Contains(resultText(res), l.T("policy.none_allowed")) {
		return res
	}
	if !c.withCard(ctx, req) || c.setup(ctx).Ready {
		return res
	}
	appendText(res, l.T("mcp.setup_hint"))
	return res
}

// ---------- the setup card's own tools ----------

// opener opens Halyard's window at a page (setupopen.go: the real one; tests
// set a fake, so no test starts a program on the screen).
type opener interface {
	Open(page string) error
}

// quietOpener starts the window at a page without handing it the
// foreground (for something the AI caused, as at a draft).
type quietOpener interface {
	OpenQuiet(page string) error
}

// openGap is the shortest time between two windows started by this program:
// a press that comes sooner (a double click, a host that repeats calls) is
// answered as opened, because the window is on its way.
const openGap = 2 * time.Second

type openGuard struct {
	mu   sync.Mutex
	last time.Time
}

// setupOut is what the setup card's tools say: codes only.
type setupOut struct {
	setupState
	Off     bool   `json:"off,omitempty"`     // the card is switched off for this client
	Outcome string `json:"outcome,omitempty"` // halyard_setup_open: opened, failed, card_off
}

// setupOpenIn is halyard_setup_open's input: Chats from the chooser (the
// window's Chats page); otherwise the page follows from the setup's state.
type setupOpenIn struct {
	Chats bool `json:"chats,omitempty" jsonschema:"true: open the window's Chats page (the chooser's button)"`
}

// addSetup registers the setup card's page and its app-only tools. The gate
// keeps them from every request that may not get a card.
func addSetup(s *mcp.Server, c *conn) {
	no := false
	appMeta := mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}}
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no, IdempotentHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolSetupState, Title: "Setup state (card)", Meta: appMeta, Annotations: ro,
		Description: "Called only by Halyard's setup card to follow the setup's next step. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			if !c.withCard(ctx, req) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "card_off"}}, StructuredContent: setupOut{Off: true}}, nil, nil
			}
			st := c.setup(ctx)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: st.Why}}, StructuredContent: setupOut{setupState: st}}, nil, nil
		})
	// Opens a window: it changes nothing in Halyard, but it is not read-only.
	ann := &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &no, OpenWorldHint: &no, IdempotentHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolSetupOpen, Title: "Open Halyard (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's setup card when the person presses Open Halyard. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in setupOpenIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			out := setupOut{Outcome: "card_off", Off: true}
			if c.withCard(ctx, req) {
				st := c.setup(ctx)
				page := st.Page
				if in.Chats {
					page = "chats" // the chooser's Open Halyard: a fixed page, never a name from the card
				}
				out = setupOut{setupState: st, Outcome: c.open(page)}
			}
			return &mcp.CallToolResult{IsError: out.Outcome != "opened", Content: []mcp.Content{&mcp.TextContent{Text: out.Outcome}}, StructuredContent: out}, nil, nil
		})
	s.AddResource(&mcp.Resource{URI: card.SetupURI, Name: "Halyard setup card", MIMEType: card.MIME, Description: "Where Halyard's setup stands, with a button that opens Halyard at the next step"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
				URI: card.SetupURI, MIMEType: card.MIME, Text: card.SetupPage,
				// No csp: hosts must then apply their restrictive default (no network).
				Meta: mcp.Meta{"ui": map[string]any{"prefersBorder": true}},
			}}}, nil
		})
}

// open opens Halyard's window at page, at most once per openGap.
func (c *conn) open(page string) string { return c.openAs(page, false) }

// openQuiet is open without handing the window the foreground: it comes up
// above the others without taking the keyboard.
func (c *conn) openQuiet(page string) string { return c.openAs(page, true) }

func (c *conn) openAs(page string, quiet bool) string {
	if _, ok := card.WindowURL(page); !ok {
		page = "start"
	}
	c.og.mu.Lock()
	defer c.og.mu.Unlock()
	if !c.og.last.IsZero() && time.Since(c.og.last) < openGap {
		return "opened"
	}
	o := c.opener
	if o == nil {
		o = windowOpener{}
	}
	open := o.Open
	if q, ok := o.(quietOpener); ok && quiet {
		open = q.OpenQuiet
	} else if quiet {
		return "failed" // an opener that cannot keep the keyboard where it is
	}
	if err := open(page); err != nil {
		return "failed"
	}
	c.og.last = time.Now()
	return "opened"
}
