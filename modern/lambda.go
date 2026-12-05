package modern

func makeOperator(loc Srcloc, op byte, a, b *BodyForm) *BodyForm {
	return callForm(loc, []*BodyForm{valueForm(NewAtom(loc, []byte{op})), a, b}, nil)
}

func makeConsForm(loc Srcloc, a, b *BodyForm) *BodyForm { return makeOperator(loc, 4, a, b) }

func makeListForm(loc Srcloc, args []*BodyForm) *BodyForm {
	res := quotedForm(NewNil(loc))
	consAtom := valueForm(NewAtom(loc, []byte{4}))
	for i := len(args) - 1; i >= 0; i-- {
		res = callForm(loc, []*BodyForm{consAtom, args[i], res}, nil)
	}
	return res
}

func makeCaptures(opts *Opts, s *SExp) (*BodyForm, error) {
	if s.Kind == Cons {
		f, err := makeCaptures(opts, s.First)
		if err != nil {
			return nil, err
		}
		r, err := makeCaptures(opts, s.Rest)
		if err != nil {
			return nil, err
		}
		return makeOperator(s.Loc, 4, f, r), nil
	}
	if !truthy(s) {
		return quotedForm(NewNil(s.Loc)), nil
	}
	return compileBodyform(opts, s)
}

// lambdaCodegen is the expression that builds a lambda's closure:
// (list 2 (c 1 name) (list 4 (c 1 captures) 1)).
func lambdaCodegen(name []byte, d *LambdaData) *BodyForm {
	l := d.Loc
	quoteAtom := valueForm(NewAtom(l, []byte{1}))
	applyAtom := valueForm(NewAtom(l, []byte{2}))
	consAtom := valueForm(NewAtom(l, []byte{4}))
	composeCaptures := makeConsForm(l, quoteAtom, d.Captures)
	return makeListForm(l, []*BodyForm{
		applyAtom,
		makeConsForm(l, quoteAtom, valueForm(NewAtom(l, name))),
		makeListForm(l, []*BodyForm{consAtom, composeCaptures, quoteAtom}),
	})
}

func handleLambda(opts *Opts, siteLoc Srcloc, kwLoc *Srcloc, v []*SExp) (*BodyForm, error) {
	if len(v) < 2 {
		return nil, errAt(siteLoc, "Must provide at least arguments and body to lambda")
	}
	args, captureArgs, captures := v[0], NewNil(v[0].Loc), quotedForm(NewNil(v[0].Loc))
	if v[0].Kind == Cons && v[0].First.Kind == Cons && v[0].First.First.Kind == Atom && string(v[0].First.First.Bytes) == "&" {
		args = v[0].Rest
		captureArgs = v[0].First.Rest
		var err error
		if captures, err = makeCaptures(opts, captureArgs); err != nil {
			return nil, err
		}
	}
	body, err := compileBodyform(opts, v[1])
	if err != nil {
		return nil, err
	}
	return &BodyForm{Kind: BodyLambda, Lambda: &LambdaData{
		Loc: v[0].Loc, KW: kwLoc, Args: args, CaptureArgs: captureArgs, Captures: captures, Body: body,
	}}, nil
}
