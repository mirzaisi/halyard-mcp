package appshell

import (
	"context"
	"encoding/json"
	"time"
)

// The daemon on main has no app.watch (docs/APP_UI.md); until it does, the
// window asks for the state and the pending drafts every Poll and sends the
// page the events app.watch would: state, draft.new, draft.outcome. While
// nothing changes it asks less often, up to every maxQuiet Polls; the first
// change brings it back to every Poll.

// maxQuiet is how many Polls the watch loop waits at most while nothing
// changes. Kept small: this loop is how a new waiting draft and a lost
// connection reach the window, so the quiet wait (4 s at the default Poll)
// only halves the idle asking and never delays them by much.
const maxQuiet = 2

func (s *Shell) opWatch(ctx context.Context, _ json.RawMessage) (any, *Error) {
	s.watchOnce.Do(func() {
		s.mu.Lock()
		s.stop = make(chan struct{})
		stop := s.stop
		s.mu.Unlock()
		go s.watch(stop)
	})
	return result(nil), nil
}

// watchKey is what of a state the watch loop compares: all of it but the
// link's two times. last_message_at moves with every message that arrives,
// and the page leaves both out of what makes it redraw (app.js facts), so a
// state event for them only made the page ask the whole state again on
// every Poll while messages came in (review-4 m4).
func watchKey(st map[string]any) string {
	if lk, ok := st["link"].(map[string]any); ok {
		c := make(map[string]any, len(st))
		for k, v := range st {
			c[k] = v
		}
		l := make(map[string]any, len(lk))
		for k, v := range lk {
			if k != "last_message_at" && k != "phone_seen_at" {
				l[k] = v
			}
		}
		c["link"] = l
		st = c
	}
	b, _ := json.Marshal(st)
	return string(b)
}

func (s *Shell) watch(stop chan struct{}) {
	every := s.Poll
	if every <= 0 {
		every = 2 * time.Second
	}
	wait := every
	t := time.NewTimer(wait)
	defer t.Stop()
	var last string
	ids := map[string]bool{}
	first := true
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		changed := false
		if st := watchKey(s.state(ctx)); st != last {
			if !first {
				s.emit(Event{"type": "state"})
				changed = true
			}
			last = st
		}
		if ds, e := s.drafts(ctx); e == nil {
			now := map[string]bool{}
			for _, d := range ds {
				if d.State != "pending" {
					continue
				}
				now[d.ID] = true
				if !ids[d.ID] && !first {
					s.emit(Event{"type": "draft.new", "id": d.ID})
					changed = true
				}
			}
			for id := range ids {
				if !now[id] {
					s.emit(Event{"type": "draft.outcome", "id": id})
					changed = true
				}
			}
			ids = now
		}
		cancel()
		first = false
		if changed {
			wait = every
		} else {
			wait = min(wait*2, maxQuiet*every)
		}
		t.Reset(wait)
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}
