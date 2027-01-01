package appshell

import (
	"context"
	"encoding/json"
)

// The person changes a waiting draft's text in the window (docs/APP_UI.md
// "Presses"). The window sends the whole text as the page shows it, or asks
// for an earlier text (Undo: the AI's; Escape: the one before this edit),
// with the draft's id, the hash the page showed and the one-time value this
// window got when it opened the draft (kept here, never on the page). The
// daemon checks it like a press and keeps the change as a new revision with
// a new id, hash and value; nothing is sent.

type editIn struct {
	ID      string  `json:"id"`
	Hash    string  `json:"hash"`
	Text    *string `json:"text,omitempty"`
	Restore string  `json:"restore,omitempty"`
}

// editAnswer is approval.EditAnswer.
type editAnswer struct {
	Outcome string `json:"outcome"`
	View    *view  `json:"view"`
	Notice  bool   `json:"notice"`
	Char    string `json:"char"`
	State   string `json:"state"`
}

// MaxEditText caps the text one change carries (the daemon's limit is
// 64 KB of text in WhatsApp's form; a page message is at most MaxMessage).
const maxEditText = MaxMessage - 1024

// opEdit keeps the person's change of a draft this window opened. The answer
// is {ok, outcome, draft, notice} or {ok: false, error, reason, char}:
// outcome "edited" (draft is the new revision), "unchanged", or
// "changed_elsewhere" (a change on a card was kept first: draft is that
// revision and nothing of this one was kept).
func (s *Shell) opEdit(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in editIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	if (in.Text == nil) == (in.Restore == "") || (in.Text != nil && len(*in.Text) > maxEditText) {
		return nil, fail(codeInvalid, "")
	}
	s.mu.Lock()
	o, ok := s.opened[in.ID]
	s.mu.Unlock()
	if !ok {
		return s.whyNotOpened(ctx, in.ID), nil
	}
	if in.Hash == "" || in.Hash != o.view.Hash {
		return result(fail(codeNotPending, "changed")), nil
	}
	p := map[string]any{"id": o.view.ID, "hash": o.view.Hash, "token": o.token, "place": "window"}
	if in.Text != nil {
		p["text"] = *in.Text
	}
	if in.Restore != "" {
		p["restore"] = in.Restore
	}
	var a editAnswer
	if e := s.callJSON(ctx, "draft.edit", p, &a); e != nil {
		return result(e), nil
	}
	switch a.Outcome {
	case "unchanged":
		if a.View == nil {
			return result(fail(codeInternal, "bad_answer")), nil
		}
		v := *a.View
		v.Token = o.token
		return map[string]any{"ok": true, "outcome": a.Outcome, "draft": toDraft(v)}, nil
	case "edited", "changed_elsewhere":
		if a.View == nil || a.View.Token == "" || a.View.Kind != kindSend {
			return result(fail(codeInternal, "bad_answer")), nil
		}
		d := toDraft(*a.View)
		s.mu.Lock()
		// the old revision stays known until the list no longer has it, so a
		// press on it is told that it was changed (whyNotOpened)
		delete(s.opened, in.ID)
		s.opened[d.ID] = opened{view: *a.View, token: a.View.Token}
		if s.pending == nil {
			s.pending = map[string]Draft{}
		}
		s.pending[d.ID] = d
		s.mu.Unlock()
		s.emit(Event{"type": "draft.new", "id": d.ID})
		return map[string]any{"ok": a.Outcome == "edited", "outcome": a.Outcome, "draft": d, "notice": a.Notice}, nil
	}
	// refused: nothing was kept
	out := map[string]any{"ok": false, "error": codeNotPending, "reason": a.Outcome}
	if a.Char != "" {
		out["char"] = a.Char
	}
	switch a.Outcome {
	case "refused_char", "too_long", "empty", "secret", "no_earlier", "not_editable":
		out["error"] = "edit"
	case "expired":
		out["error"], out["reason"] = codeExpired, ""
	}
	// the draft ended meanwhile: the page shows how, as after a press
	if a.State != "" && a.State != "waiting" {
		if st, final := s.whyEnded(ctx, in.ID, nil); st != "" {
			s.ended(in.ID, st, final)
		}
	}
	return out, nil
}
