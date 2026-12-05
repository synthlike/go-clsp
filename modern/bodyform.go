package modern

// pathArc is one step of a path into a BodyForm (clvm_tools_rs's
// BodyformPathArc): a let binding, a call argument (the tail being the
// argument after the last), or the body of a let, lambda or mod.
type pathArc struct {
	kind pathArcKind
	n    int
}

type pathArcKind uint8

const (
	arcLetBinding pathArcKind = iota
	arcCallArgument
	arcBodyOf
)

func letBindingArc(n int) pathArc   { return pathArc{arcLetBinding, n} }
func callArgumentArc(n int) pathArc { return pathArc{arcCallArgument, n} }

var bodyOfArc = pathArc{kind: arcBodyOf}

func comparePathArc(a, b pathArc) int {
	if a.kind != b.kind {
		return int(a.kind) - int(b.kind)
	}
	return a.n - b.n
}

func comparePaths(a, b []pathArc) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := comparePathArc(a[i], b[i]); c != 0 {
			return c
		}
	}
	return len(a) - len(b)
}

func pathsEqual(a, b []pathArc) bool { return comparePaths(a, b) == 0 }

func clonePath(p []pathArc) []pathArc { return append([]pathArc(nil), p...) }

// pathOverlapOneWay reports whether a is a prefix of b.
func pathOverlapOneWay(a, b []pathArc) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func pathOverlap(a, b []pathArc) bool { return pathOverlapOneWay(a, b) || pathOverlapOneWay(b, a) }

type pathDetectResult[R any] struct {
	path    []pathArc
	subexp  *BodyForm
	context R
}

type detectFunc[R any] func(path []pathArc, original, form *BodyForm) (R, bool, error)

func visitDetectInner[R any](path *[]pathArc, res *[]pathDetectResult[R], f detectFunc[R], original, bf *BodyForm) error {
	idx := len(*path)
	visit := func(arc pathArc, sub *BodyForm) error {
		*path = append(*path, arc)
		err := visitDetectInner(path, res, f, original, sub)
		*path = (*path)[:idx]
		return err
	}
	switch bf.Kind {
	case BodyCall:
		for i, a := range bf.Args {
			if err := visit(callArgumentArc(i), a); err != nil {
				return err
			}
		}
		if bf.Tail != nil {
			if err := visit(callArgumentArc(len(bf.Args)), bf.Tail); err != nil {
				return err
			}
		}
	case BodyLet:
		for i, b := range bf.Let.Bindings {
			if err := visit(letBindingArc(i), b.Body); err != nil {
				return err
			}
		}
		if err := visit(bodyOfArc, bf.Let.Body); err != nil {
			return err
		}
	case BodyLambda:
		if err := visit(bodyOfArc, bf.Lambda.Body); err != nil {
			return err
		}
	case BodyMod:
		if err := visit(bodyOfArc, bf.Mod.Exp); err != nil {
			return err
		}
	}
	r, ok, err := f(*path, original, bf)
	if err != nil {
		return err
	}
	if ok {
		*res = append(*res, pathDetectResult[R]{path: clonePath(*path), subexp: bf, context: r})
	}
	return nil
}

// visitDetectInBodyform collects the subexpressions of bf that f selects,
// children before parents.
func visitDetectInBodyform[R any](f detectFunc[R], bf *BodyForm) ([]pathDetectResult[R], error) {
	var path []pathArc
	var res []pathDetectResult[R]
	err := visitDetectInner(&path, &res, f, bf, bf)
	return res, err
}

type replaceFunc[R any] func(r *pathDetectResult[R], bf *BodyForm) *BodyForm

func overlapping[R any](current []pathArc, replacements []pathDetectResult[R]) []pathDetectResult[R] {
	var out []pathDetectResult[R]
	for _, r := range replacements {
		if pathOverlap(current, r.path) {
			out = append(out, r)
		}
	}
	return out
}

func replaceInnerList[R any](current *[]pathArc, replacements []pathDetectResult[R], items []*BodyForm, tail *BodyForm, arc func(int) pathArc, f replaceFunc[R]) ([]*BodyForm, *BodyForm) {
	var collection []*BodyForm
	var newTail *BodyForm
	idx := len(*current)
	n := len(items)
	all := append([]*BodyForm(nil), items...)
	if tail != nil {
		all = append(all, tail)
	}
	for i, a := range all {
		*current = append(*current, arc(i))
		pass := overlapping(*current, replacements)
		v := a
		if len(pass) > 0 {
			v = replaceInSubset(current, pass, a, f)
		}
		if i == n {
			newTail = v
		} else {
			collection = append(collection, v)
		}
		*current = (*current)[:idx]
	}
	return collection, newTail
}

func replaceInnerBody[R any](current *[]pathArc, replacements []pathDetectResult[R], outer, inner *BodyForm, make func(*BodyForm) *BodyForm, f replaceFunc[R]) *BodyForm {
	idx := len(*current)
	*current = append(*current, bodyOfArc)
	defer func() { *current = (*current)[:idx] }()
	pass := overlapping(*current, replacements)
	if len(pass) == 0 {
		return outer
	}
	return make(replaceInSubset(current, pass, inner, f))
}

func replaceInSubset[R any](current *[]pathArc, replacements []pathDetectResult[R], bf *BodyForm, f replaceFunc[R]) *BodyForm {
	for i := range replacements {
		if pathsEqual(replacements[i].path, *current) {
			return f(&replacements[i], bf)
		}
	}
	switch bf.Kind {
	case BodyCall:
		args, tail := replaceInnerList(current, replacements, bf.Args, bf.Tail, callArgumentArc, f)
		return callForm(bf.CallLoc, args, tail)
	case BodyLet:
		d := bf.Let
		idx := len(*current)
		*current = append(*current, bodyOfArc)
		newBody := replaceInSubset(current, overlapping(*current, replacements), d.Body, f)
		*current = (*current)[:idx]
		bodies := make([]*BodyForm, len(d.Bindings))
		for i, b := range d.Bindings {
			bodies[i] = b.Body
		}
		newBodies, _ := replaceInnerList(current, replacements, bodies, nil, letBindingArc, f)
		bindings := make([]*Binding, len(d.Bindings))
		for i, b := range d.Bindings {
			if newBodies[i] == b.Body {
				bindings[i] = b
			} else {
				nb := *b
				nb.Body = newBodies[i]
				bindings[i] = &nb
			}
		}
		nd := *d
		nd.Bindings = bindings
		nd.Body = newBody
		return letForm(bf.LetKind, &nd)
	case BodyLambda:
		return replaceInnerBody(current, replacements, bf, bf.Lambda.Body, func(b *BodyForm) *BodyForm {
			nl := *bf.Lambda
			nl.Body = b
			return &BodyForm{Kind: BodyLambda, Lambda: &nl}
		}, f)
	case BodyMod:
		return replaceInnerBody(current, replacements, bf, bf.Mod.Exp, func(b *BodyForm) *BodyForm {
			nm := *bf.Mod
			nm.Exp = b
			return &BodyForm{Kind: BodyMod, CallLoc: bf.CallLoc, Mod: &nm}
		}, f)
	}
	return bf
}

// replaceInBodyform replaces the subexpressions at the replacements' paths
// with what f makes of them; nil if two of the paths overlap.
func replaceInBodyform[R any](replacements []pathDetectResult[R], bf *BodyForm, f replaceFunc[R]) *BodyForm {
	if len(replacements) == 0 {
		return bf
	}
	for i, p := range replacements {
		for _, q := range replacements[i+1:] {
			if pathOverlap(p.path, q.path) {
				return nil
			}
		}
	}
	var current []pathArc
	return replaceInSubset(&current, replacements, bf, f)
}

// retrieveBodyform is the subexpression of found at path, or nil.
func retrieveBodyform(path []pathArc, found *BodyForm) *BodyForm {
	for _, p := range path {
		switch p.kind {
		case arcLetBinding:
			if found.Kind != BodyLet || p.n >= len(found.Let.Bindings) {
				return nil
			}
			found = found.Let.Bindings[p.n].Body
		case arcCallArgument:
			if found.Kind != BodyCall {
				return nil
			}
			switch {
			case p.n > len(found.Args):
				return nil
			case p.n == len(found.Args):
				if found.Tail == nil {
					return nil
				}
				found = found.Tail
			default:
				found = found.Args[p.n]
			}
		case arcBodyOf:
			switch found.Kind {
			case BodyLet:
				found = found.Let.Body
			case BodyLambda:
				found = found.Lambda.Body
			case BodyMod:
				found = found.Mod.Exp
			default:
				return nil
			}
		}
	}
	return found
}
