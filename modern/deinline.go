package modern

import (
	"slices"
	"strings"
)

// sexpScale is the size measure deinlining minimizes.
func sexpScale(s *SExp) uint64 {
	switch s.Kind {
	case Cons:
		return 1 + sexpScale(s.First) + sexpScale(s.Rest)
	case Nil:
		return 1
	case QuotedString, Atom:
		return 1 + uint64(len(s.Bytes))
	case Integer:
		bits := uint64(s.Int.BitLen())
		if bits > 0 {
			bits--
		}
		return 1 + bits/8
	}
	return 1
}

func findRoots(visited, roots stringSet, g *functionDependencyGraph, function string) {
	if visited[function] {
		return
	}
	visited[function] = true
	if f, ok := g.helpers[function]; ok && f.status == depUserNonInline {
		roots[function] = true
		return
	}
	if parents, ok := g.parents(function); ok {
		for _, p := range sortedSet(parents) {
			findRoots(visited, roots, g, p)
		}
	}
}

func compareStringSlices(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := strings.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return len(a) - len(b)
}

func intersects(a, b stringSet) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

// deinlineOpt makes synthetic functions (from let forms) inline or not,
// whichever makes the program smaller. clvm_tools_rs walks the function
// sets in HashMap order before stepping 25; this walks them sorted, as
// clvm_tools_rs does from stepping 25.
func deinlineOpt(ctx *compileContext, opts *Opts, cf *CompileForm) (*CompileForm, error) {
	if len(cf.Helpers) == 0 {
		return cf, nil
	}
	// In a module's phases the search can't change the program, since
	// synthetic helpers stay non-inline there.
	if opts.modulePhase != nil {
		return cf, nil
	}
	g := newDepgraph(cf, false)
	compileform := *cf
	compileform.Helpers = append([]*HelperForm(nil), cf.Helpers...)
	best := cf
	generated, err := codegen(ctx, opts, best)
	if err != nil {
		return nil, err
	}
	metric := sexpScale(generated)

	flip := func(i int) bool {
		h := compileform.Helpers[i]
		if h.Kind == HelperDefun && h.Defun.Synthetic == NoInlinePreference {
			compileform.Helpers[i] = defunHelper(!h.Inline, h.Defun)
			return true
		}
		return false
	}
	helperToIndex := map[string]int{}
	for i, h := range cf.Helpers {
		helperToIndex[string(h.Name())] = i
	}
	var leaves []string
	for _, l := range g.leaves() {
		if h, ok := g.helpers[l]; ok && h.status != depUserNonInline {
			leaves = append(leaves, l)
		}
	}
	roots := map[string]stringSet{}
	for _, l := range leaves {
		leafRoots := stringSet{}
		findRoots(stringSet{}, leafRoots, g, l)
		if len(leafRoots) == 0 {
			leafRoots[l] = true
		}
		roots[l] = leafRoots
	}
	type rootSet struct {
		names  []string
		set    stringSet
		leaves stringSet
	}
	rootSets := map[string]*rootSet{}
	for _, l := range leaves {
		names := sortedSet(roots[l])
		key := strings.Join(names, "\x00")
		if _, ok := rootSets[key]; !ok {
			rootSets[key] = &rootSet{names: names, set: roots[l], leaves: stringSet{}}
		}
	}
	for _, l := range leaves {
		for _, rs := range rootSets {
			if intersects(rs.set, roots[l]) {
				rs.leaves[l] = true
			}
		}
	}
	type inlineTree struct {
		roots     []string
		functions []string
	}
	var trees []inlineTree
	for _, rs := range rootSets {
		full := stringSet{}
		for _, r := range rs.names {
			g.getFullDependsOn(full, r)
		}
		if len(full) == 0 {
			full = copyMap(rs.leaves)
		}
		trees = append(trees, inlineTree{roots: rs.names, functions: sortedSet(full)})
	}
	slices.SortFunc(trees, func(a, b inlineTree) int {
		if c := compareStringSlices(a.roots, b.roots); c != 0 {
			return c
		}
		return compareStringSlices(a.functions, b.functions)
	})
	for _, t := range trees {
		for {
			start := metric
			for _, f := range t.functions {
				i, ok := helperToIndex[f]
				if !ok {
					return nil, errAt(compileform.Loc, "We have a helper name that has no index?")
				}
				old := compileform.Helpers[i]
				if !flip(i) {
					continue
				}
				smaller, err := codegen(ctx, opts, &compileform)
				if err != nil {
					return nil, err
				}
				if m := sexpScale(smaller); m >= metric {
					compileform.Helpers[i] = old
				} else {
					metric = m
					b := compileform
					b.Helpers = append([]*HelperForm(nil), compileform.Helpers...)
					best = &b
				}
			}
			if start == metric {
				break
			}
		}
	}
	return best, nil
}
