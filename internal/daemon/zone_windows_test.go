//go:build windows

package daemon

import (
	"testing"
	"time"
)

// The zone read from Windows now gives the same local time as Go's own
// time.Local, which Go read from Windows at start: the zone the daemon
// switches to after a change is built the same way.
func TestSystemZoneMatchesGoLocal(t *testing.T) {
	id, build, ok := systemZone()
	if !ok || id == "" {
		t.Fatal("cannot read the Windows time zone")
	}
	loc, err := build()
	if err != nil {
		t.Fatal(err)
	}
	for at := time.Now().AddDate(-1, 0, 0); at.Before(time.Now().AddDate(1, 0, 0)); at = at.Add(13 * time.Hour) {
		if g, w := at.In(loc).Format("2006-01-02 15:04"), at.In(time.Local).Format("2006-01-02 15:04"); g != w {
			t.Fatalf("at %s: %s, Go's time.Local %s", at.UTC().Format(time.RFC3339), g, w)
		}
	}
}
