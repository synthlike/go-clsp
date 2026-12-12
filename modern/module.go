package modern

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	clvm "github.com/synthlike/go-clvm"
)

// Module-style Chialisp: import, export and namespaces, from
// clvm_tools_rs's comptypes.rs, frontend.rs and compiler.rs.

// parseLongNameRelative is ImportLongName::parse: a name starting with a
// dot is relative to the importing module.
func parseLongNameRelative(name []byte) (bool, importLongName) {
	return len(name) > 0 && name[0] == '.', parseLongName(name)
}

func (n importLongName) parent() *importLongName {
	if len(n.components) < 2 {
		return nil
	}
	p := importLongName{n.components[:len(n.components)-1]}
	return &p
}

func (n importLongName) combine(with importLongName) importLongName {
	return importLongName{append(append([][]byte(nil), n.components...), with.components...)}
}

// filename is the name as a path: components joined by slashes, with ext.
func (n importLongName) filename(ext string) string {
	var r []byte
	for i, c := range n.components {
		if i > 0 {
			r = append(r, '/')
		}
		r = append(r, c...)
	}
	return string(r) + ext
}

func (n importLongName) equal(o importLongName) bool {
	if len(n.components) != len(o.components) {
		return false
	}
	for i := range n.components {
		if string(n.components[i]) != string(o.components[i]) {
			return false
		}
	}
	return true
}

// sameNamespace compares two optional namespaces.
func sameNamespace(a, b *importLongName) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.equal(*b)
}

type importSpecKind uint8

const (
	importQualified importSpecKind = iota
	importExposing
	importHiding
)

// qualifiedTarget is the "as Y" of (import qualified X as Y).
type qualifiedTarget struct {
	NL, KW   Srcloc
	Relative bool
	Name     importLongName
}

// listedName is a name after exposing or hiding, with its "as" alias.
type listedName struct {
	NL       Srcloc
	Name     []byte
	HasAlias bool
	Alias    []byte
}

func (n listedName) toSexp() *SExp {
	name := NewAtom(n.NL, n.Name)
	if !n.HasAlias {
		return name
	}
	return NewCons(n.NL, name, NewCons(n.NL, NewAtomString(n.NL, "as"), NewCons(n.NL, NewAtom(n.NL, n.Alias), NewNil(n.NL))))
}

// ModuleImportSpec is how an import names the imported helpers:
// qualified (with an optional target name), exposing some names, or
// hiding some names.
type ModuleImportSpec struct {
	Kind importSpecKind
	// Loc is the qualified import's location, or the exposing or hiding
	// keyword's.
	Loc Srcloc
	// for qualified imports
	NL, KW Srcloc
	Name   importLongName
	Target *qualifiedTarget
	// for exposing and hiding
	Names []listedName
}

func requireKwAtom(kw string, s *SExp) error {
	if s.Kind == Atom && string(s.Bytes) == kw {
		return nil
	}
	return errAt(s.Loc, "'as' keyword expected")
}

// nameAndLoc is a name with its location, if it has one.
type nameAndLoc struct {
	Value []byte
	Loc   *Srcloc
}

// exportFunctionDesc is (export NAME) or (export NAME as ALIAS), and an
// exposed (NAME as ALIAS).
type exportFunctionDesc struct {
	Loc    Srcloc
	KWLoc  *Srcloc
	Name   nameAndLoc
	AsLoc  *Srcloc
	AsName *nameAndLoc
}

// exportProgramDesc is a main program export, (export ARGS BODY).
type exportProgramDesc struct {
	Loc   Srcloc
	KWLoc *Srcloc
	Args  *SExp
	Expr  *BodyForm
}

// Export is one of a module's exports: a main program or a helper.
type Export struct {
	Main     *exportProgramDesc
	Function *exportFunctionDesc
}

// matchAsNamed is match_as_named: NAME or NAME as ALIAS at offset in lst.
func matchAsNamed(loc Srcloc, lst []*SExp, offset int) *exportFunctionDesc {
	small, large := 1+offset, 3+offset
	if len(lst) != small && len(lst) != large {
		return nil
	}
	if lst[offset].Kind != Atom {
		return nil
	}
	kw, nl := lst[0].Loc, lst[offset].Loc
	r := &exportFunctionDesc{Loc: loc, KWLoc: &kw, Name: nameAndLoc{Value: lst[offset].Bytes, Loc: &nl}}
	if len(lst) == large {
		if requireKwAtom("as", lst[1+offset]) != nil {
			return nil
		}
		asLoc := lst[1+offset].Loc
		r.AsLoc = &asLoc
		as := lst[2+offset]
		if as.Kind != Atom {
			return nil
		}
		asNL := as.Loc
		r.AsName = &nameAndLoc{Value: as.Bytes, Loc: &asNL}
	}
	return r
}

// parseImportSpec is ModuleImportSpec::parse: the import spec in forms,
// starting at index at.
func parseImportSpec(loc Srcloc, forms []*SExp, at int) (ModuleImportSpec, error) {
	if at >= len(forms) {
		return ModuleImportSpec{Kind: importHiding, Loc: loc}, nil
	}
	first := forms[at]
	if first.Kind != Atom {
		return ModuleImportSpec{}, errAt(first.Loc, "import must be followed by a name or 'qualified'")
	}
	if string(first.Bytes) == "qualified" {
		if len(forms) < 3 {
			return ModuleImportSpec{}, errAt(loc, "import qualified must be followed by a name")
		}
		second := forms[2]
		if second.Kind != Atom {
			return ModuleImportSpec{}, errAt(second.Loc, "import qualified must be followed by a name")
		}
		p := parseLongName(second.Bytes)
		switch len(forms) {
		case 5:
			if forms[4].Kind != Atom {
				return ModuleImportSpec{}, errAt(forms[4].Loc, "import qualified ... as qname must be a name")
			}
			if err := requireKwAtom("as", forms[3]); err != nil {
				return ModuleImportSpec{}, err
			}
			rel, name := parseLongNameRelative(forms[4].Bytes)
			return ModuleImportSpec{Kind: importQualified, Loc: loc, KW: first.Loc, NL: second.Loc, Name: p,
				Target: &qualifiedTarget{KW: forms[3].Loc, NL: forms[4].Loc, Relative: rel, Name: name}}, nil
		case 3:
			return ModuleImportSpec{Kind: importQualified, Loc: loc, KW: first.Loc, NL: second.Loc, Name: p}, nil
		}
		return ModuleImportSpec{}, errAt(forms[0].Loc, "allowed qualified import forms are (import qualified X) and (import qualified X as Y)")
	}
	at++
	if at >= len(forms) {
		return ModuleImportSpec{Kind: importHiding, Loc: loc}, nil
	}
	kwForm := forms[at]
	var kind importSpecKind
	switch {
	case kwForm.Kind == Atom && string(kwForm.Bytes) == "exposing":
		kind = importExposing
	case kwForm.Kind == Atom && string(kwForm.Bytes) == "hiding":
		kind = importHiding
	default:
		return ModuleImportSpec{}, errAt(kwForm.Loc, "Bad keyword "+kwForm.String()+" in import")
	}
	var words []listedName
	for _, atom := range forms[at+1:] {
		if lst, ok := atom.ProperList(); ok && kind == importExposing {
			if desc := matchAsNamed(loc, lst, 0); desc != nil {
				nl := kwForm.Loc
				if desc.Name.Loc != nil {
					nl = *desc.Name.Loc
				}
				w := listedName{NL: nl, Name: desc.Name.Value}
				if desc.AsName != nil {
					w.HasAlias, w.Alias = true, desc.AsName.Value
				}
				words = append(words, w)
				continue
			}
		}
		switch {
		case atom.Kind == Atom:
			words = append(words, listedName{NL: atom.Loc, Name: atom.Bytes})
		case kind == importHiding:
			return ModuleImportSpec{}, errAt(atom.Loc, "Hiding only allows atoms")
		default:
			return ModuleImportSpec{}, errAt(atom.Loc, "Exposed names must be single atoms or rename directives with 'as'")
		}
	}
	return ModuleImportSpec{Kind: kind, Loc: kwForm.Loc, Names: words}, nil
}

func (s *ModuleImportSpec) toSexp() *SExp {
	switch s.Kind {
	case importQualified:
		items := []*SExp{NewAtomString(s.KW, "qualified"), NewAtom(s.NL, s.Name.bytes())}
		if t := s.Target; t != nil {
			items = append(items, NewAtomString(t.KW, "as"), NewAtom(t.NL, t.Name.bytes()))
		}
		return Enlist(s.Loc, items)
	case importExposing:
		items := []*SExp{NewAtomString(s.Loc, "exposing")}
		for _, n := range s.Names {
			items = append(items, n.toSexp())
		}
		return Enlist(s.Loc, items)
	}
	if len(s.Names) == 0 {
		return NewNil(s.Loc)
	}
	items := []*SExp{NewAtomString(s.Loc, "hiding")}
	for _, n := range s.Names {
		items = append(items, NewAtom(n.NL, n.Name))
	}
	return Enlist(s.Loc, items)
}

// NamespaceData is a namespace: a container of helpers with a dotted
// name, which module resolution draws from.
type NamespaceData struct {
	Loc, KW, NL  Srcloc
	RenderedName []byte
	Longname     importLongName
	Helpers      []*HelperForm
}

func (d *NamespaceData) toSexp() *SExp {
	items := []*SExp{NewAtomString(d.KW, "namespace"), NewAtom(d.NL, d.RenderedName)}
	for _, h := range d.Helpers {
		items = append(items, h.ToSexp())
	}
	return listToCons(d.Loc, items)
}

// NamespaceRefData is an import in a namespace: which namespace it
// refers to and how it names that namespace's helpers.
type NamespaceRefData struct {
	Loc, KW, NL  Srcloc
	RenderedName []byte
	Longname     importLongName
	Spec         ModuleImportSpec
}

func (d *NamespaceRefData) toSexp() *SExp {
	var tail *SExp
	if d.Spec.Kind == importQualified {
		tail = d.Spec.toSexp()
	} else {
		tail = NewCons(d.Loc, NewAtom(d.NL, d.RenderedName), d.Spec.toSexp())
	}
	return NewCons(d.Loc, NewAtomString(d.Loc, "import"), tail)
}

func namespaceRef(loc, kw, nl Srcloc, target importLongName, spec ModuleImportSpec) *HelperForm {
	return &HelperForm{Kind: HelperDefnsref, Nsref: &NamespaceRefData{Loc: loc, KW: kw, NL: nl,
		RenderedName: target.bytes(), Longname: target, Spec: spec}}
}

// compileNamespace is compile_namespace: (namespace NAME HELPERS...).
func compileNamespace(opts *Opts, loc Srcloc, internal []*SExp) (*HelperForm, error) {
	if len(internal) < 2 {
		return nil, errAt(loc, "Namespace must have a name")
	}
	if internal[1].Kind != Atom {
		return nil, errAt(internal[1].Loc, "Namespace name must be an atom")
	}
	parsed := parseLongName(internal[1].Bytes)
	var helpers []*HelperForm
	for _, s := range internal[2:] {
		hs, ok, err := compileHelperform(opts, s)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errAt(s.Loc, "Namespaces must contain only definitions")
		}
		helpers = append(helpers, hs...)
	}
	return &HelperForm{Kind: HelperDefnamespace, Namespace: &NamespaceData{Loc: loc, KW: internal[0].Loc, NL: internal[1].Loc,
		RenderedName: parsed.bytes(), Longname: parsed, Helpers: helpers}}, nil
}

// compileNsref is compile_nsref: an import form.
func compileNsref(loc Srcloc, internal []*SExp) (*HelperForm, error) {
	if len(internal) < 2 {
		return nil, errAt(loc, "import must import a module")
	}
	spec, err := parseImportSpec(loc, internal, 1)
	if err != nil {
		return nil, err
	}
	if spec.Kind == importQualified {
		return namespaceRef(loc, internal[0].Loc, spec.NL, spec.Name, spec), nil
	}
	if internal[1].Kind != Atom {
		return nil, errAt(internal[1].Loc, "Import name must be an atom")
	}
	return namespaceRef(loc, internal[0].Loc, internal[1].Loc, parseLongName(internal[1].Bytes), spec), nil
}

// matchExportForm is match_export_form: an export, or nil if form is not
// one.
func matchExportForm(opts *Opts, form *SExp) (*Export, error) {
	lst, ok := form.ProperList()
	if !ok || len(lst) == 0 || lst[0].Kind != Atom || string(lst[0].Bytes) != "export" {
		return nil, nil
	}
	if efd := matchAsNamed(form.Loc, lst, 1); efd != nil {
		return &Export{Function: efd}, nil
	}
	if len(lst) != 3 {
		return nil, errAt(form.Loc, "Malformed export "+form.String())
	}
	expr, err := compileBodyform(opts, lst[2])
	if err != nil {
		return nil, err
	}
	kw := lst[0].Loc
	return &Export{Main: &exportProgramDesc{Loc: form.Loc, KWLoc: &kw, Args: lst[1], Expr: expr}}, nil
}

// frontendModule is clvm_tools_rs's frontend for a module: the program's
// helpers, including the namespaces of what it imports, and its exports.
func frontendModule(opts *Opts, preForms []*SExp) (*CompileForm, []*Export, error) {
	var includes []IncludeDesc
	forms, err := preprocessModule(opts, &includes, preForms)
	if err != nil {
		return nil, nil, err
	}
	if len(forms) == 0 {
		return nil, nil, errAt(StartOf(opts.Filename), "Module style chialisp programs require at least one export")
	}
	var helpers []*HelperForm
	var exports []*Export
	for _, form := range forms {
		e, err := matchExportForm(opts, form)
		if err != nil {
			return nil, nil, err
		}
		if e != nil {
			exports = append(exports, e)
			continue
		}
		hs, _, err := compileHelperformMM(opts, form, true)
		if err != nil {
			return nil, nil, err
		}
		helpers = append(helpers, hs...)
	}
	loc := forms[0].Loc
	return &CompileForm{Loc: loc, IncludeForms: includes, Args: NewNil(loc), Helpers: helpers,
		Exp: &BodyForm{Kind: BodyQuoted, Sexp: NewNil(loc)}}, exports, nil
}

// moduleCompileOpts is module_compile_opts: modules always have the fixes
// that came before them, and are optimized.
func moduleCompileOpts(opts *Opts) *Opts {
	d := opts.Dialect
	d.IntFix = true
	d.CseDominance = true
	if d.Stepping != 0 && d.Stepping < 26 {
		d.Stepping = 26
	}
	return opts.withOptimize(true).withDialect(d)
}

// captureStandaloneConstants is capture_standalone_constants: the exported
// helpers nothing else depends on.
func captureStandaloneConstants(standalone stringSet, g *functionDependencyGraph, helpers []*HelperForm, exports []*Export) {
	for _, h := range helpers {
		if h.Kind == HelperDefnamespace {
			captureStandaloneConstants(standalone, g, h.Namespace.Helpers, exports)
			continue
		}
		if h.Kind != HelperDefconstant && h.Kind != HelperDefun {
			continue
		}
		exported := false
		for _, e := range exports {
			if e.Function != nil && string(e.Function.Name.Value) == string(h.Name()) {
				exported = true
			}
		}
		if !exported {
			continue
		}
		dependedOn := stringSet{}
		g.getFullDependedOnBy(dependedOn, string(h.Name()))
		if len(dependedOn) == 0 {
			standalone[string(h.Name())] = true
		}
	}
}

// modernizeConstants is modernize_constants: standalone constants become
// module constants.
func modernizeConstants(helpers []*HelperForm, standalone stringSet) []*HelperForm {
	out := make([]*HelperForm, len(helpers))
	for i, h := range helpers {
		switch {
		case h.Kind == HelperDefconstant && standalone[string(h.Const.Name)]:
			d := *h.Const
			d.Kind = ConstModule
			out[i] = &HelperForm{Kind: HelperDefconstant, Const: &d}
		case h.Kind == HelperDefnamespace:
			d := *h.Namespace
			d.Helpers = modernizeConstants(d.Helpers, standalone)
			out[i] = &HelperForm{Kind: HelperDefnamespace, Namespace: &d}
		default:
			out[i] = h
		}
	}
	return out
}

// ModuleComponent is one compiled export of a module.
type ModuleComponent struct {
	Shortname []byte
	Filename  string
	Content   *SExp
	Hash      []byte
}

// ModuleOutput is a compiled module: the summary run prints, a list of
// (name . hash), and the exports, each written to its file.
type ModuleOutput struct {
	Summary    *SExp
	Includes   []IncludeDesc
	Components []ModuleComponent
}

// writeHexFile writes the serialized program to target, as
// DefaultCompilerOpts::write_new_file does.
func writeHexFile(opts *Opts, target string, code *SExp) error {
	a := clvm.NewAllocator()
	n, err := convertToClvm(a, code)
	if err != nil {
		return err
	}
	b, err := clvm.NodeToBytes(a, n)
	if err != nil {
		return err
	}
	data := []byte(hex.EncodeToString(b))
	if opts.WriteFile != nil {
		if err := opts.WriteFile(target, data); err != nil {
			return errAt(StartOf(opts.Filename), fmt.Sprintf("could not write output file %s for %s, error %v", target, opts.Filename, err))
		}
		return nil
	}
	if dir := filepath.Dir(target); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errAt(StartOf(opts.Filename), fmt.Sprintf("could not write output file %s for %s, error %v", target, opts.Filename, err))
		}
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return errAt(StartOf(opts.Filename), fmt.Sprintf("could not write output file %s for %s, error %v", target, opts.Filename, err))
	}
	return nil
}

// withExtension is PathBuf::set_extension.
func withExtension(path, ext string) string {
	dir, file := filepath.Split(path)
	if i := strings.LastIndexByte(file, '.'); i > 0 {
		file = file[:i]
	}
	return dir + file + "." + ext
}

func exportSummary(loc Srcloc, tail *SExp, shortname []byte, code *SExp) ([]byte, *SExp) {
	hash := sha256tree(code)
	return hash, NewCons(loc, NewCons(loc, NewAtom(loc, shortname), NewQuoted(loc, 'x', hash)), tail)
}

// compileModule is compile_module.
func compileModule(ctx *compileContext, opts *Opts, standalone stringSet, program *CompileForm, exports []*Export) (*ModuleOutput, error) {
	loc := program.Loc
	opts = moduleCompileOpts(opts)
	if len(exports) == 0 {
		return nil, errAt(loc, "A chialisp module should have at least one export")
	}
	if len(exports) == 1 && exports[0].Main != nil {
		p := *program
		p.Args = exports[0].Main.Args
		p.Exp = exports[0].Main.Expr
		resolved, err := resolveNamespaces(opts, &p)
		if err != nil {
			return nil, err
		}
		resolved.Helpers = modernizeConstants(resolved.Helpers, standalone)
		output, err := compileFromCompileform(ctx, opts, resolved)
		if err != nil {
			return nil, err
		}
		path := withExtension(opts.Filename, "hex")
		if err := writeHexFile(opts, path, output); err != nil {
			return nil, err
		}
		hash, summary := exportSummary(loc, NewNil(loc), []byte("program"), output)
		return &ModuleOutput{Summary: summary, Includes: resolved.IncludeForms,
			Components: []ModuleComponent{{Shortname: []byte("program"), Filename: path, Content: output, Hash: hash}}}, nil
	}
	return compileNamedExports(ctx, opts, standalone, program, exports)
}

// sha256treeProgram is SHA256TREE_PROGRAM_CLVM, which computes the tree
// hash of its argument.
const sha256treeProgram = "(2 (1 2 (3 (7 5) (1 11 (1 . 2) (2 2 (4 2 (4 9 ()))) (2 2 (4 2 (4 13 ())))) (1 11 (1 . 1) 5)) 1) (4 (1 2 (3 (7 5) (1 11 (1 . 2) (2 2 (4 2 (4 9 ()))) (2 2 (4 2 (4 13 ())))) (1 11 (1 . 1) 5)) 1) 1))"

var sha256treeSexp = sync.OnceValue(func() *SExp {
	parsed, err := ParseSexp(StartOf("*sha256tree*"), []byte(sha256treeProgram), 0)
	if err != nil {
		panic(err)
	}
	return parsed[0]
})

// formHashExpression is form_hash_expression: the tree hash of inner.
func formHashExpression(inner *BodyForm) *BodyForm {
	l := inner.Loc()
	return callForm(l, []*BodyForm{
		valueForm(NewInt(l, 2)),
		quotedForm(sha256treeSexp()),
		callForm(l, []*BodyForm{valueForm(NewInt(l, 4)), inner, quotedForm(NewNil(l))}, nil),
	}, nil)
}

// addInlineHashForConstant is add_inline_hash_for_constant: NAME_hash, an
// inline function giving NAME's tree hash.
func addInlineHashForConstant(program *CompileForm, loc Srcloc, name []byte) {
	program.Helpers = append(program.Helpers, defunHelper(true, &DefunData{
		Loc: loc, NL: loc, Name: append(append([]byte(nil), name...), "_hash"...),
		Args: NewNil(loc), OrigArgs: NewNil(loc),
		Body:      formHashExpression(valueForm(NewAtom(loc, name))),
		Synthetic: WantInline,
	}))
}

// exportName is the name an export is written under: its alias, if any.
func (e *exportFunctionDesc) exportName() []byte {
	if e.AsName != nil {
		return e.AsName.Value
	}
	return e.Name.Value
}

// exportPair is (c (c "name" value) rest).
func exportPair(loc Srcloc, name []byte, value *BodyForm, rest *BodyForm) *BodyForm {
	cons := valueForm(NewInt(loc, 4))
	return callForm(loc, []*BodyForm{cons, callForm(loc, []*BodyForm{cons, valueForm(NewQuoted(loc, '"', name)), value}, nil), rest}, nil)
}

// formModuleProgramCommonBody is form_module_program_common_body: the
// program without its standalone constants, giving the list of the other
// exports.
func formModuleProgramCommonBody(standalone stringSet, program CompileForm, exports []*Export) *CompileForm {
	var helpers []*HelperForm
	for _, h := range program.Helpers {
		if !standalone[string(h.Name())] {
			helpers = append(helpers, h)
		}
	}
	program.Helpers = helpers
	loc := program.Loc
	body := valueForm(NewNil(loc))
	for _, e := range exports {
		if f := e.Function; f != nil && !standalone[string(f.Name.Value)] {
			body = exportPair(loc, f.exportName(), valueForm(NewAtom(loc, f.Name.Value)), body)
		}
	}
	program.Exp = body
	return &program
}

// populateExportMap is populate_export_map: it runs code, which gives a
// list of (name . value), and records each value and its hash.
func populateExportMap(exportMap map[string]*SExp, opts *Opts, code *SExp) error {
	result, err := runSexp(opts.primMap, nil, code, NewNil(code.Loc))
	if err != nil {
		return toCompileErr(err)
	}
	for result.Kind == Cons {
		if first := result.First; first.Kind == Cons {
			if name := first.First.Atomize(); name.Kind == Atom {
				value := first.Rest
				exportMap[string(name.Bytes)+"_hash"] = NewAtom(value.Loc, sha256tree(value))
				exportMap[string(name.Bytes)] = value
			}
		}
		result = result.Rest
	}
	return nil
}

// hexOutputPath is create_hex_output_path: FILE_NAME.hex beside the source
// file.
func hexOutputPath(filename, name string) string {
	dir, file := filepath.Split(filename)
	if i := strings.LastIndexByte(file, '.'); i > 0 {
		file = file[:i]
	}
	if file == "" {
		file = "program"
	}
	return filepath.Join(dir, file+"_"+name+".hex")
}

// compileNamedExports is compile_module for (export NAME) forms: a common
// phase compiles the exports others depend on, with their shared
// environment, then each export is compiled over that environment.
func compileNamedExports(ctx *compileContext, opts *Opts, standalone stringSet, program *CompileForm, exports []*Export) (*ModuleOutput, error) {
	loc := program.Loc
	prog := *program
	prog.Helpers = append([]*HelperForm(nil), program.Helpers...)
	for _, e := range exports {
		if f := e.Function; f != nil && !standalone[string(f.Name.Value)] {
			addInlineHashForConstant(&prog, prog.Loc, f.Name.Value)
		}
	}

	commonOpts := opts.withModulePhase(&ModulePhase{Kind: phaseCommon, HasEnv: true})
	commonProgram, err := resolveNamespaces(commonOpts, formModuleProgramCommonBody(standalone, prog, exports))
	if err != nil {
		return nil, err
	}
	hasFunctions, hasEnv := false, false
	for _, h := range commonProgram.Helpers {
		switch {
		case h.Kind == HelperDefun:
			hasFunctions, hasEnv = true, true
		case h.Kind == HelperDefconstant && h.Const.Tabled:
			hasEnv = true
		}
	}
	if !hasFunctions {
		commonOpts = opts.withModulePhase(&ModulePhase{Kind: phaseCommon, HasEnv: hasEnv})
		if commonProgram, err = resolveNamespaces(commonOpts, formModuleProgramCommonBody(standalone, prog, exports)); err != nil {
			return nil, err
		}
	}
	commonProgram.Helpers = modernizeConstants(commonProgram.Helpers, standalone)
	commonOutput, err := compileFromCompileform(ctx, commonOpts, commonProgram)
	if err != nil {
		return nil, err
	}
	triple, ok := commonOutput.ProperList()
	if !ok || len(triple) != 3 {
		return nil, errAt(commonProgram.Loc, fmt.Sprintf("Wrong environment shape result from common phase code generation: %s", commonOutput))
	}
	envShape, env, code := triple[0], triple[1], triple[2]
	exportMap := map[string]*SExp{}
	if err := populateExportMap(exportMap, opts, code); err != nil {
		return nil, err
	}

	standaloneOpts := opts.withModulePhase(&ModulePhase{Kind: phaseStandalone, Env: envShape, EmptyCommonPhase: !hasEnv, LeftEnvValue: env})
	for _, e := range exports {
		f := e.Function
		if f == nil {
			return nil, errAt(loc, "got program, wanted fun")
		}
		_, h, found := findHelperTarget(prog.Helpers, nil, f.Name.Value, parseLongName(f.Name.Value))
		if !found {
			return nil, errAt(prog.Loc, fmt.Sprintf("export helper %s not present while generating standalone constant code", decodeString(f.Name.Value)))
		}
		hl := h.Loc()
		second := prog
		second.Exp = exportPair(hl, f.exportName(), valueForm(NewAtom(hl, f.Name.Value)), valueForm(NewNil(hl)))
		resolved, err := resolveNamespaces(standaloneOpts, &second)
		if err != nil {
			return nil, err
		}
		resolved.Helpers = modernizeConstants(resolved.Helpers, standalone)
		compiled, err := compileFromCompileform(ctx, standaloneOpts, resolved)
		if err != nil {
			return nil, err
		}
		if err := populateExportMap(exportMap, opts, compiled); err != nil {
			return nil, err
		}
	}

	names := make([]string, 0, len(exportMap))
	for n := range exportMap {
		names = append(names, n)
	}
	sort.Strings(names)
	out := &ModuleOutput{Summary: NewNil(loc), Includes: prog.IncludeForms}
	for _, n := range names {
		value := exportMap[n]
		path := hexOutputPath(opts.Filename, decodeString([]byte(n)))
		m := ModuleComponent{Shortname: []byte(n), Filename: path, Content: value, Hash: sha256tree(value)}
		out.Summary = NewCons(loc, NewCons(loc, NewAtom(loc, m.Shortname), NewQuoted(loc, 'x', m.Hash)), out.Summary)
		if err := writeHexFile(opts, path, value); err != nil {
			return nil, err
		}
		out.Components = append(out.Components, m)
	}
	return out, nil
}
