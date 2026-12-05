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

// foundHelper is a helper reachable in a namespaced program, with the
// namespace it is in (nil for the root).
type foundHelper struct {
	namespace *importLongName
	helper    *HelperForm
}

// tourHelpers is tour_helpers: every helper reachable in helpers, entering
// each namespace where it appears.
func tourHelpers(helpers []*HelperForm) []foundHelper {
	var r []foundHelper
	var walk func(hs []*HelperForm, ns *importLongName)
	walk = func(hs []*HelperForm, ns *importLongName) {
		for _, h := range hs {
			if h.Kind == HelperDefnamespace {
				walk(h.Namespace.Helpers, &h.Namespace.Longname)
				continue
			}
			r = append(r, foundHelper{namespace: ns, helper: h})
		}
	}
	walk(helpers, nil)
	return r
}

// namespaceHelper gives a helper its fully qualified name.
func namespaceHelper(name importLongName, h *HelperForm) *HelperForm {
	switch h.Kind {
	case HelperDefun:
		d := *h.Defun
		d.Name = name.bytes()
		return defunHelper(h.Inline, &d)
	case HelperDefconstant:
		d := *h.Const
		d.Name = name.bytes()
		return &HelperForm{Kind: HelperDefconstant, Const: &d}
	case HelperDefmacro:
		d := *h.Macro
		d.Name = name.bytes()
		return &HelperForm{Kind: HelperDefmacro, Macro: &d}
	}
	return h
}

func exposedNameMatches(exposed listedName, origName []byte) bool {
	if exposed.HasAlias {
		return string(origName) == string(exposed.Alias)
	}
	return string(origName) == string(exposed.Name)
}

func isMacroName(name importLongName) bool {
	if len(name.components) == 0 {
		return false
	}
	return bytes.HasPrefix(name.components[len(name.components)-1], []byte("__chia__defmac__"))
}

// findHelperTarget is find_helper_target: the helper name refers to from
// namespace parentNs (nil for the root), given the imports there, with
// its fully qualified name.
func findHelperTarget(helpers []*HelperForm, parentNs *importLongName, origName []byte, name importLongName) (importLongName, *HelperForm, bool) {
	parent, child := name.parentAndName()
	var home []foundHelper
	for _, f := range tourHelpers(helpers) {
		if sameNamespace(f.namespace, parentNs) {
			home = append(home, f)
		}
	}
	for _, h := range home {
		if (parent == nil || sameNamespace(parent, parentNs)) && string(h.helper.Name()) == string(child) &&
			h.helper.Kind != HelperDefnsref && h.helper.Kind != HelperDefnamespace {
			if parentNs != nil {
				return parentNs.withChild(child), h.helper, true
			}
			return parseLongName(child), h.helper, true
		}
	}
	for _, h := range home {
		if h.helper.Kind != HelperDefnsref {
			continue
		}
		ns := h.helper.Nsref
		lookIn := func(target importLongName) (importLongName, *HelperForm, bool) {
			return findHelperTarget(helpers, &ns.Longname, origName, target)
		}
		switch ns.Spec.Kind {
		case importQualified:
			if t := ns.Spec.Target; t != nil {
				if parent != nil && t.Name.equal(*parent) {
					if n, f, ok := lookIn(ns.Longname.withChild(child)); ok {
						return n, f, true
					}
				}
			} else if parent != nil && parent.equal(ns.Longname) {
				if n, f, ok := lookIn(ns.Longname.withChild(child)); ok {
					return n, f, true
				}
			}
		case importExposing:
			if parent != nil {
				continue
			}
			for _, exposed := range ns.Spec.Names {
				if !exposedNameMatches(exposed, origName) {
					continue
				}
				var target importLongName
				if isMacroName(name) {
					_, c := name.parentAndName()
					target = ns.Longname.withChild(c)
				} else {
					target = ns.Longname.withChild(exposed.Name)
				}
				if n, f, ok := lookIn(target); ok {
					return n, f, true
				}
			}
		case importHiding:
			if parent != nil {
				continue
			}
			hidden := false
			for _, hn := range ns.Spec.Names {
				if string(hn.Name) == string(origName) {
					hidden = true
				}
			}
			if hidden {
				continue
			}
			if n, f, ok := lookIn(ns.Longname.withChild(child)); ok {
				return n, f, true
			}
		}
	}
	return importLongName{}, nil, false
}

func displayNamespace(parentNs *importLongName) string {
	if parentNs != nil {
		return "namespace " + decodeString(parentNs.bytes())
	}
	return "the root module"
}

type resolver struct {
	opts     *Opts
	program  *CompileForm
	parentNs *importLongName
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
		full, target, ok := findHelperTarget(r.program.Helpers, r.parentNs, name, parsed)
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
			return nil, errAt(e.Loc(), "could not find helper "+decodeString(name)+" in "+displayNamespace(r.parentNs))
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

// helper is resolve_namespaces_in_helper, for a helper in namespace
// r.parentNs.
func (r *resolver) helper(h *HelperForm) (*HelperForm, error) {
	switch h.Kind {
	case HelperDefnamespace:
		inner := *r
		inner.parentNs = &h.Namespace.Longname
		d := *h.Namespace
		d.Helpers = nil
		for _, nh := range h.Namespace.Helpers {
			res, err := inner.helper(nh)
			if err != nil {
				return nil, err
			}
			d.Helpers = append(d.Helpers, res)
		}
		return &HelperForm{Kind: HelperDefnamespace, Namespace: &d}, nil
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

// resolveNamespaces is resolve_namespaces: it keeps the helpers reachable
// from the program's expression, under their fully qualified names,
// failing on names that are not helpers, arguments or operators.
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
			full := parseLongName([]byte(name))
			parent, _ := full.parentAndName()
			hr := &resolver{opts: opts, program: program, parentNs: parent, resolved: r.resolved}
			res, err := hr.helper(namespaceHelper(full, current[name]))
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
