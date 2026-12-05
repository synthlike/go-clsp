package clsp

import (
	"bytes"

	clvm "github.com/synthlike/go-clvm"
)

// compileError is a compilation failure about node n; it renders like
// clvm_tools_rs's EvalErr::InternalError.
func compileError(n clvm.NodePtr, msg string) error {
	return &clvm.EvalErr{Kind: clvm.KindInternal, Node: n, Msg: msg}
}

func nonNil(a *clvm.Allocator, n clvm.NodePtr) bool {
	_, _, isPair := a.Pair(n)
	return isPair || a.AtomLen(n) != 0
}

func isPair(a *clvm.Allocator, n clvm.NodePtr) bool {
	_, _, ok := a.Pair(n)
	return ok
}

func isNil(a *clvm.Allocator, n clvm.NodePtr) bool {
	return !nonNil(a, n)
}

// atomIs reports whether n is an atom with exactly the bytes b.
func atomIs(a *clvm.Allocator, n clvm.NodePtr, b []byte) bool {
	return !isPair(a, n) && bytes.Equal(a.Atom(n), b)
}

func atomIsString(a *clvm.Allocator, n clvm.NodePtr, s string) bool {
	return !isPair(a, n) && string(a.Atom(n)) == s
}

func first(a *clvm.Allocator, n clvm.NodePtr) (clvm.NodePtr, error) {
	f, _, ok := a.Pair(n)
	if !ok {
		return clvm.Nil, compileError(n, "first of non-cons")
	}
	return f, nil
}

func rest(a *clvm.Allocator, n clvm.NodePtr) (clvm.NodePtr, error) {
	_, r, ok := a.Pair(n)
	if !ok {
		return clvm.Nil, compileError(n, "rest of non-cons")
	}
	return r, nil
}

// properList returns the elements of n if it is a nil-terminated list.
func properList(a *clvm.Allocator, n clvm.NodePtr) ([]clvm.NodePtr, bool) {
	var items []clvm.NodePtr
	for {
		f, r, ok := a.Pair(n)
		if !ok {
			return items, a.AtomLen(n) == 0
		}
		items = append(items, f)
		n = r
	}
}

// equalTo compares two trees structurally.
func equalTo(a *clvm.Allocator, x, y clvm.NodePtr) bool {
	for {
		if x == y {
			return true
		}
		xf, xr, xp := a.Pair(x)
		yf, yr, yp := a.Pair(y)
		switch {
		case !xp && !yp:
			return bytes.Equal(a.Atom(x), a.Atom(y))
		case xp && yp:
			if !equalTo(a, xf, yf) {
				return false
			}
			x, y = xr, yr
		default:
			return false
		}
	}
}

// flattenAtoms returns every non-nil atom of a tree.
func flattenAtoms(a *clvm.Allocator, n clvm.NodePtr, out []clvm.NodePtr) []clvm.NodePtr {
	for {
		f, r, ok := a.Pair(n)
		if !ok {
			if a.AtomLen(n) != 0 {
				out = append(out, n)
			}
			return out
		}
		out = flattenAtoms(a, f, out)
		n = r
	}
}

// builder allocates nodes and remembers the first allocation failure, so
// constructions can be written as nested expressions.
type builder struct {
	a   *clvm.Allocator
	err error
}

func (b *builder) atom(v []byte) clvm.NodePtr {
	if b.err != nil {
		return clvm.Nil
	}
	n, err := b.a.NewAtom(v)
	b.err = err
	return n
}

func (b *builder) str(s string) clvm.NodePtr { return b.atom([]byte(s)) }

func (b *builder) pair(f, r clvm.NodePtr) clvm.NodePtr {
	if b.err != nil {
		return clvm.Nil
	}
	n, err := b.a.NewPair(f, r)
	b.err = err
	return n
}

func (b *builder) list(items ...clvm.NodePtr) clvm.NodePtr {
	l := clvm.Nil
	for i := len(items) - 1; i >= 0; i-- {
		l = b.pair(items[i], l)
	}
	return l
}

// quote returns (q . n).
func (b *builder) quote(n clvm.NodePtr) clvm.NodePtr { return b.pair(b.atom(opQuote), n) }

// evaluate returns (a prog args).
func (b *builder) evaluate(prog, args clvm.NodePtr) clvm.NodePtr {
	return b.list(b.atom(opApply), prog, args)
}

// top returns the path atom 1 (the whole environment).
func (b *builder) top() clvm.NodePtr { return b.atom(topPath.bytes()) }

var (
	opQuote = []byte{1}
	opApply = []byte{2}
	opCons  = []byte{4}
	opFirst = []byte{5}
	opRest  = []byte{6}
	opRaise = []byte{8}
)
