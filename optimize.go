package clsp

import (
	"math/big"

	clvm "github.com/synthlike/go-clvm"
)

// The classic optimizer, from clvm_tools_rs optimize.rs. Each optimizer
// rewrites R into R' with (a R ARGS) == (a R' ARGS) for any ARGS; they are
// tried in order, restarting after any change, until none applies.

// matchSexp matches sexp against pattern, as clvm_tools_rs match_sexp:
// ($ . NAME) binds NAME to an atom, (: . NAME) binds NAME to anything, and
// other atoms must be equal. It returns nil if there is no match.
func matchSexp(a *clvm.Allocator, pattern, sexp clvm.NodePtr, bindings map[string]clvm.NodePtr) map[string]clvm.NodePtr {
	pl, pr, pIsPair := a.Pair(pattern)
	sl, sr, sIsPair := a.Pair(sexp)
	if !pIsPair {
		if !sIsPair && string(a.Atom(pattern)) == string(a.Atom(sexp)) {
			return bindings
		}
		return nil
	}
	if isPair(a, pl) || isPair(a, pr) {
		if !sIsPair {
			return nil
		}
		if b := matchSexp(a, pl, sl, bindings); b != nil {
			return matchSexp(a, pr, sr, b)
		}
		return nil
	}
	left, right := string(a.Atom(pl)), string(a.Atom(pr))
	if !sIsPair {
		s := string(a.Atom(sexp))
		switch left {
		case "$":
			if right == "$" {
				if s == "$" {
					return map[string]clvm.NodePtr{}
				}
				return nil
			}
			return unifyBindings(a, bindings, right, sexp)
		case ":":
			if right == ":" && s == ":" {
				return map[string]clvm.NodePtr{}
			}
			return unifyBindings(a, bindings, right, sexp)
		}
		return nil
	}
	if left == ":" && right != ":" {
		return unifyBindings(a, bindings, right, sexp)
	}
	if b := matchSexp(a, pl, sl, bindings); b != nil {
		return matchSexp(a, pr, sr, b)
	}
	return nil
}

func unifyBindings(a *clvm.Allocator, bindings map[string]clvm.NodePtr, key string, value clvm.NodePtr) map[string]clvm.NodePtr {
	if old, ok := bindings[key]; ok {
		if !equalTo(a, old, value) {
			return nil
		}
		return bindings
	}
	nb := make(map[string]clvm.NodePtr, len(bindings)+1)
	for k, v := range bindings {
		nb[k] = v
	}
	nb[key] = value
	return nb
}

// optPatterns are the optimizers' patterns, assembled in one allocator.
type optPatterns struct {
	consQA, consFirst, consRest, cons, firstAtom, restAtom, quoteNull, applyNull clvm.NodePtr
}

func (c *Compiler) patterns(a *clvm.Allocator) (*optPatterns, error) {
	st := c.allocState(a)
	if st.patterns != nil {
		return st.patterns, nil
	}
	p := &optPatterns{}
	for _, x := range []struct {
		dst *clvm.NodePtr
		src string
	}{
		{&p.consQA, "(a (q . (: . sexp)) (: . args))"},
		{&p.consFirst, "(f (c (: . first) (: . rest)))"},
		{&p.consRest, "(r (c (: . first) (: . rest)))"},
		{&p.cons, "(c (: . first) (: . rest))"},
		{&p.firstAtom, "(f ($ . atom))"},
		{&p.restAtom, "(r ($ . atom))"},
		{&p.quoteNull, "(q . 0)"},
		{&p.applyNull, "(a 0 . (: . rest))"},
	} {
		n, err := Assemble(a, x.src)
		if err != nil {
			return nil, err
		}
		*x.dst = n
	}
	st.patterns = p
	return p, nil
}

// seemsConstant reports whether r does not depend on its environment (and
// does not raise).
func seemsConstant(a *clvm.Allocator, r clvm.NodePtr) bool {
	op, rest, ok := a.Pair(r)
	if !ok {
		return a.AtomLen(r) == 0
	}
	if isPair(a, op) {
		if !seemsConstant(a, op) {
			return false
		}
	} else {
		b := a.Atom(op)
		if len(b) == 1 && b[0] == 1 {
			return true
		}
		if len(b) == 1 && b[0] == 8 {
			return false
		}
	}
	for {
		f, r, ok := a.Pair(rest)
		if !ok {
			return a.AtomLen(rest) == 0
		}
		if !seemsConstant(a, f) {
			return false
		}
		rest = r
	}
}

func isQuoteOp(a *clvm.Allocator, n clvm.NodePtr) bool {
	return atomIs(a, n, opQuote)
}

type optimizer struct {
	c *Compiler
	a *clvm.Allocator
	p *optPatterns
	b *builder
}

func (c *Compiler) newOptimizer(a *clvm.Allocator) (*optimizer, error) {
	p, err := c.patterns(a)
	if err != nil {
		return nil, err
	}
	return &optimizer{c: c, a: a, p: p, b: &builder{a: a}}, nil
}

// opOpt implements (opt PROG).
func (c *Compiler) opOpt(a *clvm.Allocator, args clvm.NodePtr) (clvm.NodePtr, error) {
	r, err := first(a, args)
	if err != nil {
		return clvm.Nil, err
	}
	return c.optimizeSexp(a, r)
}

func (c *Compiler) optimizeSexp(a *clvm.Allocator, r clvm.NodePtr) (clvm.NodePtr, error) {
	o, err := c.newOptimizer(a)
	if err != nil {
		return clvm.Nil, err
	}
	return o.optimize(r)
}

func (o *optimizer) optimize(r clvm.NodePtr) (clvm.NodePtr, error) {
	if !isPair(o.a, r) {
		return r, nil
	}
	c := o.c
	if c.optDepth >= maxOptimizeDepth {
		return clvm.Nil, compileError(r, "optimization nested too deeply (infinite macro expansion?)")
	}
	c.optDepth++
	defer func() { c.optDepth-- }()
	st := o.c.allocState(o.a)
	if res, ok := st.optByNode[r]; ok {
		return res, nil
	}
	footprint := clvm.TreeHash(o.a, r)
	if res, ok := st.optByHash[footprint]; ok {
		return res, nil
	}
	steps := []func(clvm.NodePtr) (clvm.NodePtr, error){
		o.consOptimizer,
		o.constantOptimizer,
		o.consQAOptimizer,
		o.varChangeOptimizerConsEval,
		o.childrenOptimizer,
		o.pathOptimizer,
		o.quoteNullOptimizer,
		o.applyNullOptimizer,
	}
	for {
		if !isPair(o.a, r) {
			return r, nil
		}
		start := r
		for _, step := range steps {
			res, err := step(r)
			if err != nil {
				return clvm.Nil, err
			}
			if o.b.err != nil {
				return clvm.Nil, o.b.err
			}
			if !equalTo(o.a, r, res) {
				r = res
				break
			}
		}
		if equalTo(o.a, start, r) {
			st.optByHash[footprint] = start
			st.optByNode[r] = start
			return start, nil
		}
	}
}

// constantOptimizer evaluates an expression that does not use its
// environment and quotes the result.
func (o *optimizer) constantOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	if f, _, ok := o.a.Pair(r); ok && isQuoteOp(o.a, f) {
		return r, nil
	}
	if seemsConstant(o.a, r) && nonNil(o.a, r) {
		v, err := o.c.run(o.a, r, clvm.Nil)
		if err != nil {
			return clvm.Nil, err
		}
		return o.b.quote(v), nil
	}
	return r, nil
}

// consQAOptimizer rewrites (a (q . SEXP) 1) to SEXP.
func (o *optimizer) consQAOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	m := matchSexp(o.a, o.p.consQA, r, map[string]clvm.NodePtr{})
	if m == nil {
		return r, nil
	}
	args, ok1 := m["args"]
	sexp, ok2 := m["sexp"]
	if ok1 && ok2 && atomIs(o.a, args, topPath.bytes()) {
		return sexp, nil
	}
	return r, nil
}

func (o *optimizer) consF(args clvm.NodePtr) clvm.NodePtr {
	if m := matchSexp(o.a, o.p.cons, args, map[string]clvm.NodePtr{}); m != nil {
		if f, ok := m["first"]; ok {
			return f
		}
	}
	return o.b.list(o.b.atom(opFirst), args)
}

func (o *optimizer) consR(args clvm.NodePtr) clvm.NodePtr {
	if m := matchSexp(o.a, o.p.cons, args, map[string]clvm.NodePtr{}); m != nil {
		if r, ok := m["rest"]; ok {
			return r
		}
	}
	return o.b.list(o.b.atom(opRest), args)
}

// pathFromArgs returns the selection of path from newArgs, simplifying
// selections from conses.
func (o *optimizer) pathFromArgs(path, newArgs clvm.NodePtr) clvm.NodePtr {
	if isPair(o.a, path) {
		return newArgs
	}
	v := clvm.NumberFromBytes(o.a.Atom(path))
	for v.Cmp(bigOne) > 0 {
		if v.Bit(0) == 1 {
			newArgs = o.consR(newArgs)
		} else {
			newArgs = o.consF(newArgs)
		}
		v = new(big.Int).Rsh(v, 1)
		// clvm_tools_rs re-encodes the shifted path as a signed atom and
		// reads it back, which round-trips for positive values
	}
	return newArgs
}

// subArgs substitutes newArgs for the environment of sexp.
func (o *optimizer) subArgs(sexp, newArgs clvm.NodePtr) clvm.NodePtr {
	firstPre, rest, ok := o.a.Pair(sexp)
	if !ok {
		return o.pathFromArgs(sexp, newArgs)
	}
	var head clvm.NodePtr
	if isPair(o.a, firstPre) {
		head = o.subArgs(firstPre, newArgs)
	} else {
		if isQuoteOp(o.a, firstPre) {
			return sexp
		}
		head = firstPre
	}
	tail, ok := properList(o.a, rest)
	if !ok {
		return o.pathFromArgs(sexp, newArgs)
	}
	subs := make([]clvm.NodePtr, len(tail))
	for i, t := range tail {
		subs[i] = o.subArgs(t, newArgs)
	}
	return o.b.pair(head, o.b.list(subs...))
}

// varChangeOptimizerConsEval rewrites (a (q . (op SEXP...)) ARGS) to
// (op (a SEXP ARGS)...) when that leaves no operand computed at run time.
func (o *optimizer) varChangeOptimizerConsEval(r clvm.NodePtr) (clvm.NodePtr, error) {
	m := matchSexp(o.a, o.p.consQA, r, map[string]clvm.NodePtr{})
	if m == nil {
		return r, nil
	}
	originalArgs, ok := m["args"]
	if !ok {
		return clvm.Nil, compileError(r, "bad pattern match on args")
	}
	originalCall, ok := m["sexp"]
	if !ok {
		return clvm.Nil, compileError(r, "bad pattern match on sexp")
	}
	newEvalSexpArgs := o.subArgs(originalCall, originalArgs)
	if o.b.err != nil {
		return clvm.Nil, o.b.err
	}
	if seemsConstant(o.a, newEvalSexpArgs) {
		return o.optimize(newEvalSexpArgs)
	}
	operands, ok := properList(o.a, newEvalSexpArgs)
	if !ok {
		return r, nil
	}
	optOperands := make([]clvm.NodePtr, len(operands))
	nonConstant := 0
	for i, item := range operands {
		v, err := o.optimize(item)
		if err != nil {
			return clvm.Nil, err
		}
		optOperands[i] = v
		if f, _, ok := o.a.Pair(v); ok && !isPair(o.a, f) && !isQuoteOp(o.a, f) {
			nonConstant++
		}
	}
	if nonConstant < 1 {
		return o.b.list(optOperands...), nil
	}
	return r, nil
}

// childrenOptimizer optimizes each operand of an operator application.
func (o *optimizer) childrenOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	items, ok := properList(o.a, r)
	if !ok || len(items) == 0 || isQuoteOp(o.a, items[0]) {
		return r, nil
	}
	optimized := make([]clvm.NodePtr, len(items))
	different := false
	for i, item := range items {
		v, err := o.optimize(item)
		if err != nil {
			return clvm.Nil, err
		}
		if !different && !equalTo(o.a, item, v) {
			different = true
		}
		optimized[i] = v
	}
	if different {
		return o.b.list(optimized...), nil
	}
	return r, nil
}

// consOptimizer rewrites (f (c A B)) to A and (r (c A B)) to B.
func (o *optimizer) consOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	if m := matchSexp(o.a, o.p.consFirst, r, map[string]clvm.NodePtr{}); m != nil {
		if f, ok := m["first"]; ok {
			return f, nil
		}
	}
	if m := matchSexp(o.a, o.p.consRest, r, map[string]clvm.NodePtr{}); m != nil {
		if rest, ok := m["rest"]; ok {
			return rest, nil
		}
	}
	return r, nil
}

// pathOptimizer rewrites (f N) and (r N) for a path N to a single path.
func (o *optimizer) pathOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	var step nodePath
	var m map[string]clvm.NodePtr
	if m = matchSexp(o.a, o.p.firstAtom, r, map[string]clvm.NodePtr{}); m != nil {
		step = leftPath
	} else if m = matchSexp(o.a, o.p.restAtom, r, map[string]clvm.NodePtr{}); m != nil {
		step = rightPath
	} else {
		return r, nil
	}
	n, ok := m["atom"]
	if !ok || isPair(o.a, n) {
		return r, nil
	}
	p := newNodePath(clvm.NumberFromBytes(o.a.Atom(n))).add(step)
	return o.b.atom(p.bytes()), nil
}

// quoteNullOptimizer rewrites (q . 0) to 0.
func (o *optimizer) quoteNullOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	if matchSexp(o.a, o.p.quoteNull, r, map[string]clvm.NodePtr{}) != nil {
		return clvm.Nil, nil
	}
	return r, nil
}

// applyNullOptimizer rewrites (a 0 ...) to 0.
func (o *optimizer) applyNullOptimizer(r clvm.NodePtr) (clvm.NodePtr, error) {
	if matchSexp(o.a, o.p.applyNull, r, map[string]clvm.NodePtr{}) != nil {
		return clvm.Nil, nil
	}
	return r, nil
}
