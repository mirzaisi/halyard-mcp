package draft

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"testing"
	"unicode"
)

type shownCase struct {
	What    string `json:"what"`
	Text    string `json:"text"`
	Boxes   int    `json:"boxes"`
	Refused bool   `json:"refused"`
	Many    bool   `json:"many"`
}

// shownCases reads testdata/shown.json, the cases app/ui/tools/check.js
// also runs, with {XXXX} turned into U+XXXX.
func shownCases(t *testing.T) []shownCase {
	t.Helper()
	b, err := os.ReadFile("testdata/shown.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []shownCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	cp := regexp.MustCompile(`\{([0-9A-F]{4,6})\}`)
	for i := range f.Cases {
		f.Cases[i].Text = cp.ReplaceAllStringFunc(f.Cases[i].Text, func(m string) string {
			n, _ := strconv.ParseUint(m[1:len(m)-1], 16, 32)
			return string(rune(n))
		})
	}
	if len(f.Cases) < 30 {
		t.Fatalf("only %d cases", len(f.Cases))
	}
	return f.Cases
}

// Text people write (Turkish, Arabic, Hebrew, Persian
// with non-joiners, Hindi, emoji with joiners and selectors, the three tag
// flags) shows no box and is not refused; tag characters that hide text,
// controls, separators and fillers are refused; joiners, direction marks
// and selectors that hide something are shown as boxes.
func TestShownCases(t *testing.T) {
	for _, c := range shownCases(t) {
		if got := HiddenCount(c.Text); got != c.Boxes {
			t.Errorf("%s: %d boxes, want %d", c.What, got, c.Boxes)
		}
		if _, got := Refused(c.Text); got != c.Refused {
			t.Errorf("%s: refused %v, want %v", c.What, got, c.Refused)
		}
		if got := ManyJoiners(c.Text); got != c.Many {
			l, a, v := Joiners(c.Text)
			t.Errorf("%s: many joiners %v, want %v (%d between letters, %d in all, %d visible)", c.What, got, c.Many, l, a, v)
		}
	}
}

// Every refused character is also shown as a box (a draft can only carry
// what a view would show), and every hidden character outside the three
// flags is shown as a box when it stands alone.
func TestRefusedIsHidden(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		rs := []rune{'a', r, 'a'}
		if refusedAt(rs, 1) && !Boxed(rs, 1) {
			t.Fatalf("U+%04X is refused but not shown as a box", r)
		}
		if r != '\n' && r != '\t' && HiddenRune(r) && !Boxed(rs, 1) {
			t.Fatalf("U+%04X between two letters is not shown as a box", r)
		}
	}
}
