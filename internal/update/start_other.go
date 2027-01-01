//go:build !windows

package update

import (
	"errors"
	"os"
)

// Elsewhere Halyard is updated from source (the window says how); nothing
// is started.
func openLocked(path string) (*os.File, error) { return os.Open(path) }

func startSetup(string, []string) (<-chan struct{}, error) {
	return nil, errors.New("update: no setup on this system")
}
