package modern

// strategy23 is the optimizer for steppings 23 and above.
type strategy23 struct{ existingStrategy }

func deinlineOpt(ctx *compileContext, opts *Opts, cf *CompileForm) (*CompileForm, error) {
	return nil, errAt(cf.Loc, "deinline optimization is not implemented yet")
}
