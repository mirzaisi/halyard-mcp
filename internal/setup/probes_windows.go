//go:build windows

package setup

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// webviewClient is the Evergreen WebView2 Runtime's EdgeUpdate client id.
// Detection follows Microsoft's guide:
// https://learn.microsoft.com/microsoft-edge/webview2/concepts/distribution#detect-if-a-webview2-runtime-is-already-installed
const webviewClient = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`

func webviewVersion() (string, error) {
	try := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + webviewClient},
		{registry.LOCAL_MACHINE, `SOFTWARE\` + webviewClient},
		{registry.CURRENT_USER, `Software\` + webviewClient},
	}
	for _, t := range try {
		k, err := registry.OpenKey(t.root, t.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("pv")
		k.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return v, nil
		}
	}
	return "", nil
}

func freeBytes(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return 0, err
	}
	return free, nil
}
