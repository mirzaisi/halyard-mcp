//go:build !windows

package main

import "os"

// createOwnerOnly creates path (it must not exist) with mode 0600: readable
// and writable by the owner only.
func createOwnerOnly(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}
