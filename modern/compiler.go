// Package modern implements the modern Chialisp compiler (steppings 21–26
// and modules), ported from clvm_tools_rs.
//
// Features that delegate to the classic toolchain (embed-file hex, classic
// optimization passes, and compile-file of classic programs) use
// DecodeHexHook, ClassicOptimizeHook, and ClassicCompileHook, which are
// installed automatically when github.com/synthlike/go-clsp is imported.
package modern

import (
	"crypto/sha256"
	"encoding/hex"

	clvm "github.com/synthlike/go-clvm"
)

// compileContext is clvm_tools_rs's BasicCompileContext: the symbol table
// being written and the optimization strategy. (Each run makes its own
// allocator.)
type compileContext struct {
	symbols   map[string]string
	optimizer optimization
}

func newCompileContextWith(o optimization) *compileContext {
	return &compileContext{symbols: map[string]string{}, optimizer: o}
}

func newCompileContext(loc Srcloc, opts *Opts) (*compileContext, error) {
	o, err := getOptimizer(loc, opts)
	if err != nil {
		return nil, err
	}
	return newCompileContextWith(o), nil
}

// throwaway is the context with a symbol table whose writes are dropped.
func (c *compileContext) throwaway() *compileContext {
	return &compileContext{symbols: map[string]string{}, optimizer: c.optimizer}
}

func (c *compileContext) setSymbols(m map[string]string) {
	clear(c.symbols)
	for k, v := range m {
		c.symbols[k] = v
	}
}

// compileProgram is CompilerOpts::compile_program: it compiles one
// (mod ...) form with opts, writing symbols into ctx.
func compileProgram(ctx *compileContext, opts *Opts, sexp *SExp) (*SExp, error) {
	var res *SExp
	var err error
	withIntConversion(opts.Dialect.IntFix, func() {
		var o optimization
		if o, err = getOptimizer(sexp.Loc, opts); err != nil {
			return
		}
		res, err = compilePreForms(&compileContext{symbols: ctx.symbols, optimizer: o}, opts, []*SExp{sexp})
	})
	return res, err
}

// compilePreForms compiles a program, or a module, giving the module's
// summary (as CompilerOutput::to_sexp does).
func compilePreForms(ctx *compileContext, opts *Opts, preForms []*SExp) (*SExp, error) {
	res, mod, err := compilePreFormsOutput(ctx, opts, preForms)
	if mod != nil {
		return mod.Summary, nil
	}
	return res, err
}

// compilePreFormsOutput is compile_pre_forms: the compiled program, or the
// module output for a module.
func compilePreFormsOutput(ctx *compileContext, opts *Opts, preForms []*SExp) (*SExp, *ModuleOutput, error) {
	isModule, dialect, err := detectChialispModule(StartOf(opts.Filename), preForms)
	if err != nil {
		return nil, nil, err
	}
	if isModule {
		opts = opts.withStdenv(dialect.Strict).withDialect(dialect)
		cf, exports, err := frontendModule(opts, preForms)
		if err != nil {
			return nil, nil, err
		}
		opts = moduleCompileOpts(opts)
		// Constants that are only exported, which nothing depends on, are
		// computed once for output rather than tabled.
		standalone := stringSet{}
		captureStandaloneConstants(standalone, newDepgraph(cf, true), cf.Helpers, exports)
		mod, err := compileModule(ctx, opts, standalone, cf, exports)
		if err != nil {
			return nil, nil, err
		}
		return nil, mod, nil
	}
	p0, err := frontendCompileForm(opts, preForms)
	if err != nil {
		return nil, nil, err
	}
	res, err := compileFromCompileform(ctx, opts, p0)
	return res, nil, err
}

// doDesugar turns let forms and lambdas into helpers.
func doDesugar(opts *Opts, program *CompileForm) (*CompileForm, error) {
	newHelpers, expr, err := hoistBodyLetBinding(opts, nil, program.Args, program.Exp)
	if err != nil {
		return nil, err
	}
	combined := append(append([]*HelperForm(nil), program.Helpers...), newHelpers...)
	combined, err = processHelperLetBindings(opts, combined)
	if err != nil {
		return nil, err
	}
	r := *program
	r.Helpers = combined
	r.Exp = expr
	return &r, nil
}

func compileFromCompileform(ctx *compileContext, opts *Opts, p0 *CompileForm) (*SExp, error) {
	p1, err := ctx.optimizer.frontendOptimization(opts, p0)
	if err != nil {
		return nil, err
	}
	p2, err := doDesugar(opts, p1)
	if err != nil {
		return nil, err
	}
	p3, err := ctx.optimizer.postDesugarOptimization(opts, p2)
	if err != nil {
		return nil, err
	}
	generated, err := codegen(ctx, opts, p3)
	if err != nil {
		return nil, err
	}
	return ctx.optimizer.afterCodegenOutputOptimize(opts, generated)
}

// OptsForDialect is clvm_tools_rs's compiler_opts_for_dialect: opts for a
// program in dialect, with optimization requested or not.
func OptsForDialect(opts *Opts, d AcceptedDialect, optimize bool) *Opts {
	opts = opts.withDialect(d).withOptimize(optimize)
	if d.Stepping != 0 {
		opts = opts.withOptimize(optimize || d.Stepping > 22).withFrontendOpt(d.Stepping == 22)
	}
	return opts
}

// DialectByName is the dialect an (include NAME) form selects.
func DialectByName(name string) (AcceptedDialect, bool) {
	d, ok := knownDialects[name]
	return d.accepted, ok
}

// WithIncludeDirs returns opts searching dirs for included files.
func (o *Opts) WithIncludeDirs(dirs []string) *Opts {
	c := o.clone()
	c.IncludeDirs = append([]string(nil), dirs...)
	return c
}

// CompileFile compiles the text of a modern Chialisp program, as
// clvm_tools_rs's compile_file_maybe_opt: classicOptimize runs the classic
// optimizer on the result. Symbols receives the symbol table.
func CompileFile(opts *Opts, content string, symbols map[string]string, classicOptimize bool) (*SExp, error) {
	compileMu.Lock()
	defer compileMu.Unlock()
	gensymCounter = 0
	res, mod, err := compileFileMaybeOpt(opts, content, symbols, classicOptimize)
	if mod != nil {
		return mod.Summary, err
	}
	return res, err
}

// compileFileMaybeOpt is compile_file_maybe_opt, without CompileFile's
// lock: the compiled program, or a module's output.
func compileFileMaybeOpt(opts *Opts, content string, symbols map[string]string, classicOptimize bool) (*SExp, *ModuleOutput, error) {
	var res *SExp
	var mod *ModuleOutput
	var err error
	withIntConversion(opts.Dialect.IntFix, func() {
		flags := 0
		if opts.Dialect.ExtraNumericConstants {
			flags = NewBitConstants
		}
		srcloc := StartOf(opts.Filename)
		var preForms []*SExp
		if preForms, err = ParseSexp(srcloc, []byte(content), flags); err != nil {
			return
		}
		var ctx *compileContext
		if ctx, err = newCompileContext(srcloc, opts); err != nil {
			return
		}
		ctx.symbols = symbols
		if ctx.symbols == nil {
			ctx.symbols = map[string]string{}
		}
		res, mod, err = compilePreFormsOutput(ctx, opts, preForms)
	})
	if err != nil {
		return nil, nil, err
	}
	if mod != nil {
		// each export was finished as it was compiled
		return nil, mod, nil
	}
	if classicOptimize {
		res, err = runOptimizer(res)
	}
	return res, nil, err
}

// runSexpLimit runs sexp on context, failing with "timeout" after limit
// steps.
func runSexpLimit(prims map[string]*SExp, override primOverride, sexp, context *SExp, limit int) (*SExp, error) {
	return newEvaluator(prims, override).run(sexp, context, limit)
}

func sha256Concat(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// ToClvm converts a compiled program to a CLVM node.
func ToClvm(a *clvm.Allocator, s *SExp) (clvm.NodePtr, error) {
	return convertToClvmWith(a, s, true)
}

// BuildSymbolTable adds the location of every subtree of code to m, keyed
// by its tree hash in hex, as clvm_tools_rs's build_symbol_table_mut does.
func BuildSymbolTable(m map[string]string, code *SExp) []byte {
	switch code.Kind {
	case Cons:
		left := BuildSymbolTable(m, code.First)
		right := BuildSymbolTable(m, code.Rest)
		h := sha256Concat([]byte{2}, left, right)
		k := hex.EncodeToString(h)
		if _, ok := m[k]; !ok {
			m[k] = code.Loc.String()
		}
		return h
	case Atom:
		h := sha256treeFromAtom(code.Bytes)
		m[hex.EncodeToString(h)] = code.Loc.String()
		return h
	case QuotedString:
		return BuildSymbolTable(m, NewAtom(code.Loc, code.Bytes))
	case Integer:
		return BuildSymbolTable(m, NewAtom(code.Loc, integerAtomBytesWith(code.Int, true)))
	}
	return BuildSymbolTable(m, NewAtom(code.Loc, nil))
}
