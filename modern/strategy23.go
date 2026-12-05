package modern

import "math/big"

// strategy23 is clvm_tools_rs's Strategy23, the optimizer for steppings 23
// and above.
type strategy23 struct{}

func (strategy23) frontendOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error) {
	r := *cf
	r.Helpers = make([]*HelperForm, len(cf.Helpers))
	for i, h := range cf.Helpers {
		if h.Kind != HelperDefun {
			r.Helpers[i] = h
			continue
		}
		body, err := cseOptimizeBodyform(opts, h.Loc(), h.Name(), true, h.Defun.Body)
		if err != nil {
			return nil, err
		}
		nd := *h.Defun
		nd.Body = body
		r.Helpers[i] = defunHelper(h.Inline, &nd)
	}
	return &r, nil
}

func (s strategy23) postDesugarOptimization(opts *Opts, cf *CompileForm) (*CompileForm, error) {
	return deinlineOpt(newCompileContextWith(s), opts, cf)
}

func (strategy23) startOfCodegenOptimization(opts *Opts, s startOfCodegen) (startOfCodegen, error) {
	p := *s.program
	p.Helpers = make([]*HelperForm, len(s.program.Helpers))
	for i, h := range s.program.Helpers {
		if h.Kind != HelperDefun {
			p.Helpers[i] = h
			continue
		}
		body := h.Defun.Body
		if r := optimizeExpr(opts, s.cg, body); r != nil {
			body = r.form
		}
		nd := *h.Defun
		nd.Body = body
		p.Helpers[i] = defunHelper(h.Inline, &nd)
	}
	if r := optimizeExpr(opts, s.cg, p.Exp); r != nil {
		p.Exp = r.form
	}
	p.Helpers = computeLiveHelpers(opts, p.Helpers, p.Exp)
	return startOfCodegen{program: &p, cg: s.cg}, nil
}

func (strategy23) macroOptimization(_ *Opts, code *SExp) (*SExp, error) {
	return runOptimizer(code)
}

func optimizeUntilStable(opts *Opts, cg *PrimaryCodegen, body *BodyForm) *BodyForm {
	for {
		r := optimizeExpr(opts, cg, body)
		if r == nil {
			return body
		}
		changed := r.constant && !r.form.ToSexp().EqualTo(body.ToSexp())
		body = r.form
		if !changed {
			return body
		}
	}
}

func (strategy23) defunBodyOptimization(opts *Opts, cg *PrimaryCodegen, d *DefunData) (*BodyForm, error) {
	return optimizeUntilStable(opts, cg, d.Body), nil
}

func generatedCodeOptimize(code *SExp) *SExp {
	nullWorked, result := nullOptimization(code, true)
	doubleWorked, dbl := removeDoubleApply(result, true)
	briefWorked, brief := briefPathSelection(dbl)
	if nullWorked || doubleWorked || briefWorked {
		return brief
	}
	return code
}

func (strategy23) afterCodegenFunctionOptimize(_ *Opts, _ *HelperForm, code *SExp) (*SExp, error) {
	return generatedCodeOptimize(code), nil
}

func (strategy23) preFinalCodegenOptimize(opts *Opts, cg *PrimaryCodegen) (*BodyForm, error) {
	return optimizeUntilStable(opts, cg, cg.finalExpr), nil
}

func (strategy23) afterCodegenOutputOptimize(_ *Opts, g *SExp) (*SExp, error) {
	return generatedCodeOptimize(g), nil
}

// atomValueIs is clvm_tools_rs's AtomValue::Here match.
func atomValueIs(s *SExp, v []byte) bool {
	switch s.Kind {
	case Nil:
		return len(v) == 0
	case Atom, QuotedString:
		return string(s.Bytes) == string(v)
	case Integer:
		return string(u8FromNumber(s.Int)) == string(v)
	}
	return false
}

var (
	atomApply = []byte{2}
	atomQuote = []byte{1}
	atomIf    = []byte{3}
)

// changeDoubleToSingleApply: (a (q . P) 1 ...) is P.
func changeDoubleToSingleApply(s *SExp) (bool, *SExp) {
	if s.Kind == Cons && atomValueIs(s.First, atomApply) && s.Rest.Kind == Cons {
		prog, rest := s.Rest.First, s.Rest.Rest
		if prog.Kind == Cons && atomValueIs(prog.First, atomQuote) && rest.Kind == Cons && atomValueIs(rest.First, atomQuote) {
			return true, prog.Rest
		}
	}
	return false, s
}

// changeApplyDoubleQuote: (a (q 1 . B) ...) is (q . B).
func changeApplyDoubleQuote(s *SExp) (bool, *SExp) {
	if s.Kind == Cons && atomValueIs(s.First, atomApply) && s.Rest.Kind == Cons {
		prog := s.Rest.First
		if prog.Kind == Cons && atomValueIs(prog.First, atomQuote) && prog.Rest.Kind == Cons && atomValueIs(prog.Rest.First, atomQuote) {
			body := prog.Rest.Rest
			return true, primquote(body.Loc, body)
		}
	}
	return false, s
}

// collapseConstantCondition: (i C A B ...) with a constant C is A or B.
func collapseConstantCondition(s *SExp) (bool, *SExp) {
	if s.Kind == Cons && atomValueIs(s.First, atomIf) && s.Rest.Kind == Cons && s.Rest.Rest.Kind == Cons && s.Rest.Rest.Rest.Kind == Cons {
		cond, a, b := s.Rest.First, s.Rest.Rest.First, s.Rest.Rest.Rest.First
		if cond.Kind == Cons && atomValueIs(cond.First, atomQuote) {
			if truthy(cond.Rest) {
				return true, a
			}
			return true, b
		}
		if !truthy(cond) {
			return true, b
		}
	}
	return false, s
}

func removeDoubleApply(s *SExp, spine bool) (bool, *SExp) {
	if spine && s.Kind == Cons && atomValueIs(s.First, atomQuote) {
		return false, s
	}
	transformed := false
	for again := true; again; {
		if s.Kind != Cons {
			break
		}
		ac, na := removeDoubleApply(s.First, true)
		bc, nb := removeDoubleApply(s.Rest, false)
		result := NewCons(s.Loc, na, nb)
		if spine {
			dq, r1 := changeApplyDoubleQuote(result)
			un, r2 := changeDoubleToSingleApply(r1)
			cc, r3 := collapseConstantCondition(r2)
			again = ac || bc || dq || un || cc
			s = r3
		} else {
			again = ac || bc
			s = result
		}
		transformed = transformed || again
	}
	return transformed, s
}

func isAtomByte(a *SExp, b byte) bool {
	at := a.Atomize()
	return at.Kind == Atom && len(at.Bytes) == 1 && at.Bytes[0] == b
}

func briefPathSelectionSingle(body *SExp) (bool, *SExp) {
	orig := body
	found := 0
	target := big.NewInt(1)
	for {
		lst, ok := body.ProperList()
		if !ok || len(lst) != 2 || isAtomByte(lst[0], 1) {
			break
		}
		first := isAtomByte(lst[0], 5)
		if !first && !isAtomByte(lst[0], 6) {
			break
		}
		found++
		target.Lsh(target, 1)
		if !first {
			target.Add(target, bigOne)
		}
		body = lst[1]
	}
	if found > 0 && body.Kind == Integer {
		return true, NewInteger(body.Loc, composePaths(body.Int, target))
	}
	return false, orig
}

// briefPathSelection turns (f (r ... N)) into a single path.
func briefPathSelection(body *SExp) (bool, *SExp) {
	if changed, nb := briefPathSelectionSingle(body); changed {
		return true, nb
	}
	lst, ok := body.ProperList()
	if !ok || len(lst) < 2 || isAtomByte(lst[0], 1) {
		return false, body
	}
	end := NewNil(body.Loc)
	updated := false
	for i := len(lst) - 1; i >= 0; i-- {
		m, a := briefPathSelection(lst[i])
		updated = updated || m
		end = NewCons(body.Loc, a, end)
	}
	return updated, end
}
