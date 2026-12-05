package modern

import "sort"

type depgraphKind uint8

const (
	depUserNonInline depgraphKind = iota
	depUserInline
	depSynthetic
)

type depEntry struct {
	name           []byte
	status         depgraphKind
	dependsOn      stringSet
	isDependedOnBy stringSet
}

// functionDependencyGraph is which helpers each helper uses.
type functionDependencyGraph struct {
	helpers       map[string]*depEntry
	withConstants bool
}

func statusFromDefun(inline bool, d *DefunData) depgraphKind {
	switch {
	case d.Synthetic != NotSynthetic:
		return depSynthetic
	case inline:
		return depUserInline
	}
	return depUserNonInline
}

func newDepgraph(program *CompileForm, withConstants bool) *functionDependencyGraph {
	g := &functionDependencyGraph{helpers: map[string]*depEntry{}, withConstants: withConstants}
	for _, h := range program.Helpers {
		switch h.Kind {
		case HelperDefun:
			g.helpers[string(h.Name())] = &depEntry{name: h.Name(), status: statusFromDefun(h.Inline, h.Defun),
				dependsOn: stringSet{}, isDependedOnBy: stringSet{}}
		case HelperDefconstant:
			if withConstants {
				g.helpers[string(h.Name())] = &depEntry{name: h.Name(), status: depSynthetic,
					dependsOn: stringSet{}, isDependedOnBy: stringSet{}}
			}
		}
	}
	for _, h := range program.Helpers {
		switch h.Kind {
		case HelperDefun:
			g.processExpr(string(h.Defun.Name), h.Defun.Body)
		case HelperDefconstant:
			if withConstants {
				g.processExpr(string(h.Const.Name), h.Const.Body)
			}
		}
	}
	return g
}

func (g *functionDependencyGraph) leaves() []string {
	var r []string
	for k, h := range g.helpers {
		if len(h.dependsOn) == 0 {
			r = append(r, k)
		}
	}
	sort.Strings(r)
	return r
}

func (g *functionDependencyGraph) parents(helper string) (stringSet, bool) {
	h, ok := g.helpers[helper]
	if !ok {
		return nil, false
	}
	r := copyMap(h.isDependedOnBy)
	delete(r, helper)
	return r, true
}

func (g *functionDependencyGraph) getFullDependsOn(set stringSet, name string) {
	if h, ok := g.helpers[name]; ok {
		for _, d := range sortedSet(h.dependsOn) {
			if !set[d] {
				set[d] = true
				g.getFullDependsOn(set, d)
			}
		}
	}
}

func (g *functionDependencyGraph) addDependsOn(helper, name string) {
	h, ok1 := g.helpers[helper]
	n, ok2 := g.helpers[name]
	if !ok1 || !ok2 {
		return
	}
	h.dependsOn[name] = true
	n.isDependedOnBy[helper] = true
}

func (g *functionDependencyGraph) processExpr(helper string, e *BodyForm) {
	switch e.Kind {
	case BodyValue:
		if e.Sexp.Kind == Atom {
			g.addDependsOn(helper, string(e.Sexp.Bytes))
		}
	case BodyLet:
		for _, b := range e.Let.Bindings {
			g.processExpr(helper, b.Body)
		}
		g.processExpr(helper, e.Let.Body)
	case BodyCall:
		if e.Tail != nil {
			g.processExpr(helper, e.Tail)
		}
		for _, a := range e.Args {
			g.processExpr(helper, a)
		}
	case BodyLambda:
		g.processExpr(helper, e.Lambda.Captures)
		g.processExpr(helper, e.Lambda.Body)
	}
}

func (g *functionDependencyGraph) getFullDependedOnBy(set stringSet, name string) {
	if h, ok := g.helpers[name]; ok {
		for _, d := range sortedSet(h.isDependedOnBy) {
			if !set[d] {
				set[d] = true
				g.getFullDependedOnBy(set, d)
			}
		}
	}
}
