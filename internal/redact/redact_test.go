package redact

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// sample is one line of testdata/messages.txt.
type sample struct {
	lang, text string
	want       []Span // in text, without the markers
	line       int
}

// parseSample strips {{code}} and [[card]] markers and records their spans.
func parseSample(s string) (string, []Span, error) {
	var b strings.Builder
	var want []Span
	for len(s) > 0 {
		i := strings.IndexAny(s, "{[")
		if i < 0 || i+1 >= len(s) || s[i+1] != s[i] {
			if i < 0 {
				b.WriteString(s)
				break
			}
			b.WriteString(s[:i+1])
			s = s[i+1:]
			continue
		}
		b.WriteString(s[:i])
		kind, closing := Code, "}}"
		if s[i] == '[' {
			kind, closing = Card, "]]"
		}
		rest := s[i+2:]
		j := strings.Index(rest, closing)
		if j < 0 {
			return "", nil, fmt.Errorf("unclosed marker")
		}
		start := b.Len()
		b.WriteString(rest[:j])
		want = append(want, Span{Start: start, End: b.Len(), Kind: kind})
		s = rest[j+2:]
	}
	return b.String(), want, nil
}

func loadSamples(t *testing.T, path string) []sample {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []sample
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lang, text, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("line %d: no tab", n)
		}
		text = strings.ReplaceAll(text, `\n`, "\n")
		plain, want, err := parseSample(text)
		if err != nil {
			t.Fatalf("line %d: %v", n, err)
		}
		out = append(out, sample{lang: lang, text: plain, want: want, line: n})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// tally is one row of the measured table.
type tally struct {
	messages, normal                      int // all messages; messages with numbers that must all stay
	codes, codesHit, cards, cardsHit      int
	falseHidden, normalNumbers, wrongKind int
}

// numberCount counts the digit runs of s outside the expected spans.
func numberCount(s string, want []Span) int {
	n := 0
	in := func(i int) bool {
		for _, w := range want {
			if i >= w.Start && i < w.End {
				return true
			}
		}
		return false
	}
	prev := false
	for i, r := range s {
		d := isDigit(r)
		if d && !prev && !in(i) {
			n++
		}
		prev = d
	}
	return n
}

// score runs the detector over a set and returns the table. strict: a
// number hidden by mistake is a test error.
func score(t *testing.T, samples []sample, strict bool) (total *tally, table string) {
	by := map[string]*tally{}
	total = &tally{}
	for _, s := range samples {
		tl := by[s.lang]
		if tl == nil {
			tl = &tally{}
			by[s.lang] = tl
		}
		got := Find(s.text)
		for _, x := range []*tally{tl, total} {
			x.messages++
			if len(s.want) == 0 && strings.ContainsFunc(s.text, isDigit) {
				x.normal++
			}
			x.normalNumbers += numberCount(s.text, s.want)
		}
		for _, w := range s.want {
			var g Span
			ok := false
			for _, x := range got {
				if x.Start == w.Start && x.End == w.End {
					g, ok = x, true
				}
			}
			for _, x := range []*tally{tl, total} {
				if w.Kind == Code {
					x.codes++
				} else {
					x.cards++
				}
				switch {
				case ok && g.Kind == w.Kind && w.Kind == Code:
					x.codesHit++
				case ok && g.Kind == w.Kind:
					x.cardsHit++
				case ok:
					x.wrongKind++
				}
			}
			if !ok {
				t.Logf("missed (line %d, %s): %q in %q", s.line, s.lang, s.text[w.Start:w.End], s.text)
			}
		}
		for _, g := range got {
			expected := false
			for _, w := range s.want {
				if g.Start == w.Start && g.End == w.End {
					expected = true
				}
			}
			if !expected {
				tl.falseHidden++
				total.falseHidden++
				msg := fmt.Sprintf("hidden but must stay (line %d, %s): %q in %q", s.line, s.lang, s.text[g.Start:g.End], s.text)
				if strict {
					t.Error(msg)
				} else {
					t.Log(msg)
				}
			}
		}
	}
	langs := make([]string, 0, len(by))
	for l := range by {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	var b strings.Builder
	b.WriteString("\n| Language | Messages | Codes found | Cards found | Messages with numbers that must stay | Numbers that must stay | Hidden by mistake |\n|---|---|---|---|---|---|---|\n")
	row := func(name string, x *tally) {
		fmt.Fprintf(&b, "| %s | %d | %d of %d | %d of %d | %d | %d | %d |\n", name, x.messages, x.codesHit, x.codes, x.cardsHit, x.cards, x.normal, x.normalNumbers, x.falseHidden)
	}
	for _, l := range langs {
		row(l, by[l])
	}
	row("all", total)
	if total.wrongKind > 0 {
		t.Errorf("%d parts hidden as the wrong kind", total.wrongKind)
	}
	return total, b.String()
}

// TestMeasuredSet runs the detector over the made-up set (testdata/
// messages.txt) and prints the table that docs/DESIGN.md quotes ("Decided:
// hiding codes and card numbers"). It fails when a number that must stay is
// hidden, and when fewer codes or cards are found than the floor below.
func TestMeasuredSet(t *testing.T) {
	samples := loadSamples(t, "testdata/messages.txt")
	if len(samples) < 300 {
		t.Fatalf("the set has %d messages, want at least 300", len(samples))
	}
	total, table := score(t, samples, true)
	t.Log(table)
	if total.codesHit < total.codes*9/10 {
		t.Errorf("codes found %d of %d, want at least 90%%", total.codesHit, total.codes)
	}
	if total.cardsHit != total.cards {
		t.Errorf("cards found %d of %d, want all", total.cardsHit, total.cards)
	}
}

// TestHardSet runs the harder set (testdata/hard.txt), written after the
// rules and not used to tune them. Its misses and mistakes are recorded
// here as they were measured; the test fails only when they get worse.
func TestHardSet(t *testing.T) {
	total, table := score(t, loadSamples(t, "testdata/hard.txt"), false)
	t.Log(table)
	const recordedCodes, recordedCards, recordedFalse = hardCodesFound, hardCardsFound, hardFalseHidden
	if total.codesHit < recordedCodes || total.cardsHit < recordedCards || total.falseHidden > recordedFalse {
		t.Errorf("worse than recorded: codes %d (was %d), cards %d (was %d), hidden by mistake %d (was %d)",
			total.codesHit, recordedCodes, total.cardsHit, recordedCards, total.falseHidden, recordedFalse)
	}
}

// What TestHardSet measured on 26 Dec 2026 (docs/DESIGN.md quotes it).
const (
	hardCodesFound  = 19
	hardCardsFound  = 6
	hardFalseHidden = 1
)

func TestReplace(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Your code is 482193.", "Your code is <C>."},
		{"482193 is your code", "<C> is your code"},
		{"card 4111 1111 1111 1111 ok", "card <K> ok"},
		{"no numbers here", "no numbers here"},
		{"code 2026", "code 2026"},               // a year
		{"code +15550101", "code +15550101"},     // a phone number
		{"code #48213", "code #48213"},           // a reference
		{"code 4821%", "code 4821%"},             // a percentage
		{"code $4821", "code $4821"},             // a price
		{"code 4821 TL", "code 4821 TL"},         // a price
		{"code x4821", "code x4821"},             // glued to a word
		{"code 4821abc", "code 4821abc"},         // glued to a word
		{"code 123", "code 123"},                 // too short
		{"code 123456789", "code 123456789"},     // too long
		{"code 555 0100", "code 555 0100"},       // a phone shape, not 3-3 or 4-4
		{"code 12.12.2026", "code 12.12.2026"},   // a date
		{"zip code 90210", "zip code 90210"},     // another meaning
		{"رمز التحقق ٤٨٢١٩٣", "رمز التحقق <C>"},  // Arabic-Indic digits
		{"4111111111111112", "4111111111111112"}, // check digit wrong
		{"4222222222222", "4222222222222"},       // 13-digit Visa left out (phone numbers)
		{"15550101234567@s.whatsapp.net", "15550101234567@s.whatsapp.net"},
		{"code 482193 and 4111111111111111", "code <C> and <K>"},
	}
	for _, c := range cases {
		got, _ := Replace(c.in, "<C>", "<K>")
		if got != c.want {
			t.Errorf("Replace(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A code word claims one number: the nearest after it, else before it.
func TestOneNumberPerWord(t *testing.T) {
	got, n := Replace("Code 482193, call 4821 later", "<C>", "<K>")
	if got != "Code <C>, call 4821 later" || n != 1 {
		t.Fatalf("got %q (%d)", got, n)
	}
}

// A hidden code or card hides every copy of its digits in the same text, so
// no copy reaches the assistant or lets a search find the message.
func TestCopiesHidden(t *testing.T) {
	cases := []struct {
		in, want string
		n        int
	}{
		{"Your verification code is 482193. Do not share 482193", "Your verification code is <C>. Do not share <C>", 2},
		{"482193 is your code. Never give 482193 to anybody.", "<C> is your code. Never give <C> to anybody.", 2},
		{"Tu código es 482193 https://example.com/v/482193", "Tu código es <C> https://example.com/v/<C>", 2},
		{"code 482193, link https://example.com/?c=482193&u=7", "code <C>, link https://example.com/?c=<C>&u=7", 2},
		{"code 482193 or tap example.com/v482193x", "code <C> or tap example.com/v<C>x", 2},
		{"code 482 193, again 482193", "code <C>, again <C>", 2},
		{"card 4111 1111 1111 1111, again 4111-1111-1111-1111", "card <K>, again <K>", 2},
		// copies joined to other digits: the search index splits them out
		{"Your code is 482193. Open https://example.com/u/17/482193", "Your code is <C>. Open https://example.com/u/17/<C>", 2},
		{"Your code is 482193. Open https://example.com/v/482193/17", "Your code is <C>. Open https://example.com/v/<C>/17", 2},
		{"Your code is 482193, ref 77-482193", "Your code is <C>, ref 77-<C>", 2},
		{"Your code is 482193. Ref 482193-01", "Your code is <C>. Ref <C>-01", 2},
		{"Your code is 482193, again: 482193 482193", "Your code is <C>, again: <C> <C>", 3},
		{"Your code is 482193 (482193/482193)", "Your code is <C> (<C>/<C>)", 3},
		{"code 4111 1111 1111 1111 card, ref 7/4111111111111111", "code <K> card, ref 7/<K>", 2},
		// other numbers stay, also ones that contain the code's digits
		{"Your code is 482193. Seat 4821930, call +1 555 0148", "Your code is <C>. Seat 4821930, call +1 555 0148", 1},
		// a number seen only without a code word stays
		{"call 4821 at 4821", "call 4821 at 4821", 0},
		// known misses (DESIGN.md): two copies joined into one longer number
		// with no copy standing alone, in ASCII or mixed with Arabic-Indic
		{"Your verification code: 482193 482193", "Your verification code: 482193 482193", 0},
		{"رمز التحقق ٤٨٢١٩٣ 482193", "رمز التحقق ٤٨٢١٩٣ 482193", 0},
	}
	for _, c := range cases {
		got, n := Replace(c.in, "<C>", "<K>")
		if got != c.want || n != c.n {
			t.Errorf("Replace(%q) = %q (%d), want %q (%d)", c.in, got, n, c.want, c.n)
		}
		if c.n > 0 && !strings.Contains(c.want, "482193") && (strings.Contains(got, "482193") || strings.Contains(got, "4111")) {
			t.Errorf("Replace(%q) left a copy: %q", c.in, got)
		}
	}
}

func TestLuhnAndIssuer(t *testing.T) {
	for _, d := range []string{"4111111111111111", "5555555555554444", "378282246310005", "6011111111111117", "3530111333300000",
		"30569309025904", "6200000000000005", "2223003122003222", "9792000000000003", "2200000000000004", "4111111111111111110"} {
		if !luhn(d) || !issuer(d) {
			t.Errorf("%s: luhn %v issuer %v", d, luhn(d), issuer(d))
		}
	}
	for _, d := range []string{"9122202972997528", "104348395486200", "8579868282880727", "4222222222222"} {
		if luhn(d) && issuer(d) {
			t.Errorf("%s counts as a card", d)
		}
	}
}

// Find never panics and its spans are in order, inside the text, on rune
// boundaries, whatever the input.
func FuzzFind(f *testing.F) {
	for _, s := range []string{"code 482193", "4111 1111 1111 1111", "رمز ٤٨٢١٩٣", "\xff\xfe12345678", "1-2-3-4-5-6-7-8-9-0-1-2-3-4-5-6"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		last := 0
		for _, sp := range Find(s) {
			if sp.Start < last || sp.End <= sp.Start || sp.End > len(s) {
				t.Fatalf("bad span %+v in %q", sp, s)
			}
			last = sp.End
		}
		out, _ := Replace(s, "<C>", "<K>")
		_ = out
	})
}

// The codes found in one part of a message are hidden in its other
// parts, where they have no code word of their own.
func TestKnownSecretsAcrossParts(t *testing.T) {
	sec := SecretsOf("Your verification code is 482193", "482193.pdf", "")
	if sec["482193"] != Code || len(sec) != 1 {
		t.Fatalf("secrets: %v", sec)
	}
	if got, n := ReplaceKnown("482193.pdf", sec, "[code]", "[card]"); got != "[code].pdf" || n != 1 {
		t.Fatalf("file name: %q %d", got, n)
	}
	if got, _ := Replace("482193.pdf", "[code]", "[card]"); got != "482193.pdf" {
		t.Fatalf("control: the file name alone was hidden: %q", got)
	}
	if got, n := ReplaceKnown("room 4012, see https://example.com/x/482193", sec, "[code]", "[card]"); got != "room 4012, see https://example.com/x/[code]" || n != 1 {
		t.Fatalf("copy in a link: %q %d", got, n)
	}
	if got, n := ReplaceKnown("order 4821930", sec, "[code]", "[card]"); n != 0 || got != "order 4821930" {
		t.Fatalf("a longer number was cut: %q", got)
	}
	if SecretsOf("meet at 14:30 in room 4012") != nil {
		t.Fatal("secrets in a text without codes")
	}
	card := SecretsOf("my card is 4111 1111 1111 1111")
	if got, _ := ReplaceKnown("ref 4111111111111111", card, "[code]", "[card]"); got != "ref [card]" {
		t.Fatalf("card copy: %q", got)
	}
}

// The 16 common code-message shapes are all
// hidden (made-up numbers), and ordinary numbers next to the same verbs,
// spacing, digits and format characters stay: prices, dates, phone numbers,
// order counts.
func TestCheckShapes(t *testing.T) {
	for _, s := range []string{
		"Your WhatsApp code: 482-193",
		"482193 is your verification code.",
		"Use 482193 to sign in. Do not share it.",
		"Your login code is 4 8 2 1 9 3",
		"Your code is ４８２１９３",
		"G-482193 is your Google verification code.",
		"Kodunuz: 482193",
		"Doğrulama kodunuz 482193'dir.",
		"Your one-time password is 48219375",
		"OTP 482193 for txn of 50 EUR",
		"Your PIN: 4821",
		"Enter 482193 on the website",
		"Code: 48 21 93",
		"Your code is 482​193",
		"482193\nThat's your code",
		"Card 4111 1111 1111 1111 exp 12/29",
		// the same in the other languages
		"Gib 482193 ein, um dich anzumelden.",
		"Giriş yapmak için 482193 kullanın. Uygulamaya girin: kullan 482193",
		"Ingresa 482193 para iniciar sesión.",
		"Digite 482193 para entrar na conta.",
		"أدخل 482193 لتسجيل الدخول",
	} {
		out, n := Replace(s, "<C>", "<K>")
		if n == 0 || strings.ContainsAny(strings.Map(func(r rune) rune {
			if d, ok := digit(r); ok {
				return rune('0' + d)
			}
			return -1
		}, out), "0123456789") && !strings.Contains(s, "EUR") && !strings.Contains(s, "12/29") && !strings.Contains(s, "G-") {
			t.Errorf("not hidden: %q -> %q", s, out)
		}
	}
	for _, s := range []string{
		"Use 25000 TL for the deposit, then sign in to the app.",
		"Enter 2026 as the year on the website.",
		"Use 12000 steps a day as your goal.",
		"Enter ₺150000 in your account.",
		"Enter 15000 € on the website",
		"Use 558812 order number on the website to track it.",
		"Use +1 555 0101 to sign in? Call me instead.",
		"Log in on the website on 12.05.2026 at 14:30.",
		"We sold 4 8 2 1 9 3 boxes this week",
		"Order 48 21 93 arrived at the site.",
		"Postal code 34 12 56, sign in to see it.",
		"Price: ４８２１９３ yen",
		"Call +1 555​0101 tomorrow.",
		"Your order count is 482193 at the app store.",
		"Room 12 34 56 is free.",
	} {
		if out, n := Replace(s, "<C>", "<K>"); n != 0 {
			t.Errorf("an ordinary number was hidden: %q -> %q", s, out)
		}
	}
	// a format character inside a number is hidden with it, one inside a word
	// does not split it, and the text around stays byte for byte
	if out, _ := Replace("code: 482­193!", "<C>", "<K>"); out != "code: <C>!" {
		t.Fatalf("%q", out)
	}
	if out, _ := Replace("co​de 482193​.", "<C>", "<K>"); out != "co​de <C>​." {
		t.Fatalf("%q", out)
	}
}
