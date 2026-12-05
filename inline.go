package clsp

import (
	"math/big"

	clvm "github.com/synthlike/go-clvm"
)

// Argument destructuring for defun-inline, from clvm_tools_rs inline.rs.
// An argument list such as ((A . B) C) or (@ whole (A B)) is rewritten so
// that each name is bound to a path selection from a captured argument.

// isAtCapture recognizes (@ NAME SUBSTRUCTURE), given its first and rest.
func isAtCapture(a *clvm.Allocator, treeFirst, treeRest clvm.NodePtr) (capture, substructure clvm.NodePtr, ok bool) {
	if isPair(a, treeFirst) || string(a.Atom(treeFirst)) != "@" {
		return clvm.Nil, clvm.Nil, false
	}
	spec, proper := properList(a, treeRest)
	if !proper || len(spec) != 2 {
		return clvm.Nil, clvm.Nil, false
	}
	return spec[0], spec[1], true
}

func isInlineDestructure(a *clvm.Allocator, args clvm.NodePtr) bool {
	for {
		f, r, ok := a.Pair(args)
		if !ok {
			return false
		}
		if isPair(a, f) {
			return true
		}
		args = r
	}
}

// wrapPathSelection wraps code in the f and r calls that select path.
func wrapPathSelection(b *builder, path *big.Int, wrapped clvm.NodePtr) clvm.NodePtr {
	tail := wrapped
	p := new(big.Int).Set(path)
	for p.Cmp(bigOne) > 0 {
		op := opFirst
		if p.Bit(0) == 1 {
			op = opRest
		}
		tail = b.list(b.atom(op), tail)
		p.Rsh(p, 1)
	}
	return tail
}

func (c *Compiler) destructureArg(b *builder, arg clvm.NodePtr, argPath, argDepth *big.Int, referencedFrom *clvm.NodePtr, selections map[string]clvm.NodePtr) clvm.NodePtr {
	a := b.a
	f, r, isP := a.Pair(arg)
	if !isP {
		if a.AtomLen(arg) != 0 && referencedFrom != nil {
			selections[string(a.Atom(arg))] = wrapPathSelection(b, new(big.Int).Add(argPath, argDepth), *referencedFrom)
		}
		return arg
	}
	nextDepth := new(big.Int).Mul(argDepth, bigTwo)
	if capture, sub, ok := isAtCapture(a, f, r); ok && !isPair(a, capture) {
		newPath, newDepth := argPath, argDepth
		var tail clvm.NodePtr
		if referencedFrom != nil {
			tail = *referencedFrom
		} else {
			code := b.list(b.str("unquote"), capture)
			tail = wrapPathSelection(b, new(big.Int).Add(argPath, argDepth), code)
			newPath, newDepth = new(big.Int), big.NewInt(1)
		}
		selections[string(a.Atom(capture))] = tail
		c.destructureArg(b, sub, newPath, newDepth, &tail, selections)
		return arg
	}
	if referencedFrom != nil {
		nf := c.destructureArg(b, f, argPath, nextDepth, referencedFrom, selections)
		nr := c.destructureArg(b, r, new(big.Int).Add(argDepth, argPath), nextDepth, referencedFrom, selections)
		return b.pair(nf, nr)
	}
	// capture the whole argument under a generated name first
	name := c.gensym("destructuring_capture")
	captured := b.list(b.str("@"), b.str(name), arg)
	return c.destructureArg(b, captured, new(big.Int), big.NewInt(1), nil, selections)
}

// destructureArgs rewrites a defun-inline argument list, filling selections
// with the code that each destructured name stands for.
func (c *Compiler) destructureArgs(b *builder, args clvm.NodePtr, selections map[string]clvm.NodePtr) clvm.NodePtr {
	a := b.a
	f, r, ok := a.Pair(args)
	if !ok {
		return args
	}
	if capture, sub, ok := isAtCapture(a, f, r); ok && !isPair(a, capture) {
		tail := b.list(b.str("__chia__enlist"), b.list(b.str("unquote"), capture))
		selections[string(a.Atom(capture))] = tail
		newSub := c.destructureArg(b, sub, new(big.Int), big.NewInt(1), &tail, selections)
		return b.list(f, capture, newSub)
	}
	nf := c.destructureArg(b, f, new(big.Int), big.NewInt(1), nil, selections)
	nr := c.destructureArgs(b, r, selections)
	return b.pair(nf, nr)
}
