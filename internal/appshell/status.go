package appshell

// What the window tells a person about the states around the core: start at
// sign-in, config.json with a mistake, and the Send card in the chat.

import (
	"context"
	"encoding/json"
	"os/exec"

	"halyard/internal/config"
	"halyard/internal/setup"
	"halyard/internal/tools"
)

// ---------- start at sign-in (internal/setup/autostart.go) ----------

// autostartFor is the start-at-sign-in definition of this install: the
// daemon next to the window, exactly as `halyard setup --autostart on`
// builds it, so both see the same state.
func (s *Shell) autostartFor() (setup.Autostart, bool) {
	if s.Setup == nil || s.NoAutostart {
		return setup.Autostart{}, false
	}
	a, err := setup.AutostartFor(s.Setup.Env, DaemonPath(s.Bin), nil)
	return a, err == nil
}

// autostartState is the page's {available, on}. on is null when the file
// on disk is not the one this install would write (another install folder,
// say): the page then claims neither on nor off.
func (s *Shell) autostartState() map[string]any {
	a, ok := s.autostartFor()
	if !ok {
		return map[string]any{"available": false, "on": nil}
	}
	// start at sign-in that is on with an older Halyard's definition is
	// brought up to date once per window, without a question
	s.autoOnce.Do(func() { _, _ = setup.UpdateAutostart(a, s.run) })
	st, err := setup.CheckAutostart(a)
	var on any
	switch {
	case err != nil:
	case st == setup.AutostartInstalled:
		on = true
	case st == setup.AutostartAbsent:
		on = false
	}
	return map[string]any{"available": true, "on": on}
}

// run runs one autostart command (schtasks on Windows) without a console
// window. Tests set Run to a stand-in: no real task is ever registered.
func (s *Shell) run(argv []string) error {
	if s.Run != nil {
		return s.Run(argv)
	}
	if len(argv) == 0 {
		return nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	detach(cmd)
	return cmd.Run()
}

// opSetAutostart switches start at sign-in on or off. It needs no
// confirmation: it changes when the background program starts, not what
// the AI may read or send. The answer says what is true afterwards.
func (s *Shell) opSetAutostart(_ context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		On *bool `json:"on"`
	}
	if e := decode(raw, &in); e != nil || in.On == nil {
		return nil, fail(codeInvalid, "")
	}
	a, ok := s.autostartFor()
	if !ok {
		return result(fail(codeNotAvailable, "")), nil
	}
	err := setup.SetAutostart(a, *in.On, s.run)
	st := s.autostartState()
	if err != nil {
		if *in.On {
			// the file may be there while the task was refused: say off
			_ = setup.SetAutostart(a, false, s.run)
			st = s.autostartState()
		}
		m := result(fail(codeInternal, "autostart"))
		m["on"] = st["on"]
		return m, nil
	}
	s.emit(Event{"type": "state"})
	m := result(nil)
	m["on"] = st["on"]
	return m, nil
}

// ---------- config.json ----------

// configState is the page's {state: ok|missing|broken|unknown, path, line,
// column, detail}. A broken config.json blocks reading for the AI, never
// archiving. The daemon's own reading wins; while it does not answer (or
// is too old to know owner.config) the window reads the file itself, as
// `halyard doctor` does.
func (s *Shell) configState(ctx context.Context, running bool) map[string]any {
	var cs config.State
	got := false
	if running {
		got = s.callJSON(ctx, tools.OwnerConfig, nil, &cs) == nil
	}
	if !got && s.ConfigPath != "" {
		cs, got = config.Check(s.ConfigPath), true
	}
	if !got {
		return map[string]any{"state": "unknown"}
	}
	out := map[string]any{"state": cs.State}
	if cs.State != tools.ConfigOK && cs.State != tools.ConfigMissing && cs.State != tools.ConfigBroken {
		out["state"] = "unknown"
	}
	if cs.State == tools.ConfigBroken {
		path := cs.Path
		if path == "" {
			path = s.ConfigPath
		}
		out["path"], out["line"], out["column"], out["detail"] = path, cs.Line, cs.Column, cs.Error
	}
	return out
}

// ---------- the Send card in the chat ----------

// The daemon's switch for the Send card (tools.CardGet and tools.CardSet,
// docs/DESIGN.md): card.get answers {"switch": "on"|"off"|"", "checked":
// [client names], "since": unix seconds}; while the switch is "" (never
// switched) the card is on only in the checked AI clients. card.set takes {"on": bool}, acts at once and answers a
// policy result ("on", "off", "unchanged"). Only a daemon that answers
// "unknown method" has no card: the page then says this version has none.
// Any other error means the switch could not be read, and the page says
// that instead of guessing.

// cardSetting is approval.CardSetting (On is for the asking connection's AI
// client; the window has none, so it reads Switch).
type cardSetting struct {
	Switch  string   `json:"switch"`  // "on", "off", "": never switched
	Checked []string `json:"checked"` // the AI clients the card is on for while never switched
	Since   int64    `json:"since"`   // Unix seconds of the switch in force; 0: never switched
}

type cardIn struct {
	On bool `json:"on"`
}

// opCard is the page's {available, unreadable, on, chosen, checked, since}:
// on is the person's switch, chosen whether they ever switched it (while not,
// the card is on only in the checked AI clients), since in milliseconds or
// null. available is false only for a daemon without the card ("unknown
// method"); unreadable is true when the daemon has it but its state could
// not be read, and then on and chosen are null.
func (s *Shell) opCard(ctx context.Context, _ json.RawMessage) (any, *Error) {
	var cs cardSetting
	if e := s.callJSON(ctx, tools.CardGet, nil, &cs); e != nil {
		switch {
		case e.Code == codeStopped:
			return nil, e
		case e.unknownMethod:
			return map[string]any{"available": false, "unreadable": false, "on": false, "chosen": false, "checked": []string{}, "since": nil}, nil
		}
		return map[string]any{"available": true, "unreadable": true, "on": nil, "chosen": nil, "checked": []string{}, "since": nil}, nil
	}
	var since any
	if cs.Since > 0 {
		since = cs.Since * 1000
	}
	if cs.Checked == nil {
		cs.Checked = []string{}
	}
	return map[string]any{"available": true, "unreadable": false, "on": cs.Switch == "on", "chosen": cs.Switch != "", "checked": cs.Checked, "since": since}, nil
}

// opSetCard switches the Send card on or off. The page asks for one
// confirmation before switching it on (a press can then also come from the
// chat); switching it off needs none. The answer is checked against the
// switch the daemon then has in force.
func (s *Shell) opSetCard(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		On *bool `json:"on"`
	}
	if e := decode(raw, &in); e != nil || in.On == nil {
		return nil, fail(codeInvalid, "")
	}
	var res policyResult
	if e := s.callJSON(ctx, tools.CardSet, cardIn{On: *in.On}, &res); e != nil {
		return result(e), nil
	}
	var cs cardSetting
	if e := s.callJSON(ctx, tools.CardGet, nil, &cs); e != nil {
		return result(e), nil
	}
	if (cs.Switch == "on") != *in.On || cs.Switch == "" {
		return result(fail(codeNotPending, "changed")), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}
