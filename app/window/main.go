// halyard is the app window: it shows the front end (app/ui) from inside the
// program and carries its calls to the daemon (internal/appshell). It holds
// no WhatsApp session and no key, and decides nothing: the daemon verifies
// every signed action. See docs/APP_SHELL.md.
//
// Toolkit: Wails v3 with WebView2 on Windows (no cgo). Build only with
// `-tags production`: without it the toolkit's development mode would read
// FRONTEND_DEVSERVER_URL and turn on the developer tools, so such a build
// refuses to start (devguard.go, production.go).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	appui "halyard/app"
	logo "halyard/assets"
	"halyard/internal/appshell"
	"halyard/internal/appshell/front"
	"halyard/internal/card"
	"halyard/internal/cli"
	"halyard/internal/paths"
	"halyard/internal/setup"
)

// runCLI runs a command of the command line for the real system.
func runCLI(args []string) int {
	useParentConsole()
	e, err := setup.FromOS()
	if err != nil {
		fmt.Fprintln(os.Stderr, "halyard:", err)
		return 2
	}
	p := paths.Resolve()
	return cli.Main(args, cli.Env{Setup: e, Paths: p, Probes: setup.DefaultProbes(p), Out: os.Stdout, Err: os.Stderr})
}

var version = "dev"

// clearedEnv are variables the window clears for itself before the toolkit
// starts. WebView2 reads the first ones (one adds browser arguments, such as
// a remote debugging port). With the WAILS_UPDATER_HELPER ones,
// application.New would turn the process into the toolkit's self-update
// helper, which replaces one file with another; the window has no updater.
var clearedEnv = []string{
	"WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "WEBVIEW2_BROWSER_EXECUTABLE_FOLDER", "WEBVIEW2_USER_DATA_FOLDER",
	"WEBVIEW2_RELEASE_CHANNEL_PREFERENCE", "WEBVIEW2_PIPE_FOR_SCRIPT_DEBUGGER",
	"WAILS_UPDATER_HELPER", "WAILS_UPDATER_HELPER_TARGET", "WAILS_UPDATER_HELPER_NEW", "WAILS_UPDATER_HELPER_PID",
	"WAILS_UPDATER_HELPER_LOG", "WAILS_UPDATER_HELPER_READY",
	"FRONTEND_DEVSERVER_URL",
}

// browserArgs keep the web view off the network: every host name fails to
// resolve except the program's own asset host, which WebView2 answers from
// memory without a lookup. The page's CSP already allows no connection.
var browserArgs = []string{
	// Quoted: the toolkit joins all arguments into one command line.
	`--host-resolver-rules="MAP * ~NOTFOUND , EXCLUDE ` + pageHost + `"`,
	"--disable-background-networking",
	"--disable-component-update",
	"--disable-domain-reliability",
	"--disable-sync",
	"--no-pings",
}

// The page's own background (app/ui/halyard.css, --ground), light and
// dark: the window shows it until the page is painted, never black.
var (
	groundLight = application.RGBA{Red: 0xf4, Green: 0xf7, Blue: 0xfc, Alpha: 0xff}
	groundDark  = application.RGBA{Red: 0x0c, Green: 0x0d, Blue: 0x0f, Alpha: 0xff}
)

// windowOptions is Halyard's one window. It opens maximized every time (the
// title bar and the taskbar stay; it is not full screen); restored, it has
// the old size, and it can be made as small as 360 x 520, the size the page's
// checks measure. Started by the AI app (quiet), it is created hidden at its
// normal size: Windows has no way to show a window maximised without
// activating it, and it comes up only when the page is drawn (front.go).
func windowOptions(dark, quiet bool) application.WebviewWindowOptions {
	bg, start := groundLight, application.WindowStateMaximised
	if dark {
		bg = groundDark
	}
	if quiet {
		start = application.WindowStateNormal
	}
	return application.WebviewWindowOptions{
		Name: "halyard", Title: "Halyard",
		Width: 1120, Height: 780, MinWidth: 360, MinHeight: 520,
		StartState:                 start,
		Hidden:                     quiet,
		BackgroundColour:           bg,
		URL:                        "/",
		DevToolsEnabled:            false,
		DefaultContextMenuDisabled: true,
		EnableFileDrop:             false,
		Permissions:                deniedPermissions(),
		Windows: application.WindowsWindow{GeneralAutofillEnabled: false, PasswordAutosaveEnabled: false,
			Permissions: deniedWebView2()},
	}
}

// startPage is the page the window opens at, from --draft=<id> (a draft the
// AI app cannot show on a card, through halyard-mcp: only an id in its fixed
// form) or --page=<name> (the setup card's "Open Halyard", through
// halyard-mcp): only the names card.WindowURL knows; anything else opens the
// window's own start.
func startPage(args []string) string {
	if id, ok := front.DraftFromArgs(args); ok {
		if u, ok := front.DraftURL(id); ok {
			return u
		}
	}
	for _, a := range args {
		if name, ok := strings.CutPrefix(a, card.PageArg); ok {
			if u, ok := card.WindowURL(name); ok {
				return u
			}
		}
	}
	return "/"
}

func main() {
	// halyard doctor | setup | uninstall: no window (internal/cli)
	if len(os.Args) > 1 && cli.Commands[os.Args[1]] {
		os.Exit(runCLI(os.Args[1:]))
	}
	if !production {
		fmt.Fprintln(os.Stderr, "halyard: this is a development build of the window; build it with -tags production")
		os.Exit(2)
	}
	for _, k := range clearedEnv {
		_ = os.Unsetenv(k)
	}
	p := paths.Resolve()
	if err := os.MkdirAll(p.Data, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "halyard:", err)
		os.Exit(2)
	}
	sh := &appshell.Shell{Pipe: p.Pipe, Bin: p.Bin, Version: version, ConfigPath: p.Config, DataDir: p.Data,
		NoAutostart: os.Getenv(paths.TrialEnv) != ""}
	if su, err := appshell.SetupFor(p.Bin); err == nil {
		sh.Setup = su // AI clients: registered in this process with internal/setup
	}
	defer sh.Close()

	var (
		mu   sync.Mutex
		win  *application.WebviewWindow
		gate *door
	)
	current := func() *application.WebviewWindow { mu.Lock(); defer mu.Unlock(); return win }
	entry := func() *door { mu.Lock(); defer mu.Unlock(); return gate }
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil)) // nothing about the page reaches a log

	app := application.New(application.Options{
		Name: "Halyard",
		// One window per data folder: started again (a draft the AI app
		// cannot show, the setup card's button, or a second click), the
		// program hands its command line to the open window, which goes to
		// that draft or page and comes to the front (front.go), and ends.
		// Only a known --draft or --page in it counts, and only the
		// person's own start takes the focus.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "halyard.window." + p.InstanceID,
			OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
				if g := entry(); g != nil {
					g.handover(d.Args)
				}
			},
		},
		Icon:   logo.Icon, // Halyard's logo (assets/logo.svg) as the window's icon
		Logger: quiet,
		Assets: application.AssetOptions{Handler: assets(appui.UI(), bridgeJS), DisableLogging: true},
		// The page talks only through raw WebView2 messages (its CSP allows no
		// fetch). A message from any document that is not the program's own
		// page is dropped.
		RawMessageHandler: func(w application.Window, message string, oi *application.OriginInfo) {
			if !fromPage(oi) {
				return
			}
			if message == drawnMessage {
				if g := entry(); g != nil {
					go g.drawn()
				}
				return
			}
			go func() {
				out := sh.Handle(context.Background(), []byte(message))
				w.ExecJS("window.__hyReply&&window.__hyReply(" + string(out) + ")")
			}()
		},
		Windows: application.WindowsOptions{
			WebviewUserDataPath:   filepath.Join(p.Data, "window"),
			AdditionalBrowserArgs: browserArgs,
		},
	})
	// "Get it": the toolkit's own OpenURL hands the address to the system's
	// browser (rundll32 url.dll on Windows, open, xdg-open); the window loads
	// nothing. The shell gives it only its fixed download pages.
	sh.Open = app.Browser.OpenURL
	sh.Emit = func(ev appshell.Event) {
		if w := current(); w != nil {
			b, err := json.Marshal(ev)
			if err == nil {
				w.ExecJS("window.__hyEvent&&window.__hyEvent(" + string(b) + ")")
			}
		}
	}
	args := os.Args[1:]
	wo := windowOptions(app.Env.IsDarkMode(), fromAIApp(args))
	wo.URL = startPage(args)
	w := app.Window.NewWithOptions(wo)
	g := newDoor(toolkitWindow{w}, args)
	mu.Lock()
	win, gate = w, g
	mu.Unlock()
	// a hidden window that the page never reports drawn comes up anyway, with
	// the page's background and "Opening Halyard…"
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		time.AfterFunc(openWait, g.drawn)
	})

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "halyard:", err)
		os.Exit(1)
	}
}
