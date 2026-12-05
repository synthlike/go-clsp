package modern

import (
	"errors"
	"fmt"

	clvm "github.com/synthlike/go-clvm"
)

const (
	constFoldLimit = 10000000
	maxStepping    = 26
)

// ClassicOptimizeHook runs the classic optimizer (clvm_tools_rs's
// optimize_sexp) on a CLVM program. The root package sets it.
var ClassicOptimizeHook func(a *clvm.Allocator, n clvm.NodePtr) (clvm.NodePtr, error)

// optimization is a dialect's optimization strategy: the hooks the
// compiler calls at each stage.
type optimization interface {
	frontendOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error)
	postDesugarOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error)
	startOfCodegenOptimization(opts *Opts, s startOfCodegen) (startOfCodegen, error)
	afterCodegenOutputOptimize(opts *Opts, g *SExp) (*SExp, error)
	macroOptimization(opts *Opts, code *SExp) (*SExp, error)
	defunBodyOptimization(opts *Opts, cg *PrimaryCodegen, d *DefunData) (*BodyForm, error)
	afterCodegenFunctionOptimize(opts *Opts, h *HelperForm, code *SExp) (*SExp, error)
	preFinalCodegenOptimize(opts *Opts, cg *PrimaryCodegen) (*BodyForm, error)
}

func getOptimizer(loc Srcloc, opts *Opts) (optimization, error) {
	if s := opts.Dialect.Stepping; s != 0 {
		if s < 21 {
			return nil, errAt(loc, fmt.Sprintf("minimum language stepping is 21, %d specified", s))
		} else if s > maxStepping {
			return nil, errAt(loc, fmt.Sprintf("maximum language stepping is %d at this time, %d specified", maxStepping, s))
		} else if s >= optStrategyBaseStepping && opts.Optimize {
			return strategy23{}, nil
		}
	}
	return existingStrategy{}, nil
}

func isAtForm(head *BodyForm) bool {
	return head.Kind == BodyValue && head.Sexp.Kind == Atom && string(head.Sexp.Bytes) == "@"
}

func isNotCondition(bf *BodyForm) *BodyForm {
	if bf.Kind == BodyCall && bf.Tail == nil && len(bf.Args) == 2 && isNotAtom(bf.Args[0].ToSexp()) {
		return bf.Args[1]
	}
	return nil
}

func conditionInvertOptimize(opts *Opts, loc Srcloc, forms []*BodyForm) *BodyForm {
	if opts.Dialect.Stepping >= 23 {
		if len(forms) != 4 || !isIAtom(forms[0].ToSexp()) {
			return nil
		}
		if cond := isNotCondition(forms[1]); cond != nil {
			return callForm(loc, []*BodyForm{forms[0], cond, forms[3], forms[2]}, nil)
		}
	}
	return nil
}

type optResult struct {
	constant bool
	form     *BodyForm
}

func optimizeArgs(opts *Opts, cg *PrimaryCodegen, args []*BodyForm) ([]optResult, bool) {
	constant := true
	out := make([]optResult, len(args))
	for i, a := range args {
		if r := optimizeExpr(opts, cg, a); r != nil {
			constant = constant && r.constant
			out[i] = *r
		} else {
			constant = false
			out[i] = optResult{false, a}
		}
	}
	return out, constant
}

func constantFunResult(opts *Opts, cg *PrimaryCodegen, call *callSpec) *BodyForm {
	if opts.Dialect.Stepping < 23 {
		return nil
	}
	args, constant := optimizeArgs(opts, cg, call.args[1:])
	var tail *optResult
	if call.tail != nil {
		r := optimizeExpr(opts, cg, call.tail)
		if r != nil {
			constant = constant && r.constant
			tail = r
		} else {
			constant = false
			tail = &optResult{false, call.tail}
		}
	}
	if !constant {
		return nil
	}
	loc := call.loc
	toCompile := &CompileForm{
		Loc:     loc,
		Helpers: cg.originalHelpers,
		Args:    NewAtomString(loc, "__ARGS__"),
		Exp: callForm(loc, []*BodyForm{
			valueForm(NewAtom(loc, []byte{2})),
			valueForm(NewAtom(loc, call.name)),
			valueForm(NewAtomString(loc, "__ARGS__")),
		}, nil),
	}
	if opts.modulePhase != nil {
		// only what the function depends on; the module's phases handle
		// constant observation of the rest
		g := newDepgraph(toCompile, true)
		dependedOn := stringSet{}
		g.getFullDependsOn(dependedOn, string(call.name))
		var hs []*HelperForm
		for _, h := range cg.originalHelpers {
			if dependedOn[string(h.Name())] {
				hs = append(hs, h)
			}
		}
		toCompile.Helpers = hs
	}
	optimizer, err := getOptimizer(loc, opts)
	if err != nil {
		return nil
	}
	compiled, err := codegen(newCompileContextWith(optimizer), opts, toCompile)
	if err != nil {
		return nil
	}
	reified := NewNil(loc)
	if tail != nil {
		if reified, err = dequote(loc, tail.form); err != nil {
			return nil
		}
	}
	for i := len(args) - 1; i >= 0; i-- {
		u, err := dequote(loc, args[i].form)
		if err != nil {
			return nil
		}
		reified = NewCons(loc, u, reified)
	}
	return callForm(loc, []*BodyForm{
		valueForm(NewAtom(loc, []byte{2})),
		quotedForm(compiled),
		quotedForm(reified),
	}, nil)
}

// optimizeExpr is clvm_tools_rs's optimize_expr: nil, or whether the result
// is constant and the optimized form.
func optimizeExpr(opts *Opts, cg *PrimaryCodegen, body *BodyForm) *optResult {
	switch body.Kind {
	case BodyQuoted:
		return &optResult{true, body}
	case BodyCall:
		l, forms := body.CallLoc, body.Args
		if len(forms) == 0 {
			return &optResult{true, body}
		} else if isAtForm(forms[0]) {
			return nil
		}
		if forms[0].Kind != BodyValue {
			return nil
		}
		var al Srcloc
		var an []byte
		switch h := forms[0].Sexp; h.Kind {
		case Integer:
			al, an = h.Loc, u8FromNumber(h.Int)
		case QuotedString, Atom:
			al, an = h.Loc, h.Bytes
		default:
			return nil
		}
		ct, err := getCallable(opts, cg, l, NewAtom(al, an))
		if err != nil {
			return nil
		}
		switch ct.kind {
		case callDefun:
			ci := constantFunResult(opts, cg, &callSpec{loc: ct.loc, name: an, args: forms, tail: body.Tail, original: body})
			if ci == nil {
				return nil
			}
			if r := optimizeExpr(opts, cg, ci); r != nil {
				return &optResult{true, r.form}
			}
			return &optResult{true, ci}
		case callPrim:
			if ni := conditionInvertOptimize(opts, ct.loc, forms); ni != nil {
				if r := optimizeExpr(opts, cg, ni); r != nil {
					return &optResult{true, r.form}
				}
				return &optResult{true, ni}
			}
			args, constant := optimizeArgs(opts, cg, forms[1:])
			list := []*BodyForm{forms[0]}
			for _, a := range args {
				list = append(list, a.form)
			}
			code := callForm(ct.loc, list, nil)
			if constant {
				x, err := runSexpLimit(opts.primMap, nil, code.ToSexp(), NewNil(ct.loc), constFoldLimit)
				if err != nil {
					return &optResult{false, code}
				}
				return &optResult{true, quotedForm(x)}
			}
			return &optResult{false, code}
		}
		return nil
	case BodyValue:
		if body.Sexp.Kind == Integer {
			return &optResult{true, quotedForm(NewInteger(body.Sexp.Loc, body.Sexp.Int))}
		}
	case BodyMod:
		if opts.Dialect.Stepping >= 23 {
			optimizer, err := getOptimizer(body.CallLoc, opts)
			if err != nil {
				return nil
			}
			compiled, err := doModCodegen(newCompileContextWith(optimizer), opts, body.Mod)
			if err != nil {
				return nil
			}
			if c := compiled.code; c.Kind == Cons && c.First.Kind == Atom && string(c.First.Bytes) == "\x01" {
				return &optResult{true, quotedForm(c.Rest)}
			}
		}
	}
	return nil
}

// nullOptimization replaces quoted nils with plain nil.
func nullOptimization(sexp *SExp, spine bool) (bool, *SExp) {
	if sexp.Kind == Cons {
		a, b := sexp.First, sexp.Rest
		if at := a.Atomize(); at.Kind == Atom && (string(at.Bytes) == "\x01" || string(at.Bytes) == "q") && !spine {
			empty := false
			switch b.Kind {
			case Atom, QuotedString:
				empty = len(b.Bytes) == 0
			case Integer:
				empty = b.Int.Sign() == 0
			case Nil:
				empty = true
			}
			if empty {
				return true, b
			}
			return false, sexp
		}
		oa, na := nullOptimization(a, false)
		ob, nb := nullOptimization(b, true)
		if oa || ob {
			return true, NewCons(sexp.Loc, na, nb)
		}
	}
	return false, sexp
}

func feOpt(ctx *compileContext, opts *Opts, cf *CompileForm) (*CompileForm, error) {
	ev := newBodyEvaluator(opts, cf.Helpers)
	var optimized []*HelperForm
	for _, h := range cf.Helpers {
		if h.Kind != HelperDefun {
			optimized = append(optimized, h)
			continue
		}
		env := map[string]*BodyForm{}
		buildReflexCaptures(env, h.Defun.Args)
		body, err := ev.shrinkBodyform(ctx, h.Defun.Args, env, h.Defun.Body, true, evalStackLimit)
		if err != nil {
			return nil, err
		}
		nd := *h.Defun
		nd.Body = body
		optimized = append(optimized, defunHelper(h.Inline, &nd))
	}
	nev := newBodyEvaluator(opts, optimized)
	shrunk, err := nev.shrinkBodyform(ctx, NewNil(cf.Args.Loc), map[string]*BodyForm{}, cf.Exp, true, evalStackLimit)
	if err != nil {
		return nil, err
	}
	r := *cf
	r.Helpers = optimized
	r.Exp = shrunk
	return &r, nil
}

// runOptimizer runs the classic optimizer on r.
func runOptimizer(r *SExp) (*SExp, error) {
	a := clvm.NewAllocator()
	n, err := convertToClvm(a, r)
	if err != nil {
		var rf *RunFailure
		if errors.As(err, &rf) {
			if rf.Exn != nil {
				return nil, errAt(rf.Loc, fmt.Sprintf("exception %s\n", rf.Exn))
			}
			return nil, errAt(rf.Loc, rf.Msg)
		}
		return nil, err
	}
	if ClassicOptimizeHook == nil {
		return nil, errAt(r.Loc, "no classic optimizer")
	}
	o, err := ClassicOptimizeHook(a, n)
	if err != nil {
		return nil, errAt(r.Loc, evalErrText(err))
	}
	return ConvertFromClvm(a, r.Loc, o), nil
}

// existingStrategy optimizes as clvm_tools_rs does for steppings 21 and 22
// (and 23 and above without optimization).
type existingStrategy struct{}

func (existingStrategy) frontendOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error) {
	if opts.FrontendOpt && !(opts.Dialect.Stepping > 22) {
		return feOpt(newCompileContextWith(existingStrategy{}), opts, cf)
	}
	return cf, nil
}

func (s existingStrategy) postDesugarOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error) {
	if opts.FrontendOpt && opts.Dialect.Stepping > 22 {
		return deinlineOpt(newCompileContextWith(s), opts, cf)
	}
	return cf, nil
}

func (existingStrategy) startOfCodegenOptimization(_ *Opts, s startOfCodegen) (startOfCodegen, error) {
	return s, nil
}

func (existingStrategy) macroOptimization(opts *Opts, code *SExp) (*SExp, error) {
	if opts.Optimize {
		return runOptimizer(code)
	}
	return code, nil
}

func (existingStrategy) defunBodyOptimization(opts *Opts, cg *PrimaryCodegen, d *DefunData) (*BodyForm, error) {
	if opts.Optimize {
		if r := optimizeExpr(opts, cg, d.Body); r != nil {
			return r.form, nil
		}
	}
	return d.Body, nil
}

func (existingStrategy) afterCodegenFunctionOptimize(opts *Opts, h *HelperForm, code *SExp) (*SExp, error) {
	if opts.Optimize && h != nil {
		return runOptimizer(code)
	}
	return code, nil
}

func (existingStrategy) preFinalCodegenOptimize(opts *Opts, cg *PrimaryCodegen) (*BodyForm, error) {
	if opts.Optimize {
		if r := optimizeExpr(opts, cg, cg.finalExpr); r != nil {
			return r.form, nil
		}
	}
	return cg.finalExpr, nil
}

func (existingStrategy) afterCodegenOutputOptimize(opts *Opts, g *SExp) (*SExp, error) {
	if opts.FrontendOpt && opts.Dialect.Stepping > 22 {
		if did, o := nullOptimization(g, false); did {
			return o, nil
		}
	}
	return g, nil
}
