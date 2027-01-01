package setup

// A line-based TOML editor for one server table, used for Codex's
// config.toml. It keeps every line outside the server's own table as it
// was, keeps unknown keys and comments inside it, and refuses files whose
// structure it cannot follow.
//
// Limit: values are checked for balanced strings and brackets only, not
// fully validated. A full parser (BurntSushi/toml, MIT) would add a
// dependency, and it cannot write a file back with its comments kept; see
// docs/PACKAGING.md.

import (
	"strconv"
	"strings"
)

type tkind byte

const (
	tBlank  tkind = iota + 1 // blank or comment-only line
	tHeader                  // [table]
	tArrHdr                  // [[array of tables]]
	tKey                     // first line of key = value
	tCont                    // continuation of a multi-line value
)

type tline struct {
	text string
	kind tkind
	keys []string // header keys, or the dotted key of a key line
	val  string   // value text of a single-line key line (comment removed)
	item int      // index of the key item a tKey / tCont line belongs to
}

type tdoc struct {
	lines   []tline
	nl      string
	finalNL bool
	bom     bool
}

type tomlError struct{ line int }

func (e *tomlError) Error() string { return "toml syntax error" }

func parseTOMLDoc(s string) (*tdoc, error) {
	d := &tdoc{nl: "\n"}
	if strings.Contains(s, "\r\n") {
		d.nl = "\r\n"
	}
	if bom := string(utf8BOM); strings.HasPrefix(s, bom) {
		d.bom, s = true, s[len(bom):]
	}
	d.finalNL = strings.HasSuffix(s, "\n")
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if d.finalNL || s == "" {
		raw = raw[:len(raw)-1]
	}
	var st vstate
	open := false
	item := -1
	for i, text := range raw {
		l := tline{text: text}
		trim := strings.TrimSpace(text)
		switch {
		case open:
			l.kind, l.item = tCont, item
			if err := st.scan(text); err != nil {
				return nil, &tomlError{line: i + 1}
			}
		case trim == "" || strings.HasPrefix(trim, "#"):
			l.kind = tBlank
		case strings.HasPrefix(trim, "[["):
			keys, rest, err := parseTOMLKey(trim[2:])
			if err != nil || !strings.HasPrefix(rest, "]]") || !restIsComment(rest[2:]) {
				return nil, &tomlError{line: i + 1}
			}
			l.kind, l.keys = tArrHdr, keys
		case strings.HasPrefix(trim, "["):
			keys, rest, err := parseTOMLKey(trim[1:])
			if err != nil || !strings.HasPrefix(rest, "]") || !restIsComment(rest[1:]) {
				return nil, &tomlError{line: i + 1}
			}
			l.kind, l.keys = tHeader, keys
		default:
			keys, rest, err := parseTOMLKey(trim)
			if err != nil || !strings.HasPrefix(rest, "=") {
				return nil, &tomlError{line: i + 1}
			}
			item++
			l.kind, l.keys, l.item = tKey, keys, item
			st = vstate{}
			v := strings.TrimSpace(rest[1:])
			if v == "" {
				return nil, &tomlError{line: i + 1}
			}
			if err := st.scan(v); err != nil {
				return nil, &tomlError{line: i + 1}
			}
			l.val = strings.TrimSpace(v[:st.end])
		}
		if l.kind == tKey || l.kind == tCont {
			open = st.depth > 0 || st.ml != 0
		}
		d.lines = append(d.lines, l)
	}
	if open {
		return nil, &tomlError{line: len(raw)}
	}
	return d, nil
}

func restIsComment(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || strings.HasPrefix(s, "#")
}

// vstate follows strings and brackets across the lines of one value.
type vstate struct {
	depth int
	ml    byte // '"' or '\'' while inside a multi-line string
	end   int  // where the value ends on the last scanned line (before a comment)
}

func (st *vstate) scan(s string) error {
	st.end = len(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if st.ml != 0 {
			q := strings.Repeat(string(st.ml), 3)
			if st.ml == '"' && c == '\\' {
				i++
				continue
			}
			if strings.HasPrefix(s[i:], q) {
				i += 2
				for i+1 < len(s) && s[i+1] == st.ml { // up to two quotes may close the content
					i++
				}
				st.ml = 0
			}
			continue
		}
		switch c {
		case '#':
			st.end = i
			return nil
		case '"', '\'':
			if strings.HasPrefix(s[i:], strings.Repeat(string(c), 3)) {
				st.ml = c
				i += 2
				continue
			}
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if c == '"' && s[j] == '\\' {
					j++
				}
			}
			if j >= len(s) {
				return &tomlError{}
			}
			i = j
		case '[', '{':
			st.depth++
		case ']', '}':
			st.depth--
			if st.depth < 0 {
				return &tomlError{}
			}
		}
	}
	return nil
}

func isBareKey(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// parseTOMLKey reads a dotted key and returns the rest of the text with
// leading spaces removed.
func parseTOMLKey(s string) ([]string, string, error) {
	var keys []string
	s = strings.TrimLeft(s, " \t")
	for {
		var k string
		switch {
		case strings.HasPrefix(s, `"`):
			v, n, ok := tomlBasicString(s)
			if !ok {
				return nil, "", &tomlError{}
			}
			k, s = v, s[n:]
		case strings.HasPrefix(s, "'"):
			j := strings.IndexByte(s[1:], '\'')
			if j < 0 {
				return nil, "", &tomlError{}
			}
			k, s = s[1:1+j], s[j+2:]
		default:
			j := 0
			for j < len(s) && isBareKey(s[j:j+1]) {
				j++
			}
			if j == 0 {
				return nil, "", &tomlError{}
			}
			k, s = s[:j], s[j:]
		}
		keys = append(keys, k)
		s = strings.TrimLeft(s, " \t")
		if !strings.HasPrefix(s, ".") {
			return keys, s, nil
		}
		s = strings.TrimLeft(s[1:], " \t")
	}
}

// tomlBasicString decodes a single-line basic string at the start of s.
func tomlBasicString(s string) (string, int, bool) {
	j := 1
	for ; j < len(s) && s[j] != '"'; j++ {
		if s[j] == '\\' {
			j++
		}
	}
	if j >= len(s) {
		return "", 0, false
	}
	v, err := strconv.Unquote(s[:j+1])
	if err != nil {
		return "", 0, false
	}
	return v, j + 1, true
}

// tomlQuote renders s as a TOML basic string.
func tomlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\u` + strconv.FormatInt(int64(0x10000+r), 16)[1:])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlKey(k string) string {
	if isBareKey(k) {
		return k
	}
	return tomlQuote(k)
}

// tomlValueTokens splits a single-line value into string and punctuation
// tokens. Strings come back decoded and marked with a leading 's'.
func tomlValueTokens(v string) ([]string, bool) {
	var out []string
	for i := 0; i < len(v); {
		c := v[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '"':
			if strings.HasPrefix(v[i:], `"""`) {
				return nil, false
			}
			s, n, ok := tomlBasicString(v[i:])
			if !ok {
				return nil, false
			}
			out = append(out, "s"+s)
			i += n
		case c == '\'':
			if strings.HasPrefix(v[i:], "'''") {
				return nil, false
			}
			j := strings.IndexByte(v[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			out = append(out, "s"+v[i+1:i+1+j])
			i += j + 2
		case strings.IndexByte("[]{},=", c) >= 0:
			out = append(out, string(c))
			i++
		default:
			j := i
			for j < len(v) && isBareKey(v[j:j+1]) {
				j++
			}
			if j == i {
				return nil, false
			}
			out = append(out, "k"+v[i:j])
			i = j
		}
	}
	return out, true
}

// tomlString reads a single string value.
func tomlString(v string) (string, bool) {
	t, ok := tomlValueTokens(v)
	if !ok || len(t) != 1 || t[0][0] != 's' {
		return "", false
	}
	return t[0][1:], true
}

// tomlStringArray reads an array of strings.
func tomlStringArray(v string) ([]string, bool) {
	t, ok := tomlValueTokens(v)
	if !ok || len(t) < 2 || t[0] != "[" || t[len(t)-1] != "]" {
		return nil, false
	}
	out := []string{}
	t = t[1 : len(t)-1]
	for i := 0; i < len(t); i++ {
		if t[i][0] != 's' {
			return nil, false
		}
		out = append(out, t[i][1:])
		if i+1 < len(t) {
			if t[i+1] != "," {
				return nil, false
			}
			i++
		}
	}
	return out, true
}

// tomlStringTable reads an inline table of string values.
func tomlStringTable(v string) (map[string]string, bool) {
	t, ok := tomlValueTokens(v)
	if !ok || len(t) < 2 || t[0] != "{" || t[len(t)-1] != "}" {
		return nil, false
	}
	out := map[string]string{}
	t = t[1 : len(t)-1]
	for i := 0; i < len(t); i += 4 {
		if i+2 >= len(t) || (t[i][0] != 'k' && t[i][0] != 's') || t[i+1] != "=" || t[i+2][0] != 's' {
			return nil, false
		}
		out[t[i][1:]] = t[i+2][1:]
		if i+3 < len(t) && t[i+3] != "," {
			return nil, false
		}
	}
	return out, true
}

func keysEqual(a []string, b ...string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func hasPrefix(a []string, b ...string) bool {
	return len(a) >= len(b) && keysEqual(a[:len(b)], b...)
}

// tomlServer is the managed part of one stdio server table.
type tomlServer struct {
	command string
	args    []string
	env     map[string]string
}

func (s tomlServer) lines(key string) []string {
	switch key {
	case "command":
		return []string{"command = " + tomlQuote(s.command)}
	case "args":
		if len(s.args) == 0 {
			return nil
		}
		q := make([]string, len(s.args))
		for i, a := range s.args {
			q[i] = tomlQuote(a)
		}
		return []string{"args = [" + strings.Join(q, ", ") + "]"}
	case "env":
		if len(s.env) == 0 {
			return nil
		}
		var parts []string
		for _, k := range sortedKeys(s.env) {
			parts = append(parts, tomlKey(k)+" = "+tomlQuote(s.env[k]))
		}
		return []string{"env = { " + strings.Join(parts, ", ") + " }"}
	}
	return nil
}

func (s tomlServer) matches(key, val string) bool {
	switch key {
	case "command":
		v, ok := tomlString(val)
		return ok && v == s.command
	case "args":
		v, ok := tomlStringArray(val)
		return ok && strSliceEqual(v, s.args)
	case "env":
		v, ok := tomlStringTable(val)
		return ok && strMapEqual(v, s.env)
	}
	return false
}

var tomlManaged = []string{"command", "args", "env"}

// section is a header line and the lines up to the next header.
type section struct {
	hdr, end int // line indexes: header, and one past the last line
}

func (d *tdoc) sections() []section {
	var out []section
	for i, l := range d.lines {
		if l.kind == tHeader || l.kind == tArrHdr {
			if len(out) > 0 {
				out[len(out)-1].end = i
			}
			out = append(out, section{hdr: i, end: len(d.lines)})
		}
	}
	return out
}

// hasTable reports whether [table.name] or any of its sub-tables exists.
func (d *tdoc) hasTable(table, name string) bool {
	for _, l := range d.lines {
		if (l.kind == tHeader || l.kind == tArrHdr) && hasPrefix(l.keys, table, name) {
			return true
		}
	}
	return false
}

// contentEnd is one past the last key line of a section (or the header).
func (d *tdoc) contentEnd(s section) int {
	end := s.hdr + 1
	for i := s.hdr + 1; i < s.end; i++ {
		if d.lines[i].kind == tKey || d.lines[i].kind == tCont {
			end = i + 1
		}
	}
	return end
}

// tomlServerEdit adds, updates or removes the table [<table>.<name>].
// own reports whether an existing command belongs to us (for removal).
func tomlServerEdit(doc []byte, table, name string, want tomlServer, remove bool, own func(cmd string) bool) ([]byte, bool, error) {
	d, err := parseTOMLDoc(string(doc))
	if err != nil {
		return nil, false, err
	}
	// Forms this editor will not touch: the server defined through dotted
	// keys or inline tables, or as an array of tables.
	firstHdr := len(d.lines)
	for i, l := range d.lines {
		if l.kind == tHeader || l.kind == tArrHdr {
			firstHdr = i
			break
		}
	}
	for i, l := range d.lines {
		// [[mcp_servers]] makes the whole table an array: a [mcp_servers.x]
		// written after it would land inside the array's last element
		if l.kind == tArrHdr && (hasPrefix(l.keys, table, name) || keysEqual(l.keys, table)) {
			return nil, false, &Error{Key: ErrUnsafeForm}
		}
		if l.kind == tKey && i < firstHdr && hasPrefix(l.keys, table) && (len(l.keys) == 1 || l.keys[1] == name) {
			return nil, false, &Error{Key: ErrUnsafeForm}
		}
	}
	var main, env *section
	var family []section
	for _, s := range d.sections() {
		l := d.lines[s.hdr]
		if l.kind == tHeader && keysEqual(l.keys, table) {
			for i := s.hdr + 1; i < s.end; i++ {
				if d.lines[i].kind == tKey && d.lines[i].keys[0] == name {
					return nil, false, &Error{Key: ErrUnsafeForm}
				}
			}
		}
		if l.kind != tHeader || !hasPrefix(l.keys, table, name) {
			continue
		}
		s := s
		family = append(family, s)
		switch {
		case len(l.keys) == 2:
			if main != nil {
				return nil, false, &Error{Key: ErrDuplicateKey, Args: []any{name}}
			}
			main = &s
		case len(l.keys) == 3 && l.keys[2] == "env":
			env = &s
		}
	}
	if main != nil {
		for i := main.hdr + 1; i < main.end; i++ {
			l := d.lines[i]
			if l.kind == tKey && len(l.keys) > 1 && contains(tomlManaged, l.keys[0]) {
				return nil, false, &Error{Key: ErrUnsafeForm}
			}
		}
	}
	if main != nil && own != nil {
		// An entry with our name that runs another program is not ours to
		// change or remove.
		cmd := ""
		for i := main.hdr + 1; i < main.end; i++ {
			if l := d.lines[i]; l.kind == tKey && keysEqual(l.keys, "command") {
				cmd, _ = tomlString(l.val)
			}
		}
		if !own(cmd) {
			return nil, false, &Error{Key: ErrNotOurs}
		}
	}
	if remove {
		if main == nil && len(family) == 0 {
			return doc, false, nil
		}
		drop := map[int]bool{}
		for _, s := range family {
			end := d.contentEnd(s)
			for end < s.end && d.lines[end].kind == tBlank && strings.TrimSpace(d.lines[end].text) == "" {
				end++
			}
			for i := s.hdr; i < end; i++ {
				drop[i] = true
			}
		}
		return d.render(drop, nil), true, nil
	}

	replace := map[int][]string{} // line index -> new lines (replaces that line)
	drop := map[int]bool{}
	if main == nil && len(family) > 0 {
		// Only sub-tables such as [mcp_servers.halyard.env] exist.
		return nil, false, &Error{Key: ErrUnsafeForm}
	}
	if main == nil {
		var add []string
		if len(d.lines) > 0 && strings.TrimSpace(d.lines[len(d.lines)-1].text) != "" {
			add = append(add, "")
		}
		add = append(add, "["+tomlKey(table)+"."+tomlKey(name)+"]")
		for _, k := range tomlManaged {
			add = append(add, want.lines(k)...)
		}
		out := d.render(nil, nil)
		var b strings.Builder
		b.Write(out)
		if len(out) > 0 && !strings.HasSuffix(string(out), "\n") {
			b.WriteString(d.nl)
		}
		for _, l := range add {
			b.WriteString(l + d.nl)
		}
		return []byte(b.String()), true, nil
	}
	envInSection := env != nil
	present := map[string]bool{}
	for i := main.hdr + 1; i < main.end; i++ {
		l := d.lines[i]
		if l.kind != tKey || len(l.keys) != 1 || !contains(tomlManaged, l.keys[0]) {
			continue
		}
		k := l.keys[0]
		if k == "env" && envInSection {
			continue // TOML would reject both; leave the file's own error alone
		}
		present[k] = true
		single := i+1 >= main.end || d.lines[i+1].kind != tCont
		if single && want.matches(k, l.val) {
			continue
		}
		for j := i + 1; j < main.end && d.lines[j].kind == tCont; j++ {
			drop[j] = true
		}
		replace[i] = want.lines(k)
		if replace[i] == nil {
			drop[i] = true
			delete(replace, i)
		}
	}
	var missing []string
	for _, k := range tomlManaged {
		if !present[k] && !(k == "env" && envInSection) {
			missing = append(missing, want.lines(k)...)
		}
	}
	if len(missing) > 0 {
		replace[main.hdr] = append([]string{d.lines[main.hdr].text}, missing...)
	}
	if envInSection {
		cur := map[string]string{}
		ok := true
		for i := env.hdr + 1; i < env.end; i++ {
			l := d.lines[i]
			if l.kind == tCont || l.kind == tKey && len(l.keys) != 1 {
				ok = false
				continue
			}
			if l.kind == tKey {
				v, isStr := tomlString(l.val)
				ok = ok && isStr
				cur[l.keys[0]] = v
			}
		}
		if !ok || !strMapEqual(cur, want.env) {
			end := d.contentEnd(*env)
			for i := env.hdr; i < end; i++ {
				drop[i] = true
			}
			if len(want.env) > 0 {
				lines := []string{d.lines[env.hdr].text}
				for _, k := range sortedKeys(want.env) {
					lines = append(lines, tomlKey(k)+" = "+tomlQuote(want.env[k]))
				}
				delete(drop, env.hdr)
				replace[env.hdr] = lines
			}
		}
	}
	if len(replace) == 0 && len(drop) == 0 {
		return doc, false, nil
	}
	out := d.render(drop, replace)
	return out, string(out) != string(doc), nil
}

func (d *tdoc) render(drop map[int]bool, replace map[int][]string) []byte {
	var b strings.Builder
	if d.bom {
		b.Write(utf8BOM)
	}
	for i, l := range d.lines {
		if r, ok := replace[i]; ok {
			for _, t := range r {
				b.WriteString(t + d.nl)
			}
			continue
		}
		if drop[i] {
			continue
		}
		b.WriteString(l.text + d.nl)
	}
	s := b.String()
	if !d.finalNL && len(d.lines) > 0 && len(drop) == 0 && len(replace) == 0 {
		s = strings.TrimSuffix(s, d.nl)
	}
	return []byte(s)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func strSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func strMapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}
