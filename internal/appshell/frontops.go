package appshell

// The setting "Open Halyard's window when my AI app cannot show the card"
// (internal/appshell/front): the window reads and writes it in its own
// process, in the data folder; halyard-mcp only reads it. On by default.

import (
	"context"
	"encoding/json"

	"halyard/internal/appshell/front"
)

// opFront answers {available, on}. Without a data folder (a test window)
// the setting is not available and the page shows no switch.
func (s *Shell) opFront(_ context.Context, raw json.RawMessage) (any, *Error) {
	if e := decode(raw, &struct{}{}); e != nil {
		return nil, e
	}
	if s.DataDir == "" {
		return map[string]any{"available": false, "on": true}, nil
	}
	return map[string]any{"available": true, "on": front.On(s.DataDir)}, nil
}

// opSetFront stores {on} and answers what is in force afterwards, read
// back from the file.
func (s *Shell) opSetFront(_ context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		On *bool `json:"on"`
	}
	if e := decode(raw, &in); e != nil || in.On == nil {
		return nil, fail(codeInvalid, "")
	}
	if s.DataDir == "" {
		return result(fail(codeNotAvailable, "")), nil
	}
	if err := front.Set(s.DataDir, *in.On); err != nil {
		m := result(fail(codeInternal, "front"))
		m["on"] = front.On(s.DataDir)
		return m, nil
	}
	m := result(nil)
	m["on"] = front.On(s.DataDir)
	return m, nil
}
