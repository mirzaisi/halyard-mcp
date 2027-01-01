package main

// No test here opens a window or a credential prompt.

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/wailsapp/wails/v3/pkg/application"

	appui "halyard/app"
	logo "halyard/assets"
	"halyard/internal/appshell"
)

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, "http://"+pageHost+path, nil))
	return w
}

func TestAssetsServeThePageWithTheBridge(t *testing.T) {
	h := assets(appui.UI(), bridgeJS)
	for _, p := range []string{"/", "/index.html"} {
		w := get(t, h, "GET", p)
		body := w.Body.String()
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %s", p, w.Code, w.Header().Get("Content-Type"))
		}
		b, s := strings.Index(body, `<script src="bridge.js"></script>`), strings.Index(body, startTag)
		if strings.Count(body, "bridge.js") != 1 || b < 0 || s < b {
			t.Fatalf("%s: bridge.js must come once, right before start.js", p)
		}
		if !strings.Contains(body, "default-src 'none'") || !strings.Contains(body, "connect-src 'none'") {
			t.Fatal("the page's CSP is missing")
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal("headers")
		}
	}
	for _, name := range append(slices.Clone(appui.Files), "bridge.js") {
		if w := get(t, h, "GET", "/"+name); w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := get(t, h, "GET", "/bridge.js"); !bytes.Equal(w.Body.Bytes(), bridgeJS) || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Error("bridge.js")
	}
	// Made-up data, the checks, other files and odd paths are never served.
	for _, p := range []string{"/demo.js", "/tools/check.js", "/../go.mod", "/..%2fgo.mod", "/ui/index.html", "/embed.go",
		"/app.js/", "/%2e%2e/%2e%2e/go.mod", "/C:/Windows/win.ini", "/wails/runtime.js"} {
		if w := get(t, h, "GET", p); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE"} {
		if w := get(t, h, m, "/index.html"); w.Code != 405 {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
	if w := get(t, h, "HEAD", "/app.js"); w.Code != 200 || w.Body.Len() != 0 {
		t.Error("HEAD")
	}
}

// Without the start tag the page would run without the bridge: refuse it.
func TestAssetsFailClosedWithoutTheStartTag(t *testing.T) {
	fs := fstest.MapFS{"index.html": {Data: []byte(`<html><script src="app.js"></script></html>`)}}
	if w := get(t, assets(fs, bridgeJS), "GET", "/"); w.Code != 500 {
		t.Fatalf("got %d", w.Code)
	}
}

func TestOnlyThePageReachesTheBridge(t *testing.T) {
	page := pageScheme + "://" + pageHost
	ok := []application.OriginInfo{{Origin: page + "/", TopOrigin: page + "/"}, {Origin: page + "/#screen=home", TopOrigin: page + "/index.html#x"}}
	for _, oi := range ok {
		if !fromPage(&oi) {
			t.Errorf("refused %+v", oi)
		}
	}
	bad := []application.OriginInfo{
		{}, {Origin: page + "/"}, {TopOrigin: page + "/"},
		{Origin: "https://" + pageHost + "/", TopOrigin: "https://" + pageHost + "/"},
		{Origin: page + ".example.com/", TopOrigin: page + ".example.com/"},
		{Origin: "http://example.com/", TopOrigin: "http://example.com/"},
		{Origin: page + "/", TopOrigin: "http://example.com/"},
		{Origin: "http://example.com/", TopOrigin: page + "/"},
		{Origin: "file:///C:/Users/test/x.html", TopOrigin: "file:///C:/Users/test/x.html"},
		{Origin: pageScheme + "://user@" + pageHost + "/", TopOrigin: pageScheme + "://user@" + pageHost + "/"},
		{Origin: pageScheme + "://" + pageHost + ":8080/", TopOrigin: pageScheme + "://" + pageHost + ":8080/"},
		{Origin: "about:blank", TopOrigin: "about:blank"},
	}
	for _, oi := range bad {
		if fromPage(&oi) {
			t.Errorf("accepted %+v", oi)
		}
	}
	if fromPage(nil) {
		t.Error("accepted nil")
	}
}

func TestReleaseSettings(t *testing.T) {
	if production {
		t.Fatal("tests run without the production tag; this build must refuse to start")
	}
	if !slices.Contains(browserArgs, `--host-resolver-rules="MAP * ~NOTFOUND , EXCLUDE `+pageHost+`"`) {
		t.Error("the web view is not kept off the network")
	}
	// The toolkit joins the arguments with spaces: only a quoted value may
	// contain one.
	for _, a := range browserArgs {
		if strings.Contains(a, " ") && !strings.HasSuffix(a, `"`) {
			t.Errorf("unquoted space in %q", a)
		}
	}
	for _, k := range []string{"WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "WAILS_UPDATER_HELPER", "FRONTEND_DEVSERVER_URL"} {
		if !slices.Contains(clearedEnv, k) {
			t.Errorf("%s is not cleared", k)
		}
	}
}

// bridge.js follows the page's rules and names only ops the native side has.
func TestBridgeScriptRules(t *testing.T) {
	src := string(bridgeJS)
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "Function(", "fetch(",
		"XMLHttpRequest", "WebSocket", "navigator.credentials", "localStorage", "sessionStorage", "console.", "location.href", "import("} {
		if strings.Contains(src, banned) {
			t.Errorf("bridge.js uses %s", banned)
		}
	}
	ops := appshell.Ops()
	seen := 0
	for _, m := range regexp.MustCompile(`(?:call|data|done)\('([A-Za-z]+)'`).FindAllStringSubmatch(src, -1) {
		seen++
		if !slices.Contains(ops, m[1]) {
			t.Errorf("bridge.js calls %q, which the native side does not have", m[1])
		}
	}
	if seen < 20 {
		t.Fatalf("found only %d calls", seen)
	}
}

// bridge.js runs against a fake web view (needs node, as app/ui/tools/check.js does).
func TestBridgeScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command(node, "testdata/bridge_check.js", "bridge.js").Output()
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var r struct {
		Ready, HasBridge, Same             bool
		Listeners                          []string
		Stopped, ConfirmOp, Confirm, Pause string
		SendOp, Send                       string
		Drafts, Chats, Ignored, WatchCalls int
		Events                             string
		Ops                                []string
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if !r.Ready || !r.HasBridge || !r.Same {
		t.Errorf("start: %+v", r)
	}
	if !slices.Contains(r.Listeners, "drop") || !slices.Contains(r.Listeners, "dragover") {
		t.Error("file drops are not stopped")
	}
	if r.Stopped != "stopped" || r.Drafts != 1 || r.Chats != 0 || r.Ignored != 0 {
		t.Errorf("fallbacks: %+v", r)
	}
	if r.SendOp != "send:d1:h1" || r.Send != "declined" || r.ConfirmOp != "confirm:reading.resume" || r.Confirm != "true" || r.Pause != "stopped" {
		t.Errorf("send and confirm: %+v", r)
	}
	if r.WatchCalls != 1 || r.Events != "draft.new" {
		t.Errorf("watch: %+v", r)
	}
}

// Every source method the page uses exists in bridge.js. A quoted 'src.…' is a text key, not a method.
func TestBridgeCoversThePage(t *testing.T) {
	app, err := fs.ReadFile(appui.UI(), "app.js")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`[^'\w]src\.([A-Za-z]+)`).FindAllStringSubmatch(string(app), -1) {
		used[m[1]] = true
	}
	if len(used) < 15 {
		t.Fatalf("found only %d methods", len(used))
	}
	for m := range used {
		if !regexp.MustCompile(`(?m)^\s+` + m + `(\(|:)`).Match(bridgeJS) {
			t.Errorf("app.js uses src.%s; bridge.js does not define it", m)
		}
	}
}

// Every capability the page could ask for is refused without a
// prompt (without a policy the toolkit grants them all), main.go sets the
// policy on the window, and the window's icon is Halyard's logo.
func TestPermissionsAreDenied(t *testing.T) {
	cross := deniedPermissions()
	for _, k := range []application.PermissionType{application.PermissionMicrophone, application.PermissionCamera,
		application.PermissionGeolocation, application.PermissionNotifications, application.PermissionClipboardRead} {
		if cross[k] != application.PermissionDeny {
			t.Errorf("permission %d is not denied", k)
		}
	}
	wv := deniedWebView2()
	if webView2Kinds <= int(application.CoreWebView2PermissionKindClipboardRead) || len(wv) != webView2Kinds {
		t.Fatalf("WebView2 kinds %d", len(wv))
	}
	for k := range webView2Kinds {
		if wv[application.CoreWebView2PermissionKind(k)] != application.CoreWebView2PermissionStateDeny {
			t.Errorf("WebView2 permission kind %d is not denied", k)
		}
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Permissions:                deniedPermissions(),", "Permissions: deniedWebView2()}", "Icon:   logo.Icon,"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("main.go does not set %q", want)
		}
	}
	if !bytes.HasPrefix(logo.Icon, []byte("\x00\x00\x01\x00")) {
		t.Error("the window icon is not an ICO")
	}
}

// The toolkit passes every host that starts with its own to the handler:
// only the exact one is served.
func TestOnlyTheExactHostIsServed(t *testing.T) {
	h := assets(appui.UI(), bridgeJS)
	for _, host := range []string{pageHost + ".example.com", pageHost + ":8080", pageHost + "x", "example.com", "127.0.0.1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+host+"/index.html", nil))
		if w.Code != 404 {
			t.Errorf("%s: %d", host, w.Code)
		}
	}
}

// The page draws Halyard's logo (assets/logo.svg) in its own colours:
// every path and colour of the file is in core.js's mark.
func TestPageShowsHalyardsLogo(t *testing.T) {
	core, err := fs.ReadFile(appui.UI(), "core.js")
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout (core.autocrlf) has CRLF line ends.
	mark := strings.ReplaceAll(string(core), "\r\n", "\n")
	if i := strings.Index(mark, "HY.mark = "); i >= 0 {
		mark = mark[i:]
		mark = mark[:strings.Index(mark, ";\n")]
	} else {
		t.Fatal("core.js has no HY.mark")
	}
	attrs := regexp.MustCompile(`(d|fill|stroke|stroke-width|stroke-linecap)="([^"]+)"`).FindAllStringSubmatch(string(logo.LogoSVG), -1)
	if len(attrs) < 8 {
		t.Fatalf("logo.svg: only %d attributes", len(attrs))
	}
	for _, a := range attrs {
		if a[1] == "fill" && a[2] == "none" {
			continue
		}
		if !strings.Contains(mark, "'"+a[2]+"'") {
			t.Errorf("the page's mark lacks %s=%q from assets/logo.svg", a[1], a[2])
		}
	}
	if strings.Contains(mark, "currentColor") {
		t.Error("the page's mark is drawn in the text colour, not the logo's colours")
	}
}

// The window opens maximized every time (not full screen) and can still be
// made as small as the size the page's checks measure.
func TestWindowOpensMaximized(t *testing.T) {
	o := windowOptions(false, false)
	if o.StartState != application.WindowStateMaximised {
		t.Errorf("start state %v, want maximised", o.StartState)
	}
	if o.MinWidth != 360 || o.MinHeight != 520 || o.Width < o.MinWidth || o.Height < o.MinHeight {
		t.Errorf("sizes %dx%d, smallest %dx%d", o.Width, o.Height, o.MinWidth, o.MinHeight)
	}
	if o.DevToolsEnabled || !o.DefaultContextMenuDisabled || o.EnableFileDrop || o.URL != "/" {
		t.Error("the window's other settings changed")
	}
}

// The fonts are served from memory as woff2 files, and the page allows fonts
// only from the program itself.
func TestFontsAreServedFromThePage(t *testing.T) {
	h := assets(appui.UI(), bridgeJS)
	n := 0
	for _, name := range appui.Files {
		if !strings.HasSuffix(name, ".woff2") {
			continue
		}
		n++
		w := get(t, h, "GET", "/"+name)
		if w.Code != 200 || w.Header().Get("Content-Type") != "font/woff2" || !bytes.HasPrefix(w.Body.Bytes(), []byte("wOF2")) {
			t.Errorf("%s: %d %q", name, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if n != 2 {
		t.Errorf("%d font files in the program, want 2 (Figtree, Noto Sans Arabic)", n)
	}
	page := get(t, h, "GET", "/").Body.String()
	if !strings.Contains(page, "font-src 'self';") || strings.Contains(page, "font-src 'none'") {
		t.Error("the page's CSP does not allow its own fonts, or allows more")
	}
}
