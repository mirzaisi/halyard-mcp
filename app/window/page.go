package main

import (
	"bytes"
	_ "embed"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	appui "halyard/app"
	"halyard/internal/i18n"
)

// bridge.js gives the page its source (window.HYBridge) over the toolkit's
// message channel.
//
//go:embed bridge.js
var bridgeJS []byte

// pageHost and pageScheme are where the toolkit serves the program's own
// assets from memory: http://wails.localhost on Windows, wails://localhost on
// macOS and Linux. Nothing listens there.
var pageScheme, pageHost = func() (string, string) {
	if runtime.GOOS == "windows" {
		return "http", "wails.localhost"
	}
	return "wails", "localhost"
}()

// fromPage reports whether a message comes from the program's own page,
// both the frame that sent it and the top document. A remote page, a
// dropped file or anything else the web view might show is ignored.
func fromPage(oi *application.OriginInfo) bool {
	if oi == nil {
		return false
	}
	for _, s := range []string{oi.Origin, oi.TopOrigin} {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != pageScheme || u.Host != pageHost || u.User != nil {
			return false
		}
	}
	return true
}

// startTag is where bridge.js goes: right before start.js, which picks
// window.HYBridge when it exists.
const startTag = `<script src="start.js"></script>`

// assets serves the embedded front end and bridge.js, nothing else. demo.js
// (made-up data) is not in the program; its tag in index.html gets a 404.
func assets(ui fs.FS, bridge []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// The toolkit hands over every host that starts with its own
		// name: only the exact one is ours.
		if r.Host != pageHost {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "", http.StatusMethodNotAllowed)
			return
		}
		// Exact names only: no cleaning, so no other spelling reaches a file.
		name := strings.TrimPrefix(r.URL.Path, "/")
		if r.URL.Path == "/" {
			name = "index.html"
		}
		var body []byte
		switch {
		case name == "bridge.js":
			body = bridge
		case slices.Contains(appui.Files, name):
			b, err := fs.ReadFile(ui, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			body = b
			if name == "index.html" {
				if bytes.Count(b, []byte(startTag)) != 1 {
					http.Error(w, "", http.StatusInternalServerError) // fail closed: no page without the bridge
					return
				}
				body = bytes.Replace(b, []byte(startTag), []byte(`<script src="bridge.js"></script>`+"\n"+startTag), 1)
				body = withOpening(body, r.Header.Get("Accept-Language"))
			}
		default:
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", contentType(name))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(body)
	})
}

// bodyTag is where the line "Opening Halyard…" goes.
const bodyTag = "<body>"

// openingID is the line's id; bridge.js takes the line away once the page
// has drawn its first screen.
const openingID = "hy-opening"

// withOpening puts one plain line "Opening Halyard…" at the top of the first
// HTML, in the first language the web view asks for (Accept-Language), so a
// window that comes up before the page's script has drawn is never empty
// (front.go). It needs no script and no style of its own.
func withOpening(page []byte, accept string) []byte {
	if bytes.Count(page, []byte(bodyTag)) != 1 {
		return page
	}
	lang, _, _ := strings.Cut(accept, ",")
	lang, _, _ = strings.Cut(lang, ";")
	l := i18n.New(lang)
	dir := "ltr"
	if l.Lang() == "ar" {
		dir = "rtl"
	}
	line := `<p id="` + openingID + `" lang="` + html.EscapeString(l.Lang()) + `" dir="` + dir + `">` +
		html.EscapeString(l.T("front.opening")) + `</p>`
	return bytes.Replace(page, []byte(bodyTag), []byte(bodyTag+"\n"+line), 1)
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".woff2":
		return "font/woff2" // the two fonts in app/ui/fonts (SIL OFL 1.1, see THIRD_PARTY_NOTICES.md)
	}
	return "application/octet-stream"
}

// deniedPermissions refuses every capability the page could ask for (camera,
// microphone, location, notifications, clipboard reading) without a prompt.
// Without a policy the toolkit would grant them all.
func deniedPermissions() map[application.PermissionType]application.Permission {
	m := map[application.PermissionType]application.Permission{}
	for _, k := range []application.PermissionType{application.PermissionMicrophone, application.PermissionCamera,
		application.PermissionGeolocation, application.PermissionNotifications, application.PermissionClipboardRead} {
		m[k] = application.PermissionDeny
	}
	return m
}

// webView2Kinds is how many permission kinds WebView2 names today (unknown,
// microphone, camera, location, notifications, other sensors, clipboard
// read, automatic downloads, file access, autoplay, local fonts, MIDI
// system-exclusive messages, window management). A kind not set would get
// WebView2's own prompt.
const webView2Kinds = 13

// deniedWebView2 refuses every WebView2 permission kind, also those the
// toolkit's cross-platform list does not name.
func deniedWebView2() map[application.CoreWebView2PermissionKind]application.CoreWebView2PermissionState {
	m := map[application.CoreWebView2PermissionKind]application.CoreWebView2PermissionState{}
	for k := range webView2Kinds {
		m[application.CoreWebView2PermissionKind(k)] = application.CoreWebView2PermissionStateDeny
	}
	return m
}
