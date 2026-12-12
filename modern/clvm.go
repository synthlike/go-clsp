package modern

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"sync"

	clvm "github.com/synthlike/go-clvm"
)

// newStyleInt is clvm_tools_rs's NewStyleIntConversion setting: whether
// integer conversions follow the int_fix dialect flag's corrected rules.
// It is process-wide in clvm_tools_rs (a thread local defaulting to true);
// here compileMu serializes compilations so that it can be too.
var (
	newStyleInt = true
	compileMu   sync.Mutex
)

// withIntConversion sets newStyleInt for the duration of f.
func withIntConversion(v bool, f func()) {
	old := newStyleInt
	newStyleInt = v
	defer func() { newStyleInt = old }()
	f()
}

// RunFailure is an error from the compiler's evaluator: a RunErr, or an
// exception (RunExn) raised by x.
type RunFailure struct {
	Loc Srcloc
	Msg string
	Exn *SExp // set for an (x ...) raise
}

func (e *RunFailure) Error() string {
	if e.Exn != nil {
		return fmt.Sprintf("%s: throw(x) %s", e.Loc, e.Exn)
	}
	return fmt.Sprintf("%s: %s", e.Loc, e.Msg)
}

// toCompileErr is CompileErr::from(RunFailure); other errors pass through.
func toCompileErr(err error) error {
	var rf *RunFailure
	if errors.As(err, &rf) {
		if rf.Exn != nil {
			return errAt(rf.Loc, "Runtime exception: "+rf.Exn.String())
		}
		return errAt(rf.Loc, "Runtime error: "+rf.Msg)
	}
	return err
}

// toRunFailure is RunFailure::from(CompileErr); other errors pass through.
func toRunFailure(err error) error {
	var ce *CompileErr
	if errors.As(err, &ce) {
		return runErr(ce.Loc, ce.Msg)
	}
	return err
}

func runErr(l Srcloc, msg string) *RunFailure { return &RunFailure{Loc: l, Msg: msg} }

// primOverride lets the preprocessor add operators to the evaluator.
type primOverride interface {
	tryHandle(head, context, tail *SExp) (*SExp, error)
}

type stepKind uint8

const (
	stepDone stepKind = iota
	stepOpResult
	stepOp
	stepStep
)

// runStep is one state of the evaluator.
type runStep struct {
	kind    stepKind
	loc     Srcloc  // Done, OpResult
	sexp    *SExp   // Done/OpResult value, Op head, Step expression
	context *SExp   // Op, Step
	tail    *SExp   // Op: evaluated arguments so far
	rest    []*SExp // Op: arguments left to evaluate
	hasRest bool    // Op: whether rest is Some
	parent  *runStep
}

func (s *runStep) stepLoc() Srcloc {
	if s.kind == stepDone || s.kind == stepOpResult {
		return s.loc
	}
	return s.sexp.Loc
}

func choosePath(l Srcloc, orig, p *big.Int, all, context *SExp) (*SExp, error) {
	two := big.NewInt(2)
	for {
		if p.Cmp(big.NewInt(1)) == 0 {
			return context, nil
		}
		if context.Kind != Cons {
			return nil, runErr(l, fmt.Sprintf("bad path %s in %s", orig, all))
		}
		l = context.Loc
		if new(big.Int).Mod(p, two).Sign() == 0 {
			context = context.First
		} else {
			context = context.Rest
		}
		p = new(big.Int).Quo(p, two)
	}
}

// evaluator holds what a run needs: the operator names, the CLVM
// allocator for primitive operators, and the preprocessor's extensions.
type evaluator struct {
	a        *clvm.Allocator
	prims    map[string]*SExp
	override primOverride
}

func (ev *evaluator) translateHead(sexp, context *SExp) (*SExp, error) {
	switch sexp.Kind {
	case Nil:
		return nil, runErr(sexp.Loc, "cannot apply nil")
	case QuotedString:
		return ev.translateHead(NewAtom(sexp.Loc, sexp.Bytes), context)
	case Atom:
		if v, ok := ev.prims[string(sexp.Bytes)]; ok {
			return v.WithLoc(sexp.Loc), nil
		}
		return ev.translateHead(NewInteger(sexp.Loc, numberFromU8(sexp.Bytes)), context)
	case Integer:
		if v, ok := ev.prims[string(u8FromNumber(sexp.Int))]; ok {
			return v.WithLoc(sexp.Loc), nil
		}
		return sexp, nil
	}
	if sexp.Rest.Kind == Nil {
		return ev.run(sexp, context, -1)
	}
	return nil, runErr(sexp.Loc, fmt.Sprintf("Unexpected head form in clvm %s", sexp))
}

func evalArgs(head, sexp0, context *SExp, parent *runStep) (*runStep, error) {
	var list []*SExp
	sexp := sexp0
	for sexp.Kind == Cons {
		list = append(list, sexp.First)
		sexp = sexp.Rest
	}
	if truthy(sexp) {
		return nil, runErr(sexp.Loc, fmt.Sprintf("bad argument list %s %s", sexp0, context))
	}
	return &runStep{kind: stepOp, sexp: head, context: context, tail: sexp, rest: list, hasRest: true, parent: parent}, nil
}

// integerAtomBytesWith is how an Integer becomes CLVM atom bytes.
func integerAtomBytesWith(v *big.Int, intFix bool) []byte {
	if intFix && v.Sign() == 0 {
		return nil
	}
	return u8FromNumber(v)
}

// integerAtomBytes is how an Integer becomes CLVM atom bytes under the
// current compilation's newStyleInt setting.
func integerAtomBytes(v *big.Int) []byte {
	return integerAtomBytesWith(v, newStyleInt)
}

// convertToClvm converts an s-expression to a CLVM node under the current
// compilation's newStyleInt setting.
func convertToClvm(a *clvm.Allocator, s *SExp) (clvm.NodePtr, error) {
	return convertToClvmWith(a, s, newStyleInt)
}

func convertToClvmWith(a *clvm.Allocator, s *SExp, intFix bool) (clvm.NodePtr, error) {
	switch s.Kind {
	case Nil:
		return clvm.Nil, nil
	case Atom, QuotedString:
		n, err := a.NewAtom(s.Bytes)
		if err != nil {
			return clvm.Nil, runErr(s.Loc, fmt.Sprintf("failed to alloc atom %s", s))
		}
		return n, nil
	case Integer:
		n, err := a.NewAtom(integerAtomBytesWith(s.Int, intFix))
		if err != nil {
			return clvm.Nil, runErr(s.Loc, fmt.Sprintf("failed to alloc integer %s", s))
		}
		return n, nil
	}
	f, err := convertToClvmWith(a, s.First, intFix)
	if err != nil {
		return clvm.Nil, err
	}
	r, err := convertToClvmWith(a, s.Rest, intFix)
	if err != nil {
		return clvm.Nil, err
	}
	n, err := a.NewPair(f, r)
	if err != nil {
		return clvm.Nil, runErr(s.First.Loc, fmt.Sprintf("failed to alloc cons %s", s))
	}
	return n, nil
}

// ConvertFromClvm converts a CLVM node to an s-expression located at loc,
// choosing integers for atoms in canonical integer form.
func ConvertFromClvm(a *clvm.Allocator, loc Srcloc, n clvm.NodePtr) *SExp {
	return convertFromClvmWith(a, loc, n, true)
}

func convertFromClvm(a *clvm.Allocator, loc Srcloc, n clvm.NodePtr) *SExp {
	return convertFromClvmWith(a, loc, n, newStyleInt)
}

func convertFromClvmWith(a *clvm.Allocator, loc Srcloc, n clvm.NodePtr, intFix bool) *SExp {
	if f, r, ok := a.Pair(n); ok {
		return NewCons(loc, convertFromClvmWith(a, loc, f, intFix), convertFromClvmWith(a, loc, r, intFix))
	}
	data := append([]byte(nil), a.Atom(n)...)
	if len(data) == 0 {
		return NewNil(loc)
	}
	i := numberFromU8(data)
	if string(u8FromNumber(i)) == string(data) {
		if intFix && len(data) == 1 && data[0] == 0 {
			return NewQuoted(loc, 'x', data)
		}
		return NewInteger(loc, i)
	}
	if intFix && !printable(data, true) {
		return NewQuoted(loc, 'x', data)
	}
	return NewAtom(loc, data)
}

func generateArgumentRefs(start *big.Int, s *SExp) *SExp {
	if s.Kind != Cons {
		return s
	}
	next := new(big.Int).Add(big.NewInt(1), new(big.Int).Mul(big.NewInt(2), start))
	return NewCons(s.Loc, NewInteger(s.First.Loc, start), generateArgumentRefs(next, s.Rest))
}

// evalErrText is how clvm_tools_rs shows a clvm_rs error: the message of an
// internal error, otherwise the error's text.
func evalErrText(err error) string {
	var e *clvm.EvalErr
	if errors.As(err, &e) && e.Kind == clvm.KindInternal {
		return e.Msg
	}
	return err.Error()
}

// latestDialect is clvm_tools_rs's default runner at the latest operator
// version.
var latestDialect = clvm.NewChiaDialect(clvm.NoUnknownOps | clvm.EnableKeccakOpsOutsideGuard)

func (ev *evaluator) applyOp(l Srcloc, head, args *SExp) (*SExp, error) {
	wrapped := NewCons(l, NewNil(l), args)
	app := NewCons(l, head, generateArgumentRefs(big.NewInt(5), args))
	capp, err := convertToClvm(ev.a, app)
	if err != nil {
		return nil, err
	}
	cargs, err := convertToClvm(ev.a, wrapped)
	if err != nil {
		return nil, err
	}
	r, err := clvm.RunProgram(ev.a, latestDialect, capp, cargs, 0)
	if err != nil {
		return nil, runErr(head.Loc, fmt.Sprintf("%s in %s %s", evalErrText(err), app, wrapped))
	}
	return convertFromClvm(ev.a, head.Loc, r.Node), nil
}

// atomValue is an atom's numeric value.
func atomValue(s *SExp) (*big.Int, error) {
	switch s.Kind {
	case Integer:
		return s.Int, nil
	case Nil:
		return new(big.Int), nil
	case QuotedString, Atom:
		return numberFromU8(s.Bytes), nil
	}
	return nil, runErr(s.Loc, fmt.Sprintf("cons is not a number %s", s))
}

// truthy is clvm_tools_rs's truthiness test, which depends on the
// integer conversion setting.
func truthy(s *SExp) bool {
	if newStyleInt && (s.Kind == Atom || s.Kind == QuotedString) {
		return len(s.Bytes) != 0
	}
	v, err := atomValue(s)
	if err != nil {
		return true
	}
	return v.Sign() != 0
}

func combine(a, b *runStep) *runStep {
	for {
		if a.kind != stepDone {
			return a
		}
		switch b.kind {
		case stepDone:
			return &runStep{kind: stepDone, loc: a.loc, sexp: a.sexp}
		case stepOp:
			if b.hasRest {
				return &runStep{kind: stepOp, sexp: b.sexp, context: b.context,
					tail: NewCons(a.loc, a.sexp, b.tail), rest: b.rest, hasRest: true, parent: b.parent}
			}
			b = b.parent
		case stepStep:
			b = b.parent
		default:
			return a
		}
	}
}

// flattenSignedInt reads a number's two's complement bytes as unsigned.
func flattenSignedInt(v *big.Int) *big.Int {
	b := u8FromNumber(v)
	return new(big.Int).SetBytes(b)
}

func opResult(l Srcloc, v *SExp, parent *runStep) *runStep {
	return &runStep{kind: stepOpResult, loc: l, sexp: v, parent: parent}
}

func (ev *evaluator) step(step0 *runStep) (*runStep, error) {
	step := step0
	switch step0.kind {
	case stepOpResult:
		return combine(&runStep{kind: stepDone, loc: step0.loc, sexp: step0.sexp}, step0.parent), nil
	case stepDone:
	case stepStep:
		sexp, context, parent := step0.sexp, step0.context, step0.parent
		switch sexp.Kind {
		case QuotedString, Atom:
			// looked up as a path on the next step
			step = &runStep{kind: stepStep, sexp: NewInteger(sexp.Loc, numberFromU8(sexp.Bytes)), context: context, parent: parent}
		case Integer:
			flat := flattenSignedInt(sexp.Int)
			v, err := choosePath(sexp.Loc, flat, flat, context, context)
			if err != nil {
				return nil, err
			}
			return opResult(sexp.Loc, v, step0), nil
		case Nil:
			return opResult(sexp.Loc, sexp, step0), nil
		case Cons:
			h, err := ev.translateHead(sexp.First, context)
			if err != nil {
				return nil, err
			}
			head := h.WithLoc(sexp.Loc)
			v, err := atomValue(head)
			if err != nil {
				return nil, err
			}
			if v.Cmp(big.NewInt(1)) == 0 {
				step = &runStep{kind: stepDone, loc: sexp.Loc, sexp: sexp.Rest}
			} else {
				step, err = evalArgs(head, sexp.Rest, context, parent)
				if err != nil {
					return nil, err
				}
			}
		}
	case stepOp:
		if step0.hasRest {
			if n := len(step0.rest); n > 0 {
				x := step0.rest[n-1]
				step = &runStep{kind: stepStep, sexp: x, context: step0.context,
					parent: &runStep{kind: stepOp, sexp: step0.sexp, context: step0.context,
						tail: step0.tail, rest: step0.rest[:n-1], hasRest: true, parent: step0.parent}}
			} else {
				step = &runStep{kind: stepOp, sexp: step0.sexp, context: step0.context,
					tail: step0.tail, parent: step0.parent}
			}
			break
		}
		r, err := ev.doOp(step0)
		if err != nil || r.kind == stepOpResult {
			return r, err
		}
		step = r
	}
	return combine(step, step0), nil
}

func (ev *evaluator) doOp(step0 *runStep) (*runStep, error) {
	head, context, tail, parent := step0.sexp, step0.context, step0.tail, step0.parent
	aval, err := atomValue(head)
	if err != nil {
		return nil, err
	}
	var wanted int
	var op string
	switch {
	case aval.Cmp(big.NewInt(3)) == 0:
		wanted, op = 3, "i (primitive if)"
	case aval.Cmp(big.NewInt(2)) == 0:
		wanted, op = 2, "apply"
	case aval.Cmp(big.NewInt(4)) == 0:
		wanted, op = 2, "cons"
	case aval.Cmp(big.NewInt(5)) == 0:
		wanted, op = 1, "first"
	case aval.Cmp(big.NewInt(6)) == 0:
		wanted, op = 1, "rest"
	default:
		wanted, op = -1, fmt.Sprintf("operator %s", aval)
	}
	if ev.override != nil {
		res, err := ev.override.tryHandle(head, context, tail)
		if err != nil {
			return nil, err
		}
		if res != nil {
			return opResult(res.Loc, res, parent), nil
		}
	}
	l, ok := tail.ProperList()
	if !ok {
		return nil, runErr(tail.Loc, fmt.Sprintf("Bad arguments given to cons %s", tail))
	}
	if wanted != -1 && len(l) != wanted {
		return nil, runErr(tail.Loc, fmt.Sprintf("Wrong number of parameters to %s: %s", op, tail))
	}
	switch aval.Int64() {
	case 3:
		if aval.IsInt64() {
			outcome := l[2]
			if truthy(l[0]) {
				outcome = l[1]
			}
			return &runStep{kind: stepDone, loc: outcome.Loc, sexp: outcome}, nil
		}
	case 4:
		if aval.IsInt64() {
			return opResult(head.Loc, NewCons(head.Loc, l[0], l[1]), step0), nil
		}
	case 5, 6:
		if aval.IsInt64() {
			if l[0].Kind != Cons {
				return nil, runErr(tail.Loc, fmt.Sprintf("Cons expected for %s, got %s", op, tail))
			}
			v := l[0].First
			if aval.Int64() == 6 {
				v = l[0].Rest
			}
			return opResult(v.Loc, v, step0), nil
		}
	case 2:
		if aval.IsInt64() {
			return &runStep{kind: stepStep, sexp: l[0], context: l[1], parent: parent}, nil
		}
	}
	res, err := ev.applyOp(head.Loc, head, tail)
	if err != nil {
		return nil, err
	}
	return opResult(head.Loc, res, step0), nil
}

// run evaluates sexp on context, stopping after iterLimit steps if it is
// not negative.
func (ev *evaluator) run(sexp, context *SExp, iterLimit int) (*SExp, error) {
	step := &runStep{kind: stepStep, sexp: sexp, context: context,
		parent: &runStep{kind: stepDone, loc: sexp.Loc, sexp: sexp}}
	for iters := 0; ; iters++ {
		if iterLimit >= 0 && iterLimit <= iters {
			return nil, runErr(step.sexpOf().Loc, "timeout")
		}
		var err error
		step, err = ev.step(step)
		if err != nil {
			return nil, err
		}
		if step.kind == stepDone {
			return step.sexp, nil
		}
	}
}

func (s *runStep) sexpOf() *SExp { return s.sexp }

// newEvaluator makes an evaluator using prims and an optional extension.
func newEvaluator(prims map[string]*SExp, override primOverride) *evaluator {
	return &evaluator{a: clvm.NewAllocator(), prims: prims, override: override}
}

// runSexp is clvm_tools_rs's compiler::clvm::run.
func runSexp(prims map[string]*SExp, override primOverride, sexp, context *SExp) (*SExp, error) {
	return newEvaluator(prims, override).run(sexp, context, -1)
}

func sha256treeFromAtom(v []byte) []byte {
	h := sha256.New()
	h.Write([]byte{1})
	h.Write(v)
	return h.Sum(nil)
}

// Sha256tree is the tree hash of an s-expression.
func Sha256tree(s *SExp) []byte {
	return sha256treeWith(s, true)
}

func sha256tree(s *SExp) []byte {
	return sha256treeWith(s, newStyleInt)
}

func sha256treeWith(s *SExp, intFix bool) []byte {
	switch s.Kind {
	case Cons:
		h := sha256.New()
		h.Write([]byte{2})
		h.Write(sha256treeWith(s.First, intFix))
		h.Write(sha256treeWith(s.Rest, intFix))
		return h.Sum(nil)
	case Nil:
		return sha256treeFromAtom(nil)
	case Integer:
		return sha256treeFromAtom(integerAtomBytesWith(s.Int, intFix))
	}
	return sha256treeFromAtom(s.Bytes)
}

// defaultPrimMap is the operator name table.
func defaultPrimMap() map[string]*SExp {
	m := make(map[string]*SExp, len(primNames))
	for _, p := range primNames {
		m[p.name] = NewInt(primLoc(), p.op)
	}
	return m
}
