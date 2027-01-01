package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	appui "halyard/app"
)

// fakeWindow records what the door does to the window. No window is opened.
type fakeWindow struct {
	calls []string
	min   bool
	fore  bool
}

func (f *fakeWindow) minimised() bool { f.calls = append(f.calls, "minimised?"); return f.min }
func (f *fakeWindow) restoreQuiet()   { f.calls = append(f.calls, "restoreQuiet"); f.min = false }
func (f *fakeWindow) onTop(on bool)   { f.calls = append(f.calls, fmt.Sprintf("onTop(%v)", on)) }
func (f *fakeWindow) markShown()      { f.calls = append(f.calls, "markShown") }
func (f *fakeWindow) active() bool    { f.calls = append(f.calls, "active?"); return f.fore }
func (f *fakeWindow) flash()          { f.calls = append(f.calls, "flash") }
func (f *fakeWindow) showFocus()      { f.calls = append(f.calls, "showFocus") }
func (f *fakeWindow) js(s string)     { f.calls = append(f.calls, "js:"+s) }
func (f *fakeWindow) take() []string  { c := f.calls; f.calls = nil; return c }

var raised = []string{"minimised?", "onTop(true)", "markShown", "onTop(false)", "active?", "flash"}

const testDraft = "0123456789abcdef0123456789abcdef"

// A window the AI app starts at a draft stays hidden until the page is drawn,
// then comes up once, above the others, without the focus.
func TestQuietStartComesUpOnceDrawn(t *testing.T) {
	f := &fakeWindow{}
	d := newDoor(f, []string{"--draft=" + testDraft})
	if !d.quiet || d.up {
		t.Fatalf("a start at a draft is not quiet: %+v", d)
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("moved before the page was drawn: %v", c)
	}
	d.drawn()
	if c := f.take(); !slices.Equal(c, raised) {
		t.Fatalf("raise = %v, want %v", c, raised)
	}
	d.drawn() // the 2-second limit after the page's report, or the other way round
	if c := f.take(); len(c) != 0 {
		t.Fatalf("raised twice: %v", c)
	}
	for _, c := range []string{"showFocus"} {
		if slices.Contains(f.calls, c) {
			t.Fatalf("%s on a quiet start", c)
		}
	}
}

// Minimised, it is restored without activating; already in front, it does not flash.
func TestRaiseRestoresAndFlashesOnlyWhenBehind(t *testing.T) {
	f := &fakeWindow{min: true}
	raiseQuiet(f)
	if c := f.take(); !slices.Equal(c, []string{"minimised?", "restoreQuiet", "onTop(true)", "markShown", "onTop(false)", "active?", "flash"}) {
		t.Fatalf("minimised: %v", c)
	}
	f.fore = true
	raiseQuiet(f)
	if c := f.take(); slices.Contains(c, "flash") {
		t.Fatalf("flashed while in front: %v", c)
	}
}

// A second start hands over: a draft goes through the page's guard
// (__hyOpen), the window comes up without the focus; only the person's own
// start (no flag) takes the focus.
func TestHandover(t *testing.T) {
	f := &fakeWindow{}
	d := newDoor(f, nil) // the person opened Halyard themselves
	if d.quiet || !d.up {
		t.Fatalf("the person's own start is quiet: %+v", d)
	}
	d.handover([]string{"--draft=" + testDraft})
	want := append([]string{`js:window.__hyOpen&&window.__hyOpen("` + testDraft + `")`}, raised...)
	if c := f.take(); !slices.Equal(c, want) {
		t.Fatalf("draft handover = %v, want %v", c, want)
	}
	d.handover([]string{"--page=chats"})
	if c := f.take(); len(c) == 0 || c[0] != `js:location.hash="screen=chats"` || slices.Contains(c, "showFocus") || !slices.Contains(c, "markShown") {
		t.Fatalf("page handover = %v", c)
	}
	d.handover(nil)
	if c := f.take(); !slices.Equal(c, []string{"showFocus"}) {
		t.Fatalf("the person's second click = %v", c)
	}
	// a draft id that is not in the fixed form: nothing reaches the page; it is the person's own start then
	for _, bad := range []string{"--draft=../settings", `--draft=");alert(1);("`, "--draft=" + strings.ToUpper(testDraft)} {
		d.handover([]string{bad})
		c := f.take()
		for _, x := range c {
			if strings.HasPrefix(x, "js:") || x == "showFocus" {
				t.Fatalf("%q reached the page or took the focus: %v", bad, c)
			}
		}
	}
	// still hidden (quiet start, page not drawn yet): it goes to the draft, and comes up when drawn
	q := &fakeWindow{}
	qd := newDoor(q, []string{"--page=settings"})
	qd.handover([]string{"--draft=" + testDraft})
	if c := q.take(); len(c) != 1 || !strings.HasPrefix(c[0], "js:window.__hyOpen") {
		t.Fatalf("hidden handover = %v", c)
	}
	qd.drawn()
	if c := q.take(); !slices.Equal(c, raised) {
		t.Fatalf("after drawn: %v", c)
	}
}

// bridge.js reports the drawn page once and guards a draft handed to the
// open window (needs node, as the other bridge checks do).
func TestBridgeFront(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command(node, "testdata/front_check.js", "bridge.js").Output()
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var r map[string]any
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	d := "screen=approval&id=" + testDraft
	want := map[string]any{"before": false, "drawn": 1.0, "lineGone": true, "observerOff": true,
		"bad": "stay", "badHash": "", "first": "opened", "firstHash": d, "same": "there",
		"waiting": "stay", "waitingHash": d, "ended": "opened", "endedHash": "screen=approval&id=fedcba9876543210fedcba9876543210",
		"typing": "stay", "field": "stay", "idle": "opened", "idleHash": d}
	for k, v := range want {
		if r[k] != v {
			t.Errorf("%s = %v, want %v", k, r[k], v)
		}
	}
}

func TestFromAIApp(t *testing.T) {
	for _, args := range [][]string{{"--draft=" + testDraft}, {"--draft=x"}, {"--page=start"}, {"--page=settings"}} {
		if !fromAIApp(args) {
			t.Errorf("%q is not quiet", args)
		}
	}
	for _, args := range [][]string{nil, {"--page=nothing"}, {"doctor"}} {
		if fromAIApp(args) {
			t.Errorf("%q is quiet", args)
		}
	}
}

func TestStartPageOpensTheDraft(t *testing.T) {
	if u := startPage([]string{"--draft=" + testDraft}); u != "/#screen=approval&id="+testDraft {
		t.Fatalf("draft: %q", u)
	}
	if u := startPage([]string{"--draft=" + testDraft + "&screen=settings"}); u != "/" {
		t.Fatalf("a changed id: %q", u)
	}
	if u := startPage([]string{"--page=chats"}); u != "/#screen=chats" {
		t.Fatalf("page: %q", u)
	}
}

// The quiet window is created hidden at its normal size; the person's own
// opens maximised. Both have the page's own background, never black.
func TestWindowOptionsFront(t *testing.T) {
	q := windowOptions(false, true)
	if !q.Hidden || q.StartState != application.WindowStateNormal {
		t.Errorf("quiet: hidden %v, state %v", q.Hidden, q.StartState)
	}
	o := windowOptions(true, false)
	if o.Hidden || o.StartState != application.WindowStateMaximised || o.BackgroundColour != groundDark {
		t.Errorf("own: %+v", o)
	}
	if q.BackgroundColour != groundLight {
		t.Errorf("light background %+v", q.BackgroundColour)
	}
	// the colours are the page's own --ground, light and dark
	css, err := os.ReadFile("../ui/halyard.css")
	if err != nil {
		t.Fatal(err)
	}
	grounds := regexp.MustCompile(`--ground:\s*#([0-9a-f]{6})`).FindAllStringSubmatch(string(css), -1)
	if len(grounds) != 2 {
		t.Fatalf("found %d --ground colours", len(grounds))
	}
	for i, c := range []application.RGBA{groundLight, groundDark} {
		if got := fmt.Sprintf("%02x%02x%02x", c.Red, c.Green, c.Blue); got != grounds[i][1] || c.Alpha != 0xff {
			t.Errorf("colour %d is %s, the page's is %s", i, got, grounds[i][1])
		}
	}
}

// The first HTML carries one plain line "Opening Halyard…" in the web view's
// language, before any script, so a window that comes up early is not empty.
func TestFirstHTMLSaysOpening(t *testing.T) {
	h := assets(appui.UI(), bridgeJS)
	for _, c := range []struct{ accept, lang, text string }{
		{"", "en", "Opening Halyard…"},
		{"tr-TR,tr;q=0.9,en;q=0.8", "tr", "Halyard açılıyor…"},
		{"de-DE", "de", "Halyard wird geöffnet…"},
		{"ar", "ar", "جارٍ فتح Halyard…"},
		{"xx", "en", "Opening Halyard…"},
	} {
		r := httptest.NewRequest("GET", "http://"+pageHost+"/", nil)
		if c.accept != "" {
			r.Header.Set("Accept-Language", c.accept)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		line := `<p id="` + openingID + `" lang="` + c.lang + `"`
		i, s := strings.Index(body, line), strings.Index(body, "<script")
		if strings.Count(body, openingID) != 1 || i < 0 || s < i || !strings.Contains(body, ">"+c.text+"</p>") {
			t.Errorf("%q: no opening line before the scripts:\n%.400s", c.accept, body)
		}
		if c.lang == "ar" && !strings.Contains(body, `dir="rtl"`) {
			t.Error("Arabic line is not right to left")
		}
	}
	// a hostile Accept-Language never reaches the page as markup
	r := httptest.NewRequest("GET", "http://"+pageHost+"/", nil)
	r.Header.Set("Accept-Language", `"><script>x</script>`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "<script>x") {
		t.Fatal("Accept-Language reached the page")
	}
}
