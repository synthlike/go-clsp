package modern

import (
	"os"
	"path/filepath"
	"strings"
)

// AcceptedDialect is how a dialect is spoken: its stepping (21 for
// *standard-cl-21*, 0 for none) and feature flags.
type AcceptedDialect struct {
	Stepping              int
	Strict                bool
	IntFix                bool
	ExtraNumericConstants bool
	CseDominance          bool
}

// optStrategyBaseStepping is the first stepping that uses the general
// optimizer; 21 and 22 optimize their own ways.
const optStrategyBaseStepping = 23

type dialectDescription struct {
	accepted AcceptedDialect
	content  string
}

func versionPrelude(n string) string { return "(\n    (defconstant *chialisp-version* " + n + ")\n)" }

// knownDialects are the (include NAME) forms that select a modern dialect.
var knownDialects = map[string]dialectDescription{
	"*standard-cl-21*":   {AcceptedDialect{Stepping: 21}, versionPrelude("21")},
	"*strict-cl-21*":     {AcceptedDialect{Stepping: 21, Strict: true}, versionPrelude("22")},
	"*standard-cl-22*":   {AcceptedDialect{Stepping: 22}, versionPrelude("22")},
	"*standard-cl-23*":   {AcceptedDialect{Stepping: 23, Strict: true}, versionPrelude("23")},
	"*standard-cl-23.1*": {AcceptedDialect{Stepping: 23, Strict: true, IntFix: true}, versionPrelude("23")},
	"*standard-cl-24*":   {AcceptedDialect{Stepping: 24, Strict: true, IntFix: true}, versionPrelude("24")},
	"*standard-cl-25*":   {AcceptedDialect{Stepping: 25, Strict: true, IntFix: true}, versionPrelude("25")},
	"*standard-cl-nc25*": {AcceptedDialect{Stepping: 25, Strict: true, IntFix: true, ExtraNumericConstants: true}, versionPrelude("25")},
	"*bitconst*":         {AcceptedDialect{IntFix: true, ExtraNumericConstants: true}, "()"},
	"*standard-cl-26*":   {AcceptedDialect{Stepping: 26, Strict: true, IntFix: true}, versionPrelude("26")},
}

// Opts are the compiler options (clvm_tools_rs's CompilerOpts). Opts are
// copied, not changed, when compilation varies them.
type Opts struct {
	Filename          string
	IncludeDirs       []string
	InDefun           bool
	Stdenv            bool
	Optimize          bool
	FrontendOpt       bool
	FrontendCheckLive bool
	StartEnv          *SExp
	DisassemblyVer    int // -1 for none
	Dialect           AcceptedDialect
	// WriteFile, if non-nil, is called instead of writing module .hex files
	// to disk.
	WriteFile func(path string, data []byte) error

	codeGenerator    *PrimaryCodegen
	primMap          map[string]*SExp
	modulePhase      *ModulePhase
	evaluatingConsts []string
}

type modulePhaseKind uint8

const (
	// phaseCommon compiles the exports other parts of a module depend on
	// together, with their shared environment.
	phaseCommon modulePhaseKind = iota
	// phaseCommonConstant computes a constant in the common environment.
	phaseCommonConstant
	// phaseStandalone compiles an export nothing else depends on, over the
	// common environment.
	phaseStandalone
)

// ModulePhase is clvm_tools_rs's ModulePhase: which stage of compiling a
// module with named exports a compilation is.
type ModulePhase struct {
	Kind modulePhaseKind
	// HasEnv is CommonPhase's flag: whether the common phase has functions
	// or tabled constants, and so an environment.
	HasEnv bool
	// Env is the common environment for phaseCommonConstant, or its shape
	// for phaseStandalone.
	Env *SExp
	// for phaseStandalone
	EmptyCommonPhase bool
	LeftEnvValue     *SExp
}

func (p *ModulePhase) is(k modulePhaseKind) bool { return p != nil && p.Kind == k }

// NewOpts are clvm_tools_rs's DefaultCompilerOpts for a file name.
func NewOpts(filename string) *Opts {
	return &Opts{
		Filename:          filename,
		IncludeDirs:       []string{"."},
		Stdenv:            true,
		FrontendCheckLive: true,
		DisassemblyVer:    -1,
		primMap:           defaultPrimMap(),
	}
}

func (o *Opts) clone() *Opts { c := *o; return &c }

// WithWriteFile returns opts using fn to write compiled module .hex files.
func (o *Opts) WithWriteFile(fn func(path string, data []byte) error) *Opts {
	c := o.clone()
	c.WriteFile = fn
	return c
}

func (o *Opts) withStdenv(v bool) *Opts             { c := o.clone(); c.Stdenv = v; return c }
func (o *Opts) withDialect(d AcceptedDialect) *Opts { c := o.clone(); c.Dialect = d; return c }
func (o *Opts) withInDefun(v bool) *Opts            { c := o.clone(); c.InDefun = v; return c }
func (o *Opts) withOptimize(v bool) *Opts           { c := o.clone(); c.Optimize = v; return c }
func (o *Opts) withFrontendOpt(v bool) *Opts        { c := o.clone(); c.FrontendOpt = v; return c }
func (o *Opts) withStartEnv(e *SExp) *Opts          { c := o.clone(); c.StartEnv = e; return c }
func (o *Opts) withFilename(f string) *Opts         { c := o.clone(); c.Filename = f; return c }
func (o *Opts) withCodeGenerator(g *PrimaryCodegen) *Opts {
	c := o.clone()
	c.codeGenerator = g
	return c
}
func (o *Opts) withPrimMap(m map[string]*SExp) *Opts { c := o.clone(); c.primMap = m; return c }
func (o *Opts) withModulePhase(p *ModulePhase) *Opts { c := o.clone(); c.modulePhase = p; return c }
func (o *Opts) withEvaluatingConst(name string) *Opts {
	c := o.clone()
	c.evaluatingConsts = append(append([]string(nil), o.evaluatingConsts...), name)
	return c
}

// readNewFile finds an included file: the built-in *macros* and dialect
// preludes, or a file in the include directories.
func (o *Opts) readNewFile(incFrom, filename string) (string, []byte, error) {
	if filename == "*macros*" {
		if o.Dialect.Strict {
			return filename, []byte(advancedMacros), nil
		}
		return filename, []byte(standardMacros), nil
	}
	if d, ok := knownDialects[filename]; ok {
		return filename, []byte(d.content), nil
	}
	for _, dir := range o.IncludeDirs {
		p := pathPush(dir, filename)
		if b, err := os.ReadFile(p); err == nil {
			return p, b, nil
		}
	}
	return "", nil, errAt(StartOf(incFrom), "could not find "+filename+" to include")
}

// pathPush joins dir and name as Rust's PathBuf::push does: without
// cleaning, so "." and "lib/m.clinc" give "./lib/m.clinc", and an absolute
// name replaces dir.
func pathPush(dir, name string) string {
	switch {
	case filepath.IsAbs(name) || dir == "":
		return name
	case strings.HasSuffix(dir, string(filepath.Separator)):
		return dir + name
	}
	return dir + string(filepath.Separator) + name
}

// standardMacros and advancedMacros are clvm_tools_rs's *macros* for
// non-strict and strict dialects, as indoc! leaves them.
const standardMacros = `(
(defmacro if (A B C) (qq (a (i (unquote A) (com (unquote B)) (com (unquote C))) @)))
(defmacro list ARGS
                (defun compile-list
                       (args)
                       (if args
                           (qq (c (unquote (f args))
                                 (unquote (compile-list (r args)))))
                           ()))
                (compile-list ARGS)
        )
(defun-inline / (A B) (f (divmod A B)))
)
`

const advancedMacros = `(
(defmac __chia__primitive__if (A B C)
  (qq (a (i (unquote A) (com (unquote B)) (com (unquote C))) @))
  )

(defun __chia__if (ARGS)
  (__chia__primitive__if (r (r (r ARGS)))
    (qq (a (i (unquote (f ARGS)) (com (unquote (f (r ARGS)))) (com (unquote (__chia__if (r (r ARGS)))))) @))
    (qq (a (i (unquote (f ARGS)) (com (unquote (f (r ARGS)))) (com (unquote (f (r (r ARGS)))))) @))
    )
  )

(defmac if ARGS (__chia__if ARGS))

(defun __chia__compile-list (args)
  (if args
    (c 4 (c (f args) (c (__chia__compile-list (r args)) ())))
    ()
    )
  )

(defmac list ARGS (__chia__compile-list ARGS))

(defun-inline / (A B) (f (divmod A B)))
)
`
