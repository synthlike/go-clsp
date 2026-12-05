package modern

// BindingPattern is what a let or assign binding binds: a Name, or a
// Complex tree of names to destructure into.
type BindingPattern struct {
	Name    []byte // when Complex is nil
	Complex *SExp
}

// LetFormInlineHint is an assign form's preference for inlining.
type LetFormInlineHint uint8

const (
	HintNone LetFormInlineHint = iota // no hint given (let, let*)
	HintNoChoice
	HintInline
	HintNonInline
)

// Binding is one binding of a let or assign form.
type Binding struct {
	Loc     Srcloc
	NL      Srcloc // the name's location
	Pattern BindingPattern
	Body    *BodyForm
}

// LetFormKind distinguishes let (parallel), let* (sequential) and assign.
type LetFormKind uint8

const (
	LetParallel LetFormKind = iota
	LetSequential
	LetAssign
)

// LetData is a let, let* or assign form.
type LetData struct {
	Loc        Srcloc
	KW         *Srcloc
	InlineHint LetFormInlineHint
	HintLoc    Srcloc
	Bindings   []*Binding
	Body       *BodyForm
}

// LambdaData is a (lambda ...) form.
type LambdaData struct {
	Loc         Srcloc
	KW          *Srcloc
	CaptureArgs *SExp
	Captures    *BodyForm
	Args        *SExp
	Body        *BodyForm
}

// BodyKind says which form a BodyForm has.
type BodyKind uint8

const (
	BodyLet BodyKind = iota
	BodyQuoted
	BodyValue
	BodyCall
	BodyMod
	BodyLambda
)

// BodyForm is a Chialisp expression.
type BodyForm struct {
	Kind    BodyKind
	LetKind LetFormKind
	Let     *LetData    // BodyLet
	Sexp    *SExp       // BodyQuoted, BodyValue
	CallLoc Srcloc      // BodyCall, BodyMod (the mod keyword)
	Args    []*BodyForm // BodyCall: the function and its arguments
	Tail    *BodyForm   // BodyCall: an &rest argument, or nil
	Mod     *CompileForm
	Lambda  *LambdaData
}

func quotedForm(s *SExp) *BodyForm { return &BodyForm{Kind: BodyQuoted, Sexp: s} }
func valueForm(s *SExp) *BodyForm  { return &BodyForm{Kind: BodyValue, Sexp: s} }
func callForm(l Srcloc, args []*BodyForm, tail *BodyForm) *BodyForm {
	return &BodyForm{Kind: BodyCall, CallLoc: l, Args: args, Tail: tail}
}
func letForm(kind LetFormKind, d *LetData) *BodyForm {
	return &BodyForm{Kind: BodyLet, LetKind: kind, Let: d}
}

// SyntheticType marks a defun made by desugaring.
type SyntheticType uint8

const (
	NotSynthetic SyntheticType = iota
	NoInlinePreference
	MaybeRecursive
	WantInline
	WantNonInline
)

// DefunData is a defun or defun-inline.
type DefunData struct {
	Loc       Srcloc
	Name      []byte
	KW        *Srcloc
	NL        Srcloc
	OrigArgs  *SExp
	Args      *SExp
	Body      *BodyForm
	Synthetic SyntheticType
}

// DefmacData is a defmacro or defmac.
type DefmacData struct {
	Loc      Srcloc
	Name     []byte
	KW       *Srcloc
	NL       Srcloc
	Args     *SExp
	Program  *CompileForm
	Advanced bool
}

// ConstantKind distinguishes defconstant (Simple) from defconst (Complex).
type ConstantKind uint8

const (
	ConstComplex ConstantKind = iota
	ConstSimple
	ConstModule
)

// DefconstData is a defconstant or defconst.
type DefconstData struct {
	Loc    Srcloc
	Kind   ConstantKind
	Name   []byte
	KW     *Srcloc
	NL     Srcloc
	Body   *BodyForm
	Tabled bool
}

// HelperKind says which form a HelperForm has.
type HelperKind uint8

const (
	HelperDefconstant HelperKind = iota
	HelperDefmacro
	HelperDefun
	HelperDefnamespace
	HelperDefnsref
)

// HelperForm is a top-level definition in a mod.
type HelperForm struct {
	Kind      HelperKind
	Const     *DefconstData
	Macro     *DefmacData
	Inline    bool // HelperDefun
	Defun     *DefunData
	Namespace *NamespaceData
	Nsref     *NamespaceRefData
}

func defunHelper(inline bool, d *DefunData) *HelperForm {
	return &HelperForm{Kind: HelperDefun, Inline: inline, Defun: d}
}

// Name is the helper's name.
func (h *HelperForm) Name() []byte {
	switch h.Kind {
	case HelperDefconstant:
		return h.Const.Name
	case HelperDefmacro:
		return h.Macro.Name
	case HelperDefun:
		return h.Defun.Name
	case HelperDefnamespace:
		return h.Namespace.RenderedName
	case HelperDefnsref:
		return h.Nsref.RenderedName
	}
	return nil
}

// NameLoc is the location of the helper's name.
func (h *HelperForm) NameLoc() Srcloc {
	switch h.Kind {
	case HelperDefconstant:
		return h.Const.NL
	case HelperDefmacro:
		return h.Macro.NL
	case HelperDefnamespace:
		return h.Namespace.NL
	case HelperDefnsref:
		return h.Nsref.NL
	}
	return h.Defun.NL
}

// Loc is the helper's location.
func (h *HelperForm) Loc() Srcloc {
	switch h.Kind {
	case HelperDefconstant:
		return h.Const.Loc
	case HelperDefmacro:
		return h.Macro.Loc
	case HelperDefnamespace:
		return h.Namespace.Loc
	case HelperDefnsref:
		return h.Nsref.Loc
	}
	return h.Defun.Loc
}

// IncludeProcessType is how an included file is read.
type IncludeProcessType uint8

const (
	IncludeSource IncludeProcessType = iota // a plain (include ...)
	IncludeBin
	IncludeHex
	IncludeSExpression
	IncludeCompiled
	IncludeModule // an import
)

// IncludeDesc is an include or embed the program used.
type IncludeDesc struct {
	KW, NL Srcloc
	Name   []byte
	Kind   IncludeProcessType
}

// CompileForm is a whole program: its arguments, helpers and expression.
type CompileForm struct {
	Loc          Srcloc
	IncludeForms []IncludeDesc
	Args         *SExp
	Helpers      []*HelperForm
	Exp          *BodyForm
}

// listToCons is clvm_tools_rs's list_to_cons: each pair is located at its
// first item.
func listToCons(l Srcloc, list []*SExp) *SExp {
	r := NewNil(l)
	for i := len(list) - 1; i >= 0; i-- {
		r = NewCons(list[i].Loc, list[i], r)
	}
	return r
}

// Loc is the expression's location.
func (b *BodyForm) Loc() Srcloc {
	switch b.Kind {
	case BodyLet:
		return b.Let.Loc
	case BodyQuoted, BodyValue:
		return b.Sexp.Loc
	case BodyCall:
		return b.CallLoc
	case BodyMod:
		return b.CallLoc.Ext(b.Mod.Loc)
	}
	return b.Lambda.Loc.Ext(b.Lambda.Body.Loc())
}

// ToSexp writes the expression back as Chialisp.
func (b *BodyForm) ToSexp() *SExp {
	switch b.Kind {
	case BodyLet:
		if b.LetKind == LetAssign {
			return composeAssign(b.Let)
		}
		marker := "let"
		if b.LetKind == LetSequential {
			marker = "let*"
		}
		return composeLet(marker, b.Let)
	case BodyQuoted:
		return NewCons(b.Sexp.Loc, NewAtomString(b.Sexp.Loc, "q"), b.Sexp)
	case BodyValue:
		return b.Sexp
	case BodyCall:
		var conv []*SExp
		for _, x := range b.Args {
			conv = append(conv, x.ToSexp())
		}
		if b.Tail != nil {
			conv = append(conv, NewAtomString(b.Tail.Loc(), "&rest"), b.Tail.ToSexp())
		}
		return listToCons(b.CallLoc, conv)
	case BodyMod:
		return NewCons(b.CallLoc, NewAtomString(b.CallLoc, "mod"), b.Mod.ToSexp())
	}
	return composeLambda(b.Lambda)
}

func composeLambda(d *LambdaData) *SExp {
	l := d.Loc
	arguments := d.Args
	if truthy(d.CaptureArgs) {
		arguments = NewCons(l, NewCons(l, NewAtomString(l, "&"), d.CaptureArgs), d.Args)
	}
	return NewCons(l, NewAtomString(l, "lambda"), NewCons(l, arguments, NewCons(l, d.Body.ToSexp(), NewNil(l))))
}

func composeLet(marker string, d *LetData) *SExp {
	var bs []*SExp
	for _, b := range d.Bindings {
		bs = append(bs, b.ToSexp())
	}
	kw := d.Loc
	if d.KW != nil {
		kw = *d.KW
	}
	l := d.Loc
	return NewCons(l, NewAtomString(kw, marker), NewCons(l, listToCons(l, bs), NewCons(l, d.Body.ToSexp(), NewNil(l))))
}

func composeAssign(d *LetData) *SExp {
	kw := d.Loc
	if d.KW != nil {
		kw = *d.KW
	}
	marker := "assign"
	switch d.InlineHint {
	case HintInline:
		marker = "assign-inline"
	case HintNonInline:
		marker = "assign-lambda"
	}
	result := []*SExp{NewAtomString(kw, marker)}
	for _, b := range d.Bindings {
		if b.Pattern.Complex != nil {
			result = append(result, b.Pattern.Complex)
		} else {
			result = append(result, NewAtom(b.NL, b.Pattern.Name))
		}
		result = append(result, b.Body.ToSexp())
	}
	result = append(result, d.Body.ToSexp())
	return Enlist(d.Loc, result)
}

// ToSexp writes the binding back as (name body).
func (b *Binding) ToSexp() *SExp {
	pat := b.Pattern.Complex
	if pat == nil {
		pat = NewAtom(b.Loc, b.Pattern.Name)
	}
	return NewCons(b.Loc, pat, NewCons(b.Loc, b.Body.ToSexp(), NewNil(b.Loc)))
}

// ToSexp writes the program back as (args helpers... exp).
func (c *CompileForm) ToSexp() *SExp {
	var forms []*SExp
	for _, h := range c.Helpers {
		forms = append(forms, h.ToSexp())
	}
	forms = append(forms, c.Exp.ToSexp())
	return NewCons(c.Loc, c.Args, listToCons(c.Loc, forms))
}

// ToSexp writes the helper back as Chialisp.
func (h *HelperForm) ToSexp() *SExp {
	switch h.Kind {
	case HelperDefconstant:
		d := h.Const
		kw := "defconst"
		if d.Kind == ConstSimple {
			kw = "defconstant"
		}
		return listToCons(d.Loc, []*SExp{NewAtomString(d.Loc, kw), NewAtom(d.Loc, d.Name), d.Body.ToSexp()})
	case HelperDefmacro:
		m := h.Macro
		l := m.Loc
		if m.Advanced {
			return NewCons(l, NewAtomString(l, "defmac"), NewCons(l, NewAtom(m.NL, m.Name),
				NewCons(l, m.Args, NewCons(l, m.Program.Exp.ToSexp(), NewNil(l)))))
		}
		return NewCons(l, NewAtomString(l, "defmacro"), NewCons(l, NewAtom(m.NL, m.Name), m.Program.ToSexp()))
	case HelperDefnamespace:
		return h.Namespace.toSexp()
	case HelperDefnsref:
		return h.Nsref.toSexp()
	}
	d := h.Defun
	kw := "defun"
	if h.Inline {
		kw = "defun-inline"
	}
	return listToCons(d.Loc, []*SExp{NewAtomString(d.Loc, kw), NewAtom(d.NL, d.Name), d.Args, d.Body.ToSexp()})
}

// removeHelpers is the program without the named helpers.
func (c *CompileForm) removeHelpers(names map[string]bool) *CompileForm {
	r := *c
	r.Helpers = nil
	for _, h := range c.Helpers {
		if !names[string(h.Name())] {
			r.Helpers = append(r.Helpers, h)
		}
	}
	return &r
}

// replaceHelpers replaces helpers by name, appending the new ones.
func (c *CompileForm) replaceHelpers(helpers []*HelperForm) *CompileForm {
	names := map[string]bool{}
	for _, h := range helpers {
		names[string(h.Name())] = true
	}
	r := c.removeHelpers(names)
	r.Helpers = append(r.Helpers, helpers...)
	return r
}
