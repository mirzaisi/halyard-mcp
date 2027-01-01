package appshell

// The window's lists and the setup step: chats, statistics, history and the
// test read come from the daemon (app.* pipe methods, JSON); the AI clients
// are this computer's config files, changed in the window's own process with
// internal/setup (the same code as `halyard setup`). None of these widens
// what the AI may read or approves anything: widening is opWiden or a signed
// confirm, as before.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"halyard/internal/setup"
	"halyard/internal/tools"
)

// Setup is what the client operations need. Nil: they answer not_available.
type Setup struct {
	Env    setup.Env
	Server setup.Server // Command: the installed halyard-mcp
}

// SetupFor is the setup of this install: halyard-mcp next to the window.
func SetupFor(bin string) (*Setup, error) {
	e, err := setup.FromOS()
	if err != nil {
		return nil, err
	}
	name := setup.MCPBinary
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return &Setup{Env: e, Server: setup.Server{Name: setup.DefaultServerName, Command: filepath.Join(bin, name)}}, nil
}

// appChat is the page's Chat (internal/reader.AppChat), decoded field by
// field so nothing else passes through.
type appChat struct {
	JID        string `json:"jid"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	NameSource string `json:"name_source"`
	Number     string `json:"number"`
	Members    *int   `json:"members"`
	Readable   bool   `json:"readable"`
	LastAt     *int64 `json:"last_at"`
	Messages   int    `json:"messages"`
}

func (s *Shell) opChats(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var out []appChat
	if e := s.callJSON(ctx, tools.AppChats, nil, &out); e != nil {
		return nil, e
	}
	if out == nil {
		out = []appChat{}
	}
	return out, nil
}

type appStats struct {
	Messages   int    `json:"messages"`
	Chats      int    `json:"chats"`
	Readable   int    `json:"readable"`
	ReadsToday int    `json:"reads_today"`
	Approved7d int    `json:"approved_7d"`
	Declined7d int    `json:"declined_7d"`
	Expired7d  int    `json:"expired_7d"`
	Unknown7d  int    `json:"unknown_7d"`
	StoreBytes int64  `json:"store_bytes"`
	Since      *int64 `json:"since"`
}

func (s *Shell) opStats(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var st appStats
	if e := s.callJSON(ctx, tools.AppStats, nil, &st); e != nil {
		return nil, e
	}
	return st, nil
}

// "What your AI read" (internal/reader/readlog.go, app.ai_reads): the
// page's shapes, decoded field by field so nothing else passes through.
type aiReadsIn struct {
	Group  string  `json:"group"`
	JID    string  `json:"jid,omitempty"`
	Client *string `json:"client,omitempty"`
}

type aiRead struct {
	At       int64  `json:"at"`
	Client   string `json:"client"`
	JID      string `json:"jid"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Tool     string `json:"tool"`
	Messages int    `json:"messages"`
}

type aiReadChat struct {
	JID      string   `json:"jid"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Reads    int      `json:"reads"`
	Messages int      `json:"messages"`
	LastAt   int64    `json:"last_at"`
	Clients  []string `json:"clients"`
}

type aiReadClient struct {
	Client   string `json:"client"`
	Reads    int    `json:"reads"`
	Messages int    `json:"messages"`
	Chats    int    `json:"chats"`
	LastAt   int64  `json:"last_at"`
}

type aiReads struct {
	Group   string         `json:"group"`
	Total   int            `json:"total"`
	Since   *int64         `json:"since"`
	Entries []aiRead       `json:"entries"`
	Chats   []aiReadChat   `json:"chats"`
	Clients []aiReadClient `json:"clients"`
	More    bool           `json:"more"`
}

// opAIReads lists what the AI clients read: every record newest first, or
// the sums per chat or per client, optionally for one chat or one client.
func (s *Shell) opAIReads(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in aiReadsIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	if in.Group != "" && in.Group != "chat" && in.Group != "client" {
		return nil, fail(codeInvalid, "")
	}
	var out aiReads
	if e := s.callJSON(ctx, tools.AppAIReads, tools.AppAIReadsIn{Group: in.Group, JID: in.JID, Client: in.Client}, &out); e != nil {
		return nil, e
	}
	if out.Entries == nil {
		out.Entries = []aiRead{}
	}
	if out.Chats == nil {
		out.Chats = []aiReadChat{}
	}
	if out.Clients == nil {
		out.Clients = []aiReadClient{}
	}
	for i := range out.Chats {
		if out.Chats[i].Clients == nil {
			out.Chats[i].Clients = []string{}
		}
	}
	return out, nil
}

type appHistory struct {
	State    string `json:"state"`
	Pct      int    `json:"pct"`
	Messages int    `json:"messages"`
	Chats    int    `json:"chats"`
	OldestAt *int64 `json:"oldest_at"`
}

func (s *Shell) opHistory(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var h appHistory
	if e := s.callJSON(ctx, tools.AppHistory, nil, &h); e != nil {
		return nil, e
	}
	if h.State != "done" {
		h.State = "loading"
	}
	return h, nil
}

// appLink is internal/reader.AppLink.
type appLink struct {
	Number        string `json:"number"`
	DeviceName    string `json:"device_name"`
	LastMessageAt *int64 `json:"last_message_at"`
}

// chatRead is internal/reader.ChatRead.
type chatRead struct {
	At     int64  `json:"at"`
	Count  int    `json:"count"`
	Client string `json:"client"`
}

// testRead waits for an AI client to read one chat (the last setup step).
type testRead struct {
	mu   sync.Mutex
	stop chan struct{}
}

// TestReadWait is how long the window waits for the test read.
var TestReadWait = 10 * time.Minute

// opTestRead starts waiting for a wa_read of the chat that is newer than now
// and sends one client.read event when it comes. A new call replaces the
// last one.
func (s *Shell) opTestRead(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		JID string `json:"jid"`
	}
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	in.JID = strings.TrimSpace(in.JID)
	if in.JID == "" || len(in.JID) > 200 {
		return nil, fail(codeInvalid, "")
	}
	if _, e := s.call(ctx, "ping", nil); e != nil {
		return nil, e
	}
	since := s.now().UnixMilli()
	s.tr.mu.Lock()
	if s.tr.stop != nil {
		close(s.tr.stop)
	}
	stop := make(chan struct{})
	s.tr.stop = stop
	s.tr.mu.Unlock()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		end := time.After(TestReadWait)
		for {
			select {
			case <-stop:
				return
			case <-end:
				return
			case <-t.C:
			}
			var cr chatRead
			if e := s.callJSON(context.Background(), tools.AppReads, map[string]string{"jid": in.JID}, &cr); e != nil || cr.At < since {
				continue
			}
			s.emit(Event{"type": "client.read", "jid": in.JID, "client": cr.Client, "count": cr.Count, "at": cr.At})
			s.tr.mu.Lock()
			if s.tr.stop == stop {
				s.tr.stop = nil
			}
			s.tr.mu.Unlock()
			return
		}
	}()
	return map[string]any{"ok": true}, nil
}

// ---------- AI clients (internal/setup, in this process) ----------

// client is the page's Client.
type client struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Detected   bool   `json:"detected"`
	Registered bool   `json:"registered"`
	Config     string `json:"config"`
	State      string `json:"state"`
	Problem    string `json:"problem,omitempty"`
}

func (s *Shell) opClients(context.Context, json.RawMessage) (any, *Error) {
	if s.Setup == nil {
		return nil, fail(codeNotAvailable, "")
	}
	out := []client{}
	for _, st := range setup.Scan(s.Setup.Env, s.Setup.Server) {
		if st.State == setup.StateUnsupported {
			continue
		}
		out = append(out, client{ID: st.ID, Name: st.Name, Detected: st.Detected, Registered: st.State == setup.StateRegistered,
			Config: st.Path, State: string(st.State), Problem: st.Problem})
	}
	return out, nil
}

func (s *Shell) clientParam(raw json.RawMessage) (setup.Client, *Error) {
	var in struct {
		ID string `json:"id"`
	}
	if e := decode(raw, &in); e != nil {
		return setup.Client{}, e
	}
	if s.Setup == nil {
		return setup.Client{}, fail(codeNotAvailable, "")
	}
	c, ok := setup.ClientByID(in.ID)
	if !ok {
		return setup.Client{}, fail(codeInvalid, "unknown_client")
	}
	return c, nil
}

func (s *Shell) opRegister(_ context.Context, raw json.RawMessage) (any, *Error) {
	c, e := s.clientParam(raw)
	if e != nil {
		return nil, e
	}
	res, err := setup.Register(s.Setup.Env, c, s.Setup.Server, s.now())
	if err != nil {
		return nil, fail(codeInternal, "setup_refused")
	}
	return map[string]any{"ok": true, "backup": res.Backup, "changed": res.Changed}, nil
}

func (s *Shell) opUnregister(_ context.Context, raw json.RawMessage) (any, *Error) {
	c, e := s.clientParam(raw)
	if e != nil {
		return nil, e
	}
	if _, err := setup.Unregister(s.Setup.Env, c, s.Setup.Server, s.now()); err != nil {
		return nil, fail(codeInternal, "setup_refused")
	}
	return map[string]any{"ok": true}, nil
}

func (s *Shell) opSnippet(context.Context, json.RawMessage) (any, *Error) {
	if s.Setup == nil {
		return nil, fail(codeNotAvailable, "")
	}
	text, err := setup.GenericSnippet(s.Setup.Server)
	if err != nil {
		return nil, fail(codeInternal, "")
	}
	return map[string]any{"text": text}, nil
}
