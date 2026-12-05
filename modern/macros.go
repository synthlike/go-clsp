package modern

import (
	"math/big"
	"strconv"
)

// parseRustBigInt parses a decimal number as num-bigint's FromStr does: an
// optional sign, digits, and underscores anywhere after the first digit.
func parseRustBigInt(s string) (*big.Int, bool) {
	neg := false
	if len(s) > 0 && s[0] == '-' {
		neg = true
		if len(s) < 2 || s[1] != '+' {
			s = s[1:]
		}
	}
	if len(s) > 0 && s[0] == '+' && (len(s) < 2 || s[1] != '+') {
		s = s[1:]
	}
	if s == "" || s[0] == '_' {
		return nil, false
	}
	digits := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '_':
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		default:
			return nil, false
		}
	}
	n, ok := new(big.Int).SetString(string(digits), 10)
	if !ok {
		// all underscores after a sign, which num-bigint reads as zero
		n = new(big.Int)
	}
	if neg {
		n.Neg(n)
	}
	return n, true
}

func matchQuotedString(body *SExp) (Srcloc, []byte, error) {
	if body.Kind == QuotedString && body.Quote != 'x' {
		return body.Loc, body.Bytes, nil
	}
	return Srcloc{}, nil, errAt(body.Loc, "string required")
}

func matchAtom(body *SExp) (Srcloc, []byte, error) {
	if body.Kind == Atom {
		return body.Loc, body.Bytes, nil
	}
	return Srcloc{}, nil, errAt(body.Loc, "atom required")
}

// matchNumber is a number given as an integer, hex string, unprintable atom
// or nil.
func matchNumber(body *SExp) (Srcloc, *big.Int, error) {
	switch body.Kind {
	case Integer:
		return body.Loc, body.Int, nil
	case QuotedString:
		if body.Quote == 'x' {
			return body.Loc, numberFromU8(body.Bytes), nil
		}
	case Atom:
		if !printable(body.Bytes, false) {
			return body.Loc, numberFromU8(body.Bytes), nil
		}
	case Nil:
		return body.Loc, new(big.Int), nil
	}
	return Srcloc{}, nil, errAt(body.Loc, "Not a number")
}

func usizeValue(body *SExp) (int, error) {
	_, n, err := matchNumber(body)
	if err != nil {
		return 0, err
	}
	if n.Sign() < 0 || !n.IsInt64() || n.Int64() > int64(^uint(0)>>1) {
		return 0, errAt(body.Loc, "Value out of range")
	}
	return int(n.Int64()), nil
}

func boolSexp(loc Srcloc, b bool) *SExp {
	if b {
		return NewInt(loc, 1)
	}
	return NewNil(loc)
}

type extensionFunction func(loc Srcloc, args []*SExp) (*SExp, error)

// preprocessorExtension holds the operators that defmac macros can use in
// addition to CLVM's: string?, number?, symbol?, conversions and string
// functions.
var preprocessorExtension = map[string]extensionFunction{
	"string?": func(loc Srcloc, args []*SExp) (*SExp, error) {
		_, _, err := matchQuotedString(args[0])
		return boolSexp(loc, err == nil), nil
	},
	"number?": func(loc Srcloc, args []*SExp) (*SExp, error) {
		_, _, err := matchNumber(args[0])
		return boolSexp(loc, err == nil), nil
	},
	"symbol?": func(loc Srcloc, args []*SExp) (*SExp, error) {
		_, _, err := matchAtom(args[0])
		return boolSexp(loc, err == nil), nil
	},
	"string->symbol": func(_ Srcloc, args []*SExp) (*SExp, error) {
		l, v, err := matchQuotedString(args[0])
		if err != nil {
			return nil, err
		}
		return NewAtom(l, v), nil
	},
	"symbol->string": func(_ Srcloc, args []*SExp) (*SExp, error) {
		l, v, err := matchAtom(args[0])
		if err != nil {
			return nil, err
		}
		return NewQuoted(l, '"', v), nil
	},
	"string->number": func(_ Srcloc, args []*SExp) (*SExp, error) {
		l, v, err := matchQuotedString(args[0])
		if err != nil {
			return nil, err
		}
		n, ok := parseRustBigInt(decodeString(v))
		if !ok {
			return nil, errAt(l, "bad number")
		}
		return NewInteger(l, n), nil
	},
	"number->string": func(_ Srcloc, args []*SExp) (*SExp, error) {
		l, n, err := matchNumber(args[0])
		if err != nil {
			return nil, err
		}
		return NewQuoted(l, '"', []byte(n.String())), nil
	},
	"string-append": func(loc Srcloc, args []*SExp) (*SExp, error) {
		var out []byte
		var outLoc *Srcloc
		for _, a := range args {
			l, v, err := matchQuotedString(a)
			if err != nil {
				return nil, err
			}
			if outLoc == nil {
				outLoc = &l
			}
			out = append(out, v...)
		}
		if outLoc == nil {
			outLoc = &loc
		}
		return NewQuoted(*outLoc, '"', out), nil
	},
	"string-length": func(_ Srcloc, args []*SExp) (*SExp, error) {
		l, v, err := matchQuotedString(args[0])
		if err != nil {
			return nil, err
		}
		return NewInt(l, int64(len(v))), nil
	},
	"substring": func(_ Srcloc, args []*SExp) (*SExp, error) {
		start, err := usizeValue(args[1])
		if err != nil {
			return nil, err
		}
		end, err := usizeValue(args[2])
		if err != nil {
			return nil, err
		}
		s := args[0]
		if s.Kind != QuotedString {
			return nil, errAt(s.Loc, "Not a string")
		}
		if start > end || start > len(s.Bytes) || end > len(s.Bytes) {
			return nil, errAt(s.Loc, "start greater than end in substring")
		}
		return NewQuoted(s.Loc, s.Quote, append([]byte(nil), s.Bytes[start:end]...)), nil
	},
}

// extensionArity is how many arguments each extension reads; clvm_tools_rs
// panics when given fewer.
var extensionArity = map[string]int{
	"string?": 1, "number?": 1, "symbol?": 1, "string->symbol": 1, "symbol->string": 1,
	"string->number": 1, "number->string": 1, "string-append": 0, "string-length": 1,
	"substring": 3,
}

type ppExtension struct{}

func (ppExtension) tryHandle(head, _, tail *SExp) (*SExp, error) {
	if head.Kind != Atom {
		return nil, nil
	}
	args, ok := tail.ProperList()
	if !ok {
		return nil, nil
	}
	name := string(head.Bytes)
	f, ok := preprocessorExtension[name]
	if !ok {
		return nil, nil
	}
	if len(args) < extensionArity[name] {
		return nil, runErr(head.Loc, name+" needs "+strconv.Itoa(extensionArity[name])+" arguments")
	}
	res, err := f(head.Loc, args)
	if err != nil {
		return nil, toRunFailure(err)
	}
	return res, nil
}

// enrichPrims adds the extension names to a prim map, as atoms located in
// *defmac*.
func enrichPrims(prims map[string]*SExp) map[string]*SExp {
	m := make(map[string]*SExp, len(prims)+len(preprocessorExtension))
	for k, v := range prims {
		m[k] = v
	}
	for k := range preprocessorExtension {
		if _, ok := m[k]; !ok {
			m[k] = NewAtomString(StartOf("*defmac*"), k)
		}
	}
	return m
}
