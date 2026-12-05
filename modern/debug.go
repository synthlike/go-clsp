package modern

import (
	"fmt"
	"strings"
)

// Rust's {:?} of the compiler's types, which some clvm_tools_rs error
// messages include.

func debugOptLoc(l *Srcloc) string {
	if l == nil {
		return "None"
	}
	return "Some(" + debugSrcloc(*l) + ")"
}

func debugList[T any](items []T, f func(T) string) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = f(it)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

var letKindNames = [...]string{LetParallel: "Parallel", LetSequential: "Sequential", LetAssign: "Assign"}

func debugInlineHint(h LetFormInlineHint, l Srcloc) string {
	switch h {
	case HintNoChoice:
		return "Some(NoChoice)"
	case HintInline:
		return "Some(Inline(" + debugSrcloc(l) + "))"
	case HintNonInline:
		return "Some(NonInline(" + debugSrcloc(l) + "))"
	}
	return "None"
}

func debugBinding(b *Binding) string {
	pattern := "Name(" + rustDebugBytes(b.Pattern.Name) + ")"
	if b.Pattern.Complex != nil {
		pattern = "Complex(" + debugSexp(b.Pattern.Complex) + ")"
	}
	return fmt.Sprintf("Binding { loc: %s, nl: %s, pattern: %s, body: %s }",
		debugSrcloc(b.Loc), debugSrcloc(b.NL), pattern, debugBodyform(b.Body))
}

func debugLetData(d *LetData) string {
	return fmt.Sprintf("LetData { loc: %s, kw: %s, inline_hint: %s, bindings: %s, body: %s }",
		debugSrcloc(d.Loc), debugOptLoc(d.KW), debugInlineHint(d.InlineHint, d.HintLoc),
		debugList(d.Bindings, debugBinding), debugBodyform(d.Body))
}

func debugLambda(d *LambdaData) string {
	return fmt.Sprintf("LambdaData { loc: %s, kw: %s, capture_args: %s, captures: %s, args: %s, body: %s }",
		debugSrcloc(d.Loc), debugOptLoc(d.KW), debugSexp(d.CaptureArgs), debugBodyform(d.Captures),
		debugSexp(d.Args), debugBodyform(d.Body))
}

var includeKindNames = [...]string{IncludeBin: "Bin", IncludeHex: "Hex", IncludeSExpression: "SExpression", IncludeCompiled: "Compiled"}

func debugIncludeDesc(d IncludeDesc) string {
	kind := "None"
	if d.Kind != IncludeSource {
		kind = "Some(" + includeKindNames[d.Kind] + ")"
	}
	// fingerprints are not kept; clvm_tools_rs's are zero for plain includes
	return fmt.Sprintf("IncludeDesc { kw: %s, nl: %s, name: %s, kind: %s, fingerprint: %s }",
		debugSrcloc(d.KW), debugSrcloc(d.NL), rustDebugBytes(d.Name), kind, rustDebugBytes(make([]byte, 32)))
}

var syntheticNames = [...]string{NoInlinePreference: "NoInlinePreference", MaybeRecursive: "MaybeRecursive",
	WantInline: "WantInline", WantNonInline: "WantNonInline"}

var constantKindNames = [...]string{ConstComplex: "Complex", ConstSimple: "Simple", ConstModule: "Module"}

func debugHelper(h *HelperForm) string {
	switch h.Kind {
	case HelperDefconstant:
		c := h.Const
		return fmt.Sprintf("Defconstant(DefconstData { loc: %s, kind: %s, name: %s, kw: %s, nl: %s, body: %s, tabled: %t })",
			debugSrcloc(c.Loc), constantKindNames[c.Kind], rustDebugBytes(c.Name), debugOptLoc(c.KW),
			debugSrcloc(c.NL), debugBodyform(c.Body), c.Tabled)
	case HelperDefmacro:
		m := h.Macro
		return fmt.Sprintf("Defmacro(DefmacData { loc: %s, name: %s, kw: %s, nl: %s, args: %s, program: %s, advanced: %t })",
			debugSrcloc(m.Loc), rustDebugBytes(m.Name), debugOptLoc(m.KW), debugSrcloc(m.NL),
			debugSexp(m.Args), debugCompileForm(m.Program), m.Advanced)
	}
	d := h.Defun
	synthetic := "None"
	if d.Synthetic != NotSynthetic {
		synthetic = "Some(" + syntheticNames[d.Synthetic] + ")"
	}
	return fmt.Sprintf("Defun(%t, DefunData { loc: %s, name: %s, kw: %s, nl: %s, orig_args: %s, args: %s, body: %s, synthetic: %s })",
		h.Inline, debugSrcloc(d.Loc), rustDebugBytes(d.Name), debugOptLoc(d.KW), debugSrcloc(d.NL),
		debugSexp(d.OrigArgs), debugSexp(d.Args), debugBodyform(d.Body), synthetic)
}

func debugCompileForm(c *CompileForm) string {
	return fmt.Sprintf("CompileForm { loc: %s, include_forms: %s, args: %s, helpers: %s, exp: %s }",
		debugSrcloc(c.Loc), debugList(c.IncludeForms, debugIncludeDesc), debugSexp(c.Args),
		debugList(c.Helpers, debugHelper), debugBodyform(c.Exp))
}

// debugBodyform is Rust's {:?} of a BodyForm.
func debugBodyform(b *BodyForm) string {
	switch b.Kind {
	case BodyLet:
		return "Let(" + letKindNames[b.LetKind] + ", " + debugLetData(b.Let) + ")"
	case BodyQuoted:
		return "Quoted(" + debugSexp(b.Sexp) + ")"
	case BodyValue:
		return "Value(" + debugSexp(b.Sexp) + ")"
	case BodyCall:
		tail := "None"
		if b.Tail != nil {
			tail = "Some(" + debugBodyform(b.Tail) + ")"
		}
		return "Call(" + debugSrcloc(b.CallLoc) + ", " + debugList(b.Args, debugBodyform) + ", " + tail + ")"
	case BodyMod:
		return "Mod(" + debugSrcloc(b.CallLoc) + ", " + debugCompileForm(b.Mod) + ")"
	}
	return "Lambda(" + debugLambda(b.Lambda) + ")"
}
