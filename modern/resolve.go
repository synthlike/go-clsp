package modern

import (
	"bytes"
	"sort"
)

func captureScope(scope stringSet, args *SExp) {
	switch args.Kind {
	case Cons:
		if parent, children, ok := isAtCapture(args.First, args.Rest); ok {
			scope[string(parent)] = true
			captureScope(scope, children)
		} else {
			captureScope(scope, args.First)
			captureScope(scope, args.Rest)
		}
	case Atom:
		scope[string(args.Bytes)] = true
	}
}

// isAtCapture recognizes (@ name pattern) in an argument list.
func isAtCapture(head, rest *SExp) ([]byte, *SExp, bool) {
	if head.Kind == Atom && string(head.Bytes) == "@" {
		if l, ok := rest.ProperList(); ok && len(l) == 2 && l[0].Kind == Atom {
			return l[0].Bytes, l[1], true
		}
	}
	return nil, nil, false
}

func addBindingNames(set stringSet, p BindingPattern) {
	if p.Complex == nil {
		set[string(p.Name)] = true
		return
	}
	var walk func(c *SExp)
	walk = func(c *SExp) {
		switch c.Kind {
		case Cons:
			walk(c.First)
			walk(c.Rest)
		case Atom:
			set[string(c.Bytes)] = true
		}
	}
	walk(p.Complex)
}

func copySet(s stringSet) stringSet {
	r := stringSet{}
	for k := range s {
		r[k] = true
	}
	return r
}

type resolver struct {
	opts     *Opts
	program  *CompileForm
	resolved map[string]*HelperForm
}

func (r *resolver) expr(scope stringSet, e *BodyForm) (*BodyForm, error) {
	switch e.Kind {
	case BodyCall:
		var tail *BodyForm
		if e.Tail != nil {
			t, err := r.expr(scope, e.Tail)
			if err != nil {
				return nil, err
			}
			tail = t
		}
		args := make([]*BodyForm, len(e.Args))
		for i, a := range e.Args {
			na, err := r.expr(scope, a)
			if err != nil {
				return nil, err
			}
			args[i] = na
		}
		return callForm(e.CallLoc, args, tail), nil
	case BodyValue:
		if e.Sexp.Kind != Atom {
			return e, nil
		}
		name := e.Sexp.Bytes
		if scope[string(name)] {
			return e, nil
		}
		parsed := parseLongName(name)
		parent, child := parsed.parentAndName()
		full, target, ok := findHelperTarget(r.program.Helpers, parsed)
		if !ok {
			if string(name) == "com" || string(name) == "@" {
				return e, nil
			}
			if parent == nil {
				if _, ok := r.opts.primMap[string(child)]; ok {
					return e, nil
				}
				for _, v := range r.opts.primMap {
					if v.EqualTo(e.Sexp) {
						return e, nil
					}
				}
			}
			return nil, errAt(e.Loc(), "could not find helper "+decodeString(name)+" in the root module")
		}
		renamed, err := renameArgsHelperform(target)
		if err != nil {
			return nil, err
		}
		r.resolved[string(full.bytes())] = renamed
		return valueForm(NewAtom(e.Sexp.Loc, full.bytes())), nil
	case BodyQuoted, BodyMod:
		return e, nil
	case BodyLet:
		d := e.Let
		newScope := copySet(scope)
		nd := *d
		switch e.LetKind {
		case LetSequential, LetParallel:
			nd.Bindings = nil
			for _, b := range d.Bindings {
				s := newScope
				if e.LetKind == LetParallel {
					s = scope
				}
				body, err := r.expr(s, b.Body)
				if err != nil {
					return nil, err
				}
				nb := *b
				nb.Body = body
				nd.Bindings = append(nd.Bindings, &nb)
				addBindingNames(newScope, b.Pattern)
			}
		default:
			nd.Bindings = append([]*Binding(nil), d.Bindings...)
			sorted, err := toposortAssignBindings(e.Loc(), d.Bindings)
			if err != nil {
				return nil, err
			}
			for _, item := range sorted {
				b := d.Bindings[item.index]
				body, err := r.expr(newScope, b.Body)
				if err != nil {
					return nil, err
				}
				nb := *b
				nb.Body = body
				nd.Bindings[item.index] = &nb
				addBindingNames(newScope, b.Pattern)
			}
		}
		body, err := r.expr(newScope, d.Body)
		if err != nil {
			return nil, err
		}
		nd.Body = body
		return letForm(e.LetKind, &nd), nil
	}
	d := *e.Lambda
	captures, err := r.expr(scope, d.Captures)
	if err != nil {
		return nil, err
	}
	inside := copySet(scope)
	captureScope(inside, d.CaptureArgs)
	captureScope(inside, d.Args)
	body, err := r.expr(inside, d.Body)
	if err != nil {
		return nil, err
	}
	d.Captures, d.Body = captures, body
	return &BodyForm{Kind: BodyLambda, Lambda: &d}, nil
}

func (r *resolver) helper(h *HelperForm) (*HelperForm, error) {
	switch h.Kind {
	case HelperDefun:
		scope := stringSet{}
		captureScope(scope, h.Defun.Args)
		body, err := r.expr(scope, h.Defun.Body)
		if err != nil {
			return nil, err
		}
		d := *h.Defun
		d.Body = body
		return defunHelper(h.Inline, &d), nil
	case HelperDefconstant:
		body, err := r.expr(stringSet{}, h.Const.Body)
		if err != nil {
			return nil, err
		}
		d := *h.Const
		d.Body = body
		return &HelperForm{Kind: HelperDefconstant, Const: &d}, nil
	case HelperDefmacro:
		return nil, errAt(h.Loc(), "Classic macros are deprecated in module style chialisp")
	}
	return h, nil
}

// compareLongNames orders names as clvm_tools_rs's BTreeMap of
// ImportLongName does: component by component.
func compareLongNames(a, b string) int {
	ca, cb := parseLongName([]byte(a)).components, parseLongName([]byte(b)).components
	for i := 0; i < len(ca) && i < len(cb); i++ {
		if c := bytes.Compare(ca[i], cb[i]); c != 0 {
			return c
		}
	}
	return len(ca) - len(cb)
}

func sortedLongNames(m map[string]*HelperForm) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return compareLongNames(keys[i], keys[j]) < 0 })
	return keys
}

// resolveNamespaces keeps the helpers reachable from the program's
// expression, failing on names that are not helpers, arguments or
// operators.
func resolveNamespaces(opts *Opts, program *CompileForm) (*CompileForm, error) {
	resolved := map[string]*HelperForm{}
	r := &resolver{opts: opts, program: program, resolved: map[string]*HelperForm{}}
	scope := stringSet{}
	captureScope(scope, program.Args)
	exp, err := r.expr(scope, program.Exp)
	if err != nil {
		return nil, err
	}
	for len(r.resolved) > 0 {
		current := r.resolved
		r.resolved = map[string]*HelperForm{}
		for _, name := range sortedLongNames(current) {
			if _, ok := resolved[name]; ok {
				continue
			}
			res, err := r.helper(current[name])
			if err != nil {
				return nil, err
			}
			resolved[name] = res
		}
	}
	out := *program
	out.Helpers = nil
	for _, name := range sortedLongNames(resolved) {
		out.Helpers = append(out.Helpers, resolved[name])
	}
	out.Exp = exp
	return &out, nil
}

func sortedSet(s stringSet) []string {
	var keys []string
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
