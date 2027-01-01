package update

import (
	"context"
	"encoding/json"
	"strings"

	"halyard/internal/ipc"
)

// Pipe methods of the update side, for Halyard's window only. None is an
// MCP tool and halyard-mcp calls none of them (internal/guard checks that
// halyard-mcp does not even link this package). Any program of the same
// user could call them, as it could run a setup itself; the setup that
// update.install starts must still carry Halyard's signature.
const (
	MethodGet     = "update.get"     // -> View
	MethodCheck   = "update.check"   // "Check now" -> View
	MethodSet     = "update.set"     // {on} -> View
	MethodLater   = "update.later"   // -> View
	MethodInstall = "update.install" // -> View (the phase follows in update.get)
	MethodSeen    = "update.seen"    // the window said the outcome -> View
)

// Handles reports whether method belongs to the update side.
func Handles(method string) bool {
	switch method {
	case MethodGet, MethodCheck, MethodSet, MethodLater, MethodInstall, MethodSeen:
		return true
	}
	return false
}

func (s *Service) view() ipc.Response {
	b, err := json.Marshal(s.Get())
	if err != nil {
		return ipc.Response{IsError: true, Text: "internal error"}
	}
	return ipc.Response{Text: string(b)}
}

// Call answers one update pipe method.
func (s *Service) Call(ctx context.Context, method string, raw json.RawMessage) ipc.Response {
	switch method {
	case MethodGet:
		return s.view()
	case MethodCheck:
		if err := s.Check(ctx); err == errOff {
			return ipc.Response{IsError: true, Text: "off"}
		}
		return s.view() // a failed check is not an error: last_ok says when one worked
	case MethodSet:
		var in struct {
			On *bool `json:"on"`
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || in.On == nil {
			return ipc.Response{IsError: true, Text: "invalid arguments"}
		}
		s.SetOn(*in.On)
		return s.view()
	case MethodLater:
		s.Later()
		return s.view()
	case MethodInstall:
		switch err := s.Install(); err {
		case ErrNothing:
			return ipc.Response{IsError: true, Text: "nothing"}
		case ErrNotHere:
			return ipc.Response{IsError: true, Text: "not_here"}
		}
		return s.view()
	case MethodSeen:
		s.Seen()
		return s.view()
	}
	return ipc.Response{IsError: true, Text: "unknown method"}
}

// Note is wa_status's line for the AI: the newer version, or "" when there
// is none. Nothing from the release's own text reaches the AI.
func (s *Service) Note() string { return s.Available() }
