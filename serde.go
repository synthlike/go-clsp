package clsp

import (
	"encoding/hex"
	"errors"
	"strings"

	clvm "github.com/synthlike/go-clvm"
)

var errBadEncoding = errors.New("bad encoding")

// decodeHexProgram decodes hex text (whitespace ignored) into a node with
// the lenient reader the classic tools use for hex input.
func decodeHexProgram(a *clvm.Allocator, text string) (clvm.NodePtr, error) {
	stripped := strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(text)
	b, err := hex.DecodeString(stripped)
	if err != nil {
		return clvm.Nil, syntaxErr("%s in '%s'", hexErrorText(stripped), stripped)
	}
	return nodeFromBytesLenient(a, b)
}

// nodeFromBytesLenient reads one serialized node like clvm_tools'
// sexp_from_stream: length prefixes need not be minimal and bytes after the
// node are ignored.
func nodeFromBytesLenient(a *clvm.Allocator, b []byte) (clvm.NodePtr, error) {
	pos := 0
	var values []clvm.NodePtr
	ops := []bool{false} // true: cons the top two values
	for len(ops) > 0 {
		cons := ops[len(ops)-1]
		ops = ops[:len(ops)-1]
		if cons {
			n := len(values)
			p, err := a.NewPair(values[n-2], values[n-1])
			if err != nil {
				return clvm.Nil, err
			}
			values = append(values[:n-2], p)
			continue
		}
		if pos >= len(b) {
			return clvm.Nil, errBadEncoding
		}
		c := b[pos]
		pos++
		if c == 0xff {
			ops = append(ops, true, false, false)
			continue
		}
		if c == 0x80 {
			values = append(values, clvm.Nil)
			continue
		}
		if c <= 0x7f {
			n, err := a.NewAtom([]byte{c})
			if err != nil {
				return clvm.Nil, err
			}
			values = append(values, n)
			continue
		}
		bitCount := 0
		for mask := byte(0x80); c&mask != 0; mask >>= 1 {
			bitCount++
			c ^= mask
		}
		size := uint64(c)
		if pos+bitCount-1 > len(b) {
			return clvm.Nil, errBadEncoding
		}
		for i := 1; i < bitCount; i++ {
			size = size<<8 | uint64(b[pos])
			pos++
		}
		if size >= 0x400000000 {
			return clvm.Nil, errors.New("blob too large")
		}
		if uint64(len(b)-pos) < size {
			return clvm.Nil, errBadEncoding
		}
		n, err := a.NewAtom(b[pos : pos+int(size)])
		if err != nil {
			return clvm.Nil, err
		}
		pos += int(size)
		values = append(values, n)
	}
	return values[0], nil
}
