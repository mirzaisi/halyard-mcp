package main

// Files without a path (docs/DESIGN.md "Files" and "The Send card in the
// chat"). An AI app gives a local server the name of a file the person
// attached in the chat, never the file itself, so:
//
//   - wa_draft_message's `file` may be a bare name: halyard-mcp looks for
//     it in the allowed folders, within small bounds (draft.Find), and uses
//     it when exactly one file, or several identical ones, have that name;
//     for several different ones it names their folders and dates and
//     guesses nothing.
//   - `choose_file: true` opens a card with the recipient, the text and
//     "Choose file". The card's press calls halyard_card_choose, which
//     opens the system's own file dialog here, reads the chosen file under
//     internal/draft's rules (the allowed-folders rule aside: the person
//     chose the folder) and makes the draft, which the card then shows with
//     Not now and Send, as any other. The daemon holds the choice
//     (internal/approval/pick.go): an AI app may start this program more
//     than once and send the card's calls to another process than the one
//     that answered the model, and every process serves the card alike.
//   - The dialog has its own pipe connection for pick.start and pick.end
//     (dialPick). The daemon frees the choice when the connection that
//     started it closes; the process's shared connection is closed and
//     redialled after any failed call (conn.call), which must not free a
//     choice whose dialog is still on the screen. When the process ends, the
//     system closes the dialog's connection too and the choice is free at
//     once.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ncruces/zenity"

	"halyard/internal/card"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// picker opens the system's own file dialog and returns the chosen path;
// ok is false when the person cancelled. Tests use a fake: no test opens a
// dialog on the screen.
type picker interface {
	Pick(ctx context.Context, title string) (path string, ok bool, err error)
}

// systemPicker is the system's own dialog, through github.com/ncruces/zenity
// (Windows: IFileOpenDialog; macOS: the standard open panel; Linux: zenity,
// matedialog or qarma). On Windows zenity calls SetForegroundWindow before
// it shows the dialog; whether Windows lets it come to the front depends on
// the AI app that started this program (see docs/CLAIMS.md).
type systemPicker struct{}

func (systemPicker) Pick(ctx context.Context, title string) (string, bool, error) {
	p, err := zenity.SelectFile(zenity.Title(title), zenity.Context(ctx), zenity.FileFilters{
		{Name: "WhatsApp", CaseFold: true, Patterns: []string{"*.jpg", "*.jpeg", "*.png", "*.gif", "*.webp", "*.mp4", "*.pdf", "*.txt", "*.csv",
			"*.ogg", "*.opus", "*.mp3", "*.m4a", "*.docx", "*.xlsx", "*.pptx", "*.zip"}},
		{Name: "*", Patterns: []string{"*"}},
	})
	if errors.Is(err, zenity.ErrCanceled) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return p, true, nil
}

// dialogLife: an open dialog closes itself after this. The daemon frees a
// choice whose dialog stays open longer (approval.pickLease).
const dialogLife = 10 * time.Minute

// pickWait is how long one call of the card's tool waits for the dialog
// before it answers "open" (the card then asks again), so no call outlives
// an AI app's timeout for tool calls. pickPoll is how often it asks the
// daemon meanwhile. pickKeep is how often the dialog's own connection asks
// about its choice while the dialog is shown, so the daemon does not close
// it as idle (ipc.IdleTimeout) before the dialog has ended. Tests lower them.
var (
	pickWait = 20 * time.Second
	pickPoll = 150 * time.Millisecond
	pickKeep = 3 * time.Minute
)

// chooseAnswer is the card tool's answer while there is no draft yet.
type chooseAnswer struct {
	Outcome string `json:"outcome"` // open, cancelled, refused, busy, gone, idle
	Detail  string `json:"detail,omitempty"`
}

// pickAnswer is the daemon's answer to pick.start and pick.state
// (approval.PickAnswer).
type pickAnswer struct {
	Outcome string       `json:"outcome"`
	Detail  string       `json:"detail,omitempty"`
	Lease   string       `json:"lease,omitempty"`
	Draft   *draftCreate `json:"draft,omitempty"`
	Result  *pickResult  `json:"result,omitempty"`
}

// pickResult is a done choice's card result (approval.PickResult).
type pickResult struct {
	Text string          `json:"text"`
	Meta json.RawMessage `json:"meta"`
}

// pickDraft is what the daemon keeps of the draft (approval.PickDraft): no
// file yet, no reply form.
type pickDraft struct {
	To          string   `json:"to"`
	Text        string   `json:"text,omitempty"`
	Replaces    string   `json:"replaces,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TagEveryone bool     `json:"tag_everyone,omitempty"`
}

// chooseCard answers wa_draft_message with choose_file for a client that
// shows the card: no draft yet; the card shows the recipient and text as
// the AI gave them, and "Choose file". The daemon keeps the choice (any
// halyard-mcp process of the AI app can then serve the card); its id is in
// _meta only.
func (c *conn) chooseCard(ctx context.Context, fwd draftCreate) (*mcp.CallToolResult, any, error) {
	l := c.lang()
	resp, err := c.call(ctx, tools.PickNew, pickDraft{To: fwd.To, Text: fwd.Text, Replaces: fwd.Replaces, Tags: fwd.Tags, TagEveryone: fwd.TagEveryone})
	if err != nil || resp.IsError {
		return c.result(resp, err)
	}
	var out struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(resp.Text), &out) != nil || out.ID == "" {
		return c.result(ipc.Response{}, errors.New("unexpected answer from halyard-daemon"))
	}
	m := map[string]any{"choose": map[string]any{"pick_id": out.ID, "to": fwd.To, "text": fwd.Text}, "texts": card.Texts(l)}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: l.T("mcp.choose_card")}}, Meta: mcp.Meta{card.MetaKey: m}}, nil, nil
}

// askPick asks the daemon how a choice stands (pick.state).
func (c *conn) askPick(ctx context.Context, id string) (pickAnswer, error) {
	return pickAnswerOf(c.call(ctx, tools.PickState, map[string]string{"id": id}))
}

func pickAnswerOf(resp ipc.Response, err error) (pickAnswer, error) {
	if err != nil {
		return pickAnswer{}, err
	}
	var a pickAnswer
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome == "" {
		return pickAnswer{}, errors.New("unexpected answer from halyard-daemon")
	}
	return a, nil
}

// dialPick opens the dialog's own pipe connection and names the AI client
// on it, as conn.call does on the shared one (the daemon keeps a choice for
// the client that made it); a connection it redials by itself names the
// client again.
func (c *conn) dialPick(ctx context.Context) (*ipc.Client, error) {
	cl, err := ipc.Dial(c.addr)
	if err != nil {
		return nil, errNoDaemon
	}
	c.mu.Lock()
	name := c.client
	c.mu.Unlock()
	if name != "" {
		_ = cl.SetHello(tools.MCPClient, tools.MCPClientIn{Name: name})
		if _, err := cl.Call(ctx, tools.MCPClient, tools.MCPClientIn{Name: name}); err != nil {
			cl.Close()
			return nil, errNoDaemon
		}
	}
	return cl, nil
}

// startPick asks for the start of choice id on a new connection of its own.
// On "start" the connection is returned open: it holds the dialog's lease
// until runDialog ends. Otherwise it is closed, and the daemon frees a
// choice it may have opened for an answer that did not arrive.
func (c *conn) startPick(ctx context.Context, id string) (pickAnswer, *ipc.Client, error) {
	dc, err := c.dialPick(ctx)
	if err != nil {
		return pickAnswer{}, nil, err
	}
	a, err := pickAnswerOf(dc.Call(ctx, tools.PickStart, map[string]string{"id": id}))
	if err != nil || a.Outcome != "start" || a.Draft == nil || a.Lease == "" {
		dc.Close()
		if err == nil && a.Outcome == "start" {
			err = errors.New("unexpected answer from halyard-daemon")
		}
		return a, nil, err
	}
	return a, dc, nil
}

// choose is halyard_card_choose: start opens the dialog (once, in this
// process); without start the card asks how it ended. Either way it waits at
// most pickWait. The daemon holds the choice, so this works in any
// halyard-mcp process of the AI app, whichever one made the card.
func (c *conn) choose(ctx context.Context, id string, start bool) *mcp.CallToolResult {
	l := c.lang()
	answer := func(a chooseAnswer) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: a.Outcome}}, StructuredContent: a}
	}
	end := time.Now().Add(pickWait)
	for {
		var a pickAnswer
		var dc *ipc.Client
		var err error
		if start {
			start = false
			a, dc, err = c.startPick(ctx, id)
		} else {
			a, err = c.askPick(ctx, id)
		}
		if err != nil {
			// nothing is known: the card says so and offers Choose file again
			return answer(chooseAnswer{Outcome: "refused", Detail: l.T("card.no_answer")})
		}
		switch a.Outcome {
		case "start":
			c.mu.Lock()
			c.dlg = dc
			c.mu.Unlock()
			go c.runDialog(id, a.Lease, *a.Draft, dc)
		case "open":
		case "done":
			if a.Result == nil {
				return answer(chooseAnswer{Outcome: "refused", Detail: l.T("card.no_answer")})
			}
			var meta any
			if json.Unmarshal(a.Result.Meta, &meta) != nil {
				return answer(chooseAnswer{Outcome: "refused", Detail: l.T("card.no_answer")})
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: a.Result.Text}}, Meta: mcp.Meta{card.MetaKey: meta}}
		case "card_off":
			return answer(chooseAnswer{Outcome: "refused", Detail: l.T("card.st.card_off")})
		default: // idle, cancelled, refused, busy, gone
			return answer(chooseAnswer{Outcome: a.Outcome, Detail: a.Detail})
		}
		t := time.NewTimer(pickPoll)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return answer(chooseAnswer{Outcome: "open"})
		}
		if time.Now().After(end) {
			return answer(chooseAnswer{Outcome: "open"})
		}
	}
}

// runDialog shows the dialog for choice id, makes the draft from the chosen
// file and tells the daemon how it ended (with the card's result), on dc, the
// connection that started the choice, which it then closes.
func (c *conn) runDialog(id, lease string, fwd draftCreate, dc *ipc.Client) {
	defer func() {
		c.mu.Lock()
		if c.dlg == dc {
			c.dlg = nil
		}
		c.mu.Unlock()
		dc.Close()
	}()
	// dc carries nothing else: a question now and then keeps the daemon from
	// closing it as idle while the dialog is shown (its answer is not needed)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(pickKeep)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				kctx, kcancel := context.WithTimeout(context.Background(), 30*time.Second)
				_, _ = dc.Call(kctx, tools.PickState, map[string]string{"id": id})
				kcancel()
			}
		}
	}()
	l := c.lang()
	end := map[string]any{"id": id, "lease": lease, "outcome": "cancelled"}
	ctx, cancel := context.WithTimeout(context.Background(), dialogLife)
	path, ok, err := c.picker().Pick(ctx, l.T("mcp.dialog_title"))
	cancel()
	switch {
	case err != nil:
		end["outcome"], end["detail"] = "refused", err.Error()
	case ok:
		name, data, err := draft.ReadPicked(path, c.opts)
		if err != nil {
			why, known := draft.Message(l, err)
			if !known {
				why = err.Error()
			}
			end["outcome"], end["detail"] = "refused", l.T("mcp.file_refused", why)
			break
		}
		fwd.FileName, fwd.FilePath, fwd.File = name, path, data
		dctx, dcancel := context.WithTimeout(context.Background(), time.Minute)
		r, _, _ := c.cardDraft(dctx, fwd)
		dcancel()
		if m, has := r.Meta[card.MetaKey]; has && !r.IsError {
			raw, err := json.Marshal(m)
			if err != nil {
				end["outcome"], end["detail"] = "refused", err.Error()
				break
			}
			end["outcome"], end["result"] = "done", pickResult{Text: resultText(r), Meta: raw}
		} else {
			end["outcome"], end["detail"] = "refused", resultText(r)
		}
	}
	close(stop)
	<-stopped
	ectx, ecancel := context.WithTimeout(context.Background(), time.Minute)
	defer ecancel()
	// a daemon that restarted meanwhile no longer knows the choice; a draft
	// made then waits in Halyard's window
	_, _ = dc.Call(ectx, tools.PickEnd, end)
}

func resultText(r *mcp.CallToolResult) string {
	var b strings.Builder
	if r != nil {
		for _, ct := range r.Content {
			if t, ok := ct.(*mcp.TextContent); ok {
				b.WriteString(t.Text)
			}
		}
	}
	return b.String()
}

func (c *conn) picker() picker {
	if c.pick != nil {
		return c.pick
	}
	return systemPicker{}
}

// findFiles is draft.Find (tests replace it to reach its bounds).
var findFiles = draft.Find

// findFile turns a bare file name into the path of the one file it names
// (several identical ones count as one). Otherwise msg says why, for the
// assistant: none found, or several different ones with their folders and
// dates (nothing is guessed).
func (c *conn) findFile(ctx context.Context, name string, o draft.Options) (path, msg string) {
	l := c.lang()
	if !draft.ValidName(name) {
		why, _ := draft.Message(l, draft.ErrBadName)
		return "", l.T("mcp.file_refused", why)
	}
	found, complete := findFiles(ctx, name, o)
	switch len(found) {
	case 0:
		if complete {
			return "", l.T("mcp.find_none", name, draft.FindDepth)
		}
		return "", l.T("mcp.find_partial", name, draft.FindDepth)
	case 1:
		if !complete {
			// a bound stopped the search: another file of that name may exist, so nothing is guessed
			return "", l.T("mcp.find_one_partial", name, found[0].Path)
		}
		return found[0].Path, ""
	}
	// several: the same content counts as one file
	type seen struct {
		f   draft.Found
		sum string
		err error
	}
	var all []seen
	sums := map[string]bool{}
	refused := false
	for _, f := range found {
		_, data, err := draft.ReadForDraft(f.Path, o)
		s := seen{f: f, err: err}
		if err == nil {
			h := sha256.Sum256(data)
			s.sum = hex.EncodeToString(h[:])
			sums[s.sum] = true
		} else {
			refused = true
		}
		all = append(all, s)
	}
	if len(sums) == 1 && !refused {
		return found[0].Path, ""
	}
	var b strings.Builder
	b.WriteString(l.T("mcp.find_several", name))
	for _, s := range all {
		when := s.f.Modified.Local().Format("2006-01-02 15:04")
		if s.err != nil {
			why, known := draft.Message(l, s.err)
			if !known {
				why = s.err.Error()
			}
			b.WriteString(l.T("mcp.find_line_refused", filepath.Dir(s.f.Path), when, why))
			continue
		}
		b.WriteString(l.T("mcp.find_line", filepath.Dir(s.f.Path), when, size(s.f.Size)))
	}
	if !complete {
		b.WriteString(l.T("mcp.find_more", len(found)))
	}
	return "", b.String()
}

// size is a file size as people read it.
func size(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}
