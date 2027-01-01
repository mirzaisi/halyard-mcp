package draft

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The Go rule and app/ui/core.js's rule (which the Send card carries
// unchanged) give the same boxes and the same joiner counts and verdict on
// random strings made from the characters the rule looks at. Needs node, as app/ui/tools/check.js does.
func TestRuleMatchesCoreJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	pick := []rune{'a', 'Z', ' ', '\n', '\t', '1', '#', '*', ',',
		0x0633, 0x0644, 0x0627, 0x0645, 0x0631, 0x060C, // Arabic letters and comma
		0x0915, 0x094D, 0x092F, 0x09B0, 0x09CD, 0x09AF, 0x05E9, 0x05DC, // Devanagari, Bengali, Hebrew
		0x200D, 0x200D, 0x200D, 0x200C, 0x200C, 0x200C, // joiners and non-joiners, often
		0x1F468, 0x1F469, 0x1F600, 0x1F44D, 0x2764, 0x2695, 0x1F3FD, 0x20E3, 0x1F1F9, 0x1F1F7,
		0xFE0F, 0xFE0E, 0xFE00, 0x1F3F4, 0xE0067, 0xE0062, 0xE0065, 0xE006E, 0xE007F, 0xE0063,
		0x200B, 0x202E, 0x00AD, 0xFEFF, 0x0007, 0x2028, 0x3164, 0x0085, 0x00A0, 0x3000}
	// a third of the strings are mostly letters of one script, or emoji, with joiners, so that many reach the limit
	dense := [][]rune{
		{0x0633, 0x0644, 0x0627, 0x0645, 0x0633, 0x0644, 0x0627, 0x0645, 0x200C, 0x200D, 0x200C, ' '},
		{0x0915, 0x094D, 0x092F, 0x0937, 0x0915, 0x094D, 0x200D, 0x200C, 0x200D, ' '},
		{0x1F468, 0x1F469, 0x1F600, 0x2764, 0xFE0F, 0x1F3FD, 0x200D, 0x200D, 0x200D, ' '},
	}
	rng := rand.New(rand.NewPCG(45, 1))
	const n = 60000
	in := make([]string, n)
	for i := range in {
		rs := make([]rune, rng.IntN(25))
		from := pick
		if i%3 == 0 {
			from = dense[rng.IntN(len(dense))]
		}
		for k := range rs {
			if rng.IntN(10) == 0 { // now and then any character
				for rs[k] = rune(rng.IntN(0x110000)); rs[k] >= 0xd800 && rs[k] <= 0xdfff; rs[k] = rune(rng.IntN(0x110000)) {
				}
			} else {
				rs[k] = from[rng.IntN(len(from))]
			}
		}
		in[i] = string(rs)
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "strings.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, filepath.Join("testdata", "rule_check.js"), filepath.Join("..", "..", "app", "ui", "core.js"), file).Output()
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var js [][5]any
	if err := json.Unmarshal(out, &js); err != nil || len(js) != n {
		t.Fatalf("node gave %d results: %v", len(js), err)
	}
	bad, many := 0, 0
	for i, s := range in {
		l, a, v := Joiners(s)
		m := ManyJoiners(s)
		if m {
			many++
		}
		got := [5]any{float64(HiddenCount(s)), float64(l), float64(a), float64(v), m}
		if got != js[i] {
			if bad++; bad <= 10 {
				t.Errorf("%+q: Go %v, core.js %v", s, got, js[i])
			}
		}
	}
	if bad > 0 {
		t.Fatalf("Go and core.js differ on %d of %d strings", bad, n)
	}
	t.Logf("%d strings, %d of them with many joiners: Go and core.js agree on all", n, many)
	if many < 200 || many > n-n/20 {
		t.Fatalf("only %d of %d strings have many joiners: the strings do not test the limit", many, n)
	}
}
