package clsp

import (
	"encoding/hex"
	"strings"

	clvm "github.com/synthlike/go-clvm"
)

func isPrintable(b []byte) bool {
	for _, c := range b {
		// clvm_tools' printable set: ASCII letters, digits, punctuation
		// except the double quote, and space
		if c < 0x20 || c > 0x7e || c == '"' {
			return false
		}
	}
	return true
}

// formatAtom renders an atom as clvm_tools_rs's ir_for_atom does.
func formatAtom(b []byte, keyword bool, keywords map[string]string) string {
	switch {
	case len(b) == 0:
		return "()"
	case len(b) > 2:
		if isPrintable(b) {
			return `"` + string(b) + `"`
		}
	default:
		if keyword {
			if kw, ok := keywords[string(b)]; ok {
				return kw
			}
		}
		if string(clvm.NumberToBytes(clvm.NumberFromBytes(b))) == string(b) {
			return clvm.NumberFromBytes(b).String()
		}
	}
	return "0x" + hex.EncodeToString(b)
}

// Disassemble renders n as program text, naming operators with the
// keywords of the given operator set version: the first element of each
// list prints as a keyword when it is one.
func Disassemble(a *clvm.Allocator, n clvm.NodePtr, version int) string {
	return disassembleWith(a, n, keywordFromAtom[clampVersion(version)])
}

// DisassembleData renders n as data, without operator keywords.
func DisassembleData(a *clvm.Allocator, n clvm.NodePtr) string {
	return disassembleWith(a, n, nil)
}

func disassembleWith(a *clvm.Allocator, n clvm.NodePtr, keywords map[string]string) string {
	// The first element of every list may print as a keyword; other list
	// elements, dotted tails and a lone atom never do.
	type frame struct {
		n       clvm.NodePtr
		keyword bool // for an atom opened here
		tail    bool // n is the remainder of a list being printed
	}
	var sb strings.Builder
	stack := []frame{{n: n}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		first, rest, isPair := a.Pair(f.n)
		switch {
		case f.tail && isPair:
			sb.WriteByte(' ')
			stack = append(stack, frame{n: rest, tail: true}, frame{n: first})
		case f.tail && a.AtomLen(f.n) == 0:
			sb.WriteByte(')')
		case f.tail:
			sb.WriteString(" . ")
			sb.WriteString(formatAtom(a.Atom(f.n), false, keywords))
			sb.WriteByte(')')
		case isPair:
			sb.WriteByte('(')
			stack = append(stack, frame{n: rest, tail: true}, frame{n: first, keyword: true})
		default:
			sb.WriteString(formatAtom(a.Atom(f.n), f.keyword, keywords))
		}
	}
	return sb.String()
}
