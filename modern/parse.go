package modern

import (
	"fmt"
	"math/big"
)

// CompileErr is a modern compiler error at a source location.
type CompileErr struct {
	Loc Srcloc
	Msg string
}

func (e *CompileErr) Error() string { return fmt.Sprintf("%s: %s", e.Loc, e.Msg) }

func errAt(l Srcloc, msg string) *CompileErr { return &CompileErr{l, msg} }

// NewBitConstants is the parse flag that enables 0b and 0o constants and
// makes 0x case-insensitive (the extra_numeric_constants dialect flag).
const NewBitConstants = 1

type parseKind uint8

const (
	psEmpty parseKind = iota
	psComment
	psBareword
	psQuoted
	psQuotedEscaped
	psOpenList
	psParsingList
	psTermList
	psStartStructured
)

// parseState is one state of clvm_tools_rs's character-at-a-time parser.
type parseState struct {
	kind       parseKind
	loc        Srcloc
	term       byte   // quoted text
	text       []byte // bareword and quoted text
	inner      *parseState
	list       []*SExp
	structured bool
	parsed     *SExp // term list: the value after the dot
}

var emptyState = &parseState{kind: psEmpty}

// isWhitespace is Rust's char::is_whitespace for a byte read as Latin-1.
func isWhitespace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x85, 0xa0:
		return true
	}
	return false
}

func isDec(s []byte) bool {
	for i, ch := range s {
		if i == 0 && ch == '-' {
			continue
		}
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return string(s) != "-"
}

type integral uint8

const (
	notIntegral integral = iota
	decimal
	hexadecimal
	octal
	binary
)

func matchesIntegral(l Srcloc, s []byte, flags int) (integral, error) {
	if flags&NewBitConstants != 0 {
		if len(s) == 0 {
			return notIntegral, nil
		}
		if s[0] != '0' || len(s) < 3 {
			if isDec(s) {
				return decimal, nil
			}
			return notIntegral, nil
		}
		switch s[1] {
		case 'b', 'B':
			return binary, nil
		case 'o', 'O':
			return octal, nil
		case 'x', 'X':
			return hexadecimal, nil
		case '0':
			return decimal, nil
		}
		return notIntegral, errAt(l, "Constant value with wrong radix selection: "+decodeString(s))
	}
	if len(s) >= 2 && s[0] == '0' && s[1] == 'x' {
		return hexadecimal, nil
	}
	if isDec(s) {
		return decimal, nil
	}
	return notIntegral, nil
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// fromHex reads a 0x constant as a byte string. Like clvm_tools_rs, a bad
// digit leaves that byte and those after it zero.
func fromHex(l Srcloc, v []byte) *SExp {
	result := make([]byte, (len(v)-1)/2)
	digits := v[2:]
	if len(v)%2 == 1 {
		digits = append([]byte{'0'}, digits...)
	}
	for i := 0; i+1 < len(digits); i += 2 {
		h, ok1 := hexDigit(digits[i])
		lo, ok2 := hexDigit(digits[i+1])
		if !ok1 || !ok2 {
			break
		}
		result[i/2] = h<<4 | lo
	}
	return NewQuoted(l, 'x', result)
}

const bitChars = "0123456789abcdef"

// bitwiseConstant is clvm_tools_rs's reader for binary and octal digits.
func bitwiseConstant(bits uint, chars []byte) ([]byte, bool) {
	radix := 1 << bits
	var current uint
	var buffer uint16
	var out []byte
	for i := len(chars) - 1; i >= 0; i-- {
		ch := chars[i] | 0x20
		found := -1
		for j := 0; j < radix; j++ {
			if bitChars[j] == ch {
				found = j
				break
			}
		}
		if found < 0 {
			return nil, false
		}
		buffer |= uint16(found << current)
		current += bits
		if current > 8 {
			current -= 8
			out = append(out, byte(buffer))
			buffer >>= 8
		}
	}
	if (len(chars) > 1 || chars[0] != '0') && (current >= bits || current > 0 && buffer&0xff != 0) {
		out = append(out, byte(buffer))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, true
}

func makeAtom(l Srcloc, v []byte, flags int) (*SExp, error) {
	if len(v) > 1 && v[0] == '#' {
		if p, ok := primByName(string(v[1:])); ok {
			return p, nil
		}
		return NewAtom(l, v[1:]), nil
	}
	kind, err := matchesIntegral(l, v, flags)
	if err != nil {
		return nil, err
	}
	switch kind {
	case hexadecimal:
		return fromHex(l, v), nil
	case decimal:
		n, ok := new(big.Int).SetString(string(v), 10)
		if !ok {
			// clvm_tools_rs panics here (00x with extra numeric constants)
			return nil, errAt(l, "bad decimal constant "+decodeString(v))
		}
		if n.Sign() == 0 {
			return NewNil(l), nil
		}
		return NewInteger(l, n), nil
	case octal, binary:
		bits, name := uint(3), "octal"
		if kind == binary {
			bits, name = 1, "binary"
		}
		b, ok := bitwiseConstant(bits, v[2:])
		if !ok {
			return nil, errAt(l, fmt.Sprintf("bad %s constant %s", name, decodeString(v)))
		}
		return NewQuoted(l, 'x', b), nil
	}
	return NewAtom(l, v), nil
}

// restructureList makes a balanced tree of the items of a #(...) list.
func restructureList(items []*SExp, l Srcloc) *SExp {
	switch len(items) {
	case 0:
		return NewNil(l)
	case 1:
		return items[0]
	}
	mid := len(items) / 2
	return makeCons(restructureList(items[:mid], l), restructureList(items[mid:], l))
}

func closeList(l Srcloc, items []*SExp, structured bool) *SExp {
	if structured {
		return restructureList(items, l)
	}
	return Enlist(l, items)
}

// dottedList conses the items before the dot onto the value after it.
func dottedList(l Srcloc, items []*SExp, tail *SExp) (*SExp, error) {
	if len(items) == 0 {
		return nil, errAt(l, "Dot as first element of list?")
	}
	r := makeCons(items[len(items)-1], tail)
	for i := len(items) - 2; i >= 0; i-- {
		r = makeCons(items[i], r)
	}
	return r, nil
}

func appendItem(list []*SExp, o *SExp) []*SExp {
	return append(list[:len(list):len(list)], o)
}

// parseStep is clvm_tools_rs's parse_sexp_step: it consumes one character
// at loc and returns an emitted value, if any, and the next state.
func parseStep(loc Srcloc, st *parseState, ch byte, flags int) (*SExp, *parseState, error) {
	switch st.kind {
	case psEmpty:
		switch ch {
		case '(':
			return nil, &parseState{kind: psOpenList, loc: loc}, nil
		case '\n':
			return nil, emptyState, nil
		case ';':
			return nil, &parseState{kind: psComment}, nil
		case ')':
			return nil, nil, errAt(loc, "Too many close parens")
		case '"', '\'':
			return nil, &parseState{kind: psQuoted, loc: loc, term: ch}, nil
		case '#':
			return nil, &parseState{kind: psStartStructured, loc: loc}, nil
		}
		if isWhitespace(ch) {
			return nil, emptyState, nil
		}
		return nil, &parseState{kind: psBareword, loc: loc, text: []byte{ch}}, nil

	case psComment:
		if ch == '\n' {
			return nil, emptyState, nil
		}
		return nil, st, nil

	case psBareword:
		if isWhitespace(ch) {
			a, err := makeAtom(st.loc, st.text, flags)
			if err != nil {
				return nil, nil, err
			}
			return a, emptyState, nil
		}
		return nil, &parseState{kind: psBareword, loc: st.loc.Ext(loc), text: append(st.text[:len(st.text):len(st.text)], ch)}, nil

	case psQuoted:
		switch ch {
		case '\\':
			return nil, &parseState{kind: psQuotedEscaped, loc: st.loc, term: st.term, text: st.text}, nil
		case st.term:
			return NewQuoted(st.loc.Ext(loc), st.term, st.text), emptyState, nil
		}
		return nil, &parseState{kind: psQuoted, loc: st.loc, term: st.term, text: append(st.text[:len(st.text):len(st.text)], ch)}, nil

	case psQuotedEscaped:
		return nil, &parseState{kind: psQuoted, loc: st.loc, term: st.term, text: append(st.text[:len(st.text):len(st.text)], ch)}, nil

	case psOpenList:
		switch ch {
		case ')':
			return NewNil(st.loc.Ext(loc)), emptyState, nil
		case '.':
			return nil, nil, errAt(loc, "Dot can't appear directly after begin paren")
		}
		o, next, err := parseStep(loc, emptyState, ch, flags)
		if err != nil {
			return nil, nil, err
		}
		var list []*SExp
		if o != nil {
			list = []*SExp{o}
		}
		return nil, &parseState{kind: psParsingList, loc: st.loc.Ext(loc), inner: next, list: list, structured: st.structured}, nil

	case psParsingList:
		inner := st.inner
		switch {
		case ch == '.' && inner.kind == psEmpty && !st.structured:
			return nil, &parseState{kind: psTermList, loc: st.loc.Ext(loc), inner: emptyState, list: st.list}, nil
		case ch == '.' && inner.kind == psEmpty:
			return nil, nil, errAt(loc, "Dot expressions disallowed in structured lists")
		case ch == ')' && inner.kind == psEmpty:
			return closeList(st.loc, st.list, st.structured), emptyState, nil
		case ch == ')' && inner.kind == psBareword:
			a, err := makeAtom(inner.loc, inner.text, flags)
			if err != nil {
				return nil, nil, err
			}
			return closeList(st.loc, appendItem(st.list, a), st.structured), emptyState, nil
		}
		o, next, err := parseStep(loc, inner, ch, flags)
		if err != nil {
			return nil, nil, err
		}
		list := st.list
		if o != nil {
			list = appendItem(list, o)
		}
		return nil, &parseState{kind: psParsingList, loc: st.loc.Ext(loc), inner: next, list: list, structured: st.structured}, nil

	case psTermList:
		inner := st.inner
		if st.parsed != nil {
			if ch == ')' && inner.kind == psEmpty {
				r, err := dottedList(loc, st.list, st.parsed)
				if err != nil {
					return nil, nil, err
				}
				return r, emptyState, nil
			}
			o, next, err := parseStep(loc, inner, ch, flags)
			if err != nil {
				return nil, nil, err
			}
			if o != nil {
				return nil, nil, errAt(loc, "found object during termlist")
			}
			if next.kind != psEmpty && next.kind != psComment {
				return nil, nil, errAt(loc, "Illegal state during term list.")
			}
			return nil, &parseState{kind: psTermList, loc: st.loc.Ext(loc), parsed: st.parsed, inner: next, list: st.list}, nil
		}
		switch {
		case ch == '.' && inner.kind == psEmpty:
			return nil, nil, errAt(loc, "Multiple dots in list notation are illegal")
		case ch == ')' && inner.kind == psEmpty:
			if len(st.list) == 1 {
				return st.list[0], emptyState, nil
			}
			return Enlist(st.loc.Ext(loc), st.list), emptyState, nil
		case ch == ')' && inner.kind == psBareword:
			a, err := makeAtom(inner.loc, inner.text, flags)
			if err != nil {
				return nil, nil, err
			}
			r, err := dottedList(loc, st.list, a)
			if err != nil {
				return nil, nil, err
			}
			return r, emptyState, nil
		}
		o, next, err := parseStep(loc, inner, ch, flags)
		if err != nil {
			return nil, nil, err
		}
		if o != nil {
			// clvm_tools_rs restarts the term list's location here
			return nil, &parseState{kind: psTermList, loc: loc, parsed: o, inner: emptyState, list: st.list}, nil
		}
		return nil, &parseState{kind: psTermList, loc: st.loc.Ext(loc), inner: next, list: st.list}, nil

	case psStartStructured:
		if ch == '(' {
			return nil, &parseState{kind: psParsingList, loc: st.loc.Ext(loc), inner: emptyState, structured: true}, nil
		}
		return parseStep(loc, &parseState{kind: psBareword, loc: loc, text: []byte{'#'}}, ch, flags)
	}
	panic("unreachable parse state")
}

// ParseSexp reads Chialisp text into s-expressions, starting at start.
// flags may include NewBitConstants.
func ParseSexp(start Srcloc, input []byte, flags int) ([]*SExp, error) {
	var res []*SExp
	st := emptyState
	loc := start
	for _, ch := range input {
		o, next, err := parseStep(loc, st, ch, flags)
		if err != nil {
			return nil, err
		}
		loc = loc.Advance(ch)
		st = next
		if o != nil {
			res = append(res, o)
		}
	}
	switch st.kind {
	case psEmpty, psComment:
		return res, nil
	case psBareword:
		// clvm_tools_rs returns only the final word here
		a, err := makeAtom(st.loc, st.text, flags)
		if err != nil {
			return nil, err
		}
		return []*SExp{a}, nil
	case psQuoted:
		return nil, errAt(st.loc, "unterminated quoted string")
	case psQuotedEscaped:
		return nil, errAt(st.loc, "unterminated quoted string with escape")
	case psOpenList:
		return nil, errAt(st.loc, "Unterminated list (empty)")
	case psParsingList:
		return nil, errAt(st.loc, "Unterminated mid list")
	case psTermList:
		return nil, errAt(st.loc, "Unterminated tail list")
	}
	return nil, errAt(st.loc, "Unclosed structured list")
}
