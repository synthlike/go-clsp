package modern

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
)

// SExpKind says which form an SExp has.
type SExpKind uint8

const (
	// Nil is a native nil, "()".
	Nil SExpKind = iota
	// Cons is a pair.
	Cons
	// Integer is a number, printed in decimal.
	Integer
	// QuotedString is a quoted string or hex constant, reproduced exactly.
	QuotedString
	// Atom is an identifier-like atom.
	Atom
)

// SExp is the modern compiler's s-expression. Unlike CLVM nodes it keeps
// source locations and how each atom was written.
type SExp struct {
	Kind  SExpKind
	Loc   Srcloc
	First *SExp    // Cons
	Rest  *SExp    // Cons
	Int   *big.Int // Integer
	Quote byte     // QuotedString: the quote character, or 'x' for hex
	Bytes []byte   // QuotedString, Atom
}

// NewNil makes a nil.
func NewNil(l Srcloc) *SExp { return &SExp{Kind: Nil, Loc: l} }

// NewCons makes a pair located at l.
func NewCons(l Srcloc, a, b *SExp) *SExp { return &SExp{Kind: Cons, Loc: l, First: a, Rest: b} }

// NewInteger makes an integer.
func NewInteger(l Srcloc, n *big.Int) *SExp { return &SExp{Kind: Integer, Loc: l, Int: n} }

// NewInt makes an integer from an int64.
func NewInt(l Srcloc, n int64) *SExp { return NewInteger(l, big.NewInt(n)) }

// NewAtom makes an atom.
func NewAtom(l Srcloc, b []byte) *SExp { return &SExp{Kind: Atom, Loc: l, Bytes: b} }

// NewAtomString makes an atom from a string.
func NewAtomString(l Srcloc, s string) *SExp { return NewAtom(l, []byte(s)) }

// NewQuoted makes a quoted string.
func NewQuoted(l Srcloc, q byte, b []byte) *SExp {
	return &SExp{Kind: QuotedString, Loc: l, Quote: q, Bytes: b}
}

// NewQuotedString makes a double-quoted string.
func NewQuotedString(l Srcloc, s string) *SExp { return NewQuoted(l, '"', []byte(s)) }

// makeCons makes a pair located across both children.
func makeCons(a, b *SExp) *SExp { return NewCons(a.Loc.Ext(b.Loc), a, b) }

// Enlist makes a proper list of v ending in a nil at l.
func Enlist(l Srcloc, v []*SExp) *SExp {
	r := NewNil(l)
	for i := len(v) - 1; i >= 0; i-- {
		r = makeCons(v[i], r)
	}
	return r
}

// WithLoc is s moved to location l.
func (s *SExp) WithLoc(l Srcloc) *SExp {
	c := *s
	c.Loc = l
	return &c
}

// Nilp reports whether s is nil or an empty or zero atom.
func (s *SExp) Nilp() bool {
	switch s.Kind {
	case Nil:
		return true
	case QuotedString, Atom:
		return len(s.Bytes) == 0
	case Integer:
		return s.Int.Sign() == 0
	}
	return false
}

// Listp reports whether s is a nil or a pair.
func (s *SExp) Listp() bool { return s.Kind == Nil || s.Kind == Cons }

// ConsFst is the first of a pair, or nil.
func (s *SExp) ConsFst() *SExp {
	if s.Kind == Cons {
		return s.First
	}
	return NewNil(s.Loc)
}

// ConsSnd is the rest of a pair, or nil.
func (s *SExp) ConsSnd() *SExp {
	if s.Kind == Cons {
		return s.Rest
	}
	return NewNil(s.Loc)
}

// numberFromU8 reads bytes as a signed big-endian number.
func numberFromU8(b []byte) *big.Int {
	n := new(big.Int)
	if len(b) == 0 {
		return n
	}
	n.SetBytes(b)
	if b[0]&0x80 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(len(b))*8))
	}
	return n
}

// u8FromNumber is num-bigint's to_signed_bytes_be: zero is one zero byte.
func u8FromNumber(n *big.Int) []byte {
	if n.Sign() == 0 {
		return []byte{0}
	}
	if n.Sign() > 0 {
		b := n.Bytes()
		if b[0]&0x80 != 0 {
			b = append([]byte{0}, b...)
		}
		return b
	}
	// two's complement of a negative number
	l := (n.BitLen() + 8) / 8
	m := new(big.Int).Add(n, new(big.Int).Lsh(big.NewInt(1), uint(l)*8))
	b := m.FillBytes(make([]byte, l))
	// drop redundant leading 0xff bytes
	for len(b) > 1 && b[0] == 0xff && b[1]&0x80 != 0 {
		b = b[1:]
	}
	return b
}

// ToBigint is s as a number, or nil for a pair.
func (s *SExp) ToBigint() *big.Int {
	switch s.Kind {
	case Nil:
		return new(big.Int)
	case Integer:
		return s.Int
	case QuotedString, Atom:
		return numberFromU8(s.Bytes)
	}
	return nil
}

// GetNumber is s as a number, or an error for a pair.
func (s *SExp) GetNumber() (*big.Int, error) {
	if n := s.ToBigint(); n != nil {
		return n, nil
	}
	return nil, &CompileErr{s.Loc, fmt.Sprintf("wanted atom got cons cell %s", s)}
}

// Atomize turns integers and quoted strings into atoms.
func (s *SExp) Atomize() *SExp {
	switch s.Kind {
	case Integer:
		return NewAtom(s.Loc, u8FromNumber(s.Int))
	case QuotedString:
		return NewAtom(s.Loc, s.Bytes)
	}
	return s
}

// atomBytes is the atom content of a non-pair, as equal_to compares it.
func (s *SExp) atomBytes() []byte {
	switch s.Kind {
	case Integer:
		return u8FromNumber(s.Int)
	case Nil:
		return nil
	}
	return s.Bytes
}

// EqualTo compares by value, ignoring locations and how atoms are written.
func (s *SExp) EqualTo(o *SExp) bool {
	sn, on := s.Nilp(), o.Nilp()
	if sn || on {
		return sn && on
	}
	if s.Kind == Cons || o.Kind == Cons {
		return s.Kind == Cons && o.Kind == Cons && s.First.EqualTo(o.First) && s.Rest.EqualTo(o.Rest)
	}
	return string(s.atomBytes()) == string(o.atomBytes())
}

// ProperList is the items of a proper list, or false.
func (s *SExp) ProperList() ([]*SExp, bool) {
	var res []*SExp
	for t := s; ; t = t.Rest {
		if t.Nilp() {
			return res, true
		}
		if t.Kind != Cons {
			return nil, false
		}
		res = append(res, t.First)
	}
}

// printable reports whether a can be written as text.
func printable(a []byte, quoted bool) bool {
	for _, ch := range a {
		if ch < 32 || ch > 126 || ch == '"' || ch == '\\' {
			return false
		}
		if !quoted && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\f' || ch == '\r' || ch == '\'') {
			return false
		}
	}
	return true
}

func escapeQuote(q byte, s []byte) string {
	var b strings.Builder
	for _, ch := range s {
		if ch == q {
			b.WriteByte('\\')
		}
		b.WriteRune(rune(ch)) // as a Rust char: bytes above 127 become Latin-1
	}
	return b.String()
}

// decodeString is String::from_utf8_lossy.
func decodeString(v []byte) string { return strings.ToValidUTF8(string(v), "�") }

func (s *SExp) String() string {
	var b strings.Builder
	s.write(&b)
	return b.String()
}

func (s *SExp) write(b *strings.Builder) {
	switch s.Kind {
	case Nil:
		b.WriteString("()")
	case Cons:
		b.WriteByte('(')
		s.First.write(b)
		t := s.Rest
		for !t.Nilp() {
			if t.Kind != Cons {
				b.WriteString(" . ")
				t.write(b)
				break
			}
			b.WriteByte(' ')
			t.First.write(b)
			t = t.Rest
		}
		b.WriteByte(')')
	case Integer:
		b.WriteString(s.Int.String())
	case QuotedString:
		if printable(s.Bytes, true) {
			b.WriteByte('"')
			b.WriteString(escapeQuote(s.Quote, s.Bytes))
			b.WriteByte('"')
		} else {
			b.WriteString("0x")
			b.WriteString(hex.EncodeToString(s.Bytes))
		}
	case Atom:
		switch {
		case len(s.Bytes) == 0:
			b.WriteString("()")
		case printable(s.Bytes, false):
			b.WriteString(decodeString(s.Bytes))
		default:
			b.WriteString(numberFromU8(s.Bytes).String())
		}
	}
}
