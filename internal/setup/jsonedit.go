package setup

// A small JSON / JSONC editor that changes one member at a time by splicing
// text, so everything else in the file (unknown keys, key order, comments,
// indentation, line endings) stays byte for byte as it was.
//
// Reuse note: tailscale/hujson (BSD-3-Clause) does the same with RFC 6902
// patches; it was left out to keep go.mod small, and could replace this
// file (see docs/PACKAGING.md).

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

type jsonRaw = json.RawMessage

var jsonUnmarshal = json.Unmarshal

type jkind byte

const (
	jObj jkind = iota + 1
	jArr
	jStr
	jNum
	jLit
)

type jval struct {
	kind       jkind
	start, end int // value span [start, end)
	members    []jmember
	dups       map[string]bool
}

type jmember struct {
	key      string
	keyStart int
	val      *jval
	comma    int // offset of the comma after the value, or -1
}

type jparser struct {
	b     []byte
	i     int
	jsonc bool
	depth int
}

// syntaxError carries the byte offset of the first problem. It never
// carries file content, so it cannot leak a token.
type syntaxError struct{ off int }

func (e *syntaxError) Error() string { return "syntax error" }

func (p *jparser) fail() error { return &syntaxError{off: p.i} }

func (p *jparser) skip() error {
	for p.i < len(p.b) {
		c := p.b[p.i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			p.i++
		case p.jsonc && c == '/' && p.i+1 < len(p.b) && p.b[p.i+1] == '/':
			for p.i < len(p.b) && p.b[p.i] != '\n' {
				p.i++
			}
		case p.jsonc && c == '/' && p.i+1 < len(p.b) && p.b[p.i+1] == '*':
			end := bytes.Index(p.b[p.i+2:], []byte("*/"))
			if end < 0 {
				return p.fail()
			}
			p.i += 2 + end + 2
		default:
			return nil
		}
	}
	return nil
}

func (p *jparser) value() (*jval, error) {
	if err := p.skip(); err != nil {
		return nil, err
	}
	if p.i >= len(p.b) {
		return nil, p.fail()
	}
	start := p.i
	c := p.b[p.i]
	switch {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"':
		if err := p.str(); err != nil {
			return nil, err
		}
		return &jval{kind: jStr, start: start, end: p.i}, nil
	case c == '-' || (c >= '0' && c <= '9'):
		for p.i < len(p.b) && strings.IndexByte("+-0123456789.eE", p.b[p.i]) >= 0 {
			p.i++
		}
		if !json.Valid(p.b[start:p.i]) {
			p.i = start
			return nil, p.fail()
		}
		return &jval{kind: jNum, start: start, end: p.i}, nil
	}
	for _, lit := range []string{"true", "false", "null"} {
		if bytes.HasPrefix(p.b[p.i:], []byte(lit)) {
			p.i += len(lit)
			return &jval{kind: jLit, start: start, end: p.i}, nil
		}
	}
	return nil, p.fail()
}

func (p *jparser) str() error {
	p.i++ // opening quote
	for p.i < len(p.b) {
		c := p.b[p.i]
		switch {
		case c == '"':
			p.i++
			return nil
		case c < 0x20:
			return p.fail()
		case c == '\\':
			if p.i+1 >= len(p.b) {
				return p.fail()
			}
			e := p.b[p.i+1]
			switch e {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p.i += 2
			case 'u':
				if p.i+6 > len(p.b) {
					return p.fail()
				}
				for _, h := range p.b[p.i+2 : p.i+6] {
					if !strings.ContainsRune("0123456789abcdefABCDEF", rune(h)) {
						return p.fail()
					}
				}
				p.i += 6
			default:
				return p.fail()
			}
		default:
			p.i++
		}
	}
	return p.fail()
}

func (p *jparser) enter() error {
	p.depth++
	if p.depth > 200 {
		return p.fail()
	}
	return nil
}

func (p *jparser) object() (*jval, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	v := &jval{kind: jObj, start: p.i}
	p.i++
	for {
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.i >= len(p.b) {
			return nil, p.fail()
		}
		n := len(v.members)
		if p.b[p.i] == '}' {
			if n > 0 && v.members[n-1].comma >= 0 && !p.jsonc {
				p.i = v.members[n-1].comma
				return nil, p.fail()
			}
			p.i++
			break
		}
		if n > 0 && v.members[n-1].comma < 0 {
			return nil, p.fail()
		}
		if p.b[p.i] != '"' {
			return nil, p.fail()
		}
		ks := p.i
		if err := p.str(); err != nil {
			return nil, err
		}
		var key string
		if err := json.Unmarshal(p.b[ks:p.i], &key); err != nil {
			p.i = ks
			return nil, p.fail()
		}
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.i >= len(p.b) || p.b[p.i] != ':' {
			return nil, p.fail()
		}
		p.i++
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		m := jmember{key: key, keyStart: ks, val: val, comma: -1}
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.i < len(p.b) && p.b[p.i] == ',' {
			m.comma = p.i
			p.i++
		}
		for _, o := range v.members {
			if o.key == key {
				if v.dups == nil {
					v.dups = map[string]bool{}
				}
				v.dups[key] = true
			}
		}
		v.members = append(v.members, m)
	}
	p.depth--
	v.end = p.i
	return v, nil
}

func (p *jparser) array() (*jval, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	v := &jval{kind: jArr, start: p.i}
	p.i++
	count, comma := 0, -1
	for {
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.i >= len(p.b) {
			return nil, p.fail()
		}
		if p.b[p.i] == ']' {
			if count > 0 && comma >= 0 && !p.jsonc {
				p.i = comma
				return nil, p.fail()
			}
			p.i++
			break
		}
		if count > 0 && comma < 0 {
			return nil, p.fail()
		}
		if _, err := p.value(); err != nil {
			return nil, err
		}
		count++
		comma = -1
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.i < len(p.b) && p.b[p.i] == ',' {
			comma = p.i
			p.i++
		}
	}
	p.depth--
	v.end = p.i
	return v, nil
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// parseJSONRoot parses a whole document whose top value must be an object.
// off is where the document starts after an optional byte order mark.
func parseJSONRoot(b []byte, jsonc bool) (*jval, error) {
	p := &jparser{b: b, jsonc: jsonc}
	if bytes.HasPrefix(b, utf8BOM) {
		p.i = len(utf8BOM)
	}
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	if err := p.skip(); err != nil {
		return nil, err
	}
	if p.i != len(b) {
		return nil, p.fail()
	}
	if v.kind != jObj {
		return nil, &syntaxError{off: v.start}
	}
	return v, nil
}

func (v *jval) member(key string) (*jmember, error) {
	if v.dups[key] {
		return nil, &Error{Key: ErrDuplicateKey, Args: []any{key}}
	}
	for i := range v.members {
		if v.members[i].key == key {
			return &v.members[i], nil
		}
	}
	return nil, nil
}

// lookup walks path from root. It returns the object at path (nil when a
// segment is missing) and, for a missing segment, the deepest object found
// and the index of the first missing segment.
func lookup(root *jval, path []string) (obj *jval, deepest *jval, missing int, err error) {
	cur := root
	for i, seg := range path {
		m, err := cur.member(seg)
		if err != nil {
			return nil, nil, 0, err
		}
		if m == nil {
			return nil, cur, i, nil
		}
		if m.val.kind != jObj {
			return nil, nil, 0, &Error{Key: ErrNotObject, Args: []any{strings.Join(path[:i+1], ".")}}
		}
		cur = m.val
	}
	return cur, cur, len(path), nil
}

type edit struct {
	pos, del int
	ins      string
}

// applyEdits applies edits from the end of the file backwards. Edits at the
// same offset come out in the order they were listed.
func applyEdits(b []byte, es []edit) []byte {
	idx := make([]int, len(es))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		a, c := es[idx[i]], es[idx[j]]
		if a.pos != c.pos {
			return a.pos > c.pos
		}
		return idx[i] > idx[j]
	})
	sorted := make([]edit, len(es))
	for i, k := range idx {
		sorted[i] = es[k]
	}
	es = sorted
	out := append([]byte(nil), b...)
	for _, e := range es {
		tail := append([]byte(e.ins), out[e.pos+e.del:]...)
		out = append(out[:e.pos], tail...)
	}
	return out
}

func lineStart(b []byte, pos int) int {
	return bytes.LastIndexByte(b[:pos], '\n') + 1
}

func indentAt(b []byte, pos int) string {
	ls := lineStart(b, pos)
	i := ls
	for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
		i++
	}
	return string(b[ls:i])
}

func onlyWSBefore(b []byte, pos int) bool {
	return len(bytes.Trim(b[lineStart(b, pos):pos], " \t")) == 0
}

func onlyWSAfter(b []byte, pos int) bool {
	end := bytes.IndexByte(b[pos:], '\n')
	if end < 0 {
		end = len(b) - pos
	}
	return len(bytes.Trim(b[pos:pos+end], " \t\r")) == 0
}

func lineEndIncl(b []byte, pos int) int {
	end := bytes.IndexByte(b[pos:], '\n')
	if end < 0 {
		return len(b)
	}
	return pos + end + 1
}

func newlineOf(b []byte) string {
	if bytes.Contains(b, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func indentUnit(b []byte, root *jval) string {
	for _, m := range root.members {
		if onlyWSBefore(b, m.keyStart) {
			if ind := indentAt(b, m.keyStart); ind != "" {
				return ind
			}
		}
	}
	return "  "
}

// ordered is a JSON object that keeps its key order.
type ordered []field

type field struct {
	k string
	v any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := marshalPlain(f.k)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		v, err := marshalPlain(f.v)
		if err != nil {
			return nil, err
		}
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (o ordered) get(k string) (any, bool) {
	for _, f := range o {
		if f.k == k {
			return f.v, true
		}
	}
	return nil, false
}

func marshalPlain(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func renderJSON(v any, prefix, unit, nl string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent(prefix, unit)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.ReplaceAll(strings.TrimSuffix(buf.String(), "\n"), "\n", nl), nil
}

// jsonSet sets key to val in the object at path, creating missing objects
// on the way. Everything else in the document is left as it was.
func jsonSet(b []byte, jsonc bool, path []string, key string, val any) ([]byte, error) {
	root, err := parseJSONRoot(b, jsonc)
	if err != nil {
		return nil, err
	}
	unit, nl := indentUnit(b, root), newlineOf(b)
	obj, deepest, missing, err := lookup(root, path)
	if err != nil {
		return nil, err
	}
	if obj == nil {
		// Wrap val in the missing objects, innermost first.
		v := any(ordered{{key, val}})
		for i := len(path) - 1; i > missing; i-- {
			v = ordered{{path[i], v}}
		}
		return insertMember(b, deepest, path[missing], v, unit, nl)
	}
	m, err := obj.member(key)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return insertMember(b, obj, key, val, unit, nl)
	}
	prefix := indentAt(b, m.keyStart)
	if !onlyWSBefore(b, m.keyStart) {
		prefix += unit
	}
	text, err := renderJSON(val, prefix, unit, nl)
	if err != nil {
		return nil, err
	}
	return applyEdits(b, []edit{{pos: m.val.start, del: m.val.end - m.val.start, ins: text}}), nil
}

func insertMember(b []byte, obj *jval, key string, val any, unit, nl string) ([]byte, error) {
	closePos := obj.end - 1
	n := len(obj.members)
	closeIndent := indentAt(b, obj.start)
	memberIndent := closeIndent + unit
	if n > 0 && onlyWSBefore(b, obj.members[n-1].keyStart) {
		memberIndent = indentAt(b, obj.members[n-1].keyStart)
	}
	k, err := marshalPlain(key)
	if err != nil {
		return nil, err
	}
	rendered, err := renderJSON(val, memberIndent, unit, nl)
	if err != nil {
		return nil, err
	}
	text := string(k) + ": " + rendered
	var es []edit
	if n > 0 && obj.members[n-1].comma < 0 {
		es = append(es, edit{pos: obj.members[n-1].val.end, ins: ","})
	} else if n > 0 {
		// The file ends its members with a trailing comma (JSONC): do the
		// same, so removing the member later gives back the original bytes.
		text += ","
	}
	interior := b[obj.start+1 : closePos]
	switch {
	case n == 0 && len(bytes.TrimSpace(interior)) == 0:
		es = append(es, edit{pos: obj.start + 1, del: len(interior), ins: nl + memberIndent + text + nl + closeIndent})
	case onlyWSBefore(b, closePos):
		es = append(es, edit{pos: lineStart(b, closePos), ins: memberIndent + text + nl})
	default:
		es = append(es, edit{pos: closePos, ins: nl + memberIndent + text + nl + closeIndent})
	}
	return applyEdits(b, es), nil
}

// jsonDelete removes key from the object at path. A missing path or key is
// not an error; changed reports whether anything was removed.
func jsonDelete(b []byte, jsonc bool, path []string, key string) (out []byte, changed bool, err error) {
	root, err := parseJSONRoot(b, jsonc)
	if err != nil {
		return nil, false, err
	}
	obj, _, _, err := lookup(root, path)
	if err != nil || obj == nil {
		return b, false, err
	}
	if _, err := obj.member(key); err != nil {
		return nil, false, err
	}
	idx := -1
	for i := range obj.members {
		if obj.members[i].key == key {
			idx = i
		}
	}
	if idx < 0 {
		return b, false, nil
	}
	m := obj.members[idx]
	start, end := m.keyStart, m.val.end
	var es []edit
	if m.comma >= 0 {
		end = m.comma + 1
	} else if idx > 0 && obj.members[idx-1].comma >= 0 {
		es = append(es, edit{pos: obj.members[idx-1].comma, del: 1})
	}
	if onlyWSBefore(b, start) && onlyWSAfter(b, end) {
		start, end = lineStart(b, start), lineEndIncl(b, end)
	}
	if len(obj.members) == 1 {
		rest := append(append([]byte(nil), b[obj.start+1:start]...), b[end:obj.end-1]...)
		if len(bytes.TrimSpace(rest)) == 0 {
			start, end = obj.start+1, obj.end-1
		}
	}
	es = append(es, edit{pos: start, del: end - start})
	return applyEdits(b, es), true, nil
}

// jsonGet returns the value at path+key as plain JSON (comments and
// trailing commas removed).
func jsonGet(b []byte, jsonc bool, path []string, key string) (raw []byte, found bool, err error) {
	root, err := parseJSONRoot(b, jsonc)
	if err != nil {
		return nil, false, err
	}
	obj, _, _, err := lookup(root, path)
	if err != nil || obj == nil {
		return nil, false, err
	}
	m, err := obj.member(key)
	if err != nil || m == nil {
		return nil, false, err
	}
	return stripJSONC(b[m.val.start:m.val.end]), true, nil
}

// stripJSONC removes comments and trailing commas from valid JSONC. Input
// that is not valid gives some output that is not valid either, never a
// panic.
func stripJSONC(b []byte) []byte {
	var out []byte
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '"':
			j := i + 1
			for j < len(b) && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(b) {
				return append(out, b[i:]...)
			}
			out = append(out, b[i:j+1]...)
			i = j
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			i--
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			end := bytes.Index(b[i+2:], []byte("*/"))
			if end < 0 {
				return append(out, b[i:]...)
			}
			i += 2 + end + 1
		case c == ',':
			if next := nextSignificant(b, i+1); next == '}' || next == ']' {
				continue
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

func nextSignificant(b []byte, i int) byte {
	p := &jparser{b: b, i: i, jsonc: true}
	if p.skip() != nil || p.i >= len(b) {
		return 0
	}
	return b[p.i]
}

// jsonEqual compares a plain JSON value with a Go value by meaning: both
// are decoded and encoded again, which sorts object keys.
func jsonEqual(raw []byte, v any) bool {
	enc, err := marshalPlain(v)
	if err != nil {
		return false
	}
	a, okA := canonicalJSON(raw)
	b, okB := canonicalJSON(enc)
	return okA && okB && bytes.Equal(a, b)
}

func canonicalJSON(raw []byte) ([]byte, bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil, false
	}
	out, err := json.Marshal(v)
	return out, err == nil
}

// lineCol turns a byte offset into a 1-based line and column.
func lineCol(b []byte, off int) (int, int) {
	if off > len(b) {
		off = len(b)
	}
	line := bytes.Count(b[:off], []byte("\n")) + 1
	return line, off - lineStart(b, off) + 1
}
