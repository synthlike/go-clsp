package modern

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Common subexpression elimination, clvm_tools_rs's optimize::cse.

type cseInstance struct{ path []pathArc }

type cseDetectionRaw struct {
	hash      string
	subexp    *BodyForm
	instances []cseInstance
}

type cseDetection struct {
	hash      string
	root      []pathArc
	saturated bool
	subexp    *BodyForm
	instances []cseInstance
}

type cseCondition struct {
	path      []pathArc
	canonical bool
}

type bindingStackEntry struct {
	binding *Binding
	merge   bool
}

type bindingStackItem struct {
	target   []pathArc
	bindings []bindingStackEntry
}

func isConstantForm(bf *BodyForm) bool { return isPrimitive(bf) }

func isFullyDominated(cse cseDetectionRaw, detections []cseDetectionRaw) bool {
	hosts := stringSet{}
	for _, i := range cse.instances {
		for _, d := range detections {
			if d.hash == cse.hash {
				continue
			}
			for _, di := range d.instances {
				if pathOverlapOneWay(di.path, i.path) {
					hosts[d.hash] = true
				}
			}
		}
	}
	return len(hosts) == 1
}

func cseDetect(fe *BodyForm) ([]cseDetectionRaw, error) {
	found, err := visitDetectInBodyform(func(path []pathArc, _, form *BodyForm) (string, bool, error) {
		if len(path) == 0 || path[len(path)-1] == callArgumentArc(0) {
			return "", false, nil
		}
		if form.Kind == BodyValue && form.Sexp.Kind == Atom {
			return "", false, nil
		}
		if getComBody(form) != nil || isConstantForm(form) {
			return "", false, nil
		}
		return string(Sha256tree(form.ToSexp())), true, nil
	}, fe)
	if err != nil {
		return nil, err
	}
	byHash := map[string][]pathDetectResult[string]{}
	for _, e := range found {
		byHash[e.context] = append(byHash[e.context], e)
	}
	var detections []cseDetectionRaw
	for _, k := range sortedKeys(byHash) {
		v := byHash[k]
		if len(v) < 2 {
			continue
		}
		d := cseDetectionRaw{hash: k, subexp: v[0].subexp}
		for _, item := range v {
			d.instances = append(d.instances, cseInstance{item.path})
		}
		detections = append(detections, d)
	}
	var useful []cseDetectionRaw
	for _, d := range detections {
		if !isFullyDominated(d, detections) {
			useful = append(useful, d)
		}
	}
	return useful, nil
}

func numberOfOverlaps(detections []cseDetection, cse cseDetection) int {
	n := 0
	for _, i := range cse.instances {
		for _, d := range detections {
			if d.hash == cse.hash {
				continue
			}
			for _, j := range d.instances {
				if pathOverlapOneWay(i.path, j.path) {
					n++
				}
			}
		}
	}
	return n
}

type countedDetection struct {
	count int
	d     cseDetection
}

func sortedCseDetectionsByApplicability(ds []cseDetection) []countedDetection {
	r := make([]countedDetection, len(ds))
	for i, d := range ds {
		r[i] = countedDetection{numberOfOverlaps(ds, d), d}
	}
	sort.SliceStable(r, func(i, j int) bool { return r[i].count < r[j].count })
	return r
}

func isOneEnvRef(bf *BodyForm) bool {
	s := bf.ToSexp()
	l := bf.Loc()
	return s.EqualTo(NewAtom(l, []byte{1})) || s.EqualTo(NewAtomString(l, "@")) || s.EqualTo(NewAtomString(l, "@*env*"))
}

func isCanonicalApplyParent(p []pathArc, root *BodyForm) (bool, error) {
	if len(p) == 0 || p[len(p)-1] != callArgumentArc(1) {
		return false, nil
	}
	parent := retrieveBodyform(p[:len(p)-1], root)
	if parent == nil {
		return false, errAt(root.Loc(), fmt.Sprintf("Impossible: could not retrieve parent of existing expression (root %s)", root.ToSexp()))
	}
	if parent.Kind == BodyCall && parent.Tail == nil {
		if len(parent.Args) != 3 || !isApplyAtom(parent.Args[0].ToSexp()) {
			return false, nil
		}
		return isOneEnvRef(parent.Args[2]), nil
	}
	return false, nil
}

func getComBody(bf *BodyForm) *BodyForm {
	if bf.Kind == BodyCall && bf.Tail == nil && len(bf.Args) == 2 && bf.Args[0].ToSexp().EqualTo(NewAtomString(bf.Loc(), "com")) {
		return bf.Args[1]
	}
	return nil
}

func detectConditions(bf *BodyForm) ([]cseCondition, error) {
	found, err := visitDetectInBodyform(func(path []pathArc, root, form *BodyForm) (bool, bool, error) {
		ok, err := isCanonicalApplyParent(path, root)
		if err != nil || !ok {
			return false, false, err
		}
		if form.Kind == BodyCall && form.Tail == nil {
			if len(form.Args) != 4 || !isIAtom(form.Args[0].ToSexp()) {
				return false, false, nil
			}
			return getComBody(form.Args[2]) != nil && getComBody(form.Args[3]) != nil, true, nil
		}
		return false, false, nil
	}, bf)
	if err != nil {
		return nil, err
	}
	r := make([]cseCondition, len(found))
	for i, f := range found {
		r[i] = cseCondition{path: f.path, canonical: f.context}
	}
	return r, nil
}

func cseIsCovering(opts *Opts, conditions []cseCondition, cPath []pathArc, instances []cseInstance) bool {
	var targets [3][]pathArc
	for i := range targets {
		targets[i] = append(clonePath(cPath), callArgumentArc(i+1))
	}
	if !opts.Dialect.CseDominance {
		var have [3]bool
		for k, t := range targets {
			for _, i := range instances {
				if pathOverlapOneWay(t, i.path) {
					have[k] = true
					break
				}
			}
		}
		return have[0] || (have[1] && have[2])
	}
	var ok [3]bool
	for k, t := range targets {
		populated := false
		for _, i := range instances {
			if pathOverlapOneWay(t, i.path) {
				populated = true
				break
			}
		}
		undominated := 0
		for _, c := range conditions {
			if pathsEqual(c.path, cPath) || !pathOverlapOneWay(t, c.path) {
				continue
			}
			applies := false
			for _, i := range instances {
				if pathOverlapOneWay(c.path, i.path) {
					applies = true
					break
				}
			}
			if applies && !cseIsCovering(opts, conditions, c.path, instances) {
				undominated++
			}
		}
		ok[k] = populated && undominated == 0
	}
	return ok[0] || (ok[1] && ok[2])
}

func cseClassifyByConditions(opts *Opts, conditions []cseCondition, detections []cseDetectionRaw) []cseDetection {
	var r []cseDetection
	for _, d := range detections {
		if len(d.instances) == 0 {
			continue
		}
		// clvm_tools_rs's search for a common prefix starts at length 0,
		// so the root is always the first instance's path
		root := d.instances[0].path
		canonical := true
		for _, c := range conditions {
			if pathOverlapOneWay(c.path, root) {
				if !(c.canonical && cseIsCovering(opts, conditions, c.path, d.instances)) {
					canonical = false
					break
				}
			}
		}
		r = append(r, cseDetection{hash: d.hash, subexp: d.subexp, instances: d.instances, saturated: canonical, root: root})
	}
	return r
}

func detectCommonCseRoot(ceiling []pathArc, hasCeiling bool, instances []cseInstance) ([]pathArc, bool) {
	if len(instances) == 0 {
		return nil, true
	}
	minSize := len(instances[0].path)
	for _, i := range instances {
		minSize = min(minSize, len(i.path))
	}
	target := instances[0].path
	lastMatch := minSize
	for idx := 0; idx < minSize; idx++ {
		for _, i := range instances {
			if i.path[idx] != instances[0].path[idx] {
				lastMatch = min(lastMatch, idx)
				target = instances[0].path[:lastMatch]
				break
			}
		}
	}
	for idx := len(target) - 1; idx >= 0; idx-- {
		if hasCeiling {
			if len(ceiling) > idx || (len(ceiling) == idx && !pathsEqual(target[:idx], ceiling)) {
				return nil, false
			}
		}
		if target[idx] == bodyOfArc {
			return clonePath(target[:idx+1]), true
		}
	}
	if hasCeiling && len(ceiling) != 0 {
		return nil, false
	}
	return nil, true
}

func findAffectedLambdas(instances []cseInstance, commonRoot []pathArc, bf *BodyForm) ([]pathDetectResult[struct{}], error) {
	return visitDetectInBodyform(func(path []pathArc, _, form *BodyForm) (struct{}, bool, error) {
		if pathOverlapOneWay(path, commonRoot) {
			return struct{}{}, false, nil
		}
		if form.Kind == BodyLambda {
			for _, i := range instances {
				if pathOverlapOneWay(path, i.path) {
					return struct{}{}, true, nil
				}
			}
		}
		return struct{}{}, false, nil
	}, bf)
}

func addVariableToLambdaCapture(vn []byte, bf *BodyForm) *BodyForm {
	if bf.Kind != BodyLambda {
		return bf
	}
	l := bf.Loc()
	v := NewAtom(l, vn)
	nl := *bf.Lambda
	nl.CaptureArgs = NewCons(l, v, bf.Lambda.CaptureArgs)
	nl.Captures = makeConsForm(l, valueForm(v), bf.Lambda.Captures)
	return &BodyForm{Kind: BodyLambda, Lambda: &nl}
}

type cseBindingSite struct {
	target  []pathArc
	binding *Binding
}

func patternNames(p BindingPattern) [][]byte {
	if p.Complex != nil {
		return collectUsedNamesSexp(p.Complex)
	}
	return [][]byte{p.Name}
}

func namesSet(names [][]byte) stringSet {
	s := stringSet{}
	for _, n := range names {
		s[string(n)] = true
	}
	return s
}

func detectMergeIntoHostAssign(target []pathArc, body *BodyForm, b *Binding) bool {
	root := retrieveBodyform(target, body)
	if root == nil || root.Kind != BodyLet || root.LetKind == LetParallel {
		return false
	}
	used := namesSet(collectUsedNamesBodyform(b.Body))
	for _, lb := range root.Let.Bindings {
		for _, n := range patternNames(lb.Pattern) {
			if used[string(n)] {
				return true
			}
		}
	}
	return false
}

func mergeCseBinding(body *BodyForm, b *Binding) *BodyForm {
	if body.Kind == BodyLet && body.LetKind == LetAssign {
		nd := *body.Let
		nd.Bindings = append(append([]*Binding(nil), body.Let.Bindings...), b)
		return letForm(LetAssign, &nd)
	}
	return body
}

func matchBindings(bindings []*Binding, used stringSet) stringSet {
	r := stringSet{}
	for _, b := range bindings {
		for _, n := range patternNames(b.Pattern) {
			if used[string(n)] {
				r[string(n)] = true
			}
		}
	}
	return r
}

func pathDebug(p []pathArc) string {
	parts := make([]string, len(p))
	for i, a := range p {
		switch a.kind {
		case arcLetBinding:
			parts[i] = fmt.Sprintf("LetBinding(%d)", a.n)
		case arcCallArgument:
			parts[i] = fmt.Sprintf("CallArgument(%d)", a.n)
		default:
			parts[i] = "BodyOf"
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// cseOptimizeBodyform binds subexpressions that b computes more than once.
func cseOptimizeBodyform(opts *Opts, loc Srcloc, name []byte, allowMerge bool, b *BodyForm) (*BodyForm, error) {
	conditions, err := detectConditions(b)
	if err != nil {
		return nil, err
	}
	raw, err := cseDetect(b)
	if err != nil {
		return nil, err
	}
	if opts.Dialect.CseDominance || opts.Dialect.Stepping >= 26 {
		sort.SliceStable(raw, func(i, j int) bool {
			return comparePaths(raw[i].instances[0].path, raw[j].instances[0].path) < 0
		})
	}
	detections := sortedCseDetectionsByApplicability(cseClassifyByConditions(opts, conditions, raw))
	body := b
	var stack []bindingStackItem
	for len(detections) > 0 {
		split := 0
		for split < len(detections) && detections[split].count == 0 {
			split++
		}
		var keep []cseDetection
		for _, d := range detections[split:] {
			keep = append(keep, d.d)
		}
		if split == 0 && len(keep) > 0 {
			return nil, errAt(loc, fmt.Sprintf("CSE optimization failed in helper %s", decodeString(name)))
		}
		sites := map[string][]cseBindingSite{}
		var siteKeys [][]pathArc
		for _, cd := range detections[:split] {
			d := cd.d
			if len(d.instances) == 0 {
				break
			}
			if !d.saturated {
				continue
			}
			prototype := retrieveBodyform(d.instances[0].path, body)
			if prototype == nil {
				return nil, errAt(loc, fmt.Sprintf("CSE Error in %s: could not find form to replace for path %s", decodeString(name), pathDebug(d.instances[0].path)))
			}
			used := namesSet(collectUsedNamesBodyform(prototype))
			var ceiling []pathArc
			hasCeiling := false
			for _, inst := range d.instances {
				for idx := len(inst.path) - 1; idx >= 0; idx-- {
					want := clonePath(inst.path[:idx])
					if f := retrieveBodyform(want, body); f != nil && f.Kind == BodyLet {
						if len(matchBindings(f.Let.Bindings, used)) > 0 {
							ceiling = append(want, bodyOfArc)
							hasCeiling = true
							break
						}
					}
				}
			}
			newName := gensym([]byte("cse"))
			newVar := valueForm(NewAtom(prototype.Loc(), newName))
			replacement := make([]pathDetectResult[struct{}], len(d.instances))
			for i, inst := range d.instances {
				replacement[i] = pathDetectResult[struct{}]{path: inst.path, subexp: newVar}
			}
			replacePath, ok := detectCommonCseRoot(ceiling, hasCeiling, d.instances)
			if !ok {
				continue
			}
			lambdas, err := findAffectedLambdas(d.instances, replacePath, b)
			if err != nil {
				return nil, err
			}
			res := replaceInBodyform(lambdas, body, func(_ *pathDetectResult[struct{}], bf *BodyForm) *BodyForm {
				return addVariableToLambdaCapture(newName, bf)
			})
			if res == nil {
				return nil, errAt(loc, "error forwarding cse capture into lambda, which should work")
			}
			body = res
			res = replaceInBodyform(replacement, body, func(v *pathDetectResult[struct{}], _ *BodyForm) *BodyForm {
				return v.subexp
			})
			if res == nil {
				return nil, errAt(loc, fmt.Sprintf("cse replacement failed in helper %s, which shouldn't be possible", decodeString(name)))
			}
			body = res
			nameAtom := NewAtom(prototype.Loc(), newName)
			key := pathDebug(replacePath)
			if _, ok := sites[key]; !ok {
				siteKeys = append(siteKeys, replacePath)
			}
			sites[key] = append(sites[key], cseBindingSite{target: replacePath, binding: &Binding{
				Loc: prototype.Loc(), NL: prototype.Loc(), Pattern: BindingPattern{Complex: nameAtom}, Body: prototype,
			}})
		}
		detections = sortedCseDetectionsByApplicability(keep)
		// the binding sites in descending path order (a reversed BTreeMap)
		slices.SortFunc(siteKeys, func(a, b []pathArc) int { return comparePaths(b, a) })
		for _, target := range siteKeys {
			var entries []bindingStackEntry
			for _, s := range sites[pathDebug(target)] {
				entries = append(entries, bindingStackEntry{
					binding: s.binding,
					merge:   allowMerge && detectMergeIntoHostAssign(target, body, s.binding),
				})
			}
			stack = append(stack, bindingStackItem{target: target, bindings: entries})
		}
	}
	if len(stack) == 0 {
		return body, nil
	}
	var sorted []bindingStackItem
	for len(stack) > 0 {
		var still, notDominated []bindingStackItem
		for _, it := range stack {
			dominated := false
			for _, other := range stack {
				if !pathsEqual(other.target, it.target) && pathOverlapOneWay(other.target, it.target) {
					dominated = true
					break
				}
			}
			if dominated {
				still = append(still, it)
			} else {
				notDominated = append(notDominated, it)
			}
		}
		sorted = append(sorted, notDominated...)
		stack = still
	}
	for k := len(sorted) - 1; k >= 0; k-- {
		it := sorted[k]
		spec := []pathDetectResult[struct{}]{{path: it.target, subexp: body}}
		var toMerge, notToMerge []bindingStackEntry
		for _, e := range it.bindings {
			if e.merge {
				toMerge = append(toMerge, e)
			} else {
				notToMerge = append(notToMerge, e)
			}
		}
		fbLoc := body.Loc()
		res := replaceInBodyform(spec, body, func(_ *pathDetectResult[struct{}], bf *BodyForm) *BodyForm {
			out := bf
			for _, e := range toMerge {
				out = mergeCseBinding(out, e.binding)
			}
			if len(notToMerge) == 0 {
				return out
			}
			bindings := make([]*Binding, len(notToMerge))
			for i, e := range notToMerge {
				bindings[i] = e.binding
			}
			return letForm(LetParallel, &LetData{
				Loc: fbLoc, InlineHint: HintNonInline, HintLoc: loc, Bindings: bindings, Body: out,
			})
		})
		if res == nil {
			return nil, errAt(body.Loc(), fmt.Sprintf("Could not find the target to replace for path %s in %s", pathDebug(it.target), b.ToSexp()))
		}
		body = res
	}
	return body, nil
}
