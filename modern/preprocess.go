package modern

import (
	"fmt"

	clvm "github.com/synthlike/go-clvm"
)

// DecodeHexHook reads hex text as a CLVM program, as clvm_tools_rs's
// classic deserializer does (embed-file ... hex). The go-clsp package sets
// it.
var DecodeHexHook func(a *clvm.Allocator, hex string) (clvm.NodePtr, error)

// importLongName is a dotted name such as std.prelude.
type importLongName struct{ components [][]byte }

func parseLongName(name []byte) importLongName {
	if len(name) > 0 && name[0] == '.' {
		name = name[1:]
	}
	var comps [][]byte
	start := 0
	for i := 0; i <= len(name); i++ {
		if i == len(name) || name[i] == '.' {
			comps = append(comps, name[start:i])
			start = i + 1
		}
	}
	return importLongName{comps}
}

func (n importLongName) parentAndName() (*importLongName, []byte) {
	switch len(n.components) {
	case 0:
		return nil, nil
	case 1:
		return nil, n.components[0]
	}
	p := importLongName{n.components[:len(n.components)-1]}
	return &p, n.components[len(n.components)-1]
}

func (n importLongName) withChild(c []byte) importLongName {
	comps := append(append([][]byte(nil), n.components...), c)
	return importLongName{comps}
}

func (n importLongName) bytes() []byte {
	var r []byte
	for i, c := range n.components {
		if i > 0 {
			r = append(r, '.')
		}
		r = append(r, c...)
	}
	return r
}

// detectChialispModule reports whether forms are a module-style program,
// with the dialect it asks for.
func detectChialispModule(loc Srcloc, preForms []*SExp) (bool, AcceptedDialect, error) {
	dialect := knownDialects["*standard-cl-25*"].accepted
	if len(preForms) == 0 {
		return false, AcceptedDialect{}, nil
	}
	if len(preForms) > 1 {
		for _, p := range preForms {
			if p.Kind == Cons && p.First.Kind == Atom && string(p.First.Bytes) == "include" &&
				p.Rest.Kind == Cons && p.Rest.First.Kind == Atom && p.Rest.Rest.Kind == Atom && len(p.Rest.Rest.Bytes) == 0 {
				if d, ok := knownDialects[decodeString(p.Rest.First.Bytes)]; ok {
					return true, d.accepted, nil
				}
			}
		}
		return true, dialect, nil
	}
	if lst, ok := preForms[0].ProperList(); ok {
		if len(lst) == 0 {
			// clvm_tools_rs indexes the empty list and panics
			return false, AcceptedDialect{}, errAt(preForms[0].Loc, "empty program")
		}
		if lst[0].Kind == Cons {
			return true, dialect, nil
		}
	}
	return false, AcceptedDialect{}, nil
}

type toplevelMod struct {
	forms        []*SExp
	strippedArgs *SExp
	loc          Srcloc
}

// parseToplevelMod splits (mod args forms...) or returns the forms as a
// simple program to wrap.
func parseToplevelMod(opts *Opts, topLoc *Srcloc, preForms []*SExp) (*toplevelMod, []*SExp, Srcloc, error) {
	if len(preForms) == 0 {
		return nil, nil, Srcloc{}, errAt(StartOf(opts.Filename), "empty source file not allowed")
	}
	var overall Srcloc
	if topLoc != nil {
		overall = *topLoc
	} else {
		overall = preForms[0].Loc
		for _, f := range preForms {
			overall = overall.Ext(f.Loc)
		}
	}
	if x, ok := preForms[0].ProperList(); ok && len(x) > 0 && x[0].Kind == Atom {
		if len(preForms) > 1 {
			return nil, nil, Srcloc{}, errAt(preForms[0].Loc, "one toplevel mod form allowed")
		}
		if string(x[0].Bytes) == "mod" {
			if len(x) < 3 {
				// clvm_tools_rs reads x[1] first, which panics for (mod)
				return nil, nil, Srcloc{}, errAt(x[0].Loc, "incomplete mod form")
			}
			return &toplevelMod{forms: x[2:], strippedArgs: x[1].Atomize(), loc: overall}, nil, Srcloc{}, nil
		}
	}
	return nil, preForms, overall, nil
}

type storedMacro struct {
	waiting  *HelperForm
	compiled *SExp
}

type preprocessor struct {
	subcompileOpts *Opts
	opts           *Opts
	strict         bool
	preludeImport  *SExp
	prototype      []*HelperForm
	storedMacros   map[string]*storedMacro
	// namespaceStack holds the modules being imported, innermost last;
	// nil stands for the root.
	namespaceStack  []*importLongName
	importedModules map[string]bool
}

func newPreprocessor(opts *Opts) *preprocessor {
	l := StartOf(opts.Filename)
	return &preprocessor{
		subcompileOpts: opts,
		opts:           opts.withPrimMap(enrichPrims(opts.primMap)),
		strict:         opts.Dialect.Strict,
		preludeImport:  NewCons(l, NewAtomString(l, "include"), NewCons(l, NewQuotedString(l, "*macros*"), NewNil(l))),
		storedMacros:   map[string]*storedMacro{},

		importedModules: map[string]bool{},
	}
}

// getModuleIterator: an include file holding one list headed by a list is
// an enclosed list of forms.
func getModuleIterator(parsed []*SExp) []*SExp {
	if len(parsed) == 1 {
		if lst, ok := parsed[0].ProperList(); ok {
			if len(lst) == 0 {
				return nil
			}
			if lst[0].Kind != Cons {
				return parsed
			}
			return lst
		}
	}
	return parsed
}

func (p *preprocessor) processInclude(includes *[]IncludeDesc, inc IncludeDesc) ([]*SExp, error) {
	_, content, err := p.opts.readNewFile(p.opts.Filename, decodeString(inc.Name))
	if err != nil {
		return nil, err
	}
	start := StartOf(decodeString(inc.Name))
	forms, err := ParseSexp(start, content, 0)
	if err != nil {
		return nil, err
	}
	if len(forms) == 0 {
		// clvm_tools_rs panics on an empty include file
		return nil, errAt(start, "Includes should contain a list of forms")
	}
	parsed, ok := forms[0].ProperList()
	if !ok {
		return nil, errAt(start, "Includes should contain a list of forms")
	}
	if !p.strict {
		return parsed, nil
	}
	var result []*SExp
	for _, f := range getModuleIterator(parsed) {
		nf, err := p.processPPForm(includes, f)
		if err != nil {
			return nil, err
		}
		result = append(result, nf...)
	}
	return result, nil
}

func composeDefconst(loc Srcloc, name []byte, s *SExp) *SExp {
	return Enlist(loc, []*SExp{NewAtomString(loc, "defconst"), NewAtom(loc, name), NewCons(loc, NewAtom(loc, []byte{1}), s)})
}

func hexToModernSexp(loc Srcloc, text string) (*SExp, error) {
	if DecodeHexHook == nil {
		return nil, runErr(loc, "Bad conversion from hex")
	}
	a := clvm.NewAllocator()
	n, err := DecodeHexHook(a, text)
	if err != nil {
		return nil, runErr(loc, err.Error())
	}
	var conv func(n clvm.NodePtr) *SExp
	conv = func(n clvm.NodePtr) *SExp {
		if f, r, ok := a.Pair(n); ok {
			return NewCons(loc, conv(f), conv(r))
		}
		return convertFromClvm(a, loc, n)
	}
	return conv(n), nil
}

func (p *preprocessor) processEmbed(loc Srcloc, fname string, kind IncludeProcessType, constName []byte) ([]*SExp, error) {
	fullName, content, err := p.opts.readNewFile(p.opts.Filename, fname)
	if err != nil {
		return nil, err
	}
	var s *SExp
	switch kind {
	case IncludeBin:
		if p.opts.Dialect.IntFix {
			s = NewQuoted(loc, 'x', content)
		} else {
			s = NewAtom(loc, content)
		}
	case IncludeHex:
		s, err = hexToModernSexp(loc, decodeString(content))
		if err != nil {
			rf := err.(*RunFailure)
			return nil, errAt(rf.Loc, "failed to convert compiled clvm to expression: "+rf.Msg)
		}
	case IncludeCompiled:
		if s, err = p.compileClvmText(fullName, decodeString(content)); err != nil {
			return nil, subcompileErr(loc, err)
		}
	default:
		parsed, err := ParseSexp(StartOf(fullName), content, 0)
		if err != nil {
			return nil, err
		}
		if len(parsed) != 1 {
			return nil, errAt(loc, "More than one form in "+fname)
		}
		s = parsed[0]
	}
	return []*SExp{composeDefconst(loc, constName, s)}, nil
}

// recurseDependencies reads an include to record it, and for a plain
// include also preprocesses its forms, as clvm_tools_rs does (it does so
// again when it includes them).
func (p *preprocessor) recurseDependencies(includes *[]IncludeDesc, kind *IncludeProcessType, desc IncludeDesc) error {
	name := decodeString(desc.Name)
	if _, ok := knownDialects[name]; ok && desc.Kind != IncludeCompiled {
		return nil
	}
	fullName, content, err := p.opts.readNewFile(p.opts.Filename, name)
	if err != nil {
		return err
	}
	d := desc
	d.Name = []byte(fullName)
	*includes = append(*includes, d)
	if kind != nil && *kind != IncludeCompiled {
		return nil
	}
	parsed, err := ParseSexp(StartOf(fullName), content, 0)
	if err != nil {
		return err
	}
	if len(parsed) == 0 {
		return nil
	}
	if l, ok := parsed[0].ProperList(); ok {
		for _, elt := range l {
			if _, err := p.processPPForm(includes, elt); err != nil {
				return err
			}
		}
	}
	return nil
}

// currentModuleName is the module being imported, or nil in the root.
func (p *preprocessor) currentModuleName() *importLongName {
	if len(p.namespaceStack) == 0 {
		return nil
	}
	return p.namespaceStack[len(p.namespaceStack)-1]
}

// addHelper adds a definition to the prototype program the preprocessor
// compiles macros with, in the namespace of the module being imported.
func (p *preprocessor) addHelper(h *HelperForm) {
	if n := p.currentModuleName(); n != nil {
		for _, existing := range p.prototype {
			if existing.Kind == HelperDefnamespace && existing.Namespace.Longname.equal(*n) {
				existing.Namespace.Helpers = append(existing.Namespace.Helpers, h)
				break
			}
		}
		return
	}
	p.prototype = append(p.prototype, h)
}

func (p *preprocessor) addMacro(h *HelperForm) {
	full := parseLongName(h.Name())
	if m := p.currentModuleName(); m != nil {
		full = m.withChild(h.Name())
	}
	p.storedMacros[string(full.bytes())] = &storedMacro{waiting: h}
	p.addHelper(h)
}

func makeDefmacName(name []byte) []byte { return append([]byte("__chia__defmac__"), name...) }

func (p *preprocessor) findMacro(loc Srcloc, name []byte) (*SExp, error) {
	parent, clean := parseLongName(name).parentAndName()
	last := makeDefmacName(clean)
	var updated importLongName
	if parent != nil {
		updated = parent.withChild(last)
	} else {
		updated = parseLongName(last)
	}
	tname, _, ok := findHelperTarget(p.prototype, p.currentModuleName(), clean, updated)
	if !ok {
		return nil, nil
	}
	key := string(tname.bytes())
	mac, ok := p.storedMacros[key]
	if !ok {
		return nil, nil
	}
	if mac.compiled != nil {
		return mac.compiled, nil
	}
	arg := NewAtomString(loc, "__chia__arg")
	helpers := append([]*HelperForm(nil), p.prototype...)
	if parent := tname.parent(); parent != nil {
		helpers = append(helpers, namespaceRef(loc, loc, loc, *parent,
			ModuleImportSpec{Kind: importQualified, Loc: loc, NL: loc, KW: loc, Name: *parent}))
	}
	starting := &CompileForm{
		Loc:     loc,
		Args:    arg,
		Helpers: helpers,
		Exp:     callForm(loc, []*BodyForm{valueForm(NewAtom(loc, tname.bytes()))}, valueForm(NewAtomString(loc, "__chia__arg"))),
	}
	program, err := resolveNamespaces(p.opts, starting)
	if err != nil {
		return nil, err
	}
	ctx, err := newCompileContext(loc, p.opts)
	if err != nil {
		return nil, err
	}
	compiled, err := compileFromCompileform(ctx, p.opts, program)
	if err != nil {
		return nil, err
	}
	p.storedMacros[key] = &storedMacro{compiled: compiled}
	return compiled, nil
}

// nilize turns false atoms into nil.
func nilize(v *SExp) *SExp {
	if v.Kind == Cons {
		a, b := nilize(v.First), nilize(v.Rest)
		if a == v.First && b == v.Rest {
			return v
		}
		return NewCons(v.Loc, a, b)
	}
	if !truthy(v) {
		return NewNil(v.Loc)
	}
	return v
}

type locKey struct {
	file                string
	line, col           int
	hasUntil            bool
	untilLine, untilCol int
}

func keyOf(l Srcloc) locKey {
	k := locKey{file: l.File, line: l.Line, col: l.Col}
	if l.Until != nil {
		k.hasUntil, k.untilLine, k.untilCol = true, l.Until.Line, l.Until.Col
	}
	return k
}

// restoreMacroLocations keeps the locations of a macro's output that came
// from its arguments and gives the rest the invocation's location.
func restoreMacroLocations(args, result *SExp, invocation Srcloc) *SExp {
	return restoreMacroLocationsTyped(args, result, result, invocation)
}

// restoreMacroLocationsTyped is clvm_tools_rs's restore_macro_locations:
// relabeled is result with the arguments' own atom forms restored.
func restoreMacroLocationsTyped(args, result, relabeled *SExp, invocation Srcloc) *SExp {
	locations := map[locKey]bool{}
	var collect func(n *SExp)
	collect = func(n *SExp) {
		locations[keyOf(n.Loc)] = true
		if n.Kind == Cons {
			collect(n.First)
			collect(n.Rest)
		}
	}
	collect(args)
	var restore func(r, typed *SExp) *SExp
	restore = func(r, typed *SExp) *SExp {
		loc := invocation
		if locations[keyOf(r.Loc)] {
			loc = r.Loc
		}
		if r.Kind == Cons && typed.Kind == Cons {
			return NewCons(loc, restore(r.First, typed.First), restore(r.Rest, typed.Rest))
		}
		return typed.WithLoc(loc)
	}
	return restore(result, relabeled)
}

func (p *preprocessor) expandMacros(body *SExp) (*SExp, error) {
	if body.Kind != Cons {
		return nil, nil
	}
	type cell struct {
		l          Srcloc
		head, tail *SExp
	}
	var cells []cell
	rest := body
	for rest.Kind == Cons {
		cells = append(cells, cell{rest.Loc, rest.First, rest.Rest})
		rest = rest.Rest
	}
	restExpanded, err := p.expandMacros(rest)
	if err != nil {
		return nil, err
	}
	any := restExpanded != nil
	for i := len(cells) - 1; i >= 0; i-- {
		c := cells[i]
		first, err := p.expandMacros(c.head)
		if err != nil {
			return nil, err
		}
		any = any || first != nil
		if any {
			if first == nil {
				first = c.head
			}
			r := restExpanded
			if r == nil {
				r = c.tail
			}
			restExpanded = NewCons(c.l, first, r)
		}
	}
	newSelf := restExpanded
	sel := newSelf
	if sel == nil {
		sel = body
	}
	if sel.Kind == Cons && sel.First.Kind == Atom {
		args := sel.Rest
		compiled, err := p.findMacro(body.Loc, sel.First.Bytes)
		if err != nil {
			return nil, err
		}
		if compiled != nil {
			res, err := runSexp(p.opts.primMap, ppExtension{}, compiled, args)
			if err != nil {
				return nil, toCompileErr(err)
			}
			res = restoreMacroLocations(args, nilize(res), body.Loc)
			final, err := p.expandMacros(res)
			if err != nil {
				return nil, err
			}
			if final != nil {
				return final, nil
			}
			return res, nil
		}
	}
	return newSelf, nil
}

func (p *preprocessor) decodeMacro(def *SExp) error {
	if def.Kind != Cons || def.First.Kind != Atom || def.Rest.Kind != Cons || def.Rest.First.Kind != Atom || def.Rest.Rest.Kind != Cons {
		return nil
	}
	defmacLoc, kw := def.First.Loc, string(def.First.Bytes)
	nl, name := def.Rest.First.Loc, def.Rest.First.Bytes
	args, body := def.Rest.Rest.First, def.Rest.Rest.Rest
	switch kw {
	case "defmac":
		target := NewCons(defmacLoc, NewAtomString(defmacLoc, "defun"),
			NewCons(nl, NewAtom(nl, makeDefmacName(name)), NewCons(args.Loc, args, body)))
		hs, ok, err := compileHelperform(p.opts, target)
		if err != nil {
			return err
		}
		if !ok {
			return errAt(def.Loc, "defmac found but couldn't be converted to function")
		}
		for _, h := range hs {
			r, err := renameArgsHelperform(h)
			if err != nil {
				return err
			}
			p.addMacro(r)
		}
	case "defmacro", "defun", "defun-inline", "defconst", "defconstant", "defalias":
		hs, ok, err := compileHelperform(p.opts, def)
		if err != nil {
			return err
		}
		if ok {
			for _, h := range hs {
				r, err := renameArgsHelperform(h)
				if err != nil {
					return err
				}
				p.addHelper(r)
			}
		}
	}
	return nil
}

type includeType struct {
	desc      IncludeDesc
	processed bool
	name      []byte // the constant an embed defines
}

func nameOf(s *SExp) (Srcloc, []byte, error) {
	if s.Kind == Atom || s.Kind == QuotedString {
		return s.Loc, s.Bytes, nil
	}
	return Srcloc{}, nil, errAt(s.Loc, "Name must be an atom or string")
}

func (p *preprocessor) parseInclude(form []*SExp) (*includeType, error) {
	if len(form) != 2 || form[0].Kind != Atom || string(form[0].Bytes) != "include" {
		return nil, nil
	}
	nl, fname, err := nameOf(form[1])
	if err != nil {
		return nil, err
	}
	return &includeType{desc: IncludeDesc{KW: form[0].Loc, NL: nl, Name: fname}}, nil
}

func (p *preprocessor) parseEmbed(body *SExp, form []*SExp) (*includeType, error) {
	if len(form) == 4 && form[0].Kind == Atom && form[1].Kind == Atom && form[2].Kind == Atom {
		if string(form[0].Bytes) != "embed-file" {
			return nil, nil
		}
		nl, fname, err := nameOf(form[3])
		if err != nil {
			return nil, err
		}
		var kind IncludeProcessType
		switch string(form[2].Bytes) {
		case "hex":
			kind = IncludeHex
		case "bin":
			kind = IncludeBin
		case "sexp":
			kind = IncludeSExpression
		default:
			return nil, errAt(form[2].Loc, fmt.Sprintf("bad include kind in embed-file %s", body))
		}
		return &includeType{desc: IncludeDesc{KW: form[0].Loc, NL: nl, Name: fname, Kind: kind}, processed: true, name: form[1].Bytes}, nil
	}
	if len(form) == 3 && form[0].Kind == Atom && form[1].Kind == Atom {
		if string(form[0].Bytes) != "compile-file" {
			return nil, nil
		}
		nl, fname, err := nameOf(form[2])
		if err != nil {
			return nil, err
		}
		return &includeType{desc: IncludeDesc{KW: form[0].Loc, NL: nl, Name: fname, Kind: IncludeCompiled}, processed: true, name: form[1].Bytes}, nil
	}
	return nil, nil
}

func (p *preprocessor) processPPForm(includes *[]IncludeDesc, unexpanded *SExp) ([]*SExp, error) {
	body := unexpanded
	for {
		nb, err := p.expandMacros(body)
		if err != nil {
			return nil, err
		}
		if nb == nil {
			break
		}
		body = nb
	}
	var included *includeType
	if lst, ok := body.ProperList(); ok {
		x := make([]*SExp, len(lst))
		for i, e := range lst {
			x[i] = e.Atomize()
		}
		var err error
		imp, err := p.parseImport(unexpanded.Loc, x)
		if err != nil {
			return nil, err
		}
		if imp != nil {
			if len(p.namespaceStack) == 0 {
				p.namespaceStack = append(p.namespaceStack, nil)
			}
			return p.importModule(body.Loc, imp.KW, imp.NL, includes, imp.Spec, imp.RenderedName)
		}
		isNamespace, err := p.parseNamespace(unexpanded.Loc, includes, x)
		if err != nil {
			return nil, err
		}
		if isNamespace {
			if err := p.decodeMacro(body); err != nil {
				return nil, err
			}
			return []*SExp{body}, nil
		}
		if included, err = p.parseInclude(x); err != nil {
			return nil, err
		}
		if included == nil {
			if included, err = p.parseEmbed(body, x); err != nil {
				return nil, err
			}
		}
		if included == nil && len(x) > 0 && x[0].Kind == Atom && string(x[0].Bytes) == "include" {
			return nil, errAt(body.Loc, fmt.Sprintf("bad tail in include %s", body))
		}
	}
	if included != nil && !included.processed {
		if err := p.recurseDependencies(includes, nil, included.desc); err != nil {
			return nil, err
		}
		return p.processInclude(includes, included.desc)
	}
	if included != nil {
		kind := included.desc.Kind
		if err := p.recurseDependencies(includes, &kind, included.desc); err != nil {
			return nil, err
		}
		return p.processEmbed(body.Loc, decodeString(included.desc.Name), kind, included.name)
	}
	if err := p.decodeMacro(body); err != nil {
		return nil, err
	}
	return []*SExp{body}, nil
}

func (p *preprocessor) run(includes *[]IncludeDesc, cmod []*SExp) ([]*SExp, error) {
	var result []*SExp
	if p.opts.Stdenv {
		lst, err := p.processPPForm(includes, p.preludeImport)
		if err != nil {
			return nil, err
		}
		result = append(result, lst...)
	}
	for _, f := range cmod {
		lst, err := p.processPPForm(includes, f)
		if err != nil {
			return nil, err
		}
		result = append(result, lst...)
	}
	return result, nil
}

// preprocess expands includes and macros in a mod's forms.
func preprocess(opts *Opts, includes *[]IncludeDesc, cmod []*SExp) ([]*SExp, error) {
	return newPreprocessor(opts).run(includes, cmod)
}

// parseImport is parse_import: the import a form is, or nil.
func (p *preprocessor) parseImport(loc Srcloc, form []*SExp) (*NamespaceRefData, error) {
	if len(form) == 0 || form[0].Kind != Atom || string(form[0].Bytes) != "import" {
		return nil, nil
	}
	h, err := compileNsref(loc, form)
	if err != nil {
		return nil, err
	}
	return h.Nsref, nil
}

// parseNamespace is parse_namespace: for a namespace form, it reads the
// namespace's definitions as a module's, so macros can use them.
func (p *preprocessor) parseNamespace(loc Srcloc, includes *[]IncludeDesc, form []*SExp) (bool, error) {
	if len(form) == 0 || form[0].Kind != Atom || string(form[0].Bytes) != "namespace" {
		return false, nil
	}
	h, err := compileNamespace(p.opts, loc, form)
	if err != nil {
		return false, err
	}
	ns := h.Namespace
	p.importedModules[string(ns.Longname.bytes())] = true
	if _, err := p.importNewModuleContent(h.Loc(), includes, ns.Longname, form[2:]); err != nil {
		return false, err
	}
	return true, nil
}

var stdPrelude = parseLongName([]byte("std.prelude"))

// preludeRef is the (import std.prelude) every module has.
func preludeRef(loc Srcloc) *HelperForm {
	return namespaceRef(loc, loc, loc, stdPrelude, ModuleImportSpec{Kind: importHiding, Loc: loc})
}

// importModule is import_module: the forms for an import, a namespace
// holding the module's definitions and a reference to it, or just the
// reference for a module imported before.
func (p *preprocessor) importModule(loc, kw, nl Srcloc, includes *[]IncludeDesc, spec ModuleImportSpec, importName []byte) ([]*SExp, error) {
	rel, parsed := parseLongNameRelative(importName)
	full := parsed
	if rel {
		m := p.currentModuleName()
		if m == nil {
			return nil, errAt(loc, "Relative module name requested from a module entry file")
		}
		full = m.combine(parsed)
	}
	key := string(full.bytes())
	nsHelper := namespaceRef(loc, kw, nl, full, spec)
	if p.importedModules[key] {
		p.addHelper(nsHelper)
		return []*SExp{nsHelper.ToSexp()}, nil
	}
	// clvm_tools_rs recurses until its stack overflows
	for _, m := range p.namespaceStack {
		if m != nil && m.equal(full) {
			return nil, errAt(loc, "import cycle: module "+key+" imports itself")
		}
	}
	var nsHelpers []*HelperForm
	if p.opts.Stdenv {
		nsHelpers = []*HelperForm{preludeRef(loc)}
	}
	p.prototype = append(p.prototype, &HelperForm{Kind: HelperDefnamespace, Namespace: &NamespaceData{
		Loc: loc, NL: loc, KW: loc, RenderedName: full.bytes(), Longname: full, Helpers: nsHelpers}})
	content, err := p.importNewModule(loc, kw, nl, includes, full)
	if err != nil {
		return nil, err
	}
	container := Enlist(loc, append([]*SExp{NewAtomString(loc, "namespace"), NewAtom(nl, full.bytes())}, content...))
	p.importedModules[key] = true
	p.addHelper(nsHelper)
	return []*SExp{container, nsHelper.ToSexp()}, nil
}

// importNewModule is import_new_module: it reads NAME.clsp, a program to
// compile, or else NAME.clinc, a library.
func (p *preprocessor) importNewModule(loc, kw, nl Srcloc, includes *[]IncludeDesc, name importLongName) ([]*SExp, error) {
	if fullName, content, err := p.opts.readNewFile(p.opts.Filename, name.filename(".clsp")); err == nil {
		*includes = append(*includes, IncludeDesc{KW: kw, NL: nl, Name: []byte(fullName), Kind: IncludeModule})
		return p.importProgram(includes, fullName, content)
	}
	fullName, content, err := p.opts.readNewFile(p.opts.Filename, name.filename(".clinc"))
	if err != nil {
		return nil, err
	}
	parsed, err := ParseSexp(StartOf(fullName), content, 0)
	if err != nil {
		return nil, err
	}
	res, err := p.importNewModuleContent(loc, includes, name, parsed)
	if err != nil {
		return nil, err
	}
	*includes = append(*includes, IncludeDesc{KW: kw, NL: nl, Name: []byte(fullName), Kind: IncludeModule})
	return res, nil
}

// ClassicCompileHook compiles classic Chialisp text read from filename,
// searching searchPaths for its includes. The root package sets it; its
// errors are a *ClassicCompileError.
var ClassicCompileHook func(a *clvm.Allocator, searchPaths []string, filename, text string) (clvm.NodePtr, error)

// ClassicCompileError is a failure of the classic compiler, as
// clvm_tools_rs's CompileError::Classic holds it: the node it names, by
// its type (Pair, Bytes or SmallAtom) and index, and the message.
type ClassicCompileError struct {
	NodeType string
	Index    uint32
	Msg      string
}

func (e *ClassicCompileError) Error() string { return e.Msg }

// compileClvmText is compile_clvm_text_maybe_opt: it compiles text, read
// from filename, as the dialect it includes asks, with the optimization
// the program including it has. A modern program is compiled with that
// program's options, so its locations name that program's file. A
// module gives its summary.
func (p *preprocessor) compileClvmText(filename, text string) (*SExp, error) {
	optimize := p.subcompileOpts.Optimize
	var dialect AcceptedDialect
	if forms, err := ParseSexp(StartOf(filename), []byte(text), 0); err == nil && len(forms) > 0 {
		dialect = detectModern(forms[0])
	}
	if dialect.Stepping == 0 {
		if ClassicCompileHook == nil {
			return nil, &ClassicCompileError{NodeType: "SmallAtom", Msg: "no classic compiler"}
		}
		a := clvm.NewAllocator()
		r, err := ClassicCompileHook(a, p.subcompileOpts.IncludeDirs, filename, text)
		if err != nil {
			return nil, err
		}
		return convertFromClvm(a, StartOf(filename), r), nil
	}
	opts := OptsForDialect(p.subcompileOpts, dialect, optimize)
	res, mod, err := compileFileMaybeOpt(opts, text, map[string]string{}, optimize)
	if err != nil {
		return nil, err
	}
	if mod != nil {
		return mod.Summary, nil
	}
	return res, nil
}

// subcompileErr is how clvm_tools_rs reports a failed compile-file or
// program import: "Subcompile failed: " and the CompileError as Rust's
// Debug shows it.
func subcompileErr(loc Srcloc, err error) error {
	var text string
	if c, ok := err.(*ClassicCompileError); ok {
		text = fmt.Sprintf("Classic(NodePtr(%s, %d), %s)", c.NodeType, c.Index, rustDebugString(c.Msg))
	} else {
		ce, ok := toCompileErr(err).(*CompileErr)
		if !ok {
			return err
		}
		text = fmt.Sprintf("Modern(%s, %s)", debugSrcloc(ce.Loc), rustDebugString(ce.Msg))
	}
	return errAt(loc, "Subcompile failed: "+text)
}

// detectModern is detect_modern: the dialect the first (include NAME) form
// of a known dialect selects, searching depth first; stepping 0 for
// classic.
func detectModern(s *SExp) AcceptedDialect {
	var result AcceptedDialect
	l, ok := s.ProperList()
	if !ok {
		return result
	}
	if len(l) == 2 && l[0].Kind == Atom && string(l[0].Bytes) == "include" && l[1].Kind == Atom {
		if d, ok := knownDialects[decodeString(l[1].Bytes)]; ok {
			return d.accepted
		}
	}
	for _, e := range l {
		if d := detectModern(e); d != result {
			return d
		}
	}
	return result
}

// importProgram is import_program: it compiles the program in filename and
// gives constants for its outputs, program and program_hash, or each
// export of a module and its hash.
func (p *preprocessor) importProgram(includes *[]IncludeDesc, filename string, content []byte) ([]*SExp, error) {
	srcloc := StartOf(filename)
	preForms, err := ParseSexp(srcloc, content, 0)
	if err != nil {
		return nil, err
	}
	isModule, dialect, err := detectChialispModule(srcloc, preForms)
	if err != nil {
		return nil, err
	}
	makeConstant := func(name []byte, s *SExp) *SExp {
		h := &HelperForm{Kind: HelperDefconstant, Const: &DefconstData{
			Loc: srcloc, Kind: ConstComplex, Name: name, NL: srcloc, Tabled: true, Body: quotedForm(s),
		}}
		return h.ToSexp()
	}
	programConstants := func(compiled *SExp) []*SExp {
		return []*SExp{
			makeConstant([]byte("program"), compiled),
			makeConstant([]byte("program_hash"), NewQuoted(srcloc, 'x', sha256tree(compiled))),
		}
	}
	if !isModule {
		if len(preForms) == 0 {
			return nil, errAt(srcloc, "Could not parse "+filename+" to determine dialect")
		}
		dialect = detectModern(preForms[0])
		if dialect.Stepping == 0 {
			compiled, err := p.compileClvmText(filename, string(content))
			if err != nil {
				return nil, subcompileErr(srcloc, err)
			}
			return programConstants(compiled), nil
		}
	}
	opts := p.subcompileOpts.withDialect(dialect).withFilename(filename)
	ctx, err := newCompileContext(srcloc, opts)
	if err != nil {
		return nil, err
	}
	compiled, mod, err := compilePreFormsOutput(ctx, opts, preForms)
	if err != nil {
		return nil, err
	}
	if mod == nil {
		return programConstants(compiled), nil
	}
	var out []*SExp
	for _, c := range mod.Components {
		out = append(out,
			makeConstant(c.Shortname, c.Content),
			makeConstant(append(append([]byte(nil), c.Shortname...), "_hash"...), NewQuoted(srcloc, 'x', c.Hash)))
	}
	*includes = append(*includes, mod.Includes...)
	return out, nil
}

// importNewModuleContent is import_new_module_content: the module's
// forms, preprocessed in its namespace.
func (p *preprocessor) importNewModuleContent(loc Srcloc, includes *[]IncludeDesc, name importLongName, parsed []*SExp) ([]*SExp, error) {
	var out []*SExp
	if p.opts.Stdenv {
		out = append(out, preludeRef(loc).ToSexp())
	}
	n := name
	p.namespaceStack = append(p.namespaceStack, &n)
	defer func() { p.namespaceStack = p.namespaceStack[:len(p.namespaceStack)-1] }()
	for _, f := range parsed {
		forms, err := p.processPPForm(includes, f)
		if err != nil {
			return nil, err
		}
		out = append(out, forms...)
	}
	return out, nil
}

// preprocessModule is run_modules: it preprocesses a module's forms, which
// import std.prelude instead of including *macros*.
func preprocessModule(opts *Opts, includes *[]IncludeDesc, cmod []*SExp) ([]*SExp, error) {
	p := newPreprocessor(opts)
	if len(cmod) > 0 {
		l := cmod[0].Loc
		p.preludeImport = NewCons(l, NewAtomString(l, "import"), NewCons(l, NewAtomString(l, "std.prelude"), NewNil(l)))
	}
	var res []*SExp
	var err error
	withIntConversion(true, func() { res, err = p.run(includes, cmod) })
	return res, err
}
