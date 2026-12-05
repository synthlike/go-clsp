package modern

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
)

const (
	primRunLimit   = 1000000
	evalStackLimit = 200
)

// visitedInfo is shared by every level of one shrinkBodyform walk.
type visitedInfo struct {
	functions map[string]*BodyForm
	maxDepth  int // 0 for none
}

// visited is clvm_tools_rs's VisitedMarker: the depth of a walk, which
// fails with "stack limit exceeded" past its limit.
type visited struct {
	info  *visitedInfo
	depth int
}

func (v visited) again(loc Srcloc) (visited, error) {
	if v.info.maxDepth > 0 && v.depth >= v.info.maxDepth {
		return v, errAt(loc, "stack limit exceeded")
	}
	return visited{info: v.info, depth: v.depth + 1}, nil
}

type lambdaApply struct {
	lambda *LambdaData
	body   *BodyForm
	env    *BodyForm
}

// argInputs is a whole argument expression or a pair of them.
type argInputs struct {
	whole *BodyForm // nil for a pair
	a, b  *argInputs
}

func (ai *argInputs) debug() string {
	if ai.whole != nil {
		return "Whole(" + debugBodyform(ai.whole) + ")"
	}
	return "Pair(" + ai.a.debug() + ", " + ai.b.debug() + ")"
}

type callSpec struct {
	loc      Srcloc
	name     []byte
	args     []*BodyForm
	tail     *BodyForm
	original *BodyForm
}

// bodyEvaluator is clvm_tools_rs's Evaluator: it simplifies expressions,
// evaluating what is constant.
type bodyEvaluator struct {
	opts           *Opts
	prims          map[string]*SExp
	helpers        []*HelperForm
	mashConditions bool
	ignoreExn      bool
}

func newBodyEvaluator(opts *Opts, helpers []*HelperForm) *bodyEvaluator {
	return &bodyEvaluator{opts: opts, prims: opts.primMap, helpers: helpers}
}

func selectHelper(helpers []*HelperForm, name []byte) *HelperForm {
	for _, h := range helpers {
		if string(h.Name()) == string(name) {
			return h
		}
	}
	return nil
}

type namedForm struct {
	name []byte
	form *BodyForm
}

func computePathsOfDestructure(bindings *[]namedForm, structure *SExp, path, mask *big.Int, bf *BodyForm) {
	switch s := structure.Atomize(); s.Kind {
	case Cons:
		nextMask := new(big.Int).Mul(mask, bigTwo)
		nextRight := new(big.Int).Add(mask, path)
		computePathsOfDestructure(bindings, s.First, path, nextMask, bf)
		computePathsOfDestructure(bindings, s.Rest, nextRight, nextMask, bf)
	case Atom:
		produce := new(big.Int).Or(path, mask)
		out := bf
		for produce.Cmp(bigOne) > 0 {
			if new(big.Int).And(path, produce).Sign() != 0 {
				out = makeOperator1(bf.Loc(), "r", out)
			} else {
				out = makeOperator1(bf.Loc(), "f", out)
			}
			produce.Quo(produce, bigTwo)
		}
		*bindings = append(*bindings, namedForm{s.Bytes, out})
	}
}

func updateParallelBindings(env map[string]*BodyForm, have []*Binding) map[string]*BodyForm {
	n := copyMap(env)
	for _, b := range have {
		if b.Pattern.Complex == nil {
			n[string(b.Pattern.Name)] = b.Body
			continue
		}
		var getters []namedForm
		computePathsOfDestructure(&getters, b.Pattern.Complex, big.NewInt(0), big.NewInt(1), b.Body)
		for _, g := range getters {
			n[string(g.name)] = g.form
		}
	}
	return n
}

func isPrimitive(bf *BodyForm) bool {
	if bf.Kind == BodyQuoted {
		return true
	}
	if bf.Kind == BodyValue {
		switch bf.Sexp.Kind {
		case Nil, Integer, QuotedString:
			return true
		}
	}
	return false
}

func makeOperator1(l Srcloc, op string, arg *BodyForm) *BodyForm {
	return callForm(l, []*BodyForm{valueForm(NewAtomString(l, op)), arg}, nil)
}

func makeOperator2(l Srcloc, op string, a, b *BodyForm) *BodyForm {
	return callForm(l, []*BodyForm{valueForm(NewAtomString(l, op)), a, b}, nil)
}

func getBodyformFromArginput(l Srcloc, ai *argInputs) *BodyForm {
	if ai.whole != nil {
		return ai.whole
	}
	return makeOperator2(l, "c", getBodyformFromArginput(l, ai.a), getBodyformFromArginput(l, ai.b))
}

func createArgumentCaptures(captures map[string]*BodyForm, formed *argInputs, spec *SExp) error {
	switch spec.Kind {
	case Nil:
		return nil
	case Cons:
		l, f, r := spec.Loc, spec.First, spec.Rest
		capture, sub, isCap := isAtCapture(f, r)
		if formed.whole != nil {
			bf := formed.whole
			if isCap {
				captures[string(capture)] = bf
				return createArgumentCaptures(captures, formed, sub)
			}
			if bf.Kind == BodyQuoted && bf.Sexp.Kind == Cons {
				if err := createArgumentCaptures(captures, &argInputs{whole: quotedForm(bf.Sexp.First)}, f); err != nil {
					return err
				}
				return createArgumentCaptures(captures, &argInputs{whole: quotedForm(bf.Sexp.Rest)}, r)
			}
			if err := createArgumentCaptures(captures, &argInputs{whole: makeOperator1(l, "f", bf)}, f); err != nil {
				return err
			}
			return createArgumentCaptures(captures, &argInputs{whole: makeOperator1(l, "r", bf)}, r)
		}
		if isCap {
			captures[string(capture)] = makeOperator2(l, "c", getBodyformFromArginput(l, formed.a), getBodyformFromArginput(l, formed.b))
			return createArgumentCaptures(captures, formed, sub)
		}
		if err := createArgumentCaptures(captures, formed.a, f); err != nil {
			return err
		}
		return createArgumentCaptures(captures, formed.b, r)
	case Atom:
		captures[string(spec.Bytes)] = getBodyformFromArginput(spec.Loc, formed)
		return nil
	}
	return errAt(spec.Loc, fmt.Sprintf("not yet supported argument alternative: ArgInput %s SExp %s", formed.debug(), spec))
}

func argInputsPrimitive(ai *argInputs) bool {
	if ai.whole != nil {
		return isPrimitive(ai.whole)
	}
	return argInputsPrimitive(ai.a) && argInputsPrimitive(ai.b)
}

func deconsArgs(formed *BodyForm) *argInputs {
	if head, tail, ok := matchCons(formed); ok {
		return &argInputs{a: deconsArgs(head), b: deconsArgs(tail)}
	}
	return &argInputs{whole: formed}
}

func buildArgumentCaptures(l Srcloc, args []*BodyForm, tail *BodyForm, spec *SExp) (map[string]*BodyForm, error) {
	if tail == nil {
		tail = quotedForm(NewNil(l))
	}
	formed := deconsArgs(tail)
	for i := len(args) - 1; i >= 0; i-- {
		formed = &argInputs{a: &argInputs{whole: args[i]}, b: formed}
	}
	captures := map[string]*BodyForm{}
	if err := createArgumentCaptures(captures, formed, spec); err != nil {
		return nil, err
	}
	return captures, nil
}

func buildReflexCaptures(captures map[string]*BodyForm, args *SExp) {
	switch args.Kind {
	case Atom:
		captures[string(args.Bytes)] = valueForm(NewAtom(args.Loc, args.Bytes))
	case Cons:
		if capture, sub, ok := isAtCapture(args.First, args.Rest); ok {
			captures[string(capture)] = valueForm(NewAtom(args.Loc, capture))
			buildReflexCaptures(captures, sub)
			return
		}
		buildReflexCaptures(captures, args.First)
		buildReflexCaptures(captures, args.Rest)
	}
}

func dequote(l Srcloc, exp *BodyForm) (*SExp, error) {
	if exp.Kind == BodyQuoted {
		return exp.Sexp, nil
	}
	return nil, errAt(l, fmt.Sprintf("not a quoted result in macro expansion: %s %s", exp.ToSexp(), debugBodyform(exp)))
}

func evalSynthesizeArgs(template *SExp, env map[string]*BodyForm) (*BodyForm, error) {
	switch template.Kind {
	case Atom:
		if x, ok := env[string(template.Bytes)]; ok {
			return x, nil
		}
		return nil, errAt(template.Loc, fmt.Sprintf("Argument %s referenced but not in env", template))
	case Cons:
		if capture, _, ok := isAtCapture(template.First, template.Rest); ok {
			return evalSynthesizeArgs(NewAtom(template.Loc, capture), env)
		}
		f, err := evalSynthesizeArgs(template.First, env)
		if err != nil {
			return nil, err
		}
		r, err := evalSynthesizeArgs(template.Rest, env)
		if err != nil {
			return nil, err
		}
		return callForm(template.Loc, []*BodyForm{valueForm(NewAtomString(template.Loc, "c")), f, r}, nil), nil
	case Nil:
		return quotedForm(NewNil(template.Loc)), nil
	}
	return nil, errAt(template.Loc, fmt.Sprintf("unknown argument template %s", template))
}

func reflexCapture(name []byte, capture *BodyForm) bool {
	return capture.Kind == BodyValue && capture.Sexp.Kind == Atom && string(capture.Sexp.Bytes) == string(name)
}

func matchAtomToPrim(name string, p byte, h *SExp) bool {
	switch h.Kind {
	case Atom:
		return string(h.Bytes) == name || (len(h.Bytes) == 1 && h.Bytes[0] == p)
	case Integer:
		return h.Int.IsInt64() && h.Int.Int64() == int64(p)
	}
	return false
}

func isQuoteAtom(h *SExp) bool { return matchAtomToPrim("q", 1, h) }
func isApplyAtom(h *SExp) bool { return matchAtomToPrim("a", 2, h) }
func isIAtom(h *SExp) bool     { return matchAtomToPrim("i", 3, h) }
func isNotAtom(h *SExp) bool   { return matchAtomToPrim("not", 32, h) }
func isConsAtom(h *SExp) bool  { return matchAtomToPrim("c", 4, h) }

func matchCons(args *BodyForm) (*BodyForm, *BodyForm, bool) {
	if args.Kind == BodyCall && args.Tail == nil && len(args.Args) >= 3 && isConsAtom(args.Args[0].ToSexp()) {
		return args.Args[1], args.Args[2], true
	}
	return nil, nil, false
}

func promoteArgsToBodyform(head, arg *SExp, whole *BodyForm) ([]*BodyForm, error) {
	v, ok := arg.ProperList()
	if !ok {
		return nil, errAt(arg.Loc, "improper argument list for primitive")
	}
	result := []*BodyForm{valueForm(head)}
	for _, a := range v {
		p, err := promoteProgramToBodyform(a, whole)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, nil
}

func chooseFromEnvByPath(path0 *big.Int, argsProgram *BodyForm) *BodyForm {
	if path0.Sign() == 0 {
		return quotedForm(NewNil(argsProgram.Loc()))
	}
	path := new(big.Int).Set(path0)
	var ops []bool
	// clvm_tools_rs loops forever on a negative path; stop instead
	for path.Cmp(bigOne) != 0 && path.Sign() > 0 {
		ops = append(ops, path.Bit(0) == 1)
		path.Rsh(path, 1)
	}
	result := argsProgram
	for _, op := range ops {
		if head, tail, ok := matchCons(result); ok {
			if op {
				result = tail
			} else {
				result = head
			}
			continue
		}
		var apply byte = 5
		if op {
			apply = 6
		}
		result = callForm(argsProgram.Loc(), []*BodyForm{valueForm(NewAtom(argsProgram.Loc(), []byte{apply})), result}, nil)
	}
	return result
}

func promoteProgramToBodyform(program *SExp, env *BodyForm) (*BodyForm, error) {
	switch program.Kind {
	case Cons:
		if isQuoteAtom(program.First) {
			return quotedForm(program.Rest), nil
		}
		args, err := promoteArgsToBodyform(program.First, program.Rest, env)
		if err != nil {
			return nil, err
		}
		return callForm(program.Loc, args, nil), nil
	case Integer:
		return chooseFromEnvByPath(program.Int, env), nil
	case QuotedString, Atom:
		return chooseFromEnvByPath(numberFromU8(program.Bytes), env), nil
	}
	return quotedForm(program), nil
}

func matchIOp(c *BodyForm) (*BodyForm, *BodyForm, *BodyForm, bool) {
	if c.Kind == BodyCall && c.Tail == nil && len(c.Args) == 4 && c.Args[0].Kind == BodyValue && isIAtom(c.Args[0].Sexp) {
		return c.Args[1], c.Args[2], c.Args[3], true
	}
	return nil, nil, nil, false
}

func flattenExpressionToNames(expr *SExp) *BodyForm {
	names := stringSet{}
	var walk func(e *SExp)
	walk = func(e *SExp) {
		switch e.Kind {
		case Cons:
			walk(e.First)
			walk(e.Rest)
		case Atom:
			names[string(e.Bytes)] = true
		}
	}
	walk(expr)
	sorted := sortedSet(names)
	call := []*BodyForm{valueForm(NewAtomString(expr.Loc, "+"))}
	for _, n := range sorted {
		call = append(call, valueForm(NewAtom(expr.Loc, []byte(n))))
	}
	return callForm(expr.Loc, call, nil)
}

func evalDontExpandLet(hint LetFormInlineHint) bool { return hint == HintNonInline }

func filterCaptureArgs(args *SExp, names map[string]*BodyForm) *SExp {
	switch args.Kind {
	case Cons:
		a := filterCaptureArgs(args.First, names)
		b := filterCaptureArgs(args.Rest, names)
		if !truthy(a) && !truthy(b) {
			return NewNil(args.Loc)
		}
		return NewCons(args.Loc, a, b)
	case Atom:
		if _, ok := names[string(args.Bytes)]; ok {
			return NewNil(args.Loc)
		}
		return args
	}
	return NewNil(args.Loc)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (e *bodyEvaluator) invokeMacroExpansion(ctx *compileContext, vis visited, l, callLoc Srcloc, program *CompileForm, progArgs *SExp, args []*BodyForm, env map[string]*BodyForm) (*BodyForm, error) {
	macroArgs := NewNil(l)
	for i := len(args) - 1; i >= 0; i-- {
		macroArgs = NewCons(l, args[i].ToSexp(), macroArgs)
	}
	expansion, err := e.expandMacro(ctx, l, program, macroArgs)
	if err != nil {
		return nil, err
	}
	if input, err := dequote(callLoc, expansion); err == nil {
		fe := NewCons(l, NewAtomString(l, "mod"), NewCons(l, progArgs, NewCons(l, input, NewNil(l))))
		p, err := frontendCompileForm(e.opts, []*SExp{fe})
		if err != nil {
			return nil, err
		}
		return e.shrinkVisited(ctx, vis, progArgs, env, p.Exp, false)
	}
	return promoteProgramToBodyform(expansion.ToSexp(), valueForm(NewAtomString(expansion.Loc(), "@")))
}

func (e *bodyEvaluator) isLambdaApply(ctx *compileContext, vis visited, progArgs *SExp, env map[string]*BodyForm, parts []*BodyForm, onlyInline bool) (*lambdaApply, error) {
	if len(parts) == 3 && isApplyAtom(parts[0].ToSexp()) {
		v, err := vis.again(parts[0].Loc())
		if err != nil {
			return nil, err
		}
		prog, err := e.shrinkVisited(ctx, v, progArgs, env, parts[1], onlyInline)
		if err != nil {
			return nil, err
		}
		penv, err := e.shrinkVisited(ctx, v, progArgs, env, parts[2], onlyInline)
		if err != nil {
			return nil, err
		}
		if prog.Kind == BodyLambda {
			return &lambdaApply{lambda: prog.Lambda, body: prog.Lambda.Body, env: penv}, nil
		}
	}
	return nil, nil
}

func (e *bodyEvaluator) doLambdaApply(ctx *compileContext, vis visited, progArgs *SExp, env map[string]*BodyForm, la *lambdaApply, onlyInline bool) (*BodyForm, error) {
	lambdaEnv := copyMap(env)
	reified, err := e.shrinkVisited(ctx, vis, progArgs, env, la.lambda.Captures, onlyInline)
	if err != nil {
		return nil, err
	}
	if err := createArgumentCaptures(lambdaEnv, &argInputs{whole: reified}, la.lambda.CaptureArgs); err != nil {
		return nil, err
	}
	if err := createArgumentCaptures(lambdaEnv, &argInputs{whole: la.env}, la.lambda.Args); err != nil {
		return nil, err
	}
	return e.shrinkVisited(ctx, vis, la.lambda.Args, lambdaEnv, la.body, onlyInline)
}

func (e *bodyEvaluator) invokePrimitive(ctx *compileContext, vis0 visited, call *callSpec, progArgs *SExp, args []*BodyForm, env map[string]*BodyForm, onlyInline bool) (*BodyForm, error) {
	allPrimitive := true
	target := append([]*BodyForm(nil), call.args...)
	vis, err := vis0.again(call.loc)
	if err != nil {
		return nil, err
	}
	loc := call.loc
	switch string(call.name) {
	case "@":
		return quotedForm(NewCons(loc, NewNil(loc), progArgs)), nil
	case "com":
		if len(args) == 0 {
			// clvm_tools_rs indexes the empty list and panics
			return nil, errAt(loc, "com needs an argument")
		}
		end := NewCons(loc, args[0].ToSexp(), NewNil(loc))
		for _, h := range e.helpers {
			end = NewCons(loc, h.ToSexp(), end)
		}
		useBody := NewCons(loc, NewAtomString(loc, "mod"), NewCons(loc, progArgs, end))
		compiled, err := e.compileCode(ctx, false, useBody)
		if err != nil {
			return nil, err
		}
		return quotedForm(compiled), nil
	}
	prim, ok := e.lookupPrim(loc, call.name)
	if !ok {
		return nil, errAt(loc, fmt.Sprintf("Don't yet support this call type %s %s", call.original.ToSexp(), debugBodyform(call.original)))
	}
	converted := NewNil(loc)
	for i := len(args) - 1; i >= 0; i-- {
		shrunk, err := e.shrinkVisited(ctx, vis, progArgs, env, args[i], onlyInline)
		if err != nil {
			return nil, err
		}
		target[i+1] = shrunk
		if !isPrimitive(shrunk) {
			allPrimitive = false
		}
		converted = NewCons(loc, shrunk.ToSexp(), converted)
	}
	if allPrimitive {
		res, err := e.runPrim(loc, NewCons(loc, prim, converted), NewNil(loc))
		if err != nil {
			if onlyInline || e.ignoreExn {
				return callForm(loc, target, nil), nil
			}
			return nil, err
		}
		return res, nil
	}
	la, err := e.isLambdaApply(ctx, vis, progArgs, env, target, onlyInline)
	if err != nil {
		return nil, err
	}
	if la != nil {
		return e.doLambdaApply(ctx, vis, progArgs, env, la, onlyInline)
	}
	return e.chaseApply(ctx, vis, callForm(loc, target, call.tail))
}

func (e *bodyEvaluator) continueApply(ctx *compileContext, vis visited, env *BodyForm, runProgram *SExp) (*BodyForm, error) {
	program, err := promoteProgramToBodyform(runProgram, env)
	if err != nil {
		return nil, err
	}
	r, err := e.shrinkVisited(ctx, vis, NewNil(runProgram.Loc), map[string]*BodyForm{}, program, false)
	if err != nil {
		return nil, err
	}
	return e.chaseApply(ctx, vis, r)
}

func (e *bodyEvaluator) doMashCondition(ctx *compileContext, vis visited, maybe, env *BodyForm) (*BodyForm, error) {
	cond, iftrue, iffalse, ok := matchIOp(maybe)
	if !ok {
		return nil, errAt(maybe.Loc(), "not i op")
	}
	xHead := valueForm(NewAtomString(cond.Loc(), "x"))
	applyHead := valueForm(NewAtom(iftrue.Loc(), []byte{2}))
	where := cond.Loc().String()
	if present, ok := vis.info.functions[where]; ok {
		return present, nil
	}
	vis.info.functions[where] = callForm(maybe.Loc(), []*BodyForm{xHead, cond}, nil)
	t, errT := e.chaseApply(ctx, vis, callForm(iftrue.Loc(), []*BodyForm{applyHead, iftrue, env}, nil))
	f, errF := e.chaseApply(ctx, vis, callForm(iffalse.Loc(), []*BodyForm{applyHead, iffalse, env}, nil))
	if errT != nil {
		return nil, errT
	}
	if errF != nil {
		return nil, errF
	}
	return callForm(maybe.Loc(), []*BodyForm{
		xHead,
		flattenExpressionToNames(cond.ToSexp()),
		flattenExpressionToNames(t.ToSexp()),
		flattenExpressionToNames(f.ToSexp()),
	}, nil), nil
}

func (e *bodyEvaluator) chaseApply(ctx *compileContext, vis visited, body *BodyForm) (*BodyForm, error) {
	if body.Kind == BodyCall && body.Tail == nil && len(body.Args) >= 3 && isApplyAtom(body.Args[0].ToSexp()) {
		if run, err := dequote(body.CallLoc, body.Args[1]); err == nil {
			return e.continueApply(ctx, vis, body.Args[2], run)
		}
		if e.mashConditions {
			if mashed, err := e.doMashCondition(ctx, vis, body.Args[1], body.Args[2]); err == nil {
				return mashed, nil
			}
		}
	}
	return body, nil
}

func (e *bodyEvaluator) handleInvoke(ctx *compileContext, vis visited, call *callSpec, progArgs *SExp, args []*BodyForm, env map[string]*BodyForm, onlyInline bool) (*BodyForm, error) {
	helper := selectHelper(e.helpers, call.name)
	if helper != nil && helper.Kind == HelperDefmacro {
		if call.tail != nil {
			return nil, errAt(call.loc, "Macros cannot use runtime rest arguments")
		}
		m := helper.Macro
		return e.invokeMacroExpansion(ctx, vis, m.Loc, call.loc, m.Program, progArgs, args, env)
	}
	if helper != nil && helper.Kind == HelperDefun {
		if !helper.Inline && onlyInline {
			return call.original, nil
		}
		defun := helper.Defun
		var tail *BodyForm
		if call.tail != nil {
			t, err := e.shrinkVisited(ctx, vis, progArgs, env, call.tail, onlyInline)
			if err != nil {
				return nil, err
			}
			tail = t
		}
		untranslated, err := buildArgumentCaptures(call.loc, args, tail, defun.Args)
		if err != nil {
			return nil, err
		}
		captures := map[string]*BodyForm{}
		for _, k := range sortedKeys(untranslated) {
			shrunk, err := e.shrinkVisited(ctx, vis, progArgs, env, untranslated[k], onlyInline)
			if err != nil {
				return nil, err
			}
			captures[k] = shrunk
		}
		return e.shrinkVisited(ctx, vis, defun.Args, captures, defun.Body, onlyInline)
	}
	r, err := e.invokePrimitive(ctx, vis, call, progArgs, args, env, onlyInline)
	if err != nil {
		return nil, err
	}
	return e.chaseApply(ctx, vis, r)
}

func (e *bodyEvaluator) enrichLambdaSiteInfo(ctx *compileContext, vis visited, progArgs *SExp, env map[string]*BodyForm, ld *LambdaData, onlyInline bool) (*BodyForm, error) {
	if !truthy(ld.CaptureArgs) {
		c := *ld
		return &BodyForm{Kind: BodyLambda, Lambda: &c}, nil
	}
	newCaptures, err := e.shrinkVisited(ctx, vis, progArgs, env, ld.Captures, onlyInline)
	if err != nil {
		return nil, err
	}
	argCaptures := map[string]*BodyForm{}
	if err := createArgumentCaptures(argCaptures, deconsArgs(newCaptures), ld.CaptureArgs); err != nil {
		return nil, err
	}
	interpretable := map[string]*BodyForm{}
	for n, v := range argCaptures {
		if _, err := dequote(v.Loc(), v); err == nil {
			interpretable[n] = v
		}
	}
	combined := NewCons(ld.Loc, ld.CaptureArgs, ld.Args)
	simplified, err := e.shrinkVisited(ctx, vis, combined, interpretable, ld.Body, onlyInline)
	if err != nil {
		return nil, err
	}
	c := *ld
	c.CaptureArgs = filterCaptureArgs(ld.CaptureArgs, interpretable)
	c.Captures = newCaptures
	c.Body = simplified
	return &BodyForm{Kind: BodyLambda, Lambda: &c}, nil
}

func (e *bodyEvaluator) getFunction(name []byte) *DefunData {
	for _, h := range e.helpers {
		if h.Kind == HelperDefun && !h.Inline && string(h.Name()) == string(name) {
			return h.Defun
		}
	}
	return nil
}

func (e *bodyEvaluator) createModForFun(l Srcloc, f *DefunData) *BodyForm {
	return &BodyForm{Kind: BodyMod, CallLoc: l, Mod: &CompileForm{
		Loc: l, Args: f.Args, Helpers: e.helpers, Exp: f.Body,
	}}
}

func (e *bodyEvaluator) shrinkVisited(ctx *compileContext, vis0 visited, progArgs *SExp, env map[string]*BodyForm, body *BodyForm, onlyInline bool) (*BodyForm, error) {
	vis, err := vis0.again(body.Loc())
	if err != nil {
		return nil, err
	}
	switch body.Kind {
	case BodyLet:
		d := body.Let
		if evalDontExpandLet(d.InlineHint) && onlyInline {
			return body, nil
		}
		switch body.LetKind {
		case LetParallel:
			return e.shrinkVisited(ctx, vis, progArgs, updateParallelBindings(env, d.Bindings), d.Body, onlyInline)
		case LetSequential:
			if len(d.Bindings) == 0 {
				return e.shrinkVisited(ctx, vis, progArgs, env, d.Body, onlyInline)
			}
			updated := updateParallelBindings(env, d.Bindings[:1])
			nd := *d
			nd.Bindings = d.Bindings[1:]
			return e.shrinkVisited(ctx, vis, progArgs, updated, letForm(LetSequential, &nd), onlyInline)
		}
		h, err := hoistAssignForm(d)
		if err != nil {
			return nil, err
		}
		return e.shrinkVisited(ctx, vis, progArgs, env, h, onlyInline)
	case BodyQuoted:
		return body, nil
	case BodyValue:
		if body.Sexp.Kind != Atom {
			return quotedForm(body.Sexp), nil
		}
		l, name := body.Sexp.Loc, body.Sexp.Bytes
		if string(name) == "@" {
			literal, err := evalSynthesizeArgs(progArgs, env)
			if err != nil {
				return nil, err
			}
			return e.shrinkVisited(ctx, vis, progArgs, env, literal, onlyInline)
		}
		if f := e.getFunction(name); f != nil {
			return e.shrinkVisited(ctx, vis, progArgs, env, e.createModForFun(l, f), onlyInline)
		}
		if x, ok := env[string(name)]; ok {
			if reflexCapture(name, x) {
				return x, nil
			}
			return e.shrinkVisited(ctx, vis, progArgs, env, x, onlyInline)
		}
		if x := e.getConstant(name); x != nil {
			return e.shrinkVisited(ctx, vis, progArgs, env, x, onlyInline)
		}
		return valueForm(NewAtom(l, name)), nil
	case BodyCall:
		l, parts := body.CallLoc, body.Args
		if len(parts) == 0 {
			return nil, errAt(l, "Impossible empty call list")
		}
		head := parts[0]
		args := parts[1:]
		if head.Kind == BodyValue {
			switch head.Sexp.Kind {
			case Atom:
				return e.handleInvoke(ctx, vis, &callSpec{loc: l, name: head.Sexp.Bytes, args: parts, original: body, tail: body.Tail}, progArgs, args, env, onlyInline)
			case Integer:
				return e.handleInvoke(ctx, vis, &callSpec{loc: l, name: u8FromNumber(head.Sexp.Int), args: parts, original: body}, progArgs, args, env, onlyInline)
			}
		}
		return nil, errAt(l, fmt.Sprintf("Don't know how to call %s", head.ToSexp()))
	case BodyMod:
		optimizer, err := getOptimizer(body.CallLoc, e.opts)
		if err != nil {
			return nil, err
		}
		code, err := codegen(newCompileContextWith(optimizer), e.opts, body.Mod)
		if err != nil {
			return nil, err
		}
		return quotedForm(code), nil
	case BodyLambda:
		return e.enrichLambdaSiteInfo(ctx, vis, progArgs, env, body.Lambda, onlyInline)
	}
	return body, nil
}

// shrinkBodyform simplifies body, evaluating what it can. stackLimit 0 is
// unlimited.
func (e *bodyEvaluator) shrinkBodyform(ctx *compileContext, progArgs *SExp, env map[string]*BodyForm, body *BodyForm, onlyInline bool, stackLimit int) (*BodyForm, error) {
	vis := visited{info: &visitedInfo{functions: map[string]*BodyForm{}, maxDepth: stackLimit}, depth: 1}
	return e.shrinkVisited(ctx, vis, progArgs, env, body, onlyInline)
}

func (e *bodyEvaluator) expandMacro(ctx *compileContext, callLoc Srcloc, program *CompileForm, args *SExp) (*BodyForm, error) {
	var newHelpers []*HelperForm
	used := stringSet{}
	for _, h := range program.Helpers {
		newHelpers = append(newHelpers, h)
		used[string(h.Name())] = true
	}
	for _, h := range e.helpers {
		if !used[string(h.Name())] {
			newHelpers = append(newHelpers, h)
		}
	}
	end := NewCons(callLoc, program.Exp.ToSexp(), NewNil(callLoc))
	for _, h := range newHelpers {
		end = NewCons(callLoc, h.ToSexp(), end)
	}
	useBody := NewCons(callLoc, NewAtomString(callLoc, "mod"), NewCons(callLoc, program.Args, end))
	compiled, err := e.compileCode(ctx, false, useBody)
	if err != nil {
		return nil, err
	}
	return e.runPrim(callLoc, compiled, args)
}

func (e *bodyEvaluator) lookupPrim(l Srcloc, name []byte) (*SExp, bool) {
	if p, ok := e.prims[string(name)]; ok {
		return p, true
	}
	if len(name) == 1 {
		return NewAtom(l, name), true
	}
	return nil, false
}

func (e *bodyEvaluator) runPrim(callLoc Srcloc, prim, args *SExp) (*BodyForm, error) {
	res, err := runSexpLimit(e.prims, nil, prim, args, primRunLimit)
	if err != nil {
		var rf *RunFailure
		if errors.As(err, &rf) {
			if rf.Exn != nil {
				return nil, errAt(callLoc, "exception: "+rf.Exn.String())
			}
			return nil, errAt(callLoc, rf.Msg)
		}
		return nil, err
	}
	return quotedForm(res), nil
}

func (e *bodyEvaluator) compileCode(ctx *compileContext, inDefun bool, useBody *SExp) (*SExp, error) {
	updated := e.opts.withStdenv(!inDefun).withInDefun(inDefun).withFrontendOpt(false)
	return compileProgram(ctx, updated, useBody)
}

func (e *bodyEvaluator) getConstant(name []byte) *BodyForm {
	for _, h := range e.helpers {
		if h.Kind == HelperDefconstant && string(h.Const.Name) == string(name) {
			return h.Const.Body
		}
	}
	return nil
}
