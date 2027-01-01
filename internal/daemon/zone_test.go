package daemon

import (
	"testing"
	"time"
	_ "time/tzdata"

	"halyard/internal/config"
)

// The Windows zone rules become a time.Location that gives the
// same local time as the IANA zone, across daylight-saving changes, in
// both hemispheres and for half-hour and no-DST zones.
func TestWindowsZoneRulesMatchIANA(t *testing.T) {
	cases := []struct {
		iana string
		z    winZone
	}{
		{"America/Los_Angeles", winZone{Bias: 480, DstBias: -60, Std: winRule{Month: 11, Week: 1, Hour: 2}, Dst: winRule{Month: 3, Week: 2, Hour: 2}}},
		{"Europe/Berlin", winZone{Bias: -60, DstBias: -60, Std: winRule{Month: 10, Week: 5, Hour: 3}, Dst: winRule{Month: 3, Week: 5, Hour: 2}}},
		{"Australia/Sydney", winZone{Bias: -600, DstBias: -60, Std: winRule{Month: 4, Week: 1, Hour: 3}, Dst: winRule{Month: 10, Week: 1, Hour: 2}}},
		{"Europe/Istanbul", winZone{Bias: -180}},
		{"Asia/Kolkata", winZone{Bias: -330}},
	}
	for _, c := range cases {
		want, err := time.LoadLocation(c.iana)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.z.location()
		if err != nil {
			t.Fatalf("%s: %v (rule %s)", c.iana, err, c.z.posix())
		}
		for at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC); at.Year() < 2028; at = at.Add(97 * time.Minute) {
			if g, w := at.In(got).Format("2006-01-02 15:04"), at.In(want).Format("2006-01-02 15:04"); g != w {
				t.Fatalf("%s at %s UTC: %s, want %s (rule %s)", c.iana, at.Format(time.RFC3339), g, w, c.z.posix())
			}
		}
	}
}

// When the system zone changes, the reader's zone changes with it; while
// it stays, nothing is rebuilt; a zone set in config.json still wins.
func TestZoneChangeIsPickedUp(t *testing.T) {
	t.Cleanup(func() { config.SetSystemZone(nil) })
	e := newEnv(t, "")
	ist := winZone{Bias: -180}
	la := winZone{Bias: 480, DstBias: -60, Std: winRule{Month: 11, Week: 1, Hour: 2}, Dst: winRule{Month: 3, Week: 2, Hour: 2}}
	builds := 0
	source := func(z winZone, id string) func() (string, func() (*time.Location, error), bool) {
		return func() (string, func() (*time.Location, error), bool) {
			return id, func() (*time.Location, error) { builds++; return z.location() }, true
		}
	}
	at := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	last := e.d.checkZone("start", source(ist, "start"))
	if builds != 0 || last != "start" {
		t.Fatal("an unchanged zone was rebuilt")
	}
	last = e.d.checkZone(last, source(la, "la"))
	if last != "la" || builds != 1 {
		t.Fatalf("the change was not taken: %q %d", last, builds)
	}
	if got := at.In((&config.Config{}).Location()).Format("15:04"); got != "05:00" {
		t.Fatalf("after the change the reader's zone gives %s, want 05:00", got)
	}
	if got := at.In((&config.Config{Timezone: "Europe/Istanbul"}).Location()).Format("15:04"); got != "15:00" {
		t.Fatalf("a configured zone did not win: %s", got)
	}
	if e.d.checkZone(last, source(la, "la")) != "la" || builds != 1 {
		t.Fatal("rebuilt without a change")
	}
}
