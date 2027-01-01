//go:build windows

package main

import (
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/windows"
)

// createOwnerOnly creates path (it must not exist) readable and writable by
// the current user only. On Windows a file mode means only the read-only
// bit, and a new file takes its folder's ACL, which under C:\ can let every
// signed-in user read it (review-4 m8). So the file is created with a
// protected DACL with one entry, the current user's SID, already in place:
// setting it after the file exists left a moment in which another user could
// open the empty file and keep that handle (review-5 l5).
func createOwnerOnly(path string) (*os.File, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("the owner-only access could not be set up: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + u.User.Sid.String() + ")")
	if err != nil {
		return nil, fmt.Errorf("the owner-only access could not be set up: %w", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	// the struct is {uint32, pointer, uint32}: three pointer-sized words with
	// padding on every Windows target (no unsafe here: internal/guard forbids it)
	sa.Length = uint32(3 * strconv.IntSize / 8)
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
