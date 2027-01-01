package approval

import (
	"errors"
	"testing"
)

// Hiding codes and card numbers is protected exactly like private reading:
// on by default, switched off only with its own signed action over the
// account, switched on freely, audited, and a damaged or foreign row means
// hidden.

func (g *rig) codesShown() {
	g.t.Helper()
	res, err := g.m.HidingOffRequest(ctx())
	if err != nil || res.State != "needs_approval" || res.Pending.Kind != KindCodesShown {
		g.t.Fatalf("off request: %+v %v", res, err)
	}
	out, err := g.approveView(res.Pending)
	if err != nil || out.State != "done" {
		g.t.Fatalf("off approve: %+v %v", out, err)
	}
}

func TestHidingIsOnByDefault(t *testing.T) {
	g := newRig(t)
	if h := g.m.HidingGet(ctx()); !h.Hidden || h.Damaged {
		t.Fatalf("default: %+v", h)
	}
}

func TestHidingOffNeedsItsOwnPress(t *testing.T) {
	g := newRig(t)
	if _, err := g.m.Request(ctx(), KindCodesShown, "x", own); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatalf("generic request: %v", err)
	}
	res, err := g.m.HidingOffRequest(ctx())
	if err != nil || res.Pending == nil || res.Pending.Fields["account"] != own {
		t.Fatalf("request: %+v %v", res, err)
	}
	v := res.Pending
	a := g.action(v.ID)
	// a hash of the same id, nonce and fields under another label
	// serves nothing; private reading's label has exactly the same field
	for _, k := range []Kind{KindReadingVisible, KindDisconnect, KindResume, KindSend} {
		x := &Action{Kind: k, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: make([]string, len(fieldNames[k]))}
		x.Fields[0] = own
		if k == KindResume {
			x.Fields[1] = "1"
		}
		if k == KindSend {
			x.Fields[len(x.Fields)-1] = "0"
		}
		xh, _ := x.HashHex()
		if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: xh, Token: v.Token, Place: PlaceWindow}); err == nil {
			t.Fatalf("a %s hash switched hiding off", k)
		}
	}
	if !g.m.HidingGet(ctx()).Hidden {
		t.Fatal("off before a valid press")
	}
	if _, err := g.approveView(v); err != nil {
		t.Fatal(err)
	}
	if h := g.m.HidingGet(ctx()); h.Hidden || h.Account != own {
		t.Fatalf("after approval: %+v", h)
	}
	if _, err := g.m.HidingOffRequest(ctx()); !errors.Is(err, ErrAlreadyShown) {
		t.Fatalf("second request: %v", err)
	}
	if !contains(g.auditKinds(), AuditHidingOff) {
		t.Fatal("no audit entry")
	}
	// a replayed assertion finds no action
	if _, err := g.m.Approve(ctx(), ownerPress(v)); !errors.Is(err, ErrUsed) {
		t.Fatalf("replay: %v", err)
	}
	// switching private reading off does not show codes, and the other way round
	if !g.m.PrivacyGet(ctx()).Private {
		t.Fatal("showing codes switched private reading off")
	}
}

func TestPrivateOffDoesNotShowCodes(t *testing.T) {
	g := newRig(t)
	g.switchOff()
	if !g.m.HidingGet(ctx()).Hidden {
		t.Fatal("switching private reading off showed codes")
	}
}

func TestHidingOnNeedsNoPress(t *testing.T) {
	g := newRig(t)
	g.codesShown()
	res, err := g.m.HidingOn(ctx())
	if err != nil || res.State != "applied" {
		t.Fatalf("on: %+v %v", res, err)
	}
	if !g.m.HidingGet(ctx()).Hidden {
		t.Fatal("still shown after switching on")
	}
	if res, _ := g.m.HidingOn(ctx()); res.State != "unchanged" {
		t.Fatalf("second on: %+v", res)
	}
	if !contains(g.auditKinds(), AuditHidingOn) {
		t.Fatal("no audit entry")
	}
}

func TestHidingOffIsBoundToTheAccount(t *testing.T) {
	g := newRig(t)
	res, _ := g.m.HidingOffRequest(ctx())
	g.account = bob // another account linked before the approval
	if out, err := g.approveView(res.Pending); err != nil || out.State != "failed" {
		t.Fatalf("approve after relink: %+v %v", out, err)
	}
	if !g.m.HidingGet(ctx()).Hidden {
		t.Fatal("switched off for another account")
	}
	g.account = ""
	g.codesShown()
	g.account = bob // relinked afterwards: the signed setting does not carry over
	if !g.m.HidingGet(ctx()).Hidden {
		t.Fatal("setting carried over to another account")
	}
}

func TestDamagedHidingMeansHidden(t *testing.T) {
	for _, row := range []string{
		`INSERT INTO output_hiding (at, shown, account, action) VALUES (1, 1, '` + own + `', NULL)`, // no signed action
		`INSERT INTO output_hiding (at, shown, account, action) VALUES (1, 1, '', 'x')`,             // no account
		`INSERT INTO output_hiding (at, shown, account, action) VALUES (1, 2, '` + own + `', 'x')`,  // not a known value
	} {
		g := newRig(t)
		if _, err := g.db.Exec(row); err != nil {
			t.Fatal(err)
		}
		if h := g.m.HidingGet(ctx()); !h.Hidden || !h.Damaged {
			t.Fatalf("%s: %+v", row, h)
		}
	}
}
