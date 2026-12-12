package modern

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	macroTimeLimit = 1000000
	constEvalLimit = 1000000
)

// DefunCall is a generated function: the environment it expects and its
// code.
type DefunCall struct {
	RequiredEnv *SExp
	Code        *SExp
}

// InlineFunction is a defun-inline being expanded at its call sites.
type InlineFunction struct {
	Name []byte
	Args *SExp
	Body *BodyForm
}

type compiledCode struct {
	loc  Srcloc
	code *SExp
}

// PrimaryCodegen is clvm_tools_rs's code generator state. It is treated as
// a value: every change is made to a copy.
type PrimaryCodegen struct {
	prims           map[string]*SExp
	constants       map[string]*SExp
	tabledConstants map[string]*SExp
	macros          map[string]*SExp
	inlines         map[string]*InlineFunction
	defuns          map[string]*DefunCall
	parentfns       stringSet
	env             *SExp
	toProcess       []*HelperForm
	originalHelpers []*HelperForm
	finalExpr       *BodyForm
	finalEnv        *SExp
	finalCode       *compiledCode
	functionSymbols map[string]string
	leftEnv         bool
	modulePhase     *ModulePhase
}

func copyMap[K comparable, V any](m map[K]V) map[K]V {
	r := make(map[K]V, len(m))
	for k, v := range m {
		r[k] = v
	}
	return r
}

func (c *PrimaryCodegen) copy() *PrimaryCodegen {
	n := *c
	n.constants = copyMap(c.constants)
	n.tabledConstants = copyMap(c.tabledConstants)
	n.macros = copyMap(c.macros)
	n.inlines = copyMap(c.inlines)
	n.defuns = copyMap(c.defuns)
	n.parentfns = copyMap(c.parentfns)
	n.functionSymbols = copyMap(c.functionSymbols)
	n.toProcess = append([]*HelperForm(nil), c.toProcess...)
	n.originalHelpers = append([]*HelperForm(nil), c.originalHelpers...)
	return &n
}

func (c *PrimaryCodegen) addConstant(name []byte, v *SExp) *PrimaryCodegen {
	n := c.copy()
	n.constants[string(name)] = v
	return n
}

func (c *PrimaryCodegen) addTabledConstant(name []byte, v *SExp) *PrimaryCodegen {
	n := c.copy()
	n.tabledConstants[string(name)] = v
	return n
}

func (c *PrimaryCodegen) addMacro(name []byte, v *SExp) *PrimaryCodegen {
	n := c.copy()
	n.macros[string(name)] = v
	return n
}

func (c *PrimaryCodegen) addInline(name []byte, v *InlineFunction) *PrimaryCodegen {
	n := c.copy()
	n.inlines[string(name)] = v
	return n
}

func (c *PrimaryCodegen) addDefun(name []byte, args *SExp, v *DefunCall, leftEnv bool) *PrimaryCodegen {
	n := c.copy()
	n.defuns[string(name)] = v
	hash := hex.EncodeToString(sha256tree(v.Code))
	sname := decodeString(name)
	if prev, ok := n.functionSymbols[hash]; ok && prev != sname {
		n.functionSymbols[hash+"_ambiguous"] = "1"
	}
	n.functionSymbols[hash] = sname
	if leftEnv {
		n.functionSymbols[hash+"_left_env"] = "1"
	}
	n.functionSymbols[hash+"_arguments"] = args.String()
	return n
}

func emptyCompiler(prims map[string]*SExp, l Srcloc) *PrimaryCodegen {
	return &PrimaryCodegen{
		prims:           prims,
		constants:       map[string]*SExp{},
		tabledConstants: map[string]*SExp{},
		macros:          map[string]*SExp{},
		inlines:         map[string]*InlineFunction{},
		defuns:          map[string]*DefunCall{},
		parentfns:       stringSet{},
		env:             NewCons(l, NewNil(l), NewNil(l)),
		finalExpr:       quotedForm(NewNil(l)),
		finalEnv:        NewNil(l),
		functionSymbols: map[string]string{},
		leftEnv:         true,
	}
}

type nameLookupType uint8

const (
	referenceAsVariable nameLookupType = iota
	simpleEnvReference
	onlyVariableBinding
)

func consBodyform(loc Srcloc, left, right *BodyForm) *BodyForm {
	return callForm(loc, []*BodyForm{valueForm(NewAtomString(loc, "c")), left, right}, nil)
}

func emptyLeftEnv(env *SExp) (*SExp, bool) {
	if env.Kind == Cons && !truthy(env.First) {
		return env.Rest, true
	}
	return nil, false
}

func enableNilEnvModeForStepping23OrGreater(opts *Opts, cg *PrimaryCodegen) {
	if opts.Dialect.Stepping >= 23 && opts.Optimize {
		if whole, ok := emptyLeftEnv(cg.env); ok {
			cg.leftEnv = false
			cg.env = whole
		}
	}
}

// createLetEnvExpression builds the environment an inline context would
// have had as a function.
func createLetEnvExpression(args *SExp) *BodyForm {
	if args.Kind == Cons {
		return consBodyform(args.Loc, createLetEnvExpression(args.First), createLetEnvExpression(args.Rest))
	}
	return valueForm(args)
}

func helperAtom(h *HelperForm) *SExp { return NewAtom(h.Loc(), h.Name()) }

func buildTree(l Srcloc, s, e int, helpers []*HelperForm) *SExp {
	if e-s == 1 {
		return helperAtom(helpers[s])
	}
	mid := (e + s) / 2
	return NewCons(l, buildTree(l, s, mid, helpers), buildTree(l, mid, e, helpers))
}

func computeCodeShape(l Srcloc, helpers []*HelperForm) *SExp {
	switch len(helpers) {
	case 0:
		return NewNil(l)
	case 1:
		return NewAtom(l, helpers[0].Name())
	}
	return buildTree(l, 0, len(helpers), helpers)
}

// computeEnvShape is compute_env_shape: the program's environment, which
// in a module's phases places the common environment.
func computeEnvShape(phase *ModulePhase, l Srcloc, args *SExp, helpers []*HelperForm) (*SExp, error) {
	switch {
	case phase.is(phaseStandalone):
		common := collectEnvNames(phase.Env)
		var extra []*SExp
		for _, h := range helpers {
			atom := NewAtom(h.Loc(), h.Name())
			found := false
			for _, c := range common {
				if c.EqualTo(atom) {
					found = true
					break
				}
			}
			if !found {
				extra = append(extra, atom)
			}
		}
		extraTree := makeEnvTree(phase.Env.Loc, extra, 0, len(extra))
		if phase.EmptyCommonPhase {
			return NewCons(l, extraTree, args), nil
		}
		// The standalone export sees the common phase's environment as
		// old_env and its own definitions beside it.
		if phase.Env.Kind == Cons && phase.Env.First.Kind == Cons {
			el := phase.Env.Loc
			return NewCons(el, NewCons(el, phase.Env.First.First, extraTree), args), nil
		}
		return nil, errAt(l, fmt.Sprintf("standalone phase doesn't have a comprehensible env shape %s", phase.Env))
	case phase.is(phaseCommon) && phase.HasEnv:
		return NewCons(l, NewCons(l, computeCodeShape(l, helpers), NewNil(l)), args), nil
	case phase.is(phaseCommonConstant):
		return phase.Env, nil
	}
	return NewCons(l, computeCodeShape(l, helpers), args), nil
}

// collectEnvNames is collect_env_names: the atoms in env, right to left.
func collectEnvNames(env *SExp) []*SExp {
	var result []*SExp
	stack := []*SExp{env}
	for len(stack) > 0 {
		e := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch e.Kind {
		case Cons:
			stack = append(stack, e.First, e.Rest)
		case Atom:
			result = append(result, e)
		}
	}
	return result
}

func makeEnvTree(loc Srcloc, env []*SExp, start, end int) *SExp {
	switch {
	case start+1 > end:
		return NewNil(loc)
	case start+1 == end:
		return env[start]
	}
	mid := (start + end) / 2
	return NewCons(loc, makeEnvTree(loc, env, start, mid), makeEnvTree(loc, env, mid, end))
}

var (
	bigOne = big.NewInt(1)
	bigTwo = big.NewInt(2)
)

func createNameLookupInner(l Srcloc, name []byte, find *SExp) (*big.Int, error) {
	switch find.Kind {
	case Atom, Integer:
		a := find.Bytes
		if find.Kind == Integer {
			a = u8FromNumber(find.Int)
		}
		if string(a) == string(name) {
			return big.NewInt(1), nil
		}
		return nil, errAt(find.Loc, fmt.Sprintf("%s not found (via %s)", decodeString(name), decodeString(a)))
	case Cons:
		if capture, sub, ok := isAtCapture(find.First, find.Rest); ok {
			if string(capture) == string(name) {
				return big.NewInt(1), nil
			}
			return createNameLookupInner(find.Loc, name, sub)
		}
		if v, err := createNameLookupInner(find.Loc, name, find.First); err == nil {
			return v.Mul(v, bigTwo), nil
		}
		v, err := createNameLookupInner(find.Loc, name, find.Rest)
		if err != nil {
			return nil, err
		}
		v.Mul(v, bigTwo)
		return v.Add(v, bigOne), nil
	}
	return nil, errAt(l, fmt.Sprintf("operator or function atom %s not found", decodeString(name)))
}

type envDefinitionStatus uint8

const (
	notDefined envDefinitionStatus = iota
	isDefun
	isConstant
)

func isDefunOrConstantInCodegen(cg *PrimaryCodegen, name []byte) envDefinitionStatus {
	for _, h := range cg.originalHelpers {
		if string(h.Name()) == string(name) {
			if h.Kind == HelperDefun && !h.Inline {
				return isDefun
			} else if h.Kind == HelperDefconstant {
				return isConstant
			}
		}
	}
	return notDefined
}

func makeList(loc Srcloc, elements []*SExp) *SExp {
	r := NewNil(loc)
	for i := len(elements) - 1; i >= 0; i-- {
		r = primcons(loc, elements[i], r)
	}
	return r
}

func lambdaForDefun(cg *PrimaryCodegen, loc Srcloc, name []byte, lookup *SExp) *SExp {
	one := NewAtom(loc, []byte{1})
	two := NewAtom(loc, []byte{2})
	cons := NewAtom(loc, []byte{4})
	envExpr := two
	if p := cg.modulePhase; p.is(phaseStandalone) {
		// a function of the common environment gets () where path 6 was
		if _, err := createNameLookupInner(loc, name, p.Env); err == nil {
			envExpr = primcons(loc, cons, NewNil(loc))
		}
	}
	return makeList(loc, []*SExp{
		primquote(loc, two),
		primcons(loc, primquote(loc, one), lookup),
		makeList(loc, []*SExp{
			primquote(loc, cons),
			primcons(loc, primquote(loc, one), envExpr),
			primquote(loc, one),
		}),
	})
}

var u64Mask = new(big.Int).SetUint64(0xffffffffffffffff)

func earlySteppingTruncateToU64(opts *Opts, n *big.Int) *big.Int {
	if opts.Dialect.Stepping != 0 && opts.Dialect.Stepping < 26 {
		return new(big.Int).And(n, u64Mask)
	}
	return n
}

func createNameLookup(cg *PrimaryCodegen, opts *Opts, l Srcloc, name []byte, kind nameLookupType) (*SExp, error) {
	if c, ok := cg.constants[string(name)]; ok {
		return c, nil
	}
	i, err := createNameLookupInner(l, name, cg.env)
	if err != nil {
		return nil, err
	}
	status := isDefunOrConstantInCodegen(cg, name)
	find := NewInteger(l, earlySteppingTruncateToU64(opts, i))
	if kind == referenceAsVariable && status == isDefun {
		return lambdaForDefun(cg, l, name, find), nil
	} else if kind == onlyVariableBinding && status != notDefined {
		return nil, errAt(l, "Taking direct environment reference in main environment isn't allowed for now")
	}
	return find, nil
}

func getPrim(loc Srcloc, prims map[string]*SExp, name []byte) (*SExp, bool) {
	if p, ok := prims[string(name)]; ok {
		return p, true
	}
	mine := NewAtom(loc, name)
	for _, v := range prims {
		if v.EqualTo(mine) {
			return mine, true
		}
	}
	return nil, false
}

func atomIsEnvRef(a *SExp) bool {
	return a.Kind == Atom && (string(a.Bytes) == "@" || string(a.Bytes) == "@*env*")
}

func callHeadIsAtom(bf *BodyForm) bool { return bf.Kind == BodyValue && atomIsEnvRef(bf.Sexp) }

type callableKind uint8

const (
	callMacro callableKind = iota
	callDefun
	callInline
	callPrim
	runCompiler
	envPath
)

type callable struct {
	kind   callableKind
	loc    Srcloc
	sexp   *SExp
	inline *InlineFunction
}

func getCallable(opts *Opts, cg *PrimaryCodegen, l Srcloc, atom *SExp) (callable, error) {
	switch atom.Kind {
	case Atom:
		l, name := atom.Loc, atom.Bytes
		if m, ok := cg.macros[string(name)]; ok {
			return callable{kind: callMacro, loc: l, sexp: m}, nil
		}
		if in, ok := cg.inlines[string(name)]; ok {
			return callable{kind: callInline, loc: l, inline: in}, nil
		}
		if d, err := createNameLookup(cg, opts, l, name, simpleEnvReference); err == nil {
			return callable{kind: callDefun, loc: l, sexp: d}, nil
		}
		if p, ok := getPrim(l, cg.prims, name); ok {
			return callable{kind: callPrim, loc: l, sexp: p}, nil
		}
		if string(name) == "com" {
			return callable{kind: runCompiler}, nil
		}
		if atomIsEnvRef(atom) {
			return callable{kind: envPath}, nil
		}
		return callable{}, errAt(l, fmt.Sprintf("no such callable '%s'", decodeString(name)))
	case Integer:
		return callable{kind: callPrim, loc: l, sexp: NewInteger(l, atom.Int)}, nil
	}
	return callable{}, errAt(atom.Loc, fmt.Sprintf("can't call object %s", atom))
}

func processMacroCall(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, l Srcloc, args []*BodyForm, code *SExp) (compiledCode, error) {
	converted := make([]*SExp, len(args))
	for i, a := range args {
		converted[i] = a.ToSexp()
	}
	argsToMacro := listToCons(l, converted)
	swapTable := map[string]*SExp{}
	buildSwapTable(swapTable, argsToMacro)
	v, err := runSexpLimit(opts.primMap, nil, code, argsToMacro, macroTimeLimit)
	if err != nil {
		var rf *RunFailure
		if errors.As(err, &rf) {
			if rf.Exn != nil {
				return compiledCode{}, errAt(l, fmt.Sprintf("macro aborted at %s with %s", rf.Loc, rf.Exn))
			}
			return compiledCode{}, errAt(l, fmt.Sprintf("error executing macro: %s %s", rf.Loc, rf.Msg))
		}
		return compiledCode{}, err
	}
	relabeled := relabel(swapTable, v)
	sourced := restoreMacroLocationsTyped(argsToMacro, v, relabeled, l)
	body, err := compileBodyform(opts, sourced)
	if err != nil {
		return compiledCode{}, err
	}
	return generateExprCode(ctx, opts, cg, body)
}

func generateArgsCode(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, loc Srcloc, args []*BodyForm, tail *BodyForm, withPrimcons bool) (*SExp, error) {
	if len(args) == 0 && tail == nil {
		return NewNil(loc), nil
	}
	compiled := NewNil(loc)
	if tail != nil {
		c, err := generateExprCode(ctx, opts, cg, tail)
		if err != nil {
			return nil, err
		}
		compiled = c.code
	}
	for i := len(args) - 1; i >= 0; i-- {
		c, err := generateExprCode(ctx, opts, cg, args[i])
		if err != nil {
			return nil, err
		}
		g := c.code
		if withPrimcons {
			compiled = primcons(g.Loc, g, compiled)
		} else {
			compiled = NewCons(g.Loc, g, compiled)
		}
	}
	return compiled, nil
}

func processDefunCall(l Srcloc, args, lookup *SExp) compiledCode {
	env := primcons(l, NewInt(l, 2), args)
	return compiledCode{l, primapply(l, lookup, env)}
}

func getCallName(l Srcloc, body *BodyForm) (*SExp, error) {
	if body.Kind == BodyValue {
		switch body.Sexp.Kind {
		case Atom:
			return NewAtom(body.Sexp.Loc, body.Sexp.Bytes), nil
		case Integer:
			return NewInteger(body.Sexp.Loc, body.Sexp.Int), nil
		}
	}
	return nil, errAt(l, fmt.Sprintf("not yet callable %s", body.ToSexp()))
}

func computeParentOfPath(path0, steps0 *big.Int) *big.Int {
	path := new(big.Int).Set(path0)
	steps := new(big.Int).Set(steps0)
	bit := big.NewInt(1)
	for bit.Cmp(path) <= 0 {
		bit.Lsh(bit, 1)
	}
	for steps.Sign() > 0 {
		steps.Sub(steps, bigOne)
		bit.Quo(bit, bigTwo)
		if new(big.Int).And(path, bit).Sign() != 0 {
			path.Xor(path, bit)
		}
		path.Or(path, new(big.Int).Quo(bit, bigTwo))
	}
	if path.Sign() == 0 {
		return big.NewInt(1)
	}
	return path
}

func produceArgumentCheck(cg *PrimaryCodegen, opts *Opts, loc Srcloc, a []byte, steps *big.Int) (compiledCode, error) {
	x, err := createNameLookup(cg, opts, loc, a, onlyVariableBinding)
	if err != nil {
		return compiledCode{}, err
	}
	if x.Kind == Integer {
		return compiledCode{loc, NewInteger(x.Loc, computeParentOfPath(x.Int, steps))}, nil
	}
	return compiledCode{}, errAt(loc, fmt.Sprintf("Disallowed lookup of non-argument binding in @ query %s", NewAtom(loc, a)))
}

func intOfValueOrQuoted(bf *BodyForm) (*SExp, bool) {
	if (bf.Kind == BodyValue || bf.Kind == BodyQuoted) && bf.Sexp.Kind == Integer {
		return bf.Sexp, true
	}
	return nil, false
}

func isPath(bf *BodyForm) (*big.Int, bool) {
	if i, ok := intOfValueOrQuoted(bf); ok {
		return i.Int, true
	}
	if bf.Kind == BodyCall {
		if len(bf.Args) != 2 || !callHeadIsAtom(bf.Args[0]) {
			return nil, false
		}
		if i, ok := intOfValueOrQuoted(bf.Args[1]); ok {
			return i.Int, true
		}
	}
	return nil, false
}

func composePaths(path0, path1In *big.Int) *big.Int {
	path1 := new(big.Int).Set(path1In)
	mask := big.NewInt(1)
	temp := new(big.Int).Set(path0)
	for temp.Cmp(bigOne) > 0 {
		path1.Lsh(path1, 1)
		mask.Lsh(mask, 1)
		temp.Rsh(temp, 1)
	}
	mask.Sub(mask, bigOne)
	return path1.Or(path1, new(big.Int).And(path0, mask))
}

func isAppliedPath(args []*BodyForm) (*big.Int, bool) {
	if len(args) != 3 || !isApplyAtom(args[0].ToSexp()) {
		return nil, false
	}
	p, ok1 := isPath(args[1])
	q, ok2 := isPath(args[2])
	if ok1 && ok2 {
		return composePaths(q, p), true
	}
	return nil, false
}

func compileCall(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, loc Srcloc, args []*BodyForm, tail *BodyForm) (compiledCode, error) {
	weird := func() error {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = a.ToSexp().String()
		}
		return errAt(loc, "wierdly formed compile request: "+strings.Join(parts, ";"))
	}
	head := args[0]
	if head.Kind != BodyValue {
		return compiledCode{}, weird()
	}
	var al Srcloc
	var an []byte
	switch head.Sexp.Kind {
	case Integer:
		al, an = head.Sexp.Loc, u8FromNumber(head.Sexp.Int)
	case QuotedString, Atom:
		al, an = head.Sexp.Loc, head.Sexp.Bytes
	default:
		return compiledCode{}, weird()
	}
	tl := args[1:]
	ct, err := getCallable(opts, cg, loc, NewAtom(al, an))
	if err != nil {
		return compiledCode{}, err
	}
	l := ct.loc
	switch ct.kind {
	case callMacro:
		return processMacroCall(ctx, opts, cg, l, tl, ct.sexp)
	case callInline:
		return replaceInInline(ctx, opts, cg, l, ct.inline, l, tl, tail)
	case callDefun:
		a, err := generateArgsCode(ctx, opts, cg, l, tl, tail, true)
		if err != nil {
			return compiledCode{}, err
		}
		return processDefunCall(l, a, ct.sexp), nil
	case callPrim:
		a, err := generateArgsCode(ctx, opts, cg, l, tl, nil, false)
		if err != nil {
			return compiledCode{}, err
		}
		return compiledCode{l, NewCons(l, ct.sexp, a)}, nil
	case envPath:
		switch len(tl) {
		case 1:
			if i, ok := intOfValueOrQuoted(tl[0]); ok {
				return compiledCode{i.Loc, NewInteger(i.Loc, i.Int)}, nil
			}
			return compiledCode{}, errAt(al, "one argument @ form only accepts integers at present")
		case 2:
			if i, ok := intOfValueOrQuoted(tl[1]); ok {
				if tl[0].Kind == BodyValue && tl[0].Sexp.Kind == Atom {
					return produceArgumentCheck(cg, opts, loc, tl[0].Sexp.Bytes, i.Int)
				}
				if tl[0].Kind == BodyCall {
					cl := tl[0].CallLoc
					if p, ok := isAppliedPath(tl[0].Args); ok {
						return compiledCode{cl, NewInteger(cl, computeParentOfPath(p, i.Int))}, nil
					}
					return compiledCode{}, errAt(al, fmt.Sprintf("application (@ %s %s) resembles an environment parent reference, but it isn't a simple env reference.", tl[0].ToSexp(), tl[1].ToSexp()))
				}
			}
			return compiledCode{}, errAt(al, fmt.Sprintf("@ form with two arguments requires argument and integer, got (@ %s %s)", tl[0].ToSexp(), tl[1].ToSexp()))
		}
		return compiledCode{}, errAt(al, "@ form accepts a one argument form, (@ <constant-path>) or (@ <binding> <nth-parent>)")
	case runCompiler:
		if len(args) < 2 {
			return compiledCode{}, weird()
		}
		updated := opts.withStdenv(false).withInDefun(true).withFrontendOpt(false).withStartEnv(cg.env).withCodeGenerator(cg.copy())
		useBody := NewCons(loc, NewAtomString(loc, "mod"),
			NewCons(loc, NewNil(loc), NewCons(args[1].Loc(), args[1].ToSexp(), NewNil(loc))))
		code, err := compileProgram(ctx.throwaway(), updated, useBody)
		if err != nil {
			return compiledCode{}, err
		}
		return compiledCode{loc, primquote(loc, code)}, nil
	}
	return compiledCode{}, weird()
}

func doModCodegen(ctx *compileContext, opts *Opts, program *CompileForm) (compiledCode, error) {
	withoutEnv := opts.withStartEnv(nil).withInDefun(false)
	code, err := codegen(ctx.throwaway(), withoutEnv, program)
	if err != nil {
		return compiledCode{}, err
	}
	return compiledCode{program.Loc, NewCons(program.Loc, NewAtom(program.Loc, []byte{1}), code)}, nil
}

func isConsBF(bf *BodyForm) bool {
	if bf.Kind == BodyValue {
		if a := bf.Sexp.Atomize(); a.Kind == Atom {
			return string(a.Bytes) == "\x04" || string(a.Bytes) == "r"
		}
	}
	return false
}

func isAtEnv(bf *BodyForm) bool {
	if bf.Kind == BodyValue {
		if a := bf.Sexp.Atomize(); a.Kind == Atom {
			return string(a.Bytes) == "@*env*"
		}
	}
	return false
}

func addressesUserEnv(call []*BodyForm) bool {
	return len(call) == 2 && isConsBF(call[0]) && isAtEnv(call[1])
}

func generateExprCode(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, expr *BodyForm) (compiledCode, error) {
	switch expr.Kind {
	case BodyLet:
		if expr.LetKind == LetParallel {
			// the let has been desugared into a defun and this call
			return generateExprCode(ctx, opts, cg, expr.Let.Body)
		}
	case BodyQuoted:
		l := expr.Sexp.Loc
		return compiledCode{l, primquote(l, expr.Sexp)}, nil
	case BodyValue:
		v := expr.Sexp
		l := v.Loc
		switch v.Kind {
		case Atom:
			if atomIsEnvRef(v) {
				return compiledCode{l, NewInt(l, 1)}, nil
			}
			if len(v.Bytes) == 0 {
				return generateExprCode(ctx, opts, cg, valueForm(NewNil(l)))
			}
			if f, err := createNameLookup(cg, opts, l, v.Bytes, referenceAsVariable); err == nil {
				return compiledCode{l, f}, nil
			}
			if opts.Dialect.Strict && printable(v.Bytes, false) {
				return compiledCode{}, errAt(l, fmt.Sprintf("Unbound use of %s as a variable name", decodeString(v.Bytes)))
			}
			return generateExprCode(ctx, opts, cg, quotedForm(NewAtom(l, v.Bytes)))
		case Integer:
			if opts.Dialect.Strict {
				return generateExprCode(ctx, opts, cg, quotedForm(NewInteger(l, v.Int)))
			}
			return generateExprCode(ctx, opts, cg, valueForm(NewAtom(l, u8FromNumber(v.Int))))
		}
		return compiledCode{l, primquote(l, v)}, nil
	case BodyCall:
		if !cg.leftEnv && addressesUserEnv(expr.Args) {
			return generateExprCode(ctx, opts, cg, expr.Args[1])
		}
		if len(expr.Args) == 0 {
			return compiledCode{}, errAt(expr.CallLoc, "created a call with no forms")
		}
		return compileCall(ctx, opts, cg, expr.CallLoc, expr.Args, expr.Tail)
	case BodyMod:
		return doModCodegen(ctx, opts, expr.Mod)
	}
	return compiledCode{}, errAt(expr.Loc(), fmt.Sprintf("don't know how to compile %s", expr.ToSexp()))
}

func combineDefunEnv(old, newArgs *SExp) *SExp {
	if old.Kind == Cons {
		return NewCons(old.Loc, old.First, newArgs)
	}
	return old
}

func failIfPresent[T any](loc Srcloc, m map[string]T, name []byte) error {
	if _, ok := m[string(name)]; ok {
		return errAt(loc, fmt.Sprintf("Cannot redefine %s", NewAtom(loc, name)))
	}
	return nil
}

func codegenHelper(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, h *HelperForm, allowRedef bool) (*PrimaryCodegen, error) {
	if h.Kind != HelperDefun {
		return cg, nil
	}
	d := h.Defun
	if h.Inline {
		return cg.addInline(d.Name, &InlineFunction{Name: d.Name, Args: d.Args, Body: d.Body}), nil
	}
	var phase *ModulePhase
	if cg.modulePhase != nil {
		phase = &ModulePhase{Kind: phaseCommonConstant, Env: cg.env}
	}
	updated := opts.withCodeGenerator(cg.copy()).withInDefun(true).withModulePhase(phase).withStdenv(false).withFrontendOpt(false).
		withStartEnv(combineDefunEnv(cg.env, d.Args))
	opt, err := ctx.optimizer.defunBodyOptimization(opts, cg, d)
	if err != nil {
		return nil, err
	}
	toCompile := NewCons(d.Loc, NewAtomString(d.Loc, "mod"),
		NewCons(d.Loc, d.Args, NewCons(d.Loc, opt.ToSexp(), NewNil(d.Loc))))
	code, err := compileProgram(ctx.throwaway(), updated, toCompile)
	if err != nil {
		return nil, err
	}
	code, err = ctx.optimizer.afterCodegenFunctionOptimize(opts, h, code)
	if err != nil {
		return nil, err
	}
	if !allowRedef {
		if err := failIfPresent(d.Loc, cg.inlines, d.Name); err != nil {
			return nil, err
		}
		if err := failIfPresent(d.Loc, cg.defuns, d.Name); err != nil {
			return nil, err
		}
	}
	return cg.addDefun(d.Name, d.OrigArgs, &DefunCall{RequiredEnv: d.Args, Code: code}, true), nil
}

func isDefunOrTabledConstant(h *HelperForm) bool {
	switch h.Kind {
	case HelperDefun:
		return !h.Inline
	case HelperDefconstant:
		return h.Const.Tabled
	}
	return false
}

// shouldInlineLet is should_inline_let: a let is inlined if it asks to
// be, or by default outside a module's phases.
func shouldInlineLet(opts *Opts, hint LetFormInlineHint) bool {
	return hint == HintInline || opts.modulePhase == nil && hint == HintNone
}

func generateLetDefun(opts *Opts, l Srcloc, kwl *Srcloc, name []byte, args *SExp, hint LetFormInlineHint, bindings []*Binding, body *BodyForm) *HelperForm {
	newArgs := make([]*SExp, len(bindings))
	for i, b := range bindings {
		if b.Pattern.Complex != nil {
			newArgs[i] = b.Pattern.Complex
		} else {
			newArgs[i] = NewAtom(l, b.Pattern.Name)
		}
	}
	inner := NewCons(l, args, listToCons(l, newArgs))
	return defunHelper(shouldInlineLet(opts, hint), &DefunData{
		Loc: l, NL: l, KW: kwl, Name: name, OrigArgs: inner, Args: inner, Body: body,
		Synthetic: NoInlinePreference,
	})
}

func hoistAssignForm(d *LetData) (*BodyForm, error) {
	sorted, err := toposortAssignBindings(d.Loc, d.Bindings)
	if err != nil {
		return nil, err
	}
	current := stringSet{}
	var bindingLists [][]*Binding
	var thisRound []*Binding
	newProvides := stringSet{}
	for _, spec := range sorted {
		hasNew := false
		for n := range spec.needs {
			if !current[n] {
				hasNew = true
				break
			}
		}
		if hasNew {
			bindingLists = append(bindingLists, thisRound)
			thisRound = nil
			for p := range newProvides {
				current[p] = true
			}
			newProvides = stringSet{}
		}
		for p := range spec.has {
			newProvides[p] = true
		}
		thisRound = append(thisRound, d.Bindings[spec.index])
	}
	if len(thisRound) > 0 {
		bindingLists = append(bindingLists, thisRound)
	}
	if len(bindingLists) == 0 {
		// clvm_tools_rs indexes the empty list and panics
		return nil, errAt(d.Loc, "assign form has no bindings")
	}
	for i, j := 0, len(bindingLists)-1; i < j; i, j = i+1, j-1 {
		bindingLists[i], bindingLists[j] = bindingLists[j], bindingLists[i]
	}
	nd := *d
	nd.Bindings = bindingLists[0]
	out := letForm(LetParallel, &nd)
	for _, bl := range bindingLists[1:] {
		nd := *d
		nd.Bindings = bl
		nd.Body = out
		out = letForm(LetParallel, &nd)
	}
	return out, nil
}

// hoistBodyLetBinding turns let forms and lambdas in body into helper
// functions and calls of them. outer is the inline context's arguments, or
// nil.
func hoistBodyLetBinding(opts *Opts, outer, args *SExp, body *BodyForm) ([]*HelperForm, *BodyForm, error) {
	switch body.Kind {
	case BodyLet:
		d := body.Let
		switch body.LetKind {
		case LetSequential:
			if len(d.Bindings) == 0 {
				return nil, d.Body, nil
			}
			sub := d.Body
			if len(d.Bindings) > 1 {
				nd := *d
				nd.Bindings = d.Bindings[1:]
				sub = letForm(LetSequential, &nd)
			}
			nd := *d
			nd.Bindings = []*Binding{d.Bindings[0]}
			nd.Body = sub
			return hoistBodyLetBinding(opts, outer, args, letForm(LetParallel, &nd))
		case LetParallel:
			var out []*HelperForm
			name := gensym([]byte("letbinding"))
			revised := make([]*Binding, len(d.Bindings))
			for i, b := range d.Bindings {
				hs, nb, err := hoistBodyLetBinding(opts, outer, args, b.Body)
				if err != nil {
					return nil, nil, err
				}
				out = append(out, hs...)
				revised[i] = &Binding{Loc: b.Loc, NL: b.NL, Pattern: b.Pattern, Body: nb}
			}
			out = append(out, generateLetDefun(opts, d.Loc, nil, name, args, d.InlineHint, revised, d.Body))
			var passEnv *BodyForm
			if outer != nil {
				passEnv = createLetEnvExpression(outer)
			} else {
				passEnv = callForm(d.Loc, []*BodyForm{
					valueForm(NewAtomString(d.Loc, "r")),
					valueForm(NewAtomString(d.Loc, "@*env*")),
				}, nil)
			}
			callArgs := []*BodyForm{valueForm(NewAtom(d.Loc, name)), passEnv}
			for _, b := range revised {
				callArgs = append(callArgs, b.Body)
			}
			return out, callForm(d.Loc, callArgs, nil), nil
		case LetAssign:
			h, err := hoistAssignForm(d)
			if err != nil {
				return nil, nil, err
			}
			return hoistBodyLetBinding(opts, outer, args, h)
		}
	case BodyCall:
		if len(body.Args) == 0 {
			return nil, body, nil
		}
		var out []*HelperForm
		list := []*BodyForm{body.Args[0]}
		for _, a := range body.Args[1:] {
			hs, na, err := hoistBodyLetBinding(opts, outer, args, a)
			if err != nil {
				return nil, nil, err
			}
			list = append(list, na)
			out = append(out, hs...)
		}
		var tail *BodyForm
		if body.Tail != nil {
			hs, nt, err := hoistBodyLetBinding(opts, outer, args, body.Tail)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, hs...)
			tail = nt
		}
		return out, callForm(body.CallLoc, list, tail), nil
	case BodyLambda:
		ld := body.Lambda
		fargs := NewCons(ld.Loc, ld.CaptureArgs, ld.Args)
		name := gensym([]byte("lambda"))
		hs, nb, err := hoistBodyLetBinding(opts, fargs, fargs, ld.Body)
		if err != nil {
			return nil, nil, err
		}
		expr := lambdaCodegen(name, ld)
		hs = append(hs, defunHelper(false, &DefunData{
			Loc: ld.Loc, Name: name, KW: ld.KW, NL: ld.Args.Loc, OrigArgs: fargs, Args: fargs,
			Body: nb, Synthetic: WantNonInline,
		}))
		return hs, expr, nil
	}
	return nil, body, nil
}

func processHelperLetBindings(opts *Opts, helpers []*HelperForm) ([]*HelperForm, error) {
	result := append([]*HelperForm(nil), helpers...)
	for i := 0; i < len(result); {
		h := result[i]
		if h.Kind != HelperDefun {
			i++
			continue
		}
		var context *SExp
		if h.Inline {
			context = h.Defun.Args
		}
		hoisted, body, err := hoistBodyLetBinding(opts, context, h.Defun.Args, h.Defun.Body)
		if err != nil {
			return nil, err
		}
		nd := *h.Defun
		nd.Body = body
		result[i] = defunHelper(h.Inline, &nd)
		i++
		rest := append(append([]*HelperForm(nil), hoisted...), result[i:]...)
		result = append(result[:i], rest...)
	}
	return result, nil
}

func generateSimpleConstantBody(ctx *compileContext, cg *PrimaryCodegen, opts *Opts, defc *DefconstData) (*PrimaryCodegen, error) {
	dl := defc.Loc
	expand := NewCons(dl, NewAtomString(dl, "mod"),
		NewCons(dl, NewNil(dl), NewCons(dl, primquote(dl, defc.Body.ToSexp()), NewNil(dl))))
	noPhase := cg.copy()
	noPhase.modulePhase = nil
	code, err := compileProgram(ctx.throwaway(), opts.withCodeGenerator(noPhase).withModulePhase(nil), expand)
	if err != nil {
		return nil, err
	}
	res, err := runSexpLimit(opts.primMap, nil, code, NewNil(dl), constEvalLimit)
	if err != nil {
		return nil, errAt(dl, "Error evaluating constant: "+err.Error())
	}
	if !cg.modulePhase.is(phaseCommon) {
		if err := failIfPresent(dl, cg.constants, defc.Name); err != nil {
			return nil, err
		}
	}
	if defc.Tabled {
		return cg.addTabledConstant(defc.Name, res), nil
	}
	return cg.addConstant(defc.Name, primquote(dl, res)), nil
}

func generateComplexConstantBody(ctx *compileContext, cg *PrimaryCodegen, opts *Opts, program *CompileForm, h *HelperForm, defc *DefconstData) (*PrimaryCodegen, error) {
	if cg.modulePhase.is(phaseCommon) {
		phase := &ModulePhase{Kind: phaseCommonConstant, Env: cg.env}
		c := cg.copy()
		c.modulePhase = phase
		return generateModuleConstantBody(ctx, c, opts.withModulePhase(phase), program, h, defc)
	}
	name := string(defc.Name)
	for _, active := range opts.evaluatingConsts {
		if active == name {
			return nil, errAt(defc.Loc, fmt.Sprintf("circular constant definition %s", decodeString(defc.Name)))
		}
	}
	ev := newBodyEvaluator(opts.withModulePhase(nil).withEvaluatingConst(name), program.Helpers)
	r, err := ev.shrinkBodyform(ctx, NewNil(defc.Loc), map[string]*BodyForm{}, defc.Body, false, evalStackLimit)
	if err != nil {
		return nil, err
	}
	if r.Kind == BodyQuoted {
		if defc.Tabled {
			return cg.addTabledConstant(defc.Name, r.Sexp), nil
		}
		return cg.addConstant(defc.Name, primquote(defc.Loc, r.Sexp)), nil
	}
	return nil, errAt(defc.Loc, fmt.Sprintf("constant definition didn't reduce to constant value %s, got %s", h.ToSexp(), r.ToSexp()))
}

// generateModuleConstantBody is generate_module_constant_body: it computes
// the constant by compiling and running its expression as a program with
// the module's other helpers.
func generateModuleConstantBody(ctx *compileContext, cg *PrimaryCodegen, opts *Opts, program *CompileForm, h *HelperForm, defc *DefconstData) (*PrimaryCodegen, error) {
	cp := *program
	cp.Helpers = nil
	for _, other := range program.Helpers {
		if string(other.Name()) != string(h.Name()) {
			cp.Helpers = append(cp.Helpers, other)
		}
	}
	cp.Exp = defc.Body
	code, err := compileFromCompileform(ctx.throwaway(), opts.withCodeGenerator(cg.copy()), &cp)
	if err != nil {
		return nil, err
	}
	res, err := runSexpLimit(opts.primMap, nil, code, NewNil(defc.Loc), constEvalLimit)
	if err != nil {
		return nil, errAt(defc.Loc, "Error evaluating constant: "+err.Error())
	}
	if defc.Tabled {
		return cg.addTabledConstant(defc.Name, res), nil
	}
	return cg.addConstant(defc.Name, primquote(defc.Loc, res)), nil
}

func generateHelperBody(ctx *compileContext, cg *PrimaryCodegen, opts *Opts, program *CompileForm, h *HelperForm) (*PrimaryCodegen, error) {
	switch h.Kind {
	case HelperDefconstant:
		switch h.Const.Kind {
		case ConstSimple:
			return generateSimpleConstantBody(ctx, cg, opts, h.Const)
		case ConstComplex:
			return generateComplexConstantBody(ctx, cg, opts, program, h, h.Const)
		}
		return generateModuleConstantBody(ctx, cg, opts, program, h, h.Const)
	case HelperDefmacro:
		m := h.Macro
		program := NewCons(m.Loc, NewAtomString(m.Loc, "mod"), m.Program.ToSexp())
		updated := opts.withCodeGenerator(cg.copy()).withInDefun(false).withStdenv(false).withStartEnv(nil).withModulePhase(nil).withFrontendOpt(false)
		code, err := compileProgram(ctx.throwaway(), updated, program)
		if err != nil {
			return nil, err
		}
		opt, err := ctx.optimizer.macroOptimization(opts, code)
		if err != nil {
			return nil, err
		}
		return cg.addMacro(m.Name, opt), nil
	}
	return cg, nil
}

func startCodegen(ctx *compileContext, opts *Opts, program *CompileForm) (*PrimaryCodegen, error) {
	var cg *PrimaryCodegen
	if opts.codeGenerator == nil {
		cg = emptyCompiler(opts.primMap, program.Loc)
	} else {
		cg = opts.codeGenerator.copy()
	}
	if cg.modulePhase == nil {
		cg = cg.copy()
		cg.modulePhase = opts.modulePhase
	}
	if cg.modulePhase.is(phaseCommon) {
		// Constants are placeholders until the environment's shape is known.
		for _, h := range program.Helpers {
			helper := h
			if h.Kind == HelperDefconstant {
				d := *h.Const
				d.Body = valueForm(NewNil(h.Loc()))
				d.Kind = ConstSimple
				helper = &HelperForm{Kind: HelperDefconstant, Const: &d}
			}
			oldPhase := cg.modulePhase
			noPhase := cg.copy()
			noPhase.modulePhase = nil
			next, err := generateHelperBody(ctx, noPhase, opts.withModulePhase(nil), program, helper)
			if err != nil {
				return nil, err
			}
			cg = next.copy()
			cg.modulePhase = oldPhase
		}
	} else {
		for _, h := range program.Helpers {
			var err error
			if cg, err = generateHelperBody(ctx, cg, opts, program, h); err != nil {
				return nil, err
			}
		}
	}
	var onlyDefuns []*HelperForm
	for _, h := range program.Helpers {
		if isDefunOrTabledConstant(h) {
			onlyDefuns = append(onlyDefuns, h)
		}
	}
	cg = cg.copy()
	if opts.StartEnv != nil {
		cg.env = opts.StartEnv
	} else {
		env, err := computeEnvShape(cg.modulePhase, program.Loc, program.Args, onlyDefuns)
		if err != nil {
			return nil, err
		}
		cg.env = env
	}
	if cg.modulePhase.is(phaseCommon) {
		// with the environment's shape known, generate the constants
		for _, h := range program.Helpers {
			var err error
			if cg, err = generateHelperBody(ctx, cg, opts, program, h); err != nil {
				return nil, err
			}
		}
	}
	cg.toProcess = append([]*HelperForm(nil), program.Helpers...)
	cg.originalHelpers = append(append([]*HelperForm(nil), program.Helpers...), cg.originalHelpers...)
	cg.finalExpr = program.Exp
	return cg, nil
}

func finalCodegen(ctx *compileContext, opts *Opts, cg *PrimaryCodegen) (*PrimaryCodegen, error) {
	optFinal, err := ctx.optimizer.preFinalCodegenOptimize(opts, cg)
	if err != nil {
		return nil, err
	}
	code, err := generateExprCode(ctx, opts, cg, optFinal)
	if err != nil {
		return nil, err
	}
	optimized, err := ctx.optimizer.afterCodegenFunctionOptimize(opts, nil, code.code)
	if err != nil {
		return nil, err
	}
	final := cg.copy()
	final.finalCode = &compiledCode{code.loc, optimized}
	return final, nil
}

func finalizeEnvInner(ctx *compileContext, opts *Opts, c *PrimaryCodegen, env *SExp) (*SExp, error) {
	switch env.Kind {
	case Atom:
		l, v := env.Loc, string(env.Bytes)
		if d, ok := c.defuns[v]; ok {
			return d.Code, nil
		}
		if t, ok := c.tabledConstants[v]; ok {
			return t, nil
		}
		if in, ok := c.inlines[v]; ok {
			argList, argTail := synthesizeArgs(in.Args)
			r, err := replaceInInline(ctx, opts, c, l, in, in.Args.Loc, argList, argTail)
			if err != nil {
				return nil, err
			}
			return r.code, nil
		}
		// parentfns are functions in progress in the parent
		if c.parentfns[v] {
			return NewNil(l), nil
		}
		if p := c.modulePhase; p.is(phaseStandalone) {
			lv := p.LeftEnvValue
			if r := envDataFromCommonEnv(env.Bytes, p.Env, NewCons(lv.Loc, lv, NewNil(lv.Loc))); r != nil {
				return r, nil
			}
		}
		return nil, errAt(l, fmt.Sprintf("A defun was referenced in the defun env but not found %s", decodeString(env.Bytes)))
	case Cons:
		h, err := finalizeEnvInner(ctx, opts, c, env.First)
		if err != nil {
			return nil, err
		}
		r, err := finalizeEnvInner(ctx, opts, c, env.Rest)
		if err != nil {
			return nil, err
		}
		return NewCons(env.Loc, h, r), nil
	}
	return env, nil
}

// envDataFromCommonEnv is get_env_data_from_common_env: the value at
// name's place in the common environment's shape.
func envDataFromCommonEnv(name []byte, commonEnv, value *SExp) *SExp {
	if commonEnv.Kind == Cons && value.Kind == Cons {
		if l := envDataFromCommonEnv(name, commonEnv.First, value.First); l != nil {
			return l
		}
		if r := envDataFromCommonEnv(name, commonEnv.Rest, value.Rest); r != nil {
			return r
		}
	}
	if commonEnv.Kind == Atom && string(commonEnv.Bytes) == string(name) {
		return value
	}
	return nil
}

func finalizeEnv(ctx *compileContext, opts *Opts, c *PrimaryCodegen) (*SExp, error) {
	if c.env.Kind == Cons && c.leftEnv {
		return finalizeEnvInner(ctx, opts, c, c.env.First)
	}
	return c.env, nil
}

func dummyFunctions(cg *PrimaryCodegen) (*PrimaryCodegen, error) {
	c := cg
	for _, form := range cg.toProcess {
		switch form.Kind {
		case HelperDefun:
			d := form.Defun
			if !form.Inline {
				c = c.copy()
				c.parentfns[string(d.Name)] = true
				continue
			}
			if err := failIfPresent(d.Loc, c.inlines, d.Name); err != nil {
				return nil, err
			}
			if err := failIfPresent(d.Loc, c.defuns, d.Name); err != nil {
				return nil, err
			}
			c = c.addInline(d.Name, &InlineFunction{Name: d.Name, Args: d.Args, Body: d.Body})
		case HelperDefconstant:
			if form.Const.Tabled {
				c = c.copy()
				c.parentfns[string(form.Const.Name)] = true
			}
		}
	}
	return c, nil
}

type startOfCodegen struct {
	program *CompileForm
	cg      *PrimaryCodegen
}

func doStartCodegenOptimization(ctx *compileContext, opts *Opts, s startOfCodegen) (startOfCodegen, error) {
	for !opts.InDefun {
		n, err := ctx.optimizer.startOfCodegenOptimization(opts, s)
		if err != nil {
			return s, err
		}
		if n.program.ToSexp().EqualTo(s.program.ToSexp()) {
			break
		}
		started, err := startCodegen(ctx, opts, n.program)
		if err != nil {
			return s, err
		}
		cg, err := dummyFunctions(started)
		if err != nil {
			return s, err
		}
		s = startOfCodegen{program: n.program, cg: cg}
	}
	return s, nil
}

// codegen generates CLVM for a desugared program.
func codegen(ctx *compileContext, opts *Opts, cmod *CompileForm) (*SExp, error) {
	started, err := startCodegen(ctx, opts, cmod)
	if err != nil {
		return nil, err
	}
	cg, err := dummyFunctions(started)
	if err != nil {
		return nil, err
	}
	s, err := doStartCodegenOptimization(ctx, opts, startOfCodegen{program: cmod, cg: cg})
	if err != nil {
		return nil, err
	}
	cg = s.cg
	toProcess := cg.toProcess
	processed := stringSet{}
	if !opts.InDefun && cg.modulePhase.is(phaseCommon) {
		// functions first, in case constants need them
		for _, h := range toProcess {
			if h.Kind == HelperDefun {
				processed[string(h.Name())] = true
				if cg, err = codegenHelper(ctx, opts, cg, h, true); err != nil {
					return nil, err
				}
			}
		}
		// a first environment, then the constants in an order in which each
		// sees what it depends on
		if cg, err = finalCodegen(ctx, opts, cg); err != nil {
			return nil, err
		}
		finalEnv, err := finalizeEnv(ctx, opts, cg)
		if err != nil {
			return nil, err
		}
		cg.finalEnv = finalEnv
		for _, h := range decideConstantGenerationOrder(cmod.Loc, cg.toProcess) {
			processed[string(h.Name())] = true
			if cg, err = codegenHelper(ctx, opts, cg, h, true); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range toProcess {
		if processed[string(f.Name())] {
			continue
		}
		if cg, err = codegenHelper(ctx, opts, cg, f, false); err != nil {
			return nil, err
		}
	}
	cg = cg.copy()
	enableNilEnvModeForStepping23OrGreater(opts, cg)

	if p := cg.modulePhase; p.is(phaseCommon) && p.HasEnv {
		// Regenerate constants and functions until the environment, which
		// constants may contain, stops changing.
		prev := NewNil(cg.finalEnv.Loc)
		this := cg.finalEnv
		steps := 0
		for !prev.EqualTo(this) && steps < constantGenerationsAllowed {
			for _, h := range toProcess {
				if h.Kind == HelperDefconstant {
					if cg, err = generateHelperBody(ctx, cg, opts, cmod, h); err != nil {
						return nil, err
					}
				}
			}
			for _, h := range toProcess {
				if cg, err = codegenHelper(ctx, opts, cg, h, true); err != nil {
					return nil, err
				}
			}
			prev, this = this, cg.finalEnv
			steps++
		}
		if !prev.EqualTo(this) {
			return nil, errAt(StartOf(opts.Filename), "Constant generation didn't converge in allowed iteration limit")
		}
	}

	ctx.setSymbols(cg.functionSymbols)
	ctx.symbols["source_file"] = opts.Filename
	c, err := finalCodegen(ctx, opts, cg)
	if err != nil {
		return nil, err
	}
	finalEnv, err := finalizeEnv(ctx, opts, c)
	if err != nil {
		return nil, err
	}
	c.finalEnv = finalEnv
	if c.finalCode == nil {
		return nil, errAt(StartOf(opts.Filename), "Failed to generate code")
	}
	code := *c.finalCode
	ctx.symbols["__chia__main_arguments"] = cmod.Args.String()
	l := code.loc
	var produced *SExp
	switch {
	case opts.InDefun:
		produced = primapply(l, primquote(l, code.code), NewInt(l, 1))
	case cg.leftEnv:
		produced = primapply(l, primquote(l, code.code), primcons(l, primquote(l, finalEnv), NewInt(l, 1)))
	default:
		produced = code.code
	}
	if !opts.InDefun && opts.modulePhase.is(phaseCommon) {
		// the common phase gives (env-shape env code)
		return NewCons(c.env.Loc, c.env, NewCons(c.finalEnv.Loc, c.finalEnv, NewCons(code.code.Loc, produced, NewNil(code.loc)))), nil
	}
	return produced, nil
}

// constantGenerationsAllowed is how many times the common phase may
// regenerate a module's constants before giving up.
const constantGenerationsAllowed = 50

// decideConstantGenerationOrder is decide_constant_generation_order: an
// order for module constants, with the functions each needs before it.
func decideConstantGenerationOrder(loc Srcloc, helpers []*HelperForm) []*HelperForm {
	exp := quotedForm(NewNil(loc))
	for _, h := range helpers {
		if h.Kind == HelperDefconstant && h.Const.Kind == ConstModule || h.Kind == HelperDefun && !h.Inline {
			exp = callForm(loc, []*BodyForm{valueForm(NewInt(loc, 4)), valueForm(NewAtom(loc, h.Name())), exp}, nil)
		}
	}
	ce := &CompileForm{Loc: loc, Args: NewNil(loc), Helpers: helpers, Exp: exp}
	var constants, functions []*HelperForm
	constantSet := stringSet{}
	functionSet := stringSet{}
	for _, h := range helpers {
		switch {
		case h.Kind == HelperDefconstant && h.Const.Kind == ConstModule:
			constants = append(constants, h)
			constantSet[string(h.Name())] = true
		case h.Kind == HelperDefun:
			functionSet[string(h.Name())] = true
			if !h.Inline {
				functions = append(functions, h)
			}
		}
	}
	g := newDepgraph(ce, true)
	selected := stringSet{}
	var result []*HelperForm
	for len(constantSet) > 0 {
		// constants whose constant dependencies are all generated
		var satisfied []*HelperForm
		for _, c := range constants {
			if !constantSet[string(c.Name())] {
				continue
			}
			deps := stringSet{}
			g.getFullDependsOn(deps, string(c.Name()))
			uncovered := false
			for d := range deps {
				if constantSet[d] {
					uncovered = true
				}
			}
			if !uncovered {
				satisfied = append(satisfied, c)
			}
		}
		if len(satisfied) > 0 {
			for _, c := range satisfied {
				delete(constantSet, string(c.Name()))
				result = append(result, c)
			}
			continue
		}
		// Otherwise unblock the constant with the fewest unresolved
		// constant dependencies, with the functions it needs.
		var least *HelperForm
		best := 0
		for _, c := range constants {
			if !constantSet[string(c.Name())] {
				continue
			}
			deps := stringSet{}
			g.getFullDependsOn(deps, string(c.Name()))
			n := 0
			for d := range deps {
				if !functionSet[d] && !selected[d] {
					n++
				}
			}
			if least == nil || n < best {
				least, best = c, n
			}
		}
		if least == nil {
			break
		}
		selected[string(least.Name())] = true
		needed := stringSet{}
		g.getFullDependsOn(needed, string(least.Name()))
		delete(constantSet, string(least.Name()))
		for _, f := range functions {
			if needed[string(f.Name())] {
				result = append(result, f)
			}
		}
		result = append(result, least)
	}
	return result
}

// buildSwapTable is clvm_tools_rs's build_swap_table_mut: it maps the tree
// hash of every subtree of code to the subtree.
func buildSwapTable(m map[string]*SExp, code *SExp) []byte {
	switch code.Kind {
	case Cons:
		left := buildSwapTable(m, code.First)
		right := buildSwapTable(m, code.Rest)
		h := sha256Concat([]byte{2}, left, right)
		if _, ok := m[string(h)]; !ok {
			m[string(h)] = code
		}
		return h
	case Atom:
		h := sha256treeFromAtom(code.Bytes)
		m[string(h)] = code
		return h
	case QuotedString:
		return buildSwapTable(m, NewAtom(code.Loc, code.Bytes))
	case Integer:
		return buildSwapTable(m, NewAtom(code.Loc, integerAtomBytes(code.Int)))
	}
	return buildSwapTable(m, NewAtom(code.Loc, nil))
}

func swapTreeHash(code *SExp) []byte {
	switch code.Kind {
	case Cons:
		return sha256Concat([]byte{2}, swapTreeHash(code.First), swapTreeHash(code.Rest))
	case Atom, QuotedString:
		return sha256treeFromAtom(code.Bytes)
	case Integer:
		return sha256treeFromAtom(integerAtomBytes(code.Int))
	}
	return sha256treeFromAtom(nil)
}

// relabel replaces the subtrees of code that equal a subtree in the swap
// table with the table's (richly typed) version.
func relabel(m map[string]*SExp, code *SExp) *SExp {
	if r, ok := m[string(swapTreeHash(code))]; ok {
		return r
	}
	if code.Kind == Cons {
		return NewCons(code.Loc, relabel(m, code.First), relabel(m, code.Rest))
	}
	return code
}
