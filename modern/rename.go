package modern

import "strconv"

// gensymCounter numbers generated names. clvm_tools_rs keeps one counter
// for the process; Compile resets it so that each compilation names the
// same way a fresh clvm_tools_rs process would.
var gensymCounter int

// gensym is (gensym name): name_$_N.
func gensym(name []byte) []byte {
	gensymCounter++
	r := append([]byte(nil), name...)
	r = append(r, "_$_"...)
	return append(r, strconv.Itoa(gensymCounter)...)
}

type nameMap map[string][]byte

func renameInQQ(m nameMap, body *SExp) *SExp {
	if x, ok := body.ProperList(); ok && len(x) == 2 && x[0].Kind == Atom && string(x[0].Bytes) == "unquote" {
		return renameInCons(m, x[1], true)
	}
	if body.Kind == Cons {
		return NewCons(body.Loc, renameInQQ(m, body.First), renameInQQ(m, body.Rest))
	}
	return body
}

// renameInCons renames atoms in a cons tree, leaving quoted parts alone.
func renameInCons(m nameMap, body *SExp, qq bool) *SExp {
	switch body.Kind {
	case Atom:
		if v, ok := m[string(body.Bytes)]; ok {
			return NewAtom(body.Loc, v)
		}
		return body
	case Cons:
		l, f, r := body.Loc, body.First, body.Rest
		if f.Kind == Atom {
			switch string(f.Bytes) {
			case "q":
				return NewCons(l, NewAtomString(f.Loc, "q"), r)
			case "quote":
				if x, ok := r.ProperList(); ok && len(x) == 1 {
					v := x[0]
					return NewCons(l, NewAtomString(f.Loc, "quote"), NewCons(v.Loc, v, NewNil(v.Loc)))
				}
				return body
			case "qq":
				if qq {
					if x, ok := r.ProperList(); ok && len(x) == 1 {
						return renameInQQ(m, x[0])
					}
					return body
				}
			}
		}
		return NewCons(l, renameInCons(m, f, qq), renameInCons(m, r, qq))
	}
	return body
}

type namePair struct{ old, new []byte }

// inventNewNames makes a gensym for each atom in a pattern except @.
func inventNewNames(body *SExp) []namePair {
	switch body.Kind {
	case Atom:
		if string(body.Bytes) != "@" {
			return []namePair{{body.Bytes, gensym(body.Bytes)}}
		}
	case Cons:
		return append(inventNewNames(body.First), inventNewNames(body.Rest)...)
	}
	return nil
}

func namesToMap(pairs []namePair) nameMap {
	m := nameMap{}
	for _, p := range pairs {
		m[string(p.old)] = p.new
	}
	return m
}

func makeBindingUnique(b *Binding) (nameMap, *Binding) {
	nb := *b
	if b.Pattern.Complex == nil {
		n := gensym(b.Pattern.Name)
		nb.Pattern = BindingPattern{Name: n}
		return nameMap{string(b.Pattern.Name): n}, &nb
	}
	m := namesToMap(inventNewNames(b.Pattern.Complex))
	nb.Pattern = BindingPattern{Complex: renameInCons(m, b.Pattern.Complex, false)}
	return m, &nb
}

type stringSet map[string]bool

// makeProvidesSet adds the atoms of a pattern to set.
func makeProvidesSet(set stringSet, body *SExp) {
	switch a := body.Atomize(); a.Kind {
	case Cons:
		makeProvidesSet(set, a.First)
		makeProvidesSet(set, a.Rest)
	case Atom:
		set[string(a.Bytes)] = true
	}
}

type topoSortItem struct {
	index int
	needs stringSet
	has   stringSet
}

func isSubset(a, b stringSet) bool {
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// toposort is clvm_tools_rs's util::toposort.
func toposort[T any](list []T, deadlock error, needs func(stringSet, T) (stringSet, error), has func(T) stringSet) ([]topoSortItem, error) {
	possible := stringSet{}
	done := stringSet{}
	items := make([]topoSortItem, len(list))
	for i, x := range list {
		items[i] = topoSortItem{index: i, needs: stringSet{}, has: has(x)}
		for k := range items[i].has {
			possible[k] = true
		}
	}
	for i := range items {
		n, err := needs(possible, list[i])
		if err != nil {
			return nil, err
		}
		items[i].needs = n
	}
	finished := 0
	for finished < len(items) {
		var move []int
		for i := finished; i < len(items); i++ {
			if isSubset(items[i].needs, done) {
				move = append(move, i)
			}
		}
		if len(move) == 0 {
			return nil, deadlock
		}
		for _, idx := range move {
			if idx != finished {
				items[idx], items[finished] = items[finished], items[idx]
			}
			nd := stringSet{}
			for k := range done {
				if possible[k] {
					nd[k] = true
				}
			}
			for k := range items[finished].has {
				if possible[k] {
					nd[k] = true
				}
			}
			done = nd
			finished++
		}
	}
	return items, nil
}

func bindingProvides(b *Binding) stringSet {
	if b.Pattern.Complex == nil {
		return stringSet{string(b.Pattern.Name): true}
	}
	s := stringSet{}
	makeProvidesSet(s, b.Pattern.Complex)
	return s
}

func toposortAssignBindings(loc Srcloc, bindings []*Binding) ([]topoSortItem, error) {
	return toposort(bindings, error(errAt(loc, "deadlock resolving binding order")),
		func(possible stringSet, b *Binding) (stringSet, error) {
			need := stringSet{}
			makeProvidesSet(need, b.Body.ToSexp())
			r := stringSet{}
			for k := range need {
				if possible[k] {
					r[k] = true
				}
			}
			return r, nil
		}, bindingProvides)
}

func renameAssignBindings(l Srcloc, bindings []*Binding, body *BodyForm) (*BodyForm, []*Binding, error) {
	sorted, err := toposortAssignBindings(l, bindings)
	if err != nil {
		return nil, nil, err
	}
	renames := nameMap{}
	var renamed []*Binding
	for _, item := range sorted {
		b := bindings[item.index]
		if b.Pattern.Complex == nil {
			renamed = append(renamed, b)
			continue
		}
		for _, p := range inventNewNames(b.Pattern.Complex) {
			renames[string(p.old)] = p.new
		}
		inBody, err := renameArgsBodyform(b.Body)
		if err != nil {
			return nil, nil, err
		}
		nb := *b
		nb.Pattern = BindingPattern{Complex: renameInCons(renames, b.Pattern.Complex, false)}
		if nb.Body, err = renameInBodyform(renames, inBody); err != nil {
			return nil, nil, err
		}
		renamed = append(renamed, &nb)
	}
	// map_m_reverse: the results in reverse order
	for i, j := 0, len(renamed)-1; i < j; i, j = i+1, j-1 {
		renamed[i], renamed[j] = renamed[j], renamed[i]
	}
	nbody, err := renameArgsBodyform(body)
	if err != nil {
		return nil, nil, err
	}
	nbody, err = renameInBodyform(renames, nbody)
	return nbody, renamed, err
}

func renameInBodyform(m nameMap, b *BodyForm) (*BodyForm, error) {
	switch b.Kind {
	case BodyLet:
		d := *b.Let
		d.Bindings = nil
		for _, x := range b.Let.Bindings {
			body, err := renameInBodyform(m, x.Body)
			if err != nil {
				return nil, err
			}
			nb := *x
			nb.Body = body
			d.Bindings = append(d.Bindings, &nb)
		}
		body, err := renameInBodyform(m, b.Let.Body)
		if err != nil {
			return nil, err
		}
		d.Body = body
		return letForm(b.LetKind, &d), nil
	case BodyQuoted, BodyValue:
		if b.Sexp.Kind == Atom {
			if v, ok := m[string(b.Sexp.Bytes)]; ok {
				return &BodyForm{Kind: b.Kind, Sexp: NewAtom(b.Sexp.Loc, v)}, nil
			}
		}
		return b, nil
	case BodyCall:
		args := make([]*BodyForm, len(b.Args))
		for i, x := range b.Args {
			a, err := renameInBodyform(m, x)
			if err != nil {
				return nil, err
			}
			args[i] = a
		}
		// the function name is in the namespace of callables
		if len(b.Args) > 0 {
			args[0] = b.Args[0]
		}
		var tail *BodyForm
		if b.Tail != nil {
			t, err := renameInBodyform(m, b.Tail)
			if err != nil {
				return nil, err
			}
			tail = t
		}
		return callForm(b.CallLoc, args, tail), nil
	case BodyMod:
		return b, nil
	}
	d := *b.Lambda
	captures, err := renameInBodyform(m, b.Lambda.Captures)
	if err != nil {
		return nil, err
	}
	d.Captures = captures
	d.CaptureArgs = renameInCons(m, b.Lambda.CaptureArgs, false)
	body, err := renameArgsBodyform(b.Lambda.Body)
	if err != nil {
		return nil, err
	}
	if d.Body, err = renameInBodyform(m, body); err != nil {
		return nil, err
	}
	return &BodyForm{Kind: BodyLambda, Lambda: &d}, nil
}

// desugarSequentialLetBindings turns let* into nested lets.
func desugarSequentialLetBindings(bindings []*Binding, body *BodyForm, n int) *BodyForm {
	for ; n > 0; n-- {
		b := bindings[n-1]
		body = letForm(LetParallel, &LetData{Loc: b.Loc, Bindings: []*Binding{b}, Body: body})
	}
	return body
}

func renameArgsBodyform(b *BodyForm) (*BodyForm, error) {
	switch b.Kind {
	case BodyLet:
		d := b.Let
		switch b.LetKind {
		case LetSequential:
			return renameArgsBodyform(desugarSequentialLetBindings(d.Bindings, d.Body, len(d.Bindings)))
		case LetParallel:
			local := nameMap{}
			var renamedBindings []*Binding
			for _, x := range d.Bindings {
				m, nb := makeBindingUnique(x)
				renamedBindings = append(renamedBindings, nb)
				for k, v := range m {
					local[k] = v
				}
			}
			var newBindings []*Binding
			for _, x := range renamedBindings {
				body, err := renameArgsBodyform(x.Body)
				if err != nil {
					return nil, err
				}
				newBindings = append(newBindings, &Binding{Loc: x.Loc, NL: x.NL, Pattern: x.Pattern, Body: body})
			}
			body, err := renameArgsBodyform(d.Body)
			if err != nil {
				return nil, err
			}
			nd := *d
			nd.Bindings = newBindings
			if nd.Body, err = renameInBodyform(local, body); err != nil {
				return nil, err
			}
			return letForm(LetParallel, &nd), nil
		}
		body, bindings, err := renameAssignBindings(d.Loc, d.Bindings, d.Body)
		if err != nil {
			return nil, err
		}
		nd := *d
		nd.Body = body
		nd.Bindings = bindings
		return letForm(LetAssign, &nd), nil
	case BodyQuoted, BodyValue, BodyMod:
		return b, nil
	case BodyCall:
		args := make([]*BodyForm, len(b.Args))
		for i, x := range b.Args {
			a, err := renameArgsBodyform(x)
			if err != nil {
				return nil, err
			}
			args[i] = a
		}
		var tail *BodyForm
		if b.Tail != nil {
			t, err := renameArgsBodyform(b.Tail)
			if err != nil {
				return nil, err
			}
			tail = t
		}
		return callForm(b.CallLoc, args, tail), nil
	}
	own := namesToMap(inventNewNames(b.Lambda.Args))
	d := *b.Lambda
	d.Args = renameInCons(own, b.Lambda.Args, false)
	body, err := renameArgsBodyform(b.Lambda.Body)
	if err != nil {
		return nil, err
	}
	if d.Body, err = renameInBodyform(own, body); err != nil {
		return nil, err
	}
	return &BodyForm{Kind: BodyLambda, Lambda: &d}, nil
}

func renameInHelperform(m nameMap, h *HelperForm) (*HelperForm, error) {
	switch h.Kind {
	case HelperDefconstant:
		body, err := renameInBodyform(m, h.Const.Body)
		if err != nil {
			return nil, err
		}
		d := *h.Const
		d.Body = body
		return &HelperForm{Kind: HelperDefconstant, Const: &d}, nil
	case HelperDefmacro:
		prog, err := renameInCompileform(m, h.Macro.Program)
		if err != nil {
			return nil, err
		}
		d := *h.Macro
		d.Program = prog
		return &HelperForm{Kind: HelperDefmacro, Macro: &d}, nil
	case HelperDefun:
		body, err := renameInBodyform(m, h.Defun.Body)
		if err != nil {
			return nil, err
		}
		d := *h.Defun
		d.Body = body
		return defunHelper(h.Inline, &d), nil
	}
	return h, nil
}

func renameArgsHelperform(h *HelperForm) (*HelperForm, error) {
	switch h.Kind {
	case HelperDefconstant:
		body, err := renameArgsBodyform(h.Const.Body)
		if err != nil {
			return nil, err
		}
		d := *h.Const
		d.Body = body
		return &HelperForm{Kind: HelperDefconstant, Const: &d}, nil
	case HelperDefmacro:
		local := namesToMap(inventNewNames(h.Macro.Args))
		d := *h.Macro
		d.Args = renameInCons(local, h.Macro.Args, true)
		prog, err := renameArgsCompileform(h.Macro.Program)
		if err != nil {
			return nil, err
		}
		if d.Program, err = renameInCompileform(local, prog); err != nil {
			return nil, err
		}
		return &HelperForm{Kind: HelperDefmacro, Macro: &d}, nil
	case HelperDefun:
		local := namesToMap(inventNewNames(h.Defun.Args))
		d := *h.Defun
		d.Args = renameInCons(local, h.Defun.Args, true)
		body, err := renameArgsBodyform(h.Defun.Body)
		if err != nil {
			return nil, err
		}
		if d.Body, err = renameInBodyform(local, body); err != nil {
			return nil, err
		}
		return defunHelper(h.Inline, &d), nil
	}
	return h, nil
}

func renameInCompileform(m nameMap, c *CompileForm) (*CompileForm, error) {
	r := *c
	r.Helpers = nil
	for _, h := range c.Helpers {
		nh, err := renameInHelperform(m, h)
		if err != nil {
			return nil, err
		}
		r.Helpers = append(r.Helpers, nh)
	}
	exp, err := renameInBodyform(m, c.Exp)
	if err != nil {
		return nil, err
	}
	r.Exp = exp
	return &r, nil
}

// renameChildrenCompileform renames the bindings in a program's helpers
// and expression so that every binding has a unique name.
func renameChildrenCompileform(c *CompileForm) (*CompileForm, error) {
	r := *c
	r.Helpers = nil
	for _, h := range c.Helpers {
		nh, err := renameArgsHelperform(h)
		if err != nil {
			return nil, err
		}
		r.Helpers = append(r.Helpers, nh)
	}
	exp, err := renameArgsBodyform(c.Exp)
	if err != nil {
		return nil, err
	}
	r.Exp = exp
	return &r, nil
}

// renameArgsCompileform also renames the program's own arguments.
func renameArgsCompileform(c *CompileForm) (*CompileForm, error) {
	local := namesToMap(inventNewNames(c.Args))
	args := renameInCons(local, c.Args, true)
	var helpers []*HelperForm
	for _, h := range c.Helpers {
		nh, err := renameArgsHelperform(h)
		if err != nil {
			return nil, err
		}
		helpers = append(helpers, nh)
	}
	body, err := renameArgsBodyform(c.Exp)
	if err != nil {
		return nil, err
	}
	r := *c
	r.Args = args
	r.Helpers = nil
	for _, h := range helpers {
		nh, err := renameInHelperform(local, h)
		if err != nil {
			return nil, err
		}
		r.Helpers = append(r.Helpers, nh)
	}
	if r.Exp, err = renameInBodyform(local, body); err != nil {
		return nil, err
	}
	return &r, nil
}
