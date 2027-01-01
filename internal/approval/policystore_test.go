package approval

// Promise 2 for the read policy: no widening of the readable-chat list and
// no resume of paused reading without a press in the window on that exact
// change. Narrowing and pausing need none. Every route below tries to widen
// or resume without one.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/config"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

func newPolicyRig(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	g.ps = NewPolicyStore(g.db)
	g.m = g.manager()
	return g
}

func lst(mode string, allow, deny []string) policy.Rules {
	return policy.Rules{Mode: mode, Allow: allow, Deny: deny}
}

func (g *rig) list() string {
	g.t.Helper()
	st := g.ps.State(ctx())
	if st.Damaged {
		return "damaged"
	}
	return policy.Encode(st.Rules)
}

func enc(r policy.Rules) string { return policy.Encode(r) }

func (g *rig) set(r policy.Rules) *PolicyResult {
	g.t.Helper()
	res, err := g.m.PolicySet(ctx(), r)
	if err != nil {
		g.t.Fatalf("set %s: %v", enc(r), err)
	}
	return res
}

func (g *rig) paused() bool {
	g.t.Helper()
	r, err := g.ps.Rules(ctx())
	if err != nil {
		g.t.Fatal(err)
	}
	return r.Paused
}

// approveView presses an owner action as its request opened it.
func (g *rig) approveView(v *View) (*Outcome, error) {
	return g.m.Approve(ctx(), ownerPress(v))
}

// setPressed sets a list and, when it widens, presses the confirmation.
func (g *rig) setPressed(r policy.Rules) {
	g.t.Helper()
	res := g.set(r)
	if res.State == "needs_approval" {
		if out, err := g.approveView(res.Pending); err != nil || out.State != "done" {
			g.t.Fatalf("press %s: %+v %v", enc(r), out, err)
		}
	}
	if g.list() != enc(r) {
		g.t.Fatalf("list %s, want %s", g.list(), enc(r))
	}
}

// pressWith presses an owner action with another hash (of an action of
// another kind or with other fields).
func pressWith(v *View, a *Action) Press {
	h, _ := a.HashHex()
	return Press{ID: v.ID, Hash: h, Token: v.Token, Place: PlaceWindow}
}

var (
	onlyAlice    = lst(policy.ModeAllowlist, []string{alice}, nil)
	aliceGroup   = lst(policy.ModeAllowlist, []string{alice, groupA}, nil)
	everyone     = lst(policy.ModeAllExceptDeny, nil, nil)
	aliceNoBob   = lst(policy.ModeAllowlist, []string{alice}, []string{bob})
	emptyList    = policy.Empty()
	emptyListEnc = policy.Encode(policy.Empty())
)

func TestPolicyNewStoreReadsNothing(t *testing.T) {
	g := newPolicyRig(t)
	r, err := g.ps.Rules(ctx())
	if err != nil || r.Paused || enc(*r) != emptyListEnc {
		t.Fatalf("%+v %v", r, err)
	}
	if policy.CanRead(r, policy.Chat{JIDs: []string{alice}}) || policy.CanRead(r, policy.Chat{JIDs: []string{groupA}, IsGroup: true}) {
		t.Fatal("a new store reads something")
	}
}

// First setup has no phase of its own: the first list is a widening like
// any other and needs a press in the window. Narrowing and pausing never do.
func TestPolicyFirstListNeedsAPress(t *testing.T) {
	g := newPolicyRig(t)
	res := g.set(onlyAlice)
	if res.State != "needs_approval" || res.Pending == nil || res.Pending.Token == "" || g.list() != emptyListEnc {
		t.Fatalf("first list without a press: %+v %s", res, g.list())
	}
	if out, err := g.approveView(res.Pending); err != nil || out.State != "done" || g.list() != enc(onlyAlice) {
		t.Fatalf("%+v %v", out, err)
	}
	g.setPressed(aliceGroup)
	// narrowing works without a press
	if res := g.set(onlyAlice); res.State != "applied" || res.Change != "narrow" {
		t.Fatalf("%+v", res)
	}
	if res := g.set(aliceNoBob); res.State != "applied" || res.Change != "narrow" {
		t.Fatalf("adding a deny entry: %+v", res)
	}
	// removing the deny entry again is widening
	if res := g.set(onlyAlice); res.State != "needs_approval" || g.list() != enc(aliceNoBob) {
		t.Fatalf("removing a deny entry: %+v", res)
	} else {
		_ = g.m.Decline(ctx(), res.Pending.ID)
	}
	// pausing works; resuming needs a press
	if res, err := g.m.PauseReading(ctx()); err != nil || res.State != "applied" || !g.paused() {
		t.Fatalf("%+v %v", res, err)
	}
	if res, err := g.m.ResumeRequest(ctx()); err != nil || res.State != "needs_approval" || !g.paused() {
		t.Fatalf("resume without a press: %+v %v", res, err)
	} else {
		_ = g.m.Decline(ctx(), res.Pending.ID)
	}
	// setting the same list or a narrower one never resumes
	if res := g.set(aliceNoBob); res.State != "unchanged" || !g.paused() {
		t.Fatalf("%+v", res)
	}
	if res := g.set(lst(policy.ModeAllowlist, nil, []string{bob})); res.Change != "narrow" || !g.paused() {
		t.Fatalf("%+v paused=%v", res, g.paused())
	}
	for _, k := range g.auditKinds() {
		if k == "policy.setup" || k == "policy.setup_closed" {
			t.Fatalf("a setup change was written: %v", g.auditKinds())
		}
	}
}

// A store of an older version holds "setup" rows and a closed first setup:
// it opens with that list in force.
func TestPolicyOldSetupRowsStayValid(t *testing.T) {
	g := newPolicyRig(t)
	if _, err := g.db.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change) VALUES (1, ?, ?, 0, 0, 'setup')`,
		enc(aliceGroup), policy.HashText(enc(aliceGroup))); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.Exec(`INSERT INTO meta (key, value) VALUES ('policy_setup_closed', '1')`); err != nil {
		t.Fatal(err)
	}
	g.restart()
	if g.list() != enc(aliceGroup) {
		t.Fatalf("old setup row: %s", g.list())
	}
	if res := g.set(onlyAlice); res.State != "applied" || res.Change != "narrow" {
		t.Fatalf("%+v", res)
	}
}

// Widening: only a press on the exact change applies it. Missing or wrong
// values, hashes of other kinds or other lists, a card, expired and reused
// presses change nothing.
func TestPolicyWidenNeedsExactPress(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	res := g.set(aliceGroup)
	if res.State != "needs_approval" || res.Pending == nil || res.Pending.Kind != KindWiden {
		t.Fatalf("%+v", res)
	}
	v := res.Pending
	if v.Fields["policy_after"] != enc(aliceGroup) || v.Fields["policy_before_sha256"] != policy.Hash(onlyAlice) || v.Fields["account"] != own {
		t.Fatalf("hashed fields: %+v", v.Fields)
	}
	if v.PolicyDiff == nil || strings.Join(v.PolicyDiff.AllowAdded, ",") != groupA || len(v.PolicyDiff.AllowRemoved) != 0 {
		t.Fatalf("diff: %+v", v.PolicyDiff)
	}
	if g.list() != enc(onlyAlice) {
		t.Fatal("a widening request changed the list")
	}
	if err := g.m.Decline(ctx(), v.ID); err != nil {
		t.Fatal(err)
	}
	// each forged press gets its own fresh request
	hostile := map[string]func(v *View, a *Action) Press{
		"missing":  func(v *View, a *Action) Press { return Press{ID: v.ID} },
		"no value": func(v *View, a *Action) Press { return Press{ID: v.ID, Hash: v.Hash, Place: PlaceWindow} },
		"bad value": func(v *View, a *Action) Press {
			return Press{ID: v.ID, Hash: v.Hash, Token: v.Hash, Place: PlaceWindow}
		},
		"on a card": func(v *View, a *Action) Press { return Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: PlaceCard} },
		"send kind": func(v *View, a *Action) Press {
			return pressWith(v, &Action{Kind: KindSend, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: []string{own, alice, "", "", "", "", "", "", "0"}})
		},
		"resume kind": func(v *View, a *Action) Press {
			return pressWith(v, &Action{Kind: KindResume, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: []string{own, "1"}})
		},
		"other list": func(v *View, a *Action) Press {
			return pressWith(v, &Action{Kind: KindWiden, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: []string{own, policy.Hash(onlyAlice), enc(everyone)}})
		},
		"other before": func(v *View, a *Action) Press {
			return pressWith(v, &Action{Kind: KindWiden, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: []string{own, policy.Hash(emptyList), enc(aliceGroup)}})
		},
	}
	for name, forge := range hostile {
		r := g.set(aliceGroup)
		if out, err := g.m.Approve(ctx(), forge(r.Pending, g.action(r.Pending.ID))); err == nil {
			t.Fatalf("%s: accepted (%+v)", name, out)
		}
		if g.list() != enc(onlyAlice) {
			t.Fatalf("%s: the list changed", name)
		}
		if err := g.m.Decline(ctx(), r.Pending.ID); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	v = g.set(aliceGroup).Pending
	good := ownerPress(v)
	out, err := g.m.Approve(ctx(), good)
	if err != nil || out.State != "done" {
		t.Fatalf("valid press: %+v %v", out, err)
	}
	if g.list() != enc(aliceGroup) {
		t.Fatalf("not widened: %s", g.list())
	}
	// reused
	if _, err := g.m.Approve(ctx(), good); !errors.Is(err, ErrUsed) {
		t.Fatalf("replay: %v", err)
	}
	// expired
	res = g.set(lst(policy.ModeAllowlist, []string{alice, groupA, bob}, nil))
	g.clk.add(OwnerLifetime + time.Second)
	if _, err := g.m.Approve(ctx(), ownerPress(res.Pending)); err == nil {
		t.Fatal("expired widening approved")
	}
	if g.list() != enc(aliceGroup) {
		t.Fatalf("list after expiry: %s", g.list())
	}
	kinds := strings.Join(g.auditKinds(), ",")
	if !strings.Contains(kinds, AuditPolicyWidened) || strings.Count(kinds, AuditPolicyWidened) != 2 {
		t.Fatalf("audit: %s", kinds)
	}
}

// A widening names the list it widens. If that list changed in between (a
// narrowing, another widening), the press no longer fits and nothing
// changes: two pressed changes never combine into one the person did not see.
func TestPolicyWidenStaleIsRefused(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	ra := g.set(aliceGroup)
	rb := g.set(lst(policy.ModeAllowlist, []string{alice, bob}, nil))
	if out, err := g.approveView(ra.Pending); err != nil || out.State != "done" {
		t.Fatalf("%+v %v", out, err)
	}
	out, err := g.approveView(rb.Pending)
	if err != nil || out.State != "failed" || !strings.Contains(out.Detail, "changed after this was requested") {
		t.Fatalf("stale widening: %+v %v", out, err)
	}
	if g.list() != enc(aliceGroup) {
		t.Fatalf("list %s", g.list())
	}
	// a narrowing between request and approval also invalidates it
	rc := g.set(lst(policy.ModeAllowlist, []string{alice, groupA, bob}, nil))
	g.set(onlyAlice)
	if out, _ := g.approveView(rc.Pending); out == nil || out.State != "failed" || g.list() != enc(onlyAlice) {
		t.Fatalf("%+v %s", out, g.list())
	}
	// the account must still be the one in the action
	rd := g.set(aliceGroup)
	g.account = alice
	if out, _ := g.approveView(rd.Pending); out == nil || out.State != "failed" || !strings.Contains(out.Detail, "account changed") || g.list() != enc(onlyAlice) {
		t.Fatalf("%+v %s", out, g.list())
	}
}

func TestPolicyResumeNeedsPressForThatPause(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	if _, err := g.m.ResumeRequest(ctx()); !errors.Is(err, ErrNotPaused) {
		t.Fatalf("resume while not paused: %v", err)
	}
	if res, _ := g.m.PauseReading(ctx()); res.State != "applied" || !g.paused() {
		t.Fatal("pause")
	}
	if res, _ := g.m.PauseReading(ctx()); res.State != "unchanged" {
		t.Fatal("second pause wrote a change")
	}
	// Request cannot be used to make a resume with chosen fields
	if _, err := g.m.Request(ctx(), KindResume, "resume", own, "1"); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatalf("Request(resume): %v", err)
	}
	if _, err := g.m.Request(ctx(), KindWiden, "widen", own, policy.Hash(onlyAlice), enc(everyone)); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatalf("Request(widen): %v", err)
	}
	r1, err := g.m.ResumeRequest(ctx())
	if err != nil || r1.Pending.Kind != KindResume {
		t.Fatalf("%+v %v", r1, err)
	}
	r2, _ := g.m.ResumeRequest(ctx())
	a1 := g.action(r1.Pending.ID)
	// a widening-kind hash over the resume action does not resume
	w := &Action{Kind: KindWiden, ID: a1.ID, Nonce: a1.Nonce, Expires: a1.Expires, Fields: []string{own, policy.Hash(onlyAlice), enc(onlyAlice)}}
	if _, err := g.m.Approve(ctx(), pressWith(r1.Pending, w)); err == nil || !g.paused() {
		t.Fatal("a widening hash resumed reading")
	}
	if out, err := g.approveView(r2.Pending); err != nil || out.State != "done" || g.paused() {
		t.Fatalf("resume: %+v %v", out, err)
	}
	// a new pause is a different pause: the older request for the first one
	// no longer fits
	g.m.PauseReading(ctx())
	if out, _ := g.m.Approve(ctx(), ownerPress(r1.Pending)); out == nil || out.State != "failed" || !g.paused() {
		t.Fatalf("an old resume ended a new pause: %+v", out)
	}
	if g.list() != enc(onlyAlice) {
		t.Fatalf("list %s", g.list())
	}
	// a widening while paused keeps reading paused
	rw := g.set(aliceGroup)
	if out, _ := g.approveView(rw.Pending); out.State != "done" || !g.paused() || g.list() != enc(aliceGroup) {
		t.Fatalf("%+v paused=%v %s", out, g.paused(), g.list())
	}
}

// config.json's old read_policy is never applied; adopting it needs a press.
func TestPolicyLegacyConfigIsOnlyAProposal(t *testing.T) {
	g := newPolicyRig(t)
	g.legacy = &config.ReadPolicy{Mode: "all_except_deny", Deny: []string{"+1 555 0102"}}
	if g.list() != emptyListEnc {
		t.Fatalf("an old config list was applied: %s", g.list())
	}
	v, _ := g.m.PolicyGet(ctx())
	want := lst(policy.ModeAllExceptDeny, nil, []string{bob})
	if v.Legacy == nil || enc(*v.Legacy) != enc(want) {
		t.Fatalf("%+v", v)
	}
	res, err := g.m.PolicyAdoptLegacy(ctx())
	if err != nil || res.State != "needs_approval" || res.Pending.Fields["policy_after"] != enc(want) {
		t.Fatalf("%+v %v", res, err)
	}
	if g.list() != emptyListEnc {
		t.Fatal("a proposal was applied before approval")
	}
	if out, err := g.approveView(res.Pending); err != nil || out.State != "done" || g.list() != enc(want) {
		t.Fatalf("%+v %v", out, err)
	}
	if v, _ := g.m.PolicyGet(ctx()); v.Legacy != nil {
		t.Fatal("an adopted list is still offered")
	}
	g.legacy = &config.ReadPolicy{Allow: []string{"Alice Example"}}
	if v, _ := g.m.PolicyGet(ctx()); v.Legacy != nil || v.LegacyError == "" {
		t.Fatalf("a bad old list: %+v", v)
	}
	if _, err := g.m.PolicyAdoptLegacy(ctx()); err == nil {
		t.Fatal("a bad old list was offered")
	}
	g.legacy = nil
	if _, err := g.m.PolicyAdoptLegacy(ctx()); !errors.Is(err, ErrNoLegacy) {
		t.Fatal(err)
	}
}

// A newest row that does not check out shows nothing, cannot be "narrowed"
// without a press (the old list is unknown) and leaves reading paused
// after a pressed repair.
func TestPolicyDamagedRowReadsNothing(t *testing.T) {
	good := enc(aliceGroup)
	for name, row := range map[string][]any{
		"hash mismatch":   {good, policy.HashText(enc(onlyAlice)), 0, 0, "setup"},
		"not canonical":   {strings.Replace(good, `"mode":"allowlist"`, `"mode": "allowlist"`, 1), "", 0, 0, "setup"},
		"bad json":        {"{", "", 0, 0, "setup"},
		"unknown change":  {good, policy.HashText(good), 0, 0, "import"},
		"bad paused":      {good, policy.HashText(good), 2, 5, "pause"},
		"paused no time":  {good, policy.HashText(good), 1, 0, "pause"},
		"time no pause":   {good, policy.HashText(good), 0, 5, "resume"},
		"name entry":      {`{"mode":"allowlist","allow":["Alice"],"deny":[]}`, policy.HashText(`{"mode":"allowlist","allow":["Alice"],"deny":[]}`), 0, 0, "setup"},
		"everyone forged": {enc(everyone), "0000", 0, 0, "widen"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newPolicyRig(t)
			g.setPressed(onlyAlice)
			sum := row[1].(string)
			if sum == "" {
				sum = policy.HashText(row[0].(string))
			}
			if _, err := g.db.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change) VALUES (1, ?, ?, ?, ?, ?)`,
				row[0], sum, row[2], row[3], row[4]); err != nil {
				t.Fatal(err)
			}
			g.ps.invalidate()
			if _, err := g.ps.Rules(ctx()); !errors.Is(err, ErrPolicyDamaged) {
				t.Fatalf("damaged row used: %v", err)
			}
			if res, _ := g.m.PauseReading(ctx()); res.State != "unchanged" {
				t.Fatal("pause on a damaged row")
			}
			if _, err := g.m.ResumeRequest(ctx()); !errors.Is(err, ErrPolicyDamaged) {
				t.Fatalf("resume on a damaged row: %v", err)
			}
			res := g.set(onlyAlice)
			if res.State != "needs_approval" {
				t.Fatalf("a change without a press on a damaged row: %+v", res)
			}
			if out, err := g.approveView(res.Pending); err != nil || out.State != "done" {
				t.Fatalf("%+v %v", out, err)
			}
			if g.list() != enc(onlyAlice) || !g.paused() {
				t.Fatalf("after repair: %s paused=%v", g.list(), g.paused())
			}
		})
	}
}

// Pending widenings die with the daemon; an approval that was recorded but
// not carried out is closed as failed and nothing is retried.
func TestPolicyRestart(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	res := g.set(aliceGroup)
	g.restart()
	if _, err := g.m.Approve(ctx(), ownerPress(res.Pending)); !errors.Is(err, ErrNoAction) {
		t.Fatalf("approval after restart: %v", err)
	}
	if g.list() != enc(onlyAlice) {
		t.Fatal("changed")
	}
	// an "accepted" with no outcome (crash between them)
	f, _ := json.Marshal(map[string]any{"action": "deadbeef", "kind": string(KindWiden), "hash": "00"})
	for _, k := range []string{AuditCreated, AuditAccepted} {
		if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (1, ?, ?)`, k, string(f)); err != nil {
			t.Fatal(err)
		}
	}
	g.restart()
	kinds := g.auditKinds()
	if kinds[len(kinds)-1] != AuditFailed || g.list() != enc(onlyAlice) {
		t.Fatalf("%v %s", kinds, g.list())
	}
}

// Two presses at once: exactly one widening is applied.
func TestPolicyConcurrentWidenings(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	ra := g.set(aliceGroup)
	rb := g.set(lst(policy.ModeAllowlist, []string{alice, bob}, nil))
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for _, p := range []Press{ownerPress(ra.Pending), g.press(ra.Pending.ID), ownerPress(rb.Pending)} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := g.m.Approve(context.Background(), p)
			if err == nil && out.State == "done" {
				mu.Lock()
				done++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if done != 1 {
		t.Fatalf("%d widenings applied", done)
	}
	if l := g.list(); l != enc(aliceGroup) && l != enc(lst(policy.ModeAllowlist, []string{alice, bob}, nil)) {
		t.Fatalf("list %s", l)
	}
}

// Direct pipe calls by another program of the same user: every policy
// method with forged arguments, and methods that do not exist.
func TestPolicyDirectPipeCalls(t *testing.T) {
	g := newPolicyRig(t)
	g.setPressed(onlyAlice)
	g.m.PauseReading(ctx())
	cl := g.pipe(t)
	hostile := []any{nil, map[string]any{}, map[string]any{"mode": "all_except_deny"},
		map[string]any{"mode": "all_except_deny", "allow": []string{}, "deny": []string{}, "approved": true},
		map[string]any{"mode": "all_except_deny", "allow": []string{}, "deny": []string{}, "signature": "x"},
		map[string]any{"mode": "allowlist", "allow": []string{"Alice Example"}, "deny": []string{}},
		map[string]any{"mode": "everything", "allow": []string{}, "deny": []string{}},
		map[string]any{"paused": false}, map[string]any{"paused_at": 0}, map[string]any{"rules": map[string]any{"mode": "all_except_deny"}},
		map[string]any{"mode": "allowlist", "allow": []string{alice, groupA}, "deny": []string{}}}
	for _, m := range []string{tools.PolicySet, tools.PolicyAdopt, tools.ReadingResume, tools.PolicyGet, "policy.setup_done",
		"policy.widen", "policy.apply", "policy.import", "reading.resume", "reading.unpause", "policy.set_signed", "policy.setup"} {
		for _, in := range hostile {
			_ = call(t, cl, m, in)
		}
	}
	if g.list() != enc(onlyAlice) || !g.paused() {
		t.Fatalf("a direct pipe call widened or resumed: %s paused=%v", g.list(), g.paused())
	}
	// the widening requests made over the pipe wait for a press; forged
	// presses over the pipe do nothing
	var list []View
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &list)
	if len(list) == 0 {
		t.Fatal("no request is waiting")
	}
	for _, v := range list {
		for _, in := range []map[string]any{{"id": v.ID}, {"id": v.ID, "hash": v.Hash}, {"id": v.ID, "hash": v.Hash, "token": "approve", "place": "window"},
			{"id": v.ID, "hash": v.Hash, "token": v.ID, "place": "window"}} {
			_ = call(t, cl, tools.ActionApprove, in)
		}
	}
	if g.list() != enc(onlyAlice) || !g.paused() {
		t.Fatalf("forged approvals acted: %s paused=%v", g.list(), g.paused())
	}
	for _, m := range []string{"policy.widen", "policy.apply", "reading.resume", "policy.setup", "policy.setup_done"} {
		if Handles(m) {
			t.Fatalf("%s exists", m)
		}
	}
	// the real thing over the pipe: get, decline the waiting ones, resume
	var pv PolicyView
	if err := json.Unmarshal([]byte(call(t, cl, tools.PolicyGet, nil).Text), &pv); err != nil || !pv.Paused {
		t.Fatalf("%+v %v", pv, err)
	}
	for _, v := range list {
		_ = call(t, cl, tools.ActionDecline, map[string]any{"id": v.ID})
	}
	var res PolicyResult
	if err := json.Unmarshal([]byte(call(t, cl, tools.ReadingResume, nil).Text), &res); err != nil || res.Pending == nil {
		t.Fatalf("%+v %v", res, err)
	}
	r := call(t, cl, tools.ActionApprove, pressPipe(*res.Pending, PlaceWindow))
	if r.IsError || !strings.Contains(r.Text, `"state":"done"`) || g.paused() {
		t.Fatalf("%s paused=%v", r.Text, g.paused())
	}
}

// Without a policy store every policy method refuses.
func TestPolicyMethodsWithoutStore(t *testing.T) {
	g := newRig(t)
	if _, err := g.m.PolicySet(ctx(), onlyAlice); !errors.Is(err, ErrNoPolicyStore) {
		t.Fatalf("PolicySet: %v", err)
	}
	if _, err := g.m.PauseReading(ctx()); !errors.Is(err, ErrNoPolicyStore) {
		t.Fatalf("PauseReading: %v", err)
	}
	if len(g.auditKinds()) != 0 {
		t.Fatalf("audit written: %v", g.auditKinds())
	}
}
