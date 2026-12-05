package clsp

import (
	"encoding/hex"
	"strings"

	clvm "github.com/synthlike/go-clvm"
)

// errNoValue is the classic deserializer's only failure: it ignores errors
// while reading and fails if no value was read at all.
var errNoValue = compileError(clvm.Nil, "No value left after conversion")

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

// nodeFromBytesLenient reads serialized CLVM like clvm_tools_rs's classic
// sexp_from_stream. Length prefixes need not be minimal and bytes after
// the node are ignored. A failed read (truncated input) is skipped, and a
// cons with fewer than two values read drops them, so truncated input
// yields a partial value or errNoValue.
func nodeFromBytesLenient(a *clvm.Allocator, b []byte) (clvm.NodePtr, error) {
	pos := 0
	read := func(n uint64) ([]byte, bool) {
		avail := uint64(len(b) - pos)
		if n > avail {
			pos = len(b)
			return nil, false
		}
		r := b[pos : pos+int(n)]
		pos += int(n)
		return r, true
	}
	var values []clvm.NodePtr
	ops := []bool{false} // true: cons the top two values
	for len(ops) > 0 {
		cons := ops[len(ops)-1]
		ops = ops[:len(ops)-1]
		if cons {
			n := len(values)
			if n < 2 {
				values = values[:0]
				continue
			}
			p, err := a.NewPair(values[n-2], values[n-1])
			if err != nil {
				return clvm.Nil, err
			}
			values = append(values[:n-2], p)
			continue
		}
		first, ok := read(1)
		if !ok {
			continue
		}
		c := first[0]
		if c == 0xff {
			ops = append(ops, true, false, false)
			continue
		}
		var atom []byte
		switch {
		case c == 0x80:
		case c <= 0x7f:
			atom = []byte{c}
		default:
			bitCount := 0
			for mask := byte(0x80); c&mask != 0; mask >>= 1 {
				bitCount++
				c ^= mask
			}
			sizeBlob := []byte{c}
			if bitCount > 1 {
				sb, ok := read(uint64(bitCount - 1))
				if !ok {
					continue
				}
				sizeBlob = append(sizeBlob, sb...)
			}
			// read with clvm_tools_rs's byte order quirk, which only
			// matters for prefixes of four or more bytes
			size := classicUnsigned(sizeBlob).Uint64()
			if size >= 0x400000000 {
				continue // blob too large
			}
			if atom, ok = read(size); !ok {
				continue
			}
		}
		n, err := a.NewAtom(atom)
		if err != nil {
			return clvm.Nil, err
		}
		values = append(values, n)
	}
	if len(values) == 0 {
		return clvm.Nil, errNoValue
	}
	return values[len(values)-1], nil
}

// DecodeHex reads hex serialized CLVM (whitespace ignored) the way the
// classic tools do: length prefixes need not be minimal and trailing bytes
// are ignored.
func DecodeHex(a *clvm.Allocator, text string) (clvm.NodePtr, error) {
	return decodeHexProgram(a, text)
}
