package clsp

import (
	"sync"

	clvm "github.com/synthlike/go-clvm"
)

// passThroughOperators are operators compiled by compiling their
// arguments: every operator keyword and opcode, plus com and opt, which the
// optimizer may leave behind.
var passThroughOperators = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{"com": true, "opt": true}
	for name, atom := range keywordToAtom[OperatorsLatestVersion] {
		m[name] = true
		m[string(atom)] = true
	}
	return m
})

// opCom implements (com PROG [MACROS [SYMBOLS]]).
func (c *Compiler) opCom(a *clvm.Allocator, args clvm.NodePtr) (clvm.NodePtr, error) {
	prog, extras, ok := a.Pair(args)
	if !ok {
		return clvm.Nil, compileError(args, "Program is not a pair in do_com_prog")
	}
	elist, _ := properList(a, extras)
	var macroLookup, symbolTable clvm.NodePtr
	if len(elist) == 0 {
		var err error
		if macroLookup, err = c.defaultMacroLookup(a); err != nil {
			return clvm.Nil, err
		}
	} else {
		macroLookup = elist[0]
		if len(elist) > 1 {
			symbolTable = elist[1]
		}
	}
	return c.doComProg(a, prog, macroLookup, symbolTable)
}

// doComProg turns the uncompiled program prog into CLVM, expanding macros
// and resolving symbols, such that
//
//	(a (com (q . PROG) MACROS SYMBOLS) ARGS) == (a (q . RESULT) ARGS)
//
// for all ARGS. The result may itself contain com operators, evaluated
// when it runs (or by the optimizer).
func (c *Compiler) doComProg(a *clvm.Allocator, prog, macroLookup, symbolTable clvm.NodePtr) (clvm.NodePtr, error) {
	prog, err := lowerQuote(a, prog)
	if err != nil {
		return clvm.Nil, err
	}
	b := &builder{a: a}
	operator, progRest, ok := a.Pair(prog)
	if !ok {
		return transformProgramAtom(a, prog, symbolTable)
	}
	if isPair(a, operator) {
		// (com ((OP) . RIGHT)) => ((a (com (q . OP) MACROS SYMBOLS) 1))
		evalList := b.list(b.str("com"), b.quote(operator), b.quote(macroLookup), b.quote(symbolTable))
		r := b.list(b.evaluate(evalList, b.top()))
		return r, b.err
	}
	op := a.Atom(operator)
	if macro, found := getMacroProgram(a, op, macroLookup); found {
		// expand the macro, then compile its output
		postProg := b.evaluate(b.quote(macro), b.quote(progRest))
		toEval := b.list(b.str("com"), postProg, b.quote(macroLookup), b.quote(symbolTable))
		r := b.evaluate(toEval, b.top())
		return r, b.err
	}
	if len(op) == 1 && op[0] == 1 {
		return prog, nil
	}
	if binding, ok := compileBindings[string(op)]; ok {
		postProg, err := binding(c, a, progRest, macroLookup, symbolTable, 1)
		if err != nil {
			return clvm.Nil, err
		}
		r := b.evaluate(b.quote(postProg), b.top())
		return r, b.err
	}
	return c.compileApplication(a, prog, operator, op, progRest, macroLookup, symbolTable)
}

type compileBinding func(c *Compiler, a *clvm.Allocator, args, macroLookup, symbolTable clvm.NodePtr, level int) (clvm.NodePtr, error)

var compileBindings map[string]compileBinding

func init() {
	compileBindings = map[string]compileBinding{
		"qq":      (*Compiler).compileQQ,
		"macros":  compileMacros,
		"symbols": compileSymbols,
		"lambda":  (*Compiler).compileMod,
		"mod":     (*Compiler).compileMod,
	}
}

func compileMacros(_ *Compiler, a *clvm.Allocator, _, macroLookup, _ clvm.NodePtr, _ int) (clvm.NodePtr, error) {
	b := &builder{a: a}
	r := b.quote(macroLookup)
	return r, b.err
}

func compileSymbols(_ *Compiler, a *clvm.Allocator, _, _, symbolTable clvm.NodePtr, _ int) (clvm.NodePtr, error) {
	b := &builder{a: a}
	r := b.quote(symbolTable)
	return r, b.err
}

// compileQQ implements quasiquote:
//
//	(qq ATOM) => (q . ATOM)
//	(qq (unquote X)) => X
//	(qq (A . B)) => (c (qq A) (qq B))
//
// with nested qq and unquote tracked by level.
func (c *Compiler) compileQQ(a *clvm.Allocator, args, macroLookup, symbolTable clvm.NodePtr, level int) (clvm.NodePtr, error) {
	sexp, err := first(a, args)
	if err != nil {
		return clvm.Nil, err
	}
	b := &builder{a: a}
	com := func(n clvm.NodePtr) (clvm.NodePtr, error) {
		if b.err != nil {
			return clvm.Nil, b.err
		}
		return c.doComProg(a, n, macroLookup, symbolTable)
	}
	op, sexpRest, ok := a.Pair(sexp)
	if !ok {
		r := b.quote(sexp)
		return r, b.err
	}
	if !isPair(a, op) {
		switch string(a.Atom(op)) {
		case "qq":
			subexp, err := c.compileQQ(a, sexpRest, macroLookup, symbolTable, level+1)
			if err != nil {
				return clvm.Nil, err
			}
			consed := b.list(b.atom(opCons), subexp, b.quote(clvm.Nil))
			return com(b.list(b.atom(opCons), op, consed))
		case "unquote":
			if level == 1 {
				x, err := first(a, sexpRest)
				if err != nil {
					return clvm.Nil, err
				}
				return com(x)
			}
			subexp, err := c.compileQQ(a, sexpRest, macroLookup, symbolTable, level-1)
			if err != nil {
				return clvm.Nil, err
			}
			consed := b.list(b.atom(opCons), subexp, b.quote(clvm.Nil))
			return com(b.list(b.atom(opCons), op, consed))
		}
	}
	qq := b.str("qq")
	l, err := com(b.list(qq, op))
	if err != nil {
		return clvm.Nil, err
	}
	r, err := com(b.list(qq, sexpRest))
	if err != nil {
		return clvm.Nil, err
	}
	res := b.list(b.atom(opCons), l, r)
	return res, b.err
}

// lowerQuote rewrites (quote X) to (q . X) everywhere. Like clvm_tools_rs it
// also recognizes quote in the tail of a list, so (sha256 3 quote ()) is
// (sha256 3 q).
func lowerQuote(a *clvm.Allocator, prog clvm.NodePtr) (clvm.NodePtr, error) {
	if !nonNil(a, prog) {
		return prog, nil
	}
	if items, ok := properList(a, prog); ok && atomIsString(a, items[0], "quote") {
		if len(items) != 2 {
			return clvm.Nil, compileError(prog, "Compilation error while compiling ["+Disassemble(a, prog, OperatorsLatestVersion)+"]. quote takes exactly one argument.")
		}
		lowered, err := lowerQuote(a, items[1])
		if err != nil {
			return clvm.Nil, err
		}
		b := &builder{a: a}
		r := b.quote(lowered)
		return r, b.err
	}
	f, r, ok := a.Pair(prog)
	if !ok {
		return prog, nil
	}
	lf, err := lowerQuote(a, f)
	if err != nil {
		return clvm.Nil, err
	}
	lr, err := lowerQuote(a, r)
	if err != nil {
		return clvm.Nil, err
	}
	return a.NewPair(lf, lr)
}

// tableEntry returns the name and value of a (NAME VALUE) entry of a macro
// or symbol table; entries that are not proper lists or are empty are
// skipped, and a missing value is nil.
func tableEntry(a *clvm.Allocator, entry clvm.NodePtr) (name, value clvm.NodePtr, ok bool) {
	items, proper := properList(a, entry)
	if !proper || len(items) == 0 {
		return clvm.Nil, clvm.Nil, false
	}
	if len(items) > 1 {
		value = items[1]
	}
	return items[0], value, true
}

func getMacroProgram(a *clvm.Allocator, operator []byte, macroLookup clvm.NodePtr) (clvm.NodePtr, bool) {
	macros, _ := properList(a, macroLookup)
	for _, m := range macros {
		if name, value, ok := tableEntry(a, m); ok && atomIs(a, name, operator) {
			return value, true
		}
	}
	return clvm.Nil, false
}

// transformProgramAtom compiles an atom: @ is the whole environment, a
// symbol is its table value, and anything else is quoted.
func transformProgramAtom(a *clvm.Allocator, prog, symbolTable clvm.NodePtr) (clvm.NodePtr, error) {
	atom := a.Atom(prog)
	if string(atom) == "@" {
		return a.NewAtom(topPath.bytes())
	}
	symbols, _ := properList(a, symbolTable)
	for _, s := range symbols {
		if name, value, ok := tableEntry(a, s); ok && atomIs(a, name, atom) {
			return value, nil
		}
	}
	b := &builder{a: a}
	r := b.quote(prog)
	return r, b.err
}

func (c *Compiler) compileApplication(a *clvm.Allocator, prog, operator clvm.NodePtr, op []byte, rest, macroLookup, symbolTable clvm.NodePtr) (clvm.NodePtr, error) {
	unknown := func() error {
		return compileError(prog, "can't compile "+Disassemble(a, prog, OperatorsLatestVersion)+", unknown operator")
	}
	if string(op) == "\x01" || string(op) == "q" {
		return a.NewPair(operator, rest)
	}
	args, ok := properList(a, rest)
	if !ok {
		return clvm.Nil, unknown()
	}
	compiled := []clvm.NodePtr{operator}
	for _, arg := range args {
		n, err := c.doComProg(a, arg, macroLookup, symbolTable)
		if err != nil {
			return clvm.Nil, err
		}
		compiled = append(compiled, n)
	}
	b := &builder{a: a}
	r := b.list(compiled...)
	if b.err != nil {
		return clvm.Nil, b.err
	}
	if passThroughOperators()[string(op)] || len(op) > 0 && op[0] == '_' {
		return r, nil
	}
	symbols, _ := properList(a, symbolTable)
	for _, s := range symbols {
		name, value, ok := tableEntry(a, s)
		if !ok || isPair(a, name) {
			continue
		}
		switch string(a.Atom(name)) {
		case "*":
			return r, nil
		case string(op):
			// a call of a function in the symbol table:
			// (a FUNCTION (c 2 (opt (com (q . (list ARGS...)) MACROS SYMBOLS))))
			listApp := b.pair(b.str("list"), b.list(args...))
			compiledArgs := b.list(b.str("com"), b.quote(listApp), b.quote(macroLookup), b.quote(symbolTable))
			newArgs := b.evaluate(b.list(b.str("opt"), compiledArgs), b.top())
			call := b.list(b.atom(opApply), value, b.list(b.atom(opCons), b.atom(leftPath.bytes()), newArgs))
			return call, b.err
		}
	}
	return clvm.Nil, unknown()
}
