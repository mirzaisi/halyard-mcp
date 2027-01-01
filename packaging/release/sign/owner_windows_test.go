//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The key file is the current user's alone on Windows: a protected DACL with
// one entry, whatever the folder lets others do (review-4 m8).
func TestKeyFileOwnerOnlyOnWindows(t *testing.T) {
	dir := t.TempDir()
	if inRepository(dir) {
		t.Skip("the temp folder is inside a repository")
	}
	// a folder that lets every signed-in user change what is in it, as a
	// folder made under C:\ does
	open, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, _ := open.DACL()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"keygen", "-out", dir}, &out); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, KeyFile)
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// protected (P; AI only marks it as set the newer way), one entry: full
	// access for the current user
	flags, aces, _ := strings.Cut(strings.TrimPrefix(sd.String(), "D:"), "(")
	if !strings.Contains(flags, "P") || "("+aces != "(A;;FA;;;"+u.User.Sid.String()+")" {
		t.Fatalf("the key file is not the current user's alone: flags %q, entries (%s", flags, aces)
	}
	if b, err := os.ReadFile(p); err != nil || len(strings.TrimSpace(string(b))) == 0 {
		t.Fatalf("the owner cannot read the key: %v", err)
	}
	// the file was created with that DACL (review-5 l5); a second keygen
	// leaves the key alone and says why
	before, _ := os.ReadFile(p)
	if err := run([]string{"keygen", "-out", dir}, &out); err == nil || !strings.Contains(err.Error(), "a key is already there") {
		t.Fatalf("a second keygen: %v", err)
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(before, after) {
		t.Fatal("a second keygen changed the key")
	}
}
