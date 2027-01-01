//go:build windows

package daemon

import (
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

// systemZone reads the Windows time zone now (GetTimeZoneInformation, the
// call Go's time package reads once at start). id changes whenever the zone
// or its rules change.
func systemZone() (id string, build func() (*time.Location, error), ok bool) {
	var i windows.Timezoneinformation
	if _, err := windows.GetTimeZoneInformation(&i); err != nil {
		return "", nil, false
	}
	z := winZone{Bias: int(i.Bias), StdBias: int(i.StandardBias), DstBias: int(i.DaylightBias),
		Std: winRule{Month: int(i.StandardDate.Month), Week: int(i.StandardDate.Day), Weekday: int(i.StandardDate.DayOfWeek),
			Hour: int(i.StandardDate.Hour), Minute: int(i.StandardDate.Minute), Second: int(i.StandardDate.Second)},
		Dst: winRule{Month: int(i.DaylightDate.Month), Week: int(i.DaylightDate.Day), Weekday: int(i.DaylightDate.DayOfWeek),
			Hour: int(i.DaylightDate.Hour), Minute: int(i.DaylightDate.Minute), Second: int(i.DaylightDate.Second)}}
	return fmt.Sprintf("%+v %s", z, windows.UTF16ToString(i.StandardName[:])), z.location, true
}
