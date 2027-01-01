package draft

import (
	"slices"
	"unicode"
)

// The hidden-character rule as views show it: every HiddenRune is drawn as a
// box with its code point, except tab and line feed and a few characters
// that change how ordinary text looks (benign). It is the Go copy of
// app/ui/core.js and the Send card (benign, HIDDEN); all three are tested
// against testdata/shown.json. The emoji properties come from
// emoji_table.go, which app/ui/tools/emoji-table.js generates.

// The England, Scotland and Wales flags: a black flag and tag characters,
// the only tag characters a chat message needs.
var tagFlags = [][]rune{
	{0x1f3f4, 0xe0067, 0xe0062, 0xe0065, 0xe006e, 0xe0067, 0xe007f},
	{0x1f3f4, 0xe0067, 0xe0062, 0xe0073, 0xe0063, 0xe0074, 0xe007f},
	{0x1f3f4, 0xe0067, 0xe0062, 0xe0077, 0xe006c, 0xe0073, 0xe007f},
}

// joiningScripts use the zero-width non-joiner or joiner inside words
// (Persian, Urdu, Hindi and other Indian scripts).
var joiningScripts = []*unicode.RangeTable{unicode.Arabic, unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati,
	unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala}

func at(rs []rune, i int) rune {
	if i < 0 || i >= len(rs) {
		return -1
	}
	return rs[i]
}

func picto(r rune) bool { return r >= 0 && unicode.Is(pictoTable, r) }

func letter(r rune) bool { return r >= 0 && unicode.In(r, unicode.L, unicode.M) }

// inTagFlag reports whether the tag character at rs[i] is part of one of
// tagFlags.
func inTagFlag(rs []rune, i int) bool {
	for _, f := range tagFlags {
		for k := max(0, i-len(f)+1); k <= i; k++ {
			if k+len(f) <= len(rs) && slices.Equal(rs[k:k+len(f)], f) {
				return true
			}
		}
	}
	return false
}

// benign reports whether the hidden character at rs[i] is left as it is
// because it changes how the text looks: an emoji's variation selector or
// keycap, a joiner inside an emoji, a joiner or non-joiner between two
// letters of a script whose words use them, the tags of the three flags.
func benign(rs []rune, i int) bool {
	c, b, a := rs[i], at(rs, i-1), at(rs, i+1)
	switch {
	case c >= 0xe0020 && c <= 0xe007f:
		return inTagFlag(rs, i)
	case c == 0x200d && a >= 0 && picto(a) && ((b == 0xfe0f && picto(at(rs, i-2))) || (b != 0xfe0f && picto(b))):
		return true
	case c == 0x200c || c == 0x200d:
		if !letter(b) || !letter(a) {
			return false
		}
		for _, sc := range joiningScripts {
			if unicode.Is(sc, b) && unicode.Is(sc, a) {
				return true
			}
		}
		return false
	case c == 0xfe0e:
		return picto(b) && unicode.Is(emojiPresentation, b)
	case c == 0xfe0f:
		return (picto(b) && !unicode.Is(emojiPresentation, b)) || ((b >= '0' && b <= '9' || b == '#' || b == '*') && a == 0x20e3)
	}
	return false
}

// Boxed reports whether a view shows the character rs[i] as a box with its
// code point.
func Boxed(rs []rune, i int) bool {
	r := rs[i]
	return r != '\n' && r != '\t' && HiddenRune(r) && !benign(rs, i)
}

// HiddenCount is how many characters of s a view shows as boxes.
func HiddenCount(s string) int {
	rs := []rune(s)
	n := 0
	for i := range rs {
		if Boxed(rs, i) {
			n++
		}
	}
	return n
}

// Joiners counts, in s, the zero-width joiners and non-joiners a view leaves
// alone (not boxes): between letters (letters), and in all, emoji joiners
// included (all); and the visible characters (neither white space nor
// hidden). It is the Go copy of joiners() in app/ui/core.js.
func Joiners(s string) (letters, all, visible int) {
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case unicode.IsSpace(r):
		case !HiddenRune(r):
			visible++
		case (r == 0x200c || r == 0x200d) && benign(rs, i):
			all++
			if r == 0x200c || !picto(at(rs, i+1)) {
				letters++
			}
		}
	}
	return letters, all, visible
}

// ManyJoiners reports a draft with more joiners than text people write
// needs. A joiner or non-joiner left alone changes
// nothing on screen where the letters join anyway, or cannot join, or where
// two emoji have no joined form, so many of them could carry hidden bits.
// Among n visible characters, more than 2 + n/10 between letters, or more
// than 3 + n/40 between emoji, are too many: the window warns and the Send
// card leaves Send to the window. Emoji get the tighter budget because a
// joiner between any two of them is left alone, also where they have no
// joined form (a family emoji needs 3; 3 + n/40 keeps the window's older
// warning above 3 for short texts). Persian, Urdu, Hindi and
// Bengali sentences, a family emoji and a family with a profession emoji in
// a sentence stay under it (testdata/shown.json).
func ManyJoiners(s string) bool {
	letters, all, visible := Joiners(s)
	return letters > 2+visible/10 || all-letters > 3+visible/40
}

// refusedAt reports a character no chat message needs: control characters
// other than tab and line feed, line and paragraph separators, tag
// characters outside the three flags, fillers that look like nothing, and
// the interlinear annotation and deprecated format characters. Joiners,
// direction marks and variation selectors are not refused (real scripts and
// emoji use them); a view shows them as boxes where they hide something.
func refusedAt(rs []rune, i int) bool {
	r := rs[i]
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		return true
	case r == 0x2028 || r == 0x2029:
		return true
	case r >= 0xe0000 && r <= 0xe0fff:
		return !inTagFlag(rs, i)
	case r == 0x115f || r == 0x1160 || r == 0x3164 || r == 0xffa0 || r == 0x2800:
		return true
	case r >= 0xfff9 && r <= 0xfffb, r >= 0x206a && r <= 0x206f:
		return true
	}
	return false
}

// Refused returns the first character of s that no chat message needs (see
// refusedAt), and false when there is none.
func Refused(s string) (rune, bool) {
	rs := []rune(s)
	for i := range rs {
		if refusedAt(rs, i) {
			return rs[i], true
		}
	}
	return 0, false
}
