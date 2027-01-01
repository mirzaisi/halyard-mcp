package daemon

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"halyard/internal/config"
)

// Time zone changes while the daemon runs. Go reads the system
// time zone once per process, so after a flight, with Windows set to change
// the zone by itself, "today", dates and times would stay in the old zone
// until the daemon restarts, which can be weeks. zoneWatcher looks at the
// system zone every few minutes and, when it changed, gives the new zone
// to config.SetSystemZone, which the reader uses whenever config.json has
// no timezone of its own.

// zoneCheckEvery is how often the system time zone is looked at.
const zoneCheckEvery = 5 * time.Minute

// zoneWatcher runs until ctx ends. systemZone (zone_windows.go,
// zone_other.go) names the current zone and builds it.
func (d *Daemon) zoneWatcher(ctx context.Context) {
	last, _, ok := systemZone()
	if !ok {
		return
	}
	t := time.NewTicker(zoneCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		last = d.checkZone(last, systemZone)
	}
}

// checkZone compares the system zone with last and switches to it when it
// changed. It returns the zone id now in use.
func (d *Daemon) checkZone(last string, source func() (string, func() (*time.Location, error), bool)) string {
	id, build, ok := source()
	if !ok || id == last {
		return last
	}
	loc, err := build()
	if err != nil {
		d.Log.Warnf("the system time zone changed, but it cannot be read: %v", err)
		return last
	}
	config.SetSystemZone(loc)
	d.Log.Infof("the system time zone changed; dates and times now use the new zone (UTC offset now %s)", time.Now().In(loc).Format("-07:00"))
	return id
}

// winRule is a Windows daylight-saving date in "day in month" form:
// Week 1 to 5 (5 = the last such weekday of the month), Weekday 0 = Sunday,
// and the local wall time of the change.
type winRule struct {
	Month, Week, Weekday, Hour, Minute, Second int
}

// winZone is the part of a Windows TIME_ZONE_INFORMATION that decides the
// time: biases in minutes west of UTC, and the two dates (Std.Month 0: no
// daylight saving). As Go's own reading of the Windows zone does, this
// year's rules apply to every year.
type winZone struct {
	Bias, StdBias, DstBias int
	Std, Dst               winRule // Std: back to standard time; Dst: start of daylight saving
}

// posix is the zone as a POSIX TZ rule, for example "<+03>-3" or
// "<-08>8<-07>7,M3.2.0/2:00:00,M11.1.0/2:00:00". POSIX offsets, like
// Windows biases, count west of UTC.
func (z winZone) posix() string {
	if z.Std.Month == 0 || z.Dst.Month == 0 {
		return zoneName(z.Bias) + posixOffset(z.Bias)
	}
	std, dst := z.Bias+z.StdBias, z.Bias+z.DstBias
	rule := func(r winRule) string {
		w := r.Week
		if w < 1 || w > 5 {
			w = 5
		}
		return fmt.Sprintf("M%d.%d.%d/%d:%02d:%02d", r.Month, w, r.Weekday, r.Hour, r.Minute, r.Second)
	}
	return zoneName(std) + posixOffset(std) + zoneName(dst) + posixOffset(dst) + "," + rule(z.Dst) + "," + rule(z.Std)
}

// zoneName is a quoted POSIX zone name for a bias, such as <+0530>.
func zoneName(west int) string {
	east := -west
	sign := '+'
	if east < 0 {
		sign, east = '-', -east
	}
	if east%60 == 0 {
		return fmt.Sprintf("<%c%02d>", sign, east/60)
	}
	return fmt.Sprintf("<%c%02d%02d>", sign, east/60, east%60)
}

func posixOffset(west int) string {
	sign := ""
	if west < 0 {
		sign, west = "-", -west
	}
	if west%60 == 0 {
		return fmt.Sprintf("%s%d", sign, west/60)
	}
	return fmt.Sprintf("%s%d:%02d", sign, west/60, west%60)
}

// location builds a time.Location from the zone: a TZif version 2 file with
// no transitions and the POSIX rule as its footer, which Go applies to all
// times (time.LoadLocationFromTZData).
func (z winZone) location() (*time.Location, error) {
	west := z.Bias
	if z.Std.Month != 0 && z.Dst.Month != 0 {
		west += z.StdBias // ignored without daylight saving, as Windows does
	}
	return time.LoadLocationFromTZData("Local", tzifFooterOnly(-west*60, z.posix()))
}

// tzifFooterOnly is a TZif v2 file with one local time type (offset in
// seconds east of UTC), no transitions, and footer as the rule for all
// times (RFC 8536).
func tzifFooterOnly(offset int, footer string) []byte {
	block := func() []byte {
		b := []byte("TZif2")
		b = append(b, make([]byte, 15)...)
		for _, n := range []uint32{0, 0, 0, 0, 1, 4} { // isutcnt isstdcnt leapcnt timecnt typecnt charcnt
			b = binary.BigEndian.AppendUint32(b, n)
		}
		b = binary.BigEndian.AppendUint32(b, uint32(int32(offset)))
		b = append(b, 0, 0) // not daylight saving; abbreviation at 0
		return append(b, "LMT\x00"...)
	}
	out := append(block(), block()...)
	return append(append(append(out, '\n'), footer...), '\n')
}
