package update

import (
	"strconv"
	"strings"
)

// version is a release version: three numbers, nothing after them. A
// pre-release ("0.2.0-rc1") or a build note ("0.2.0+x") is not one, so it
// is never offered.
type version [3]int

// parseVersion reads "0.2.0" or "v0.2.0". ok is false for anything else,
// including "dev" builds.
func parseVersion(s string) (v version, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') {
			return v, false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return v, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func (v version) String() string {
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2])
}

// compare is -1, 0 or 1.
func (v version) compare(w version) int {
	for i := range v {
		switch {
		case v[i] < w[i]:
			return -1
		case v[i] > w[i]:
			return 1
		}
	}
	return 0
}

// Newer reports whether latest is a release version above current. A
// current version that is not a release (a "dev" build) is never updated.
func Newer(latest, current string) bool {
	l, ok := parseVersion(latest)
	if !ok {
		return false
	}
	c, ok := parseVersion(current)
	if !ok {
		return false
	}
	return l.compare(c) > 0
}

// IsRelease reports whether s is a release version (not "dev", not a
// pre-release).
func IsRelease(s string) bool {
	_, ok := parseVersion(s)
	return ok
}
