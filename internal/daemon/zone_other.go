//go:build !windows

package daemon

import (
	"os"
	"time"
)

// systemZone reads /etc/localtime now (Go reads it once at start); TZ set
// in the environment wins, as it does for Go, and does not change.
func systemZone() (id string, build func() (*time.Location, error), ok bool) {
	if _, set := os.LookupEnv("TZ"); set {
		return "", nil, false
	}
	b, err := os.ReadFile("/etc/localtime")
	if err != nil {
		return "", nil, false
	}
	return string(b), func() (*time.Location, error) { return time.LoadLocationFromTZData("Local", b) }, true
}
