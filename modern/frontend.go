package modern

import (
	"fmt"
	"strings"
)

func collectUsedNamesSexp(body *SExp) [][]byte {
	switch body.Kind {
	case Atom:
		return [][]byte{body.Bytes}
	case Cons:
		return append(collectUsedNamesSexp(body.First), collectUsedNamesSexp(body.Rest)...)
	}
	return nil
}

func collectUsedNamesBodyform(body *BodyForm) [][]byte {
	switch body.Kind {
	case BodyLet:
		var r [][]byte
		for _, b := range body.Let.Bindings {
			r = append(r, collectUsedNamesBodyform(b.Body)...)
		}
		return append(r, collectUsedNamesBodyform(body.Let.Body)...)
	case BodyValue:
		switch body.Sexp.Kind {
		case Atom:
			return [][]byte{body.Sexp.Bytes}
		case Cons:
			return append(collectUsedNamesSexp(body.Sexp.First), collectUsedNamesSexp(body.Sexp.Rest)...)
		}
		return nil
	case BodyCall:
		var r [][]byte
		for _, a := range body.Args {
			r = append(r, collectUsedNamesBodyform(a)...)
		}
		if body.Tail != nil {
			r = append(r, collectUsedNamesBodyform(body.Tail)...)
		}
		return r
	case BodyLambda:
		return append(collectUsedNamesBodyform(body.Lambda.Captures), collectUsedNamesBodyform(body.Lambda.Body)...)
	}
	return nil
}

func collectUsedNamesHelperform(h *HelperForm) [][]byte {
	switch h.Kind {
	case HelperDefconstant:
		return collectUsedNamesBodyform(h.Const.Body)
	case HelperDefmacro:
		r := collectUsedNamesCompileform(h.Macro.Program)
		// names mentioned in qq blocks
		return append(r, collectUsedNamesSexp(h.Macro.Program.ToSexp())...)
	case HelperDefun:
		return collectUsedNamesBodyform(h.Defun.Body)
	}
	return nil
}

func collectUsedNamesCompileform(c *CompileForm) [][]byte {
	var r [][]byte
	for _, h := range c.Helpers {
		r = append(r, collectUsedNamesHelperform(h)...)
	}
	return append(r, collectUsedNamesBodyform(c.Exp)...)
}

func calculateLiveHelpers(last, names stringSet, helperMap map[string]*HelperForm) stringSet {
	for len(last) != len(names) {
		needed := stringSet{}
		for k := range names {
			needed[k] = true
		}
		for name := range names {
			if last[name] {
				continue
			}
			if h, ok := helperMap[name]; ok {
				for _, n := range collectUsedNamesHelperform(h) {
					needed[string(n)] = true
				}
			}
		}
		last, names = names, needed
	}
	return names
}

func qqToExpression(opts *Opts, body *SExp) (*BodyForm, error) {
	if body.Kind != Cons {
		return quotedForm(body), nil
	}
	l, f, r := body.Loc, body.First, body.Rest
	var op []byte
	switch f.Kind {
	case Atom, QuotedString:
		op = f.Bytes
	case Integer:
		op = u8FromNumber(f.Int)
	}
	if len(op) == 1 && (op[0] == 'q' || op[0] == 1) {
		return quotedForm(body), nil
	}
	if list, ok := r.ProperList(); ok {
		switch string(op) {
		case "quote":
			if len(list) != 1 {
				return nil, errAt(l, fmt.Sprintf("bad form %s", body))
			}
			return quotedForm(list[0]), nil
		case "unquote":
			if len(list) != 1 {
				return nil, errAt(l, fmt.Sprintf("bad form %s", body))
			}
			return compileBodyform(opts, list[0])
		}
	}
	return qqToExpressionList(opts, body)
}

func qqToExpressionList(opts *Opts, body *SExp) (*BodyForm, error) {
	switch body.Kind {
	case Cons:
		f, err := qqToExpression(opts, body.First)
		if err != nil {
			return nil, err
		}
		r, err := qqToExpressionList(opts, body.Rest)
		if err != nil {
			return nil, err
		}
		l := body.Loc
		return callForm(l, []*BodyForm{valueForm(NewAtomString(l, "c")), f, r}, nil), nil
	case Nil:
		return quotedForm(NewNil(body.Loc)), nil
	}
	return nil, errAt(body.Loc, fmt.Sprintf("Bad list tail in qq %s", body))
}

type argsAndTail struct {
	args []*BodyForm
	tail *BodyForm
}

func argsToExpressionList(opts *Opts, body *SExp) (argsAndTail, error) {
	if body.Nilp() {
		return argsAndTail{}, nil
	}
	if body.Kind != Cons {
		return argsAndTail{}, errAt(body.Loc, fmt.Sprintf("Bad arg list tail %s", body))
	}
	first, rest := body.First, body.Rest
	if first.Kind == Atom && string(first.Bytes) == "&rest" {
		noTail, err := argsToExpressionList(opts, rest)
		if err != nil {
			return argsAndTail{}, err
		}
		if noTail.tail != nil {
			return argsAndTail{}, errAt(rest.Loc, "only one use of &rest is allowed")
		}
		if len(noTail.args) != 1 {
			return argsAndTail{}, errAt(body.Loc, "&rest specified with bad tail")
		}
		return argsAndTail{tail: noTail.args[0]}, nil
	}
	f, err := compileBodyform(opts, first)
	if err != nil {
		return argsAndTail{}, err
	}
	at, err := argsToExpressionList(opts, rest)
	if err != nil {
		return argsAndTail{}, err
	}
	return argsAndTail{args: append([]*BodyForm{f}, at.args...), tail: at.tail}, nil
}

func makeLetBindings(opts *Opts, body *SExp) ([]*Binding, error) {
	bad := func() error { return errAt(body.Loc, "Bad binding tail "+debugSexp(body)) }
	switch body.Kind {
	case Nil:
		return nil, nil
	case Cons:
		x, ok := body.First.ProperList()
		if !ok || len(x) != 2 {
			return nil, bad()
		}
		name := x[0]
		if !opts.Dialect.Strict {
			name = name.Atomize()
		}
		if name.Kind != Atom {
			return nil, bad()
		}
		compiled, err := compileBodyform(opts, x[1])
		if err != nil {
			return nil, err
		}
		rest, err := makeLetBindings(opts, body.Rest)
		if err != nil {
			return nil, err
		}
		b := &Binding{Loc: name.Loc, NL: name.Loc, Pattern: BindingPattern{Name: name.Bytes}, Body: compiled}
		return append([]*Binding{b}, rest...), nil
	}
	return nil, bad()
}

func handleAssignForm(opts *Opts, l Srcloc, v []*SExp, hint LetFormInlineHint) (*BodyForm, error) {
	if len(v)%2 == 0 {
		return nil, errAt(l, "assign form should be in pairs of pattern value followed by an expression")
	}
	var bindings []*Binding
	seen := stringSet{}
	for idx := 0; idx < (len(v)-1)/2*2; idx += 2 {
		pattern := v[idx]
		body, err := compileBodyform(opts, v[idx+1])
		if err != nil {
			return nil, err
		}
		provides := stringSet{}
		makeProvidesSet(provides, pattern)
		// clvm_tools_rs reports the first duplicate its HashSet visits;
		// go in sorted order instead
		for _, item := range sortedSet(provides) {
			if seen[item] {
				return nil, errAt(pattern.Loc, "Duplicate binding "+decodeString([]byte(item)))
			}
			seen[item] = true
		}
		bindings = append(bindings, &Binding{
			Loc: v[idx].Loc.Ext(v[idx+1].Loc), NL: pattern.Loc,
			Pattern: BindingPattern{Complex: pattern}, Body: body,
		})
	}
	body, err := compileBodyform(opts, v[len(v)-1])
	if err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return body, nil
	}
	kw := l
	return letForm(LetAssign, &LetData{Loc: l, KW: &kw, Bindings: bindings, InlineHint: hint, HintLoc: l, Body: body}), nil
}

func compileBodyform(opts *Opts, body *SExp) (*BodyForm, error) {
	if body.Kind != Cons {
		return valueForm(body), nil
	}
	l, op, tail := body.Loc, body.First, body.Rest
	finishErr := func(site string) error {
		return errAt(l, fmt.Sprintf("%s: bad argument list for form %s", site, body))
	}
	switch op.Kind {
	case Atom:
		name := string(op.Bytes)
		ol := op.Loc
		if name == "q" || name == "\x01" {
			return quotedForm(tail), nil
		}
		v, ok := tail.ProperList()
		if !ok {
			return nil, finishErr("tail_proper")
		}
		switch name {
		case "let", "let*":
			if len(v) != 2 {
				return nil, finishErr("let")
			}
			kind := LetParallel
			if name == "let*" {
				kind = LetSequential
			}
			bindings, err := makeLetBindings(opts, v[0])
			if err != nil {
				return nil, err
			}
			compiled, err := compileBodyform(opts, v[1])
			if err != nil {
				return nil, err
			}
			return letForm(kind, &LetData{Loc: ol, KW: &ol, Bindings: bindings, Body: compiled}), nil
		case "assign-lambda":
			return handleAssignForm(opts, ol, v, HintNonInline)
		case "assign-inline":
			return handleAssignForm(opts, ol, v, HintInline)
		case "assign":
			return handleAssignForm(opts, ol, v, HintNoChoice)
		case "quote":
			if len(v) != 1 {
				return nil, finishErr("quote")
			}
			return quotedForm(v[0]), nil
		case "qq":
			if len(v) != 1 {
				return nil, finishErr("qq")
			}
			return qqToExpression(opts, v[0])
		case "mod":
			sub, err := frontendCompileForm(opts, []*SExp{body})
			if err != nil {
				return nil, err
			}
			return &BodyForm{Kind: BodyMod, CallLoc: op.Loc, Mod: sub}, nil
		case "lambda":
			return handleLambda(opts, body.Loc, &ol, v)
		}
		at, err := argsToExpressionList(opts, tail)
		if err != nil {
			return nil, err
		}
		f, err := compileBodyform(opts, op)
		if err != nil {
			return nil, err
		}
		ending := l.Ending()
		if len(at.args) > 0 {
			ending = at.args[len(at.args)-1].Loc().Ending()
		}
		return callForm(l.Ext(ending), append([]*BodyForm{f}, at.args...), at.tail), nil
	case Integer:
		return compileBodyform(opts, NewCons(op.Loc, NewAtom(op.Loc, u8FromNumber(op.Int)), tail))
	case QuotedString:
		return valueForm(body), nil
	case Nil:
		return quotedForm(body), nil
	}
	return nil, finishErr("bad cons")
}

func compileDefconst(opts *Opts, l, nl Srcloc, kl *Srcloc, name []byte, body *SExp) (*HelperForm, error) {
	bf, err := compileBodyform(opts, body)
	if err != nil {
		return nil, err
	}
	return &HelperForm{Kind: HelperDefconstant, Const: &DefconstData{
		KW: kl, NL: nl, Loc: l, Kind: ConstComplex, Name: name, Body: bf,
		Tabled: opts.FrontendOpt || opts.Dialect.Stepping > 22,
	}}, nil
}

func compileDefconstant(opts *Opts, l, nl Srcloc, kl *Srcloc, name []byte, body *SExp) (*HelperForm, error) {
	var bf *BodyForm
	if body.Kind == Cons {
		bf = valueForm(body)
	} else {
		var err error
		if bf, err = compileBodyform(opts, body); err != nil {
			return nil, err
		}
	}
	return &HelperForm{Kind: HelperDefconstant, Const: &DefconstData{
		Loc: l, NL: nl, KW: kl, Kind: ConstSimple, Name: name, Body: bf,
	}}, nil
}

func locationSpan(l Srcloc, lst *SExp) Srcloc {
	for lst.Kind == Cons {
		l = locationSpan(l, lst.First).Ext(lst.Rest.Loc)
		lst = lst.Rest
	}
	return l
}

func compileDefun(opts *Opts, l, nl Srcloc, kwl *Srcloc, inline bool, name []byte, args, body *SExp) (*HelperForm, error) {
	take := body
	if body.Kind == Cons {
		take = body.First
	}
	bf, err := compileBodyform(opts, take)
	if err != nil {
		return nil, err
	}
	return defunHelper(inline, &DefunData{Loc: l, NL: nl, KW: kwl, Name: name, Args: args, OrigArgs: args, Body: bf}), nil
}

func compileDefmacro(opts *Opts, l, nl Srcloc, kwl *Srcloc, name []byte, args, body *SExp) (*HelperForm, error) {
	program := NewCons(l, NewAtomString(l, "mod"), NewCons(l, args, body))
	p, err := frontendCompileForm(opts.withStdenv(false), []*SExp{program})
	if err != nil {
		return nil, err
	}
	return &HelperForm{Kind: HelperDefmacro, Macro: &DefmacData{
		Loc: l, NL: nl, KW: kwl, Name: name, Args: args, Program: p,
	}}, nil
}

type opName4Match struct {
	opl    Srcloc
	opName []byte
	nl     Srcloc
	name   []byte
	args   *SExp
	body   *SExp
	orig   []*SExp
}

func matchOpName4(pl []*SExp) *opName4Match {
	if len(pl) == 0 {
		return nil
	}
	op := pl[0].Atomize()
	if op.Kind != Atom {
		return nil
	}
	l := op.Loc
	m := &opName4Match{opl: l, opName: op.Bytes, nl: l, args: NewNil(l), body: NewNil(l), orig: pl}
	if len(pl) < 3 {
		return m
	}
	n := pl[1].Atomize()
	if n.Kind != Atom {
		m.nl = pl[0].Loc
		return m
	}
	m.nl = n.Loc
	m.name = n.Bytes
	m.args = pl[2]
	m.body = Enlist(l, pl[3:])
	return m
}

// compileHelperform parses a definition, returning nil if body is not one.
func compileHelperform(opts *Opts, body *SExp) ([]*HelperForm, bool, error) {
	return compileHelperformMM(opts, body, false)
}

// compileHelperformMM is compile_helperform_mm: in a module (modules),
// a defmac defines nothing, since the preprocessor has taken it.
func compileHelperformMM(opts *Opts, body *SExp, modules bool) ([]*HelperForm, bool, error) {
	l := locationSpan(body.Loc, body)
	pl, ok := body.ProperList()
	if !ok {
		return nil, false, nil
	}
	m := matchOpName4(pl)
	if m == nil {
		return nil, false, nil
	}
	kwl := m.opl
	var h *HelperForm
	var err error
	switch string(m.opName) {
	case "defconstant":
		h, err = compileDefconstant(opts, l, m.nl, &kwl, m.name, m.args)
	case "defconst":
		h, err = compileDefconst(opts, l, m.nl, &kwl, m.name, m.args)
	case "defmacro", "defmac":
		if string(m.opName) == "defmac" && modules {
			return nil, true, nil
		}
		h, err = compileDefmacro(opts, l, m.nl, &kwl, m.name, m.args, m.body)
	case "defun", "defun-inline":
		h, err = compileDefun(opts, l, m.nl, &kwl, string(m.opName) == "defun-inline", m.name, m.args, m.body)
	case "namespace":
		h, err = compileNamespace(opts, body.Loc, m.orig)
	case "import":
		h, err = compileNsref(body.Loc, m.orig)
	default:
		return nil, false, errAt(m.body.Loc, fmt.Sprintf("unknown keyword in helper %s", body))
	}
	if err != nil {
		return nil, false, err
	}
	return []*HelperForm{h}, true, nil
}

// modAccum collects a mod's helpers and final expression.
type modAccum struct {
	loc     Srcloc
	helpers []*HelperForm
	expForm *CompileForm
}

func frontendStart(opts *Opts, includes *[]IncludeDesc, preForms []*SExp) (*modAccum, error) {
	var topLoc *Srcloc
	if len(preForms) > 0 {
		l := preForms[0].Loc
		topLoc = &l
	}
	tm, simple, simpleLoc, err := parseToplevelMod(opts, topLoc, preForms)
	if err != nil {
		return nil, err
	}
	if tm == nil {
		// wrap the forms in (mod () ...)
		l := simpleLoc
		wrapped := NewCons(l, NewAtomString(l, "mod"), NewCons(l, NewNil(l), listToCons(l, simple)))
		return frontendStart(opts, includes, []*SExp{wrapped})
	}
	forms, err := preprocess(opts, includes, tm.forms)
	if err != nil {
		return nil, err
	}
	if len(forms) == 0 {
		l := StartOf(opts.Filename)
		if topLoc != nil {
			l = *topLoc
		}
		return nil, errAt(l, "Empty module isn't allowed")
	}
	ma := &modAccum{loc: tm.loc}
	for _, form := range forms[:len(forms)-1] {
		hs, ok, err := compileHelperform(opts, form)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errAt(form.Loc, "only the last form can be an exprssion in mod")
		}
		ma.helpers = append(ma.helpers, hs...)
	}
	exp, err := compileBodyform(opts, forms[len(forms)-1])
	if err != nil {
		return nil, err
	}
	ma.expForm = &CompileForm{Loc: ma.loc, Args: tm.strippedArgs, IncludeForms: append([]IncludeDesc(nil), *includes...), Helpers: ma.helpers, Exp: exp}
	return ma, nil
}

func computeLiveHelpers(opts *Opts, helpers []*HelperForm, mainExp *BodyForm) []*HelperForm {
	exprNames := stringSet{}
	for _, n := range collectUsedNamesBodyform(mainExp) {
		exprNames[string(n)] = true
	}
	helperMap := map[string]*HelperForm{}
	for _, h := range helpers {
		helperMap[string(h.Name())] = h
	}
	live := calculateLiveHelpers(stringSet{}, exprNames, helperMap)
	var r []*HelperForm
	for _, h := range helpers {
		if !opts.FrontendCheckLive || live[string(h.Name())] {
			r = append(r, h)
		}
	}
	return r
}

// frontendCompileForm is clvm_tools_rs's frontend for a plain program,
// returning its CompileForm.
func frontendCompileForm(opts *Opts, preForms []*SExp) (*CompileForm, error) {
	isModule, _, err := detectChialispModule(StartOf(opts.Filename), preForms)
	if err != nil {
		return nil, err
	}
	if isModule {
		return nil, errAt(StartOf(opts.Filename), "module style chialisp is not supported yet")
	}
	var includes []IncludeDesc
	started, err := frontendStart(opts, &includes, preForms)
	if err != nil {
		return nil, err
	}
	if started.expForm == nil {
		return nil, errAt(started.loc, "mod must end on an expression")
	}
	ourMod, err := renameChildrenCompileform(started.expForm)
	if err != nil {
		return nil, err
	}
	r := *ourMod
	r.IncludeForms = includes
	r.Helpers = computeLiveHelpers(opts, ourMod.Helpers, ourMod.Exp)
	return &r, nil
}

// debugSrcloc is Rust's {:?} of a Srcloc.
func debugSrcloc(l Srcloc) string {
	until := "None"
	if l.Until != nil {
		until = fmt.Sprintf("Some(Until { line: %d, col: %d })", l.Until.Line, l.Until.Col)
	}
	return fmt.Sprintf("Srcloc { file: %s, line: %d, col: %d, until: %s }", rustDebugString(l.File), l.Line, l.Col, until)
}

func rustDebugBytes(b []byte) string {
	parts := make([]string, len(b))
	for i, c := range b {
		parts[i] = fmt.Sprint(c)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// rustDebugString is Rust's {:?} of a string.
func rustDebugString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\0`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// debugSexp is Rust's {:?} of an SExp.
func debugSexp(s *SExp) string {
	switch s.Kind {
	case Nil:
		return "Nil(" + debugSrcloc(s.Loc) + ")"
	case Cons:
		return "Cons(" + debugSrcloc(s.Loc) + ", " + debugSexp(s.First) + ", " + debugSexp(s.Rest) + ")"
	case Integer:
		return "Integer(" + debugSrcloc(s.Loc) + ", " + s.Int.String() + ")"
	case QuotedString:
		return fmt.Sprintf("QuotedString(%s, %d, %s)", debugSrcloc(s.Loc), s.Quote, rustDebugBytes(s.Bytes))
	}
	return "Atom(" + debugSrcloc(s.Loc) + ", " + rustDebugBytes(s.Bytes) + ")"
}
