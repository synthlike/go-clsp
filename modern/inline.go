package modern

import (
	"fmt"
	"math/big"
)

func applyFn(loc Srcloc, name string, expr *BodyForm) *BodyForm {
	return callForm(loc, []*BodyForm{valueForm(NewAtomString(loc, name)), expr}, nil)
}

func atForm(loc Srcloc, path *big.Int) *BodyForm {
	return applyFn(loc, "@", valueForm(NewInteger(loc, path)))
}

// synthesizeArgs makes the argument expressions that pass an inline
// function's own arguments through: (@ 5), (@ 11), ... and a tail.
func synthesizeArgs(arg *SExp) ([]*BodyForm, *BodyForm) {
	start := big.NewInt(5)
	tail := big.NewInt(1)
	var result []*BodyForm
	for {
		switch arg.Kind {
		case Cons:
			result = append(result, atForm(arg.Loc, new(big.Int).Set(start)))
			tail = new(big.Int).Or(bigOne, new(big.Int).Mul(bigTwo, tail))
			start = new(big.Int).Add(bigOne, new(big.Int).Mul(start, bigTwo))
			arg = arg.Rest
		case Atom:
			return result, atForm(arg.Loc, tail)
		default:
			return result, nil
		}
	}
}

func enlistRemainingArgs(loc Srcloc, argChoice int, args []*BodyForm, tail *BodyForm) *BodyForm {
	result := tail
	if result == nil {
		result = valueForm(NewNil(loc))
	}
	for i := len(args) - 1; i >= argChoice; i-- {
		result = callForm(loc, []*BodyForm{valueForm(NewInt(loc, 4)), args[i], result}, nil)
	}
	return result
}

func pickValueFromArgElement(match *SExp, provided *BodyForm, apply func(*BodyForm) *BodyForm, name []byte) *BodyForm {
	switch match.Kind {
	case Cons:
		l := match.Loc
		if capture, children, ok := isAtCapture(match.First, match.Rest); ok {
			if string(capture) == string(name) {
				return apply(provided)
			}
			return pickValueFromArgElement(children, provided, apply, name)
		}
		if a := pickValueFromArgElement(match.First, provided, func(x *BodyForm) *BodyForm {
			return applyFn(l, "f", apply(x))
		}, name); a != nil {
			return a
		}
		return pickValueFromArgElement(match.Rest, provided, func(x *BodyForm) *BodyForm {
			return applyFn(l, "r", apply(x))
		}, name)
	case Atom:
		if string(match.Bytes) == string(name) {
			return apply(provided)
		}
	}
	return nil
}

func identityForm(x *BodyForm) *BodyForm { return x }

func chooseArgFromListOrTail(callsite Srcloc, args []*BodyForm, tail *BodyForm, index int) (*BodyForm, error) {
	if index >= len(args) {
		if tail != nil {
			shift := uint(index - len(args))
			two := new(big.Int).Lsh(bigTwo, shift)
			low := new(big.Int).Sub(two, bigOne)
			low.Rsh(low, 2)
			path := new(big.Int).Or(two, low)
			return callForm(callsite, []*BodyForm{
				valueForm(NewInt(tail.Loc(), 2)),
				valueForm(NewInteger(tail.Loc(), path)),
				tail,
			}, nil), nil
		}
		return nil, errAt(callsite, fmt.Sprintf("Lookup for argument %d that wasn't passed", index+1))
	}
	return args[index], nil
}

func argLookup(callsite Srcloc, match *SExp, args []*BodyForm, tail *BodyForm, name []byte) (*BodyForm, error) {
	argChoice := 0
	for {
		if match.Kind == Cons {
			provided, err := chooseArgFromListOrTail(callsite, args, tail, argChoice)
			if err != nil {
				return nil, err
			}
			if x := pickValueFromArgElement(match.First, provided, identityForm, name); x != nil {
				return x, nil
			}
			argChoice++
			match = match.Rest
			continue
		}
		if argChoice > len(args) && tail != nil {
			underflow := uint(argChoice - len(args))
			tailPath := new(big.Int).Sub(new(big.Int).Lsh(bigTwo, underflow), bigOne)
			tail = callForm(tail.Loc(), []*BodyForm{
				valueForm(NewInt(tail.Loc(), 2)),
				valueForm(NewInteger(tail.Loc(), tailPath)),
				tail,
			}, nil)
		}
		tailList := enlistRemainingArgs(match.Loc, argChoice, args, tail)
		return pickValueFromArgElement(match, tailList, identityForm, name), nil
	}
}

func getInlineCallable(opts *Opts, cg *PrimaryCodegen, loc Srcloc, head *BodyForm) (callable, error) {
	name, err := getCallName(loc, head)
	if err != nil {
		return callable{}, err
	}
	return getCallable(opts, cg, loc, name)
}

func copyVisited(v stringSet) stringSet { return copyMap(v) }

func makeArgsForCallFromInline(visited stringSet, opts *Opts, cg *PrimaryCodegen, inline *InlineFunction,
	inArgs []*BodyForm, inTail *BodyForm, callLoc Srcloc, callArgs []*BodyForm, callTail *BodyForm) ([]*BodyForm, *BodyForm, error) {
	if len(callArgs) == 0 {
		return nil, callTail, nil
	}
	newArgs := []*BodyForm{callArgs[0]}
	for _, arg := range callArgs[1:] {
		r, err := replaceInlineBody(copyVisited(visited), opts, cg, arg.Loc(), inline, inArgs, inTail, callLoc, arg)
		if err != nil {
			return nil, nil, err
		}
		newArgs = append(newArgs, r)
	}
	var replacedTail *BodyForm
	if callTail != nil {
		r, err := replaceInlineBody(copyVisited(visited), opts, cg, callTail.Loc(), inline, inArgs, inTail, callLoc, callTail)
		if err != nil {
			return nil, nil, err
		}
		replacedTail = r
	}
	return newArgs, replacedTail, nil
}

func replaceInlineBody(visited stringSet, opts *Opts, cg *PrimaryCodegen, loc Srcloc, inline *InlineFunction,
	args []*BodyForm, tail *BodyForm, callsite Srcloc, expr *BodyForm) (*BodyForm, error) {
	switch expr.Kind {
	case BodyLet:
		return nil, errAt(loc, "let binding should have been hoisted before optimization")
	case BodyCall:
		newArgs, newTail, err := makeArgsForCallFromInline(visited, opts, cg, inline, args, tail, callsite, expr.Args, expr.Tail)
		if err != nil {
			return nil, err
		}
		ct, err := getInlineCallable(opts, cg, expr.CallLoc, expr.Args[0])
		if err != nil {
			return nil, err
		}
		if ct.kind == callInline {
			if visited[string(ct.inline.Name)] {
				return nil, errAt(ct.loc, fmt.Sprintf("recursive call to inline function %s", decodeString(inline.Name)))
			}
			visited[string(ct.inline.Name)] = true
			return replaceInlineBody(visited, opts, cg, ct.loc, ct.inline, newArgs[1:], newTail, callsite, ct.inline.Body)
		}
		return callForm(expr.CallLoc, newArgs, newTail), nil
	case BodyValue:
		if expr.Sexp.Kind != Atom {
			return expr, nil
		}
		l, a := expr.Sexp.Loc, string(expr.Sexp.Bytes)
		if a == "@*env*" {
			leftEnv := callForm(l, []*BodyForm{valueForm(NewAtomString(l, "@")), valueForm(NewInt(l, 2))}, nil)
			env := quotedForm(NewNil(l))
			for i := len(args) - 1; i >= 0; i-- {
				env = makeConsForm(l, args[i], env)
			}
			return makeConsForm(l, leftEnv, env), nil
		} else if a == "@" {
			return valueForm(NewAtomString(l, "@")), nil
		}
		r, err := argLookup(callsite, inline.Args, args, tail, expr.Sexp.Bytes)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return expr, nil
		}
		return r, nil
	case BodyLambda:
		caps, err := replaceInlineBody(visited, opts, cg, loc, inline, args, tail, callsite, expr.Lambda.Captures)
		if err != nil {
			return nil, err
		}
		nl := *expr.Lambda
		nl.Captures = caps
		return &BodyForm{Kind: BodyLambda, Lambda: &nl}, nil
	}
	return expr, nil
}

// replaceInInline expands a call of an inline function.
func replaceInInline(ctx *compileContext, opts *Opts, cg *PrimaryCodegen, loc Srcloc, inline *InlineFunction,
	callsite Srcloc, args []*BodyForm, tail *BodyForm) (compiledCode, error) {
	visited := stringSet{string(inline.Name): true}
	x, err := replaceInlineBody(visited, opts, cg, loc, inline, args, tail, callsite, inline.Body)
	if err != nil {
		return compiledCode{}, err
	}
	return generateExprCode(newCompileContextWith(ctx.optimizer), opts, cg, x)
}
