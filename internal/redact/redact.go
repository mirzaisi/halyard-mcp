// Package redact finds one-time codes and payment card numbers in message
// text, so the reader can hide them from the assistant (docs/DESIGN.md,
// "Decided: hiding codes and card numbers"). It never changes the archive:
// it rewrites a copy of a text for one answer. It holds no state and reads
// no settings; whether hiding is on is the daemon's signed setting.
//
// The rules prefer missing an unusual format over hiding an ordinary number
// (a date, price, phone number, address, order number or year).
//
//   - Card numbers: 14 to 19 digits, written together or in the usual groups
//     with one kind of separator (space or hyphen), whose issuer prefix and
//     length belong to a card scheme and whose Luhn check digit is right. The
//     issuer table and the checksum follow Microsoft Presidio's
//     presidio_analyzer/predefined_recognizers/generic/payment_card.py (MIT,
//     Copyright (c) Microsoft Corporation, at commit
//     9fca0322720224cecdc8e5c7203cb37a2ef08519), narrowed and extended:
//     13-digit Visa and UATP are left out (they collide with phone numbers
//     and are rare), Mir (2200-2204) and Troy (9792) are added.
//   - One-time codes: a number of 4 to 8 digits (or two groups of 3 or 4)
//     close to a word that names a code, password, PIN or verification in
//     one of Halyard's six languages. The shape "code word, then a few
//     characters, then 4 to 8 digits" is Jiksi/reed's
//     apps/server/internal/privacy/redact.go (MIT, Copyright (c) Jiksi, at
//     commit b4187827d6643cf691a4302d115e622129aaeb42); here the word may
//     also follow the number, words that make "code" mean something else
//     (postal code, discount code, error code, order) cancel it, and the
//     number's own shape and neighbours (a year, a price, a phone number,
//     a percentage) rule it out.
//   - Sign-in steps: a number of 5 to 8 digits (or two groups of 3 or 4)
//     right after a verb that asks to type or use it ("use", "enter",
//     "eingeben", "girin", "ingresa", "digite", "أدخل" and the like), when a
//     word about signing in, an account, an app or a website is near ("Use
//     482193 to sign in", "Enter 482193 on the website").
//   - Spaced digits: next to a code word, 4 to 8 digits written one by one
//     or in pairs with the same separator ("4 8 2 1 9 3", "48 21 93").
//   - Copies: once a number is hidden as a code or card, every other copy
//     of the same digits in that text is hidden too: any run of digits
//     between non-digits, so also inside a link, glued to letters or joined
//     to other digits ("/u/17/482193", "77-482193"). Not hidden: a copy
//     in groups inside a longer number ("17/482 193"), and two
//     copies joined into one longer number when no copy stands alone
//     ("code: 482193 482193", or ASCII and Arabic-Indic digits side by side).
//
// Digits may be ASCII, Arabic-Indic (U+0660-0669, U+06F0-06F9) or
// full-width (U+FF10-FF19). Format characters (zero-width space, soft
// hyphen, direction marks and the like) between two digits or two letters
// are skipped, so "482\u200b193" is one number.
package redact

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind says what a span hides.
type Kind uint8

const (
	Code Kind = 1 // a one-time code, password or PIN
	Card Kind = 2 // a payment card number
)

// Span is one hidden part: byte offsets [Start, End) in the text.
type Span struct {
	Start, End int
	Kind       Kind
}

// Limits of the rules (see the package comment).
const (
	minCode, maxCode = 4, 8
	minCard, maxCard = 14, 19
	// a code word reaches this many characters (runes) after itself, and
	// fewer before itself, to find its number
	reachAfter  = 60
	reachBefore = 40
)

// digit returns the value of an ASCII or Arabic-Indic digit.
func digit(r rune) (int, bool) {
	switch {
	case r >= '0' && r <= '9':
		return int(r - '0'), true
	case r >= 0x0660 && r <= 0x0669:
		return int(r - 0x0660), true
	case r >= 0x06F0 && r <= 0x06F9:
		return int(r - 0x06F0), true
	case r >= 0xFF10 && r <= 0xFF19: // full-width
		return int(r - 0xFF10), true
	}
	return 0, false
}

func isDigit(r rune) bool { _, ok := digit(r); return ok }

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || isDigit(r) || unicode.IsDigit(r)
}

// number is a run of digit groups joined by single separators.
type number struct {
	start, end int    // rune indexes [start, end)
	groups     []int  // digits per group
	seps       []rune // separator after each group but the last
	digits     string // ASCII digits
}

// sepRune can join two digit groups of one number.
func sepRune(r rune) bool {
	switch r {
	case ' ', '-', '.', ',', '/', ' ', ' ', ' ':
		return true
	}
	return false
}

// numbers lists the digit runs of rs. A run glued to a letter on either side
// (a word such as "4821abc", "x4821" or "12th") is not a number.
func numbers(rs []rune) []number {
	var out []number
	for i := 0; i < len(rs); {
		if !isDigit(rs[i]) {
			i++
			continue
		}
		glued := i > 0 && isWordRune(rs[i-1])
		n := number{start: i}
		var b strings.Builder
		j := i
		for {
			k := j
			for k < len(rs) && isDigit(rs[k]) {
				d, _ := digit(rs[k])
				b.WriteByte(byte('0' + d))
				k++
			}
			n.groups = append(n.groups, k-j)
			j = k
			if j+1 < len(rs) && sepRune(rs[j]) && isDigit(rs[j+1]) {
				n.seps = append(n.seps, rs[j])
				j++
				continue
			}
			break
		}
		n.end, n.digits = j, b.String()
		if j < len(rs) && isWordRune(rs[j]) {
			glued = true
		}
		if glued {
			// skip the rest of the word as well
			for j < len(rs) && isWordRune(rs[j]) {
				j++
			}
		} else {
			out = append(out, n)
		}
		i = j
	}
	return out
}

// ---------- cards ----------

// luhn reports whether digits passes the Luhn checksum (ISO/IEC 7812).
func luhn(digits string) bool {
	sum := 0
	for i := 0; i < len(digits); i++ {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

func prefix(digits string, n int) int {
	if len(digits) < n {
		return -1
	}
	v := 0
	for i := 0; i < n; i++ {
		v = v*10 + int(digits[i]-'0')
	}
	return v
}

// issuer reports whether the prefix and length belong to a card scheme.
func issuer(d string) bool {
	n, p2, p3, p4 := len(d), prefix(d, 2), prefix(d, 3), prefix(d, 4)
	switch {
	case d[0] == '4' && (n == 16 || n == 19): // Visa
		return true
	case (p2 >= 51 && p2 <= 55 || p4 >= 2221 && p4 <= 2720) && n == 16: // Mastercard
		return true
	case (p2 == 34 || p2 == 37) && n == 15: // American Express
		return true
	case (p4 == 6011 || p2 == 65 || p3 >= 644 && p3 <= 649) && (n == 16 || n == 19): // Discover
		return true
	case (p3 >= 300 && p3 <= 305 || p2 == 36 || p2 == 38) && n == 14: // Diners Club
		return true
	case p2 == 35 && n >= 16 && n <= 19: // JCB
		return true
	case p2 == 62 && n >= 16 && n <= 19: // UnionPay
		return true
	case p4 >= 2200 && p4 <= 2204 && n == 16: // Mir
		return true
	case p4 == 9792 && n == 16: // Troy
		return true
	}
	return false
}

// cardShape: digits together, or groups of four (the last one 1 to 4), or
// the 4-6-5 and 4-6-4 groups of American Express and Diners Club, with one
// kind of separator, a space or a hyphen.
func cardShape(n number) bool {
	if len(n.groups) == 1 {
		return true
	}
	for _, s := range n.seps {
		if s != n.seps[0] || (s != ' ' && s != '-') {
			return false
		}
	}
	g := n.groups
	if len(g) == 3 && g[0] == 4 && g[1] == 6 && (g[2] == 5 || g[2] == 4) {
		return true
	}
	for i, x := range g {
		if i < len(g)-1 && x != 4 || i == len(g)-1 && (x < 1 || x > 4) {
			return false
		}
	}
	return true
}

func isCard(rs []rune, n number) bool {
	if len(n.digits) < minCard || len(n.digits) > maxCard || !cardShape(n) {
		return false
	}
	if n.start > 0 && rs[n.start-1] == '+' || n.end < len(rs) && rs[n.end] == '@' {
		return false // a phone number or a chat id
	}
	return issuer(n.digits) && luhn(n.digits)
}

// ---------- codes ----------

// codeShape: 4 to 8 digits together, or two groups of 3 or two of 4 joined
// by a space or a hyphen (123 456, 1234-5678), or 4 to 8 digits written one
// by one or in three or four pairs with one such separator (4 8 2 1 9 3,
// 48 21 93).
func codeShape(n number) bool {
	switch len(n.groups) {
	case 1:
		return n.groups[0] >= minCode && n.groups[0] <= maxCode
	case 2:
		return (n.seps[0] == ' ' || n.seps[0] == '-') && n.groups[0] == n.groups[1] && (n.groups[0] == 3 || n.groups[0] == 4)
	}
	return spacedShape(n)
}

// spacedShape: 4 to 8 single digits, or 3 or 4 pairs, all joined by the same
// space or hyphen.
func spacedShape(n number) bool {
	g := n.groups
	if len(n.digits) < minCode || len(n.digits) > maxCode || (g[0] != 1 && g[0] != 2) || (g[0] == 2 && len(g) < 3) {
		return false
	}
	for i, x := range g {
		if x != g[0] || i < len(n.seps) && (n.seps[i] != n.seps[0] || n.seps[0] != ' ' && n.seps[0] != '-') {
			return false
		}
	}
	return true
}

// currency symbols before an amount
const currency = "$€£¥₺₹₽₩₪﷼¢"

// money and unit words after a number (folded, as fold makes them)
var unitWords = map[string]bool{
	"tl": true, "try": true, "usd": true, "eur": true, "gbp": true, "lira": true, "liras": true, "euro": true, "euros": true,
	"dolar": true, "dolares": true, "dollar": true, "dollars": true, "reais": true, "real": true, "pesos": true, "peso": true,
	"kr": true, "chf": true, "sar": true, "aed": true, "egp": true, "km": true, "kg": true, "m": true, "m2": true, "gb": true,
	"mb": true, "ml": true, "cm": true, "mm": true, "kb": true, "ريال": true, "دولار": true, "جنيه": true, "درهم": true, "دينار": true, "يورو": true,
}

// plausibleCode rules out numbers that are something else by their
// neighbours or value: a year, a price, a phone number (+), a reference
// number (#), a percentage, a chat id.
func plausibleCode(rs []rune, n number, words []word) bool {
	if !codeShape(n) {
		return false
	}
	if len(n.groups) == 1 && len(n.digits) == 4 {
		if y := prefix(n.digits, 4); y >= 1900 && y <= 2099 {
			return false
		}
	}
	prev := n.start - 1
	if prev >= 0 && rs[prev] == ' ' {
		prev--
	}
	if prev >= 0 && (rs[prev] == '+' || rs[prev] == '#' || strings.ContainsRune(currency, rs[prev])) {
		return false
	}
	if n.end < len(rs) {
		switch rs[n.end] {
		case '%', '@', '°':
			return false
		}
		// a currency sign right after, or after one space: "15000€", "15000 €"
		if next := n.end + 1; strings.ContainsRune(currency, rs[n.end]) || rs[n.end] == ' ' && next < len(rs) && strings.ContainsRune(currency, rs[next]) {
			return false
		}
	}
	// a money or unit word right after: "1500 TL", "2500 km"
	for _, w := range words {
		if w.start >= n.end {
			if w.start-n.end <= 1 && unitWords[w.folded] {
				return false
			}
			break
		}
	}
	return true
}

// word is a run of letters and digits with its folded form. Numbers are
// words too; they match no code word and no other word.
type word struct {
	start, end int // rune indexes
	folded     string
}

// fold lowers a rune and drops the accents of the letters these languages
// use, one rune for one rune, so indexes stay aligned.
func fold(r rune) rune {
	switch r {
	case 'İ', 'I', 'ı':
		return 'i'
	}
	r = unicode.ToLower(r)
	if f, ok := plainLetter[r]; ok {
		return f
	}
	return r
}

var plainLetter = map[rune]rune{
	'á': 'a', 'à': 'a', 'â': 'a', 'ä': 'a', 'ã': 'a', 'å': 'a', 'ç': 'c', 'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i', 'ñ': 'n', 'ó': 'o', 'ò': 'o', 'ô': 'o', 'ö': 'o', 'õ': 'o',
	'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ğ': 'g', 'ş': 's',
	// Arabic letter forms that vary in writing
	'أ': 'ا', 'إ': 'ا', 'آ': 'ا', 'ة': 'ه', 'ى': 'ي',
}

func words(rs []rune) []word {
	var out []word
	for i := 0; i < len(rs); {
		if !isWordRune(rs[i]) {
			i++
			continue
		}
		j := i
		var b strings.Builder
		for j < len(rs) && isWordRune(rs[j]) {
			if !unicode.IsMark(rs[j]) && rs[j] != 'ـ' { // Arabic tatweel and marks are left out
				b.WriteRune(fold(rs[j]))
			}
			j++
		}
		out = append(out, word{start: i, end: j, folded: b.String()})
		i = j
	}
	return out
}

// codeWord reports whether w names a code. how: '=' the whole word, '<' the
// word starts with it, '>' the word ends with it, '~' the word contains it.
type match struct {
	w   string
	how byte
}

var codeWords = []match{
	// English
	{"code", '<'}, {"passcode", '<'}, {"password", '<'}, {"otp", '='}, {"pin", '='}, {"2fa", '='}, {"token", '='},
	{"passwort", '>'},
	// verify, verification, verificar, verificación, verificação, verifizieren
	{"verif", '<'},
	// German (compounds end with the word: Bestätigungscode, Einmalpasswort)
	{"code", '>'}, {"tan", '='}, {"mtan", '='}, {"smstan", '='}, {"kennwort", '<'}, {"bestatig", '<'},
	// Turkish
	{"kod", '<'}, {"sifre", '<'}, {"parola", '<'}, {"dogrulama", '<'},
	// Spanish and Portuguese
	{"codigo", '<'}, {"clave", '<'}, {"contrasena", '<'}, {"senha", '<'},
	// Arabic (prefixes such as ال and suffixes such as ك attach to the word)
	{"رمز", '~'}, {"كود", '~'}, {"تحقق", '~'}, {"المرور", '~'}, {"السري", '~'},
}

// otherWords make a code word mean something else: postal code, area code,
// discount code, error code, order number, colour code, barcode. An entry
// that starts with "=" counts only as the whole word.
var otherWords = []string{
	// English
	"zip", "postal", "=post", "postcode", "area", "country", "=dial", "promo", "discount", "coupon", "voucher", "gift", "referral", "invite",
	"product", "=item", "error", "status", "dress", "=qr", "bar", "colour", "color", "source", "tracking", "order", "reference",
	"=ref", "=sku", "=tax", "swift", "iban", "=sort", "booking",
	// German
	"rabatt", "gutschein", "aktion", "fehler", "farbe", "lander", "vorwahl", "produkt", "artikel", "sendung", "bestell",
	"referenz", "einladung", "quell", "steuer", "postleit",
	// Turkish
	"posta", "=alan", "ulke", "indirim", "kupon", "hediye", "urun", "hata", "renk", "kaynak", "takip", "siparis", "referans",
	"davet", "kampanya", "promosyon", "vergi", "barkod",
	// Spanish
	"pais", "descuento", "cupon", "promocion", "regalo", "producto", "seguimiento", "pedido", "referencia", "invitacion",
	"barras", "fuente", "impuesto",
	// Portuguese
	"=cep", "desconto", "cupom", "promocao", "presente", "produto", "=erro", "=cor", "rastreio", "rastreamento", "convite", "fonte", "imposto",
	// Arabic
	"بريد", "خصم", "قسيمه", "ترويج", "هديه", "منتج", "خطا", "منطقه", "تتبع", "طلب", "مرجع", "دعوه", "شريطي", "ضريب", "لون",
}

func arabic(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return r >= 0x0600 && r <= 0x06FF
}

func matches(w string, m match) bool {
	switch m.how {
	case '=':
		return w == m.w
	case '<':
		return strings.HasPrefix(w, m.w)
	case '>':
		return strings.HasSuffix(w, m.w)
	case '~':
		return strings.Contains(w, m.w)
	}
	return false
}

func isCodeWord(w string) bool {
	for _, m := range codeWords {
		if matches(w, m) {
			return true
		}
	}
	return false
}

// otherWord: w starts with one of otherWords, or contains one of at least
// five letters (a compound such as "rabattcode") or an Arabic one (prefixes
// such as ال attach to the word); "=" entries only as the whole word.
func otherWord(w string) bool {
	for _, o := range otherWords {
		if whole, ok := strings.CutPrefix(o, "="); ok {
			if w == whole {
				return true
			}
			continue
		}
		if strings.HasPrefix(w, o) || (utf8.RuneCountInString(o) >= 5 || arabic(o)) && strings.Contains(w, o) {
			return true
		}
	}
	return false
}

// keywords returns the code words of ws that no neighbouring word (two
// before, two after, or the word itself) turns into something else.
func keywords(ws []word) []word {
	var out []word
	for i, w := range ws {
		if !isCodeWord(w.folded) {
			continue
		}
		other := false
		for k := max(0, i-2); k <= min(len(ws)-1, i+2) && !other; k++ {
			other = otherWord(ws[k].folded)
		}
		if !other {
			out = append(out, w)
		}
	}
	return out
}

// Sign-in steps: a verb that asks to type or use a
// number, with the number right after it, counts as a code word when a
// sign-in word is near.
var useVerbs = []match{
	// English
	{"use", '='}, {"enter", '='}, {"type", '='},
	// German
	{"verwende", '<'}, {"eingeben", '='}, {"gib", '='},
	// Turkish
	{"gir", '='}, {"girin", '='}, {"giriniz", '='}, {"kullan", '='}, {"kullanin", '='},
	// Spanish and Portuguese
	{"usa", '='}, {"ingresa", '='}, {"ingrese", '='}, {"introduce", '='}, {"introduzca", '='}, {"digite", '='}, {"insira", '='}, {"utilize", '='},
	// Arabic
	{"ادخل", '='}, {"استخدم", '='},
}

var signInWords = []match{
	// English
	{"sign", '<'}, {"log", '='}, {"login", '<'}, {"logon", '<'}, {"website", '<'}, {"site", '='}, {"app", '='},
	{"account", '<'}, {"access", '<'}, {"confirm", '<'},
	// German
	{"anmeld", '<'}, {"anzumeld", '<'}, {"einlogg", '<'}, {"einzulogg", '<'}, {"webseite", '<'}, {"konto", '<'},
	// Turkish
	{"giris", '<'}, {"oturum", '<'}, {"hesab", '<'}, {"hesap", '<'}, {"uygulama", '<'}, {"sitesi", '<'},
	// Spanish and Portuguese
	{"iniciar", '<'}, {"sesion", '<'}, {"acceder", '<'}, {"cuenta", '<'}, {"sitio", '<'}, {"web", '='}, {"aplicacion", '<'},
	{"entrar", '<'}, {"acessar", '<'}, {"conta", '='}, {"aplicativo", '<'},
	// Arabic
	{"الدخول", '~'}, {"حساب", '~'}, {"تسجيل", '~'}, {"الموقع", '~'}, {"التطبيق", '~'},
}

func isOneOf(w string, ms []match) bool {
	for _, m := range ms {
		if matches(w, m) {
			return true
		}
	}
	return false
}

// signInNumbers returns the numbers a use verb asks to type: right after the
// verb (one space), at least 5 digits or two groups, with a sign-in word
// within reach and no word next to the verb that makes it something else.
func signInNumbers(rs []rune, ws []word, nums []number) []int {
	var out []int
	for i, w := range ws {
		if !isOneOf(w.folded, useVerbs) || w.end >= len(rs) || rs[w.end] != ' ' {
			continue
		}
		other := false
		for k := max(0, i-2); k <= min(len(ws)-1, i+3) && !other; k++ {
			other = otherWord(ws[k].folded)
		}
		if other {
			continue
		}
		for ni, n := range nums {
			if n.start != w.end+1 || !plausibleCode(rs, n, ws) || len(n.groups) == 1 && n.groups[0] < 5 {
				continue
			}
			for _, x := range ws {
				if x.end >= w.start-reachBefore && x.start <= n.end+reachAfter && isOneOf(x.folded, signInWords) {
					out = append(out, ni)
					break
				}
			}
		}
	}
	return out
}

// ---------- finding and replacing ----------

// Find returns the parts of s to hide, in order, not overlapping.
func Find(s string) []Span {
	spans, _ := find(s, nil)
	return spans
}

// Secrets are the digits of the codes and card numbers found in some
// texts, with their kind, so that the same digits can be hidden in the
// other parts of one message (FindKnown, ReplaceKnown).
type Secrets map[string]Kind

// SecretsOf finds the codes and card numbers in each of texts, the parts
// and versions of one message (text, caption, file name, every edit, a
// voice transcript, the quoted text). A code hidden in one part must be
// hidden in the others too: "Your verification code is 482193" with the
// file 482193.pdf, or an edit that repeats only the number, would show it
// otherwise.
func SecretsOf(texts ...string) Secrets {
	var out Secrets
	for _, t := range texts {
		_, sec := find(t, nil)
		for d, k := range sec {
			if out == nil {
				out = Secrets{}
			}
			if out[d] != Card {
				out[d] = k
			}
		}
	}
	return out
}

// FindKnown is Find that also hides every copy of known's digits in s,
// under the same rules as a copy of a code found in s itself.
func FindKnown(s string, known Secrets) []Span {
	spans, _ := find(s, known)
	return spans
}

// ReplaceKnown is Replace with FindKnown.
func ReplaceKnown(s string, known Secrets, codeMark, cardMark string) (string, int) {
	return replace(s, FindKnown(s, known), codeMark, cardMark)
}

// find returns the parts of s to hide and the digits of every code and card
// found in s by the rules (known is added to them for hiding copies).
func find(s string, known Secrets) ([]Span, Secrets) {
	if !strings.ContainsFunc(s, isDigit) {
		return nil, nil
	}
	// runes and the byte offsets where each starts and ends (an invalid byte
	// is one rune); format characters between two digits or two letters are
	// left out, so they split no number and no word
	type at struct {
		r          rune
		start, end int
	}
	var all []at
	for i, r := range s {
		_, size := utf8.DecodeRuneInString(s[i:])
		all = append(all, at{r, i, i + size})
	}
	rs := make([]rune, 0, len(all))
	off := make([]int, 0, len(all)+1)
	ends := make([]int, 0, len(all))
	for i, a := range all {
		if unicode.Is(unicode.Cf, a.r) && len(rs) > 0 {
			next := rune(-1)
			for _, x := range all[i+1:] {
				if !unicode.Is(unicode.Cf, x.r) {
					next = x.r
					break
				}
			}
			prev := rs[len(rs)-1]
			if isDigit(prev) && isDigit(next) || unicode.IsLetter(prev) && unicode.IsLetter(next) {
				continue
			}
		}
		rs, off, ends = append(rs, a.r), append(off, a.start), append(ends, a.end)
	}
	off = append(off, len(s))
	nums := numbers(rs)
	if len(nums) == 0 {
		return nil, nil
	}
	ws := words(rs)
	hide := make([]Kind, len(nums))
	for i, n := range nums {
		if isCard(rs, n) {
			hide[i] = Card
		}
	}
	// each code word hides one number: the nearest plausible one after it,
	// else the nearest before it
	for _, k := range keywords(ws) {
		best, bestGap := -1, 0
		for i, n := range nums {
			if hide[i] == Card || !plausibleCode(rs, n, ws) {
				continue
			}
			if n.start >= k.end && n.start-k.end <= reachAfter && (best < 0 || n.start-k.end < bestGap) {
				best, bestGap = i, n.start-k.end
			}
		}
		if best < 0 {
			for i, n := range nums {
				if hide[i] == Card || !plausibleCode(rs, n, ws) {
					continue
				}
				if n.end <= k.start && k.start-n.end <= reachBefore && (best < 0 || k.start-n.end < bestGap) {
					best, bestGap = i, k.start-n.end
				}
			}
		}
		if best >= 0 {
			hide[best] = Code
		}
	}
	for _, i := range signInNumbers(rs, ws, nums) {
		if hide[i] == 0 {
			hide[i] = Code
		}
	}
	// A hidden code or card hides every copy of its digits in the same text:
	// a code repeated in the sentence or in a link must not reach the AI, and
	// a search for it must not find the message through the visible copy.
	secret := map[string]Kind{}
	for i, n := range nums {
		if hide[i] != 0 {
			secret[n.digits] = hide[i]
		}
	}
	own := Secrets{}
	for d, k := range secret {
		own[d] = k
	}
	for d, k := range known {
		if _, ok := secret[d]; !ok {
			secret[d] = k
		}
	}
	if len(secret) == 0 {
		return nil, nil
	}
	covered := make([]bool, len(rs))
	var out []Span
	for i, n := range nums {
		if hide[i] == 0 {
			hide[i] = secret[n.digits]
		}
		if hide[i] != 0 {
			for j := n.start; j < n.end; j++ {
				covered[j] = true
			}
			out = append(out, Span{Start: off[n.start], End: ends[n.end-1], Kind: hide[i]})
		}
	}
	// Every other maximal digit run is compared too: a copy glued to letters
	// ("v482193", "482193abc") or joined to other digits ("/u/17/482193",
	// "77-482193", "482193 482193") is not a number of its own, but the
	// search index splits it out, so its digits are hidden as well.
	extra := false
	for i := 0; i < len(rs); {
		if covered[i] || !isDigit(rs[i]) {
			i++
			continue
		}
		var b strings.Builder
		j := i
		for j < len(rs) && isDigit(rs[j]) && !covered[j] {
			d, _ := digit(rs[j])
			b.WriteByte(byte('0' + d))
			j++
		}
		if k := secret[b.String()]; k != 0 {
			out = append(out, Span{Start: off[i], End: ends[j-1], Kind: k})
			extra = true
		}
		i = j
	}
	if extra {
		sort.Slice(out, func(a, b int) bool { return out[a].Start < out[b].Start })
	}
	return out, own
}

// Replace returns s with every code replaced by codeMark and every card
// number by cardMark, and how many parts it replaced.
func Replace(s, codeMark, cardMark string) (string, int) {
	return replace(s, Find(s), codeMark, cardMark)
}

func replace(s string, spans []Span, codeMark, cardMark string) (string, int) {
	if len(spans) == 0 {
		return s, 0
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(s[last:sp.Start])
		if sp.Kind == Card {
			b.WriteString(cardMark)
		} else {
			b.WriteString(codeMark)
		}
		last = sp.End
	}
	b.WriteString(s[last:])
	return b.String(), len(spans)
}
