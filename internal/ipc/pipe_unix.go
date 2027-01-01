//go:build !windows

package ipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Listen creates the unix socket with mode 0600 inside a 0700 folder. A
// stale socket file (no listener) is replaced; a live one means another
// daemon is running.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return nil, ErrInUse
	}
	_ = os.Remove(path)
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, ErrInUse
		}
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// ListenAgain opens the socket again after its listener broke: the old
// one is closed, so its file is stale and replaced.
func ListenAgain(path string) (net.Listener, error) { return Listen(path) }

func dial(path string, timeout time.Duration) (net.Conn, error) {
	start := time.Now()
	for {
		c, err := net.DialTimeout("unix", path, timeout)
		// no socket, or nobody listening on it: the daemon may be opening it
		// again; tried again briefly (GapWait)
		if err == nil || time.Since(start) >= min(GapWait, timeout) ||
			!(errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
			return c, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
