package clsp

import (
	"encoding/hex"
	"os"
	"sort"

	clvm "github.com/synthlike/go-clvm"
)

// Compiling (mod ARGS DECLARATIONS... BODY), from clvm_tools_rs module.rs.
//
// The declarations are collected into functions, constants and macros. The
// used functions and constants are put in a balanced tree that the compiled
// program passes to its main function as the left of its environment, the
// arguments being the right; without any, the arguments are the whole
// environment.

const mainName = ""

type symbolEntry struct {
	name clvm.NodePtr
	path []byte
}

type namedNode struct {
	name string
	node clvm.NodePtr
}

type modCollection struct {
	functions map[string]clvm.NodePtr // name to (ARGS BODY)
	constants map[string]clvm.NodePtr // name to a quoted value
	macros    []namedNode             // in declaration order
}

type modParser struct {
	c                *Compiler
	a                *clvm.Allocator
	namespace        map[string]bool
	coll             *modCollection
	delayedConstants map[string]clvm.NodePtr
}

func (c *Compiler) compileMod(a *clvm.Allocator, args, macroLookup, _ clvm.NodePtr, _ int) (clvm.NodePtr, error) {
	extraInfo := c.ExtraSymbols
	coll, err := c.compileModStage1(a, args, macroLookup, extraInfo)
	if err != nil {
		return clvm.Nil, err
	}
	return c.finishCompileFromCollection(a, args, macroLookup, coll, extraInfo)
}

func (c *Compiler) compileModStage1(a *clvm.Allocator, args, macroLookup clvm.NodePtr, extraInfo bool) (*modCollection, error) {
	p := &modParser{
		c:                c,
		a:                a,
		namespace:        map[string]bool{},
		coll:             &modCollection{functions: map[string]clvm.NodePtr{}, constants: map[string]clvm.NodePtr{}},
		delayedConstants: map[string]clvm.NodePtr{},
	}
	alist, ok := properList(a, args)
	if !ok {
		return nil, compileError(args, "miscompiled mod is not a proper list\n")
	}
	if len(alist) == 0 {
		return nil, compileError(args, "miscompiled mod is 0 size\n")
	}
	for i := 1; i < len(alist)-1; i++ {
		if err := p.parseModSexp(alist[i]); err != nil {
			return nil, err
		}
	}
	b := &builder{a: a}
	coll := p.coll
	// defconst values are computed at compile time, each once the constants
	// it uses are known
	for len(p.delayedConstants) > 0 {
		processed := false
		for _, name := range sortedKeys(p.delayedConstants) {
			body, ok := p.delayedConstants[name]
			if !ok {
				continue
			}
			coll.functions[mainName] = b.list(clvm.Nil, body)
			if b.err != nil {
				return nil, b.err
			}
			used := buildUsedConstantsNames(a, coll.functions, p.delayedConstants, coll.macros)
			usesOther := false
			for _, u := range used {
				if _, ok := p.delayedConstants[u]; ok {
					usesOther = true
				}
			}
			if usesOther {
				continue
			}
			processed = true
			compiled, err := c.finishCompileFromCollection(a, args, macroLookup, coll, extraInfo)
			if err != nil {
				return nil, err
			}
			prog, err := c.run(a, compiled, clvm.Nil)
			if err != nil {
				return nil, err
			}
			value, err := c.run(a, prog, clvm.Nil)
			if err != nil {
				return nil, err
			}
			delete(p.delayedConstants, name)
			coll.constants[name] = b.quote(value)
		}
		if !processed {
			return nil, compileError(clvm.Nil, "got stuck untangling defconst dependencies")
		}
	}
	coll.functions[mainName] = b.list(alist[0], alist[len(alist)-1])
	return coll, b.err
}

func (p *modParser) parseModSexp(decl clvm.NodePtr) error {
	a := p.a
	opNode, err := first(a, decl)
	if err != nil {
		return err
	}
	declRest, _ := rest(a, decl)
	nameNode, err := first(a, declRest)
	if err != nil {
		return err
	}
	var op, name string
	if !isPair(a, opNode) {
		op = string(a.Atom(opNode))
	}
	if !isPair(a, nameNode) {
		name = string(a.Atom(nameNode))
	}
	switch {
	case op == "include":
		return p.parseInclude(nameNode)
	case op == "embed-file":
		name, value, err := p.c.processEmbedFile(a, decl)
		if err != nil {
			return err
		}
		p.coll.constants[name] = value
		return nil
	case p.namespace[name]:
		return compileError(decl, `symbol "`+name+`" redefined`)
	}
	p.namespace[name] = true
	switch op {
	case "defmacro":
		p.coll.macros = append(p.coll.macros, namedNode{name, decl})
	case "defun":
		p.coll.functions[name], _ = rest(a, declRest)
	case "defun-inline":
		m, err := p.c.defunInlineToMacro(a, decl)
		if err != nil {
			return err
		}
		p.coll.macros = append(p.coll.macros, namedNode{name, m})
	case "defconstant", "defconst":
		rr, _ := rest(a, declRest)
		value, err := first(a, rr)
		if err != nil {
			return err
		}
		if op == "defconst" {
			p.delayedConstants[name] = value
			return nil
		}
		b := &builder{a: a}
		p.coll.constants[name] = b.quote(value)
		return b.err
	default:
		return compileError(decl, "expected defun, defmacro, defconst, compile-file or defconstant")
	}
	return nil
}

func (p *modParser) parseInclude(name clvm.NodePtr) error {
	prog, err := Assemble(p.a, "(_read (_full_path_for_name 1))")
	if err != nil {
		return err
	}
	included, err := p.c.run(p.a, prog, name)
	if err != nil {
		return err
	}
	decls, ok := properList(p.a, included)
	if !ok {
		return compileError(name, "include returned malformed result")
	}
	for _, d := range decls {
		if err := p.parseModSexp(d); err != nil {
			return err
		}
	}
	return nil
}

// processEmbedFile reads (embed-file NAME bin|hex|sexp FILENAME), returning
// the constant name and its quoted value.
func (c *Compiler) processEmbedFile(a *clvm.Allocator, decl clvm.NodePtr) (string, clvm.NodePtr, error) {
	r, err := rest(a, decl)
	if err != nil {
		return "", clvm.Nil, err
	}
	l, ok := properList(a, r)
	if !ok {
		return "", clvm.Nil, compileError(decl, "must be a proper list")
	}
	if len(l) != 3 {
		return "", clvm.Nil, compileError(decl, "must have a type and a name")
	}
	if isPair(a, l[0]) || isPair(a, l[1]) || isPair(a, l[2]) {
		return "", clvm.Nil, compileError(decl, "malformed embed-file")
	}
	name, kind, filename := string(a.Atom(l[0])), string(a.Atom(l[1])), string(a.Atom(l[2]))
	readFile := func() ([]byte, error) {
		full, err := fullPathForFilename(decl, filename, c.SearchPaths)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, compileError(decl, "error reading "+full+": "+err.Error())
		}
		return data, nil
	}
	var value clvm.NodePtr
	switch kind {
	case "bin":
		data, err := readFile()
		if err != nil {
			return "", clvm.Nil, err
		}
		if value, err = a.NewAtom(data); err != nil {
			return "", clvm.Nil, err
		}
	case "hex":
		data, err := readFile()
		if err != nil {
			return "", clvm.Nil, err
		}
		if value, err = decodeHexProgram(a, string(data)); err != nil {
			return "", clvm.Nil, compileError(clvm.Nil, err.Error())
		}
	case "sexp":
		data, err := readFile()
		if err != nil {
			return "", clvm.Nil, err
		}
		if value, err = Assemble(a, string(data)); err != nil {
			return "", clvm.Nil, err
		}
	default:
		return "", clvm.Nil, compileError(decl, "no such embed kind")
	}
	b := &builder{a: a}
	q := b.quote(value)
	return name, q, b.err
}

// unquoteArgs wraps each argument name in code in (unquote NAME), or
// replaces it with its destructuring selection.
func unquoteArgs(b *builder, code clvm.NodePtr, args map[string]bool, matches map[string]clvm.NodePtr) clvm.NodePtr {
	a := b.a
	f, r, ok := a.Pair(code)
	if ok {
		ur := unquoteArgs(b, r, args, matches)
		uf := unquoteArgs(b, f, args, matches)
		return b.pair(uf, ur)
	}
	name := string(a.Atom(code))
	if !args[name] {
		return code
	}
	if m, ok := matches[name]; ok {
		return m
	}
	return b.list(b.str("unquote"), code)
}

// defunInlineToMacro turns (defun-inline NAME ARGS BODY) into
// (defmacro NAME ARGS (qq BODY')) where BODY' unquotes the arguments.
func (c *Compiler) defunInlineToMacro(a *clvm.Allocator, decl clvm.NodePtr) (clvm.NodePtr, error) {
	r, err := rest(a, decl)
	if err != nil {
		return clvm.Nil, err
	}
	name, err := first(a, r)
	if err != nil {
		return clvm.Nil, err
	}
	rr, err := rest(a, r)
	if err != nil {
		return clvm.Nil, err
	}
	argSpec, err := first(a, rr)
	if err != nil {
		return clvm.Nil, err
	}
	rrr, err := rest(a, rr)
	if err != nil {
		return clvm.Nil, err
	}
	code, err := first(a, rrr)
	if err != nil {
		return clvm.Nil, err
	}
	b := &builder{a: a}
	matches := map[string]clvm.NodePtr{}
	useArgs := argSpec
	if isInlineDestructure(a, argSpec) {
		useArgs = c.destructureArgs(b, argSpec, matches)
	}
	argNames := map[string]bool{}
	for _, n := range flattenAtoms(a, useArgs, nil) {
		argNames[string(a.Atom(n))] = true
	}
	unquoted := unquoteArgs(b, code, argNames, matches)
	m := b.list(b.str("defmacro"), name, useArgs, b.list(b.str("qq"), unquoted))
	return m, b.err
}

// buildUsedConstantsNames returns, sorted, the functions and constants that
// main may use: the atoms reachable from main through functions and macros.
func buildUsedConstantsNames(a *clvm.Allocator, functions, constants map[string]clvm.NodePtr, macros []namedNode) []string {
	macroDict := map[string]clvm.NodePtr{}
	for _, m := range macros {
		macroDict[m.name] = m.node
	}
	used := map[string]bool{mainName: true}
	newNames := []string{mainName}
	for len(newNames) > 0 {
		iterate := newNames
		newNames = nil
		for _, name := range iterate {
			var atoms []clvm.NodePtr
			if f, ok := functions[name]; ok {
				atoms = flattenAtoms(a, f, atoms)
			}
			if m, ok := macroDict[name]; ok {
				atoms = flattenAtoms(a, m, atoms)
			}
			for _, n := range atoms {
				s := string(a.Atom(n))
				if !used[s] {
					used[s] = true
					newNames = append(newNames, s)
				}
			}
		}
	}
	var names []string
	for name := range used {
		_, isFunc := functions[name]
		_, isConst := constants[name]
		if (isFunc || isConst) && name != mainName {
			names = append(names, name)
		}
	}
	sort.Strings(names) // byte order, as Rust sorts Vec<u8>
	return names
}

func buildTree(b *builder, items []string) clvm.NodePtr {
	switch len(items) {
	case 0:
		return clvm.Nil
	case 1:
		return b.str(items[0])
	}
	half := len(items) >> 1
	return b.pair(buildTree(b, items[:half]), buildTree(b, items[half:]))
}

func buildTreeProgram(b *builder, items []clvm.NodePtr) clvm.NodePtr {
	switch len(items) {
	case 0:
		return b.quote(b.list(clvm.Nil))
	case 1:
		return items[0]
	}
	half := len(items) >> 1
	return b.list(b.atom(opCons), buildTreeProgram(b, items[:half]), buildTreeProgram(b, items[half:]))
}

// symbolTableForTree gives each name in an argument tree its path.
func symbolTableForTree(a *clvm.Allocator, tree clvm.NodePtr, root nodePath) []symbolEntry {
	if !nonNil(a, tree) {
		return nil
	}
	f, r, ok := a.Pair(tree)
	if !ok {
		return []symbolEntry{{tree, root.bytes()}}
	}
	if capture, sub, ok := isAtCapture(a, f, r); ok {
		return append([]symbolEntry{{capture, root.bytes()}}, symbolTableForTree(a, sub, root)...)
	}
	left := symbolTableForTree(a, f, root.add(leftPath))
	return append(left, symbolTableForTree(a, r, root.add(rightPath))...)
}

// buildMacroLookupProgram returns a program evaluating to the macro table
// extended with the module's macros, each compiled with those before it.
func (c *Compiler) buildMacroLookupProgram(a *clvm.Allocator, macroLookup clvm.NodePtr, macros []namedNode) (clvm.NodePtr, error) {
	b := &builder{a: a}
	prog := b.quote(macroLookup)
	for _, m := range macros {
		consList := b.list(b.atom(opCons), m.node, prog)
		compileForm := b.list(b.str("com"), b.quote(consList), prog)
		evaluated := b.evaluate(b.list(b.str("opt"), compileForm), b.top())
		if b.err != nil {
			return clvm.Nil, b.err
		}
		var err error
		if prog, err = c.optimizeSexp(a, evaluated); err != nil {
			return clvm.Nil, err
		}
	}
	return prog, b.err
}

type functionExtraInfo struct {
	args             clvm.NodePtr
	hasConstantsTree bool
}

func (c *Compiler) finishCompileFromCollection(a *clvm.Allocator, args, macroLookup clvm.NodePtr, coll *modCollection, extraInfo bool) (clvm.NodePtr, error) {
	b := &builder{a: a}
	macroLookupProgram, err := c.buildMacroLookupProgram(a, macroLookup, coll.macros)
	if err != nil {
		return clvm.Nil, err
	}
	constantNames := buildUsedConstantsNames(a, coll.functions, coll.constants, coll.macros)
	hasConstantsTree := len(constantNames) > 0
	constantsTree := buildTree(b, constantNames)
	argsRoot := topPath
	if hasConstantsTree {
		argsRoot = rightPath
	}
	constantsSymbols := symbolTableForTree(a, constantsTree, leftPath)

	compiled := map[string]clvm.NodePtr{}
	extra := map[string]functionExtraInfo{}
	for _, name := range sortedKeys(coll.functions) {
		lambda := coll.functions[name]
		functionArgs, err := first(a, lambda)
		if err != nil {
			return clvm.Nil, err
		}
		symbols := append(symbolTableForTree(a, functionArgs, argsRoot), constantsSymbols...)
		lambdaRest, _ := rest(a, lambda)
		body, err := first(a, lambdaRest)
		if err != nil {
			return clvm.Nil, err
		}
		entries := make([]clvm.NodePtr, len(symbols))
		for i, s := range symbols {
			entries[i] = b.list(s.name, b.atom(s.path))
		}
		com := b.list(b.str("com"), b.quote(body), macroLookupProgram, b.quote(b.list(entries...)))
		compiled[name] = b.list(b.str("opt"), com)
		extra[name] = functionExtraInfo{functionArgs, hasConstantsTree}
	}
	if b.err != nil {
		return clvm.Nil, b.err
	}
	main := compiled[mainName]
	if !hasConstantsTree {
		r := b.list(b.str("opt"), b.quote(b.list(b.atom(opApply), main, b.top())))
		return r, b.err
	}

	lookup := map[string]clvm.NodePtr{}
	for _, name := range constantNames {
		if f, ok := compiled[name]; ok {
			lookup[name] = f
		}
	}
	for name, v := range coll.constants {
		lookup[name] = v
	}
	var constantPrograms []clvm.NodePtr
	for _, name := range constantNames {
		if v, ok := lookup[name]; ok {
			constantPrograms = append(constantPrograms, v)
		}
	}
	treeProgram := buildTreeProgram(b, constantPrograms)
	argTree := b.list(b.atom(opCons), treeProgram, b.top())
	r := b.list(b.str("opt"), b.quote(b.list(b.atom(opApply), main, argTree)))
	if b.err != nil {
		return clvm.Nil, b.err
	}

	symbols, err := c.buildSymbolDump(a, lookup, extra, extraInfo)
	if err != nil {
		return clvm.Nil, err
	}
	setTable := "(_set_symbol_table 1)"
	if extraInfo {
		mainArgs, err := first(a, args)
		if err != nil {
			return clvm.Nil, err
		}
		entry := b.pair(b.str("__chia__main_arguments"), b.str(Disassemble(a, mainArgs, OperatorsLatestVersion)))
		symbols = b.pair(entry, symbols)
		if b.err != nil {
			return clvm.Nil, b.err
		}
		setTable = `(_set_symbol_table (c (c (q . "source_file") (_get_source_file)) 1))`
	}
	prog, err := Assemble(a, setTable)
	if err != nil {
		return clvm.Nil, err
	}
	if _, err := c.run(a, prog, symbols); err != nil {
		return clvm.Nil, err
	}
	return r, nil
}

// buildSymbolDump runs each function and constant and pairs the hex tree
// hash of its value with its name.
func (c *Compiler) buildSymbolDump(a *clvm.Allocator, lookup map[string]clvm.NodePtr, extra map[string]functionExtraInfo, extraInfo bool) (clvm.NodePtr, error) {
	b := &builder{a: a}
	var entries []clvm.NodePtr
	for _, name := range sortedKeys(lookup) {
		value, err := c.run(a, lookup[name], clvm.Nil)
		if err != nil {
			return clvm.Nil, err
		}
		h := clvm.TreeHash(a, value)
		sha := hex.EncodeToString(h[:])
		entries = append(entries, b.pair(b.str(sha), b.str(name)))
		if !extraInfo {
			continue
		}
		if e, ok := extra[name]; ok {
			var leftEnv byte
			if e.hasConstantsTree {
				leftEnv = 1
			}
			entries = append(entries,
				b.pair(b.str(sha+"_arguments"), b.str(Disassemble(a, e.args, 0))),
				b.pair(b.str(sha+"_left_env"), b.atom([]byte{leftEnv})))
		}
	}
	l := b.list(entries...)
	return l, b.err
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
