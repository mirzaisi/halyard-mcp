//go:build !windows

package setup

import (
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

// webviewVersion: macOS always has WKWebView. On Linux the app needs
// WebKitGTK; its library is looked up in the usual folders.
func webviewVersion() (string, error) {
	if runtime.GOOS == "darwin" {
		return "WKWebView", nil
	}
	for _, dir := range []string{"/usr/lib", "/usr/lib64", "/usr/lib/x86_64-linux-gnu", "/usr/lib/aarch64-linux-gnu", "/lib/x86_64-linux-gnu"} {
		for _, name := range []string{"libwebkit2gtk-4.1.so.0", "libwebkitgtk-6.0.so.4"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return name, nil
			}
		}
	}
	return "", nil
}

func freeBytes(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
