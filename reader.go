package clsp

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	clvm "github.com/synthlike/go-clvm"
)

// SyntaxError is a failure to read program text.
type SyntaxError struct{ Msg string }

func (e *SyntaxError) Error() string { return e.Msg }

func syntaxErr(format string, args ...any) error {
	return &SyntaxError{fmt.Sprintf(format, args...)}
}

// reader reads one expression the way clvm_tools_rs's classic IRReader does:
// only space, tab, CR and LF are whitespace, atoms end at a paren or
// whitespace, strings take backslash escapes, and empty input reads as nil.
type reader struct {
	s   string
	pos int
}

func isEOL(c byte) bool   { return c == '\r' || c == '\n' }
func isSpace(c byte) bool { return c == ' ' || c == '\t' || isEOL(c) }

func (r *reader) consumeWhitespace() {
	inComment := false
	for r.pos < len(r.s) {
		c := r.s[r.pos]
		if inComment {
			if isEOL(c) {
				inComment = false
			}
			r.pos++
			continue
		}
		if c == ';' {
			inComment = true
			r.pos++
			continue
		}
		if !isSpace(c) {
			return
		}
		r.pos++
	}
}

// readObject reads an expression; at end of input it yields nil.
func (r *reader) readObject(a *clvm.Allocator) (clvm.NodePtr, error) {
	r.consumeWhitespace()
	if r.pos >= len(r.s) {
		return clvm.Nil, nil
	}
	c := r.s[r.pos]
	r.pos++
	switch c {
	case '(':
		return r.readConsBody(a)
	case '"', '\'':
		return r.readQuoted(a, c)
	}
	return r.readAtom(a, c)
}

func (r *reader) readConsBody(a *clvm.Allocator) (clvm.NodePtr, error) {
	var items []clvm.NodePtr
	tail := clvm.Nil
	for {
		r.consumeWhitespace()
		if r.pos >= len(r.s) {
			return clvm.Nil, syntaxErr("missing )")
		}
		c := r.s[r.pos]
		r.pos++
		if c == ')' {
			break
		}
		var item clvm.NodePtr
		var err error
		switch c {
		case '(':
			item, err = r.readConsBody(a)
		case '.':
			r.consumeWhitespace()
			if tail, err = r.readObject(a); err != nil {
				return clvm.Nil, err
			}
			r.consumeWhitespace()
			if r.pos >= len(r.s) || r.s[r.pos] != ')' {
				return clvm.Nil, syntaxErr("missing )")
			}
			r.pos++
			return enlistWithTail(a, items, tail)
		case '"', '\'':
			item, err = r.readQuoted(a, c)
		default:
			item, err = r.readAtom(a, c)
		}
		if err != nil {
			return clvm.Nil, err
		}
		items = append(items, item)
	}
	return enlistWithTail(a, items, tail)
}

func (r *reader) readQuoted(a *clvm.Allocator, q byte) (clvm.NodePtr, error) {
	start := r.pos - 1
	var b []byte
	escaped := false
	for {
		if r.pos >= len(r.s) {
			return clvm.Nil, syntaxErr("unterminated string starting at %d: %s", start, string(q)+string(b))
		}
		c := r.s[r.pos]
		r.pos++
		switch {
		case escaped:
			escaped = false
			b = append(b, c)
		case c == '\\':
			escaped = true
		case c == q:
			return a.NewAtom(b)
		default:
			b = append(b, c)
		}
	}
}

func (r *reader) readAtom(a *clvm.Allocator, first byte) (clvm.NodePtr, error) {
	start := r.pos - 1
	for r.pos < len(r.s) {
		c := r.s[r.pos]
		if c == '(' || c == ')' || isSpace(c) {
			break
		}
		r.pos++
	}
	return atomFromToken(a, r.s[start:r.pos])
}

// atomFromToken interprets an unquoted token: 0x hex, a decimal integer, or
// a symbol (an operator keyword, optionally prefixed by #, or its own bytes).
func atomFromToken(a *clvm.Allocator, tok string) (clvm.NodePtr, error) {
	if len(tok) > 2 && tok[0] == '0' && (tok[1] == 'x' || tok[1] == 'X') {
		digits := tok[2:]
		if len(tok)%2 == 1 {
			digits = "0" + digits
		}
		b, err := hex.DecodeString(digits)
		if err != nil {
			return clvm.Nil, syntaxErr("%s in '%s'", hexErrorText(digits), digits)
		}
		return a.NewAtom(b)
	}
	if n, ok := parseRustBigInt(tok); ok {
		return a.NewAtom(clvm.NumberToBytes(n))
	}
	sym := strings.TrimPrefix(tok, "#")
	if kw, ok := KeywordToAtom(sym, OperatorsLatestVersion); ok {
		return a.NewAtom(kw)
	}
	return a.NewAtom([]byte(sym))
}

// parseRustBigInt parses a decimal integer as Rust's num-bigint FromStr
// does: one optional sign, digits, and underscores anywhere after the first
// digit.
func parseRustBigInt(s string) (*big.Int, bool) {
	neg := false
	if t, ok := strings.CutPrefix(s, "-"); ok && !strings.HasPrefix(t, "+") {
		neg, s = true, t
	}
	if t, ok := strings.CutPrefix(s, "+"); ok && !strings.HasPrefix(t, "+") {
		s = t
	}
	if s == "" || s[0] == '_' {
		return nil, false
	}
	var digits strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '_':
		case c >= '0' && c <= '9':
			digits.WriteByte(c)
		default:
			return nil, false
		}
	}
	if digits.Len() == 0 {
		return nil, false
	}
	n, _ := new(big.Int).SetString(digits.String(), 10)
	if neg {
		n.Neg(n)
	}
	return n, true
}

// hexErrorText renders the error of Rust's hex crate for bad input.
func hexErrorText(digits string) string {
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			// the hex crate reports the byte itself as a char
			return fmt.Sprintf("Invalid character %q at position %d", rune(c), i)
		}
	}
	return "Odd number of digits"
}

// decodeLossy converts bytes to a string, replacing invalid UTF-8 like
// Rust's String::from_utf8_lossy.
func decodeLossy(b []byte) string {
	return strings.ToValidUTF8(string(b), "�")
}

func enlistWithTail(a *clvm.Allocator, items []clvm.NodePtr, tail clvm.NodePtr) (clvm.NodePtr, error) {
	l := tail
	for i := len(items) - 1; i >= 0; i-- {
		var err error
		if l, err = a.NewPair(items[i], l); err != nil {
			return clvm.Nil, err
		}
	}
	return l, nil
}

func enlist(a *clvm.Allocator, items ...clvm.NodePtr) (clvm.NodePtr, error) {
	return enlistWithTail(a, items, clvm.Nil)
}

// Assemble reads the first expression of s and converts it to CLVM:
// keywords become opcodes, integers their minimal two's complement bytes,
// strings and other symbols their bytes. Text after the first expression is
// ignored, as in clvm_tools.
func Assemble(a *clvm.Allocator, s string) (clvm.NodePtr, error) {
	r := &reader{s: s}
	return r.readObject(a)
}
