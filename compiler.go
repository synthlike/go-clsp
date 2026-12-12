package clsp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	clvm "github.com/synthlike/go-clvm"
)

// Compiler compiles and runs classic Chialisp. It is the CLVM dialect in
// which compilation happens: the Chia operators (unknown operators are
// errors) plus the compiler's own operators com, opt, _read and friends,
// which the classic compiler is written in terms of.
//
// A Compiler may be reused for several compilations but is not safe for
// concurrent use.
type Compiler struct {
	// SourceFile names the program being compiled; it is reported by
	// (_get_source_file). Defaults to "*command*".
	SourceFile string
	// SearchPaths are the directories searched by include and embed-file.
	SearchPaths []string
	// OperatorsVersion selects the operator set (0, 1 or 2); a negative
	// value means OperatorsLatestVersion.
	OperatorsVersion int
	// ExtraSymbols adds argument and environment details to the symbol
	// table, as clvm_tools_rs's -g does.
	ExtraSymbols bool
	// Optimize asks Compile to optimize modern Chialisp, as run -O does.
	// Classic Chialisp is always optimized, and modern dialects from
	// stepping 23 always run their own optimizer; Optimize adds the
	// classic optimizer's pass over the result.
	Optimize bool
	// WriteFile, if non-nil, intercepts the .hex files written when
	// compiling module-style Chialisp instead of writing them to disk.
	WriteFile func(path string, data []byte) error

	// Symbols collects the symbol table (tree hash of each compiled
	// function or constant, in hex, to its name) of the mods compiled.
	Symbols map[string]string

	flags         clvm.Flags
	gensymCount   int
	prints        []PrintRecord
	printBytes    int
	printsDropped int
	depth         int
	// optDepth counts nested optimizer calls, across nested runs
	optDepth  int
	lastAlloc *clvm.Allocator
	lastState *allocState
}

// allocState holds what the compiler keeps for nodes of one allocator: the
// default macros, the optimizer's patterns and its memo, which maps tree
// hashes (and nodes) to optimized forms.
type allocState struct {
	defaultMacros clvm.NodePtr
	haveMacros    bool
	patterns      *optPatterns
	optByNode     map[clvm.NodePtr]clvm.NodePtr
	optByHash     map[[32]byte]clvm.NodePtr
}

func (c *Compiler) allocState(a *clvm.Allocator) *allocState {
	if c.lastAlloc != a || c.lastState == nil {
		c.lastAlloc = a
		c.lastState = &allocState{optByNode: map[clvm.NodePtr]clvm.NodePtr{}, optByHash: map[[32]byte]clvm.NodePtr{}}
	}
	return c.lastState
}

// NewCompiler returns a compiler with the given include search paths.
func NewCompiler(searchPaths ...string) *Compiler {
	return &Compiler{SearchPaths: searchPaths, OperatorsVersion: -1}
}

func (c *Compiler) version() int {
	if c.OperatorsVersion < 0 {
		return OperatorsLatestVersion
	}
	return clampVersion(c.OperatorsVersion)
}

func (c *Compiler) sourceFile() string {
	if c.SourceFile == "" {
		return "*command*"
	}
	return c.SourceFile
}

// runFlags are the interpreter flags for running at the given operator
// version, as clvm_tools_rs's choose_run_flags.
func runFlags(version int) clvm.Flags {
	if version < 2 {
		return clvm.NoUnknownOps
	}
	return clvm.NoUnknownOps | clvm.EnableKeccakOpsOutsideGuard
}

// run evaluates prog on env in the compiler dialect with no cost limit, as
// the compiler does for its internal evaluations.
func (c *Compiler) run(a *clvm.Allocator, prog, env clvm.NodePtr) (clvm.NodePtr, error) {
	r, err := c.runWith(a, prog, env, 0, clvm.NoUnknownOps|clvm.EnableKeccakOpsOutsideGuard)
	return r.Node, err
}

func (c *Compiler) runWith(a *clvm.Allocator, prog, env clvm.NodePtr, maxCost clvm.Cost, flags clvm.Flags) (clvm.Reduction, error) {
	saved := c.flags
	c.flags = flags
	defer func() { c.flags = saved }()
	return clvm.RunProgram(a, c, prog, env, maxCost)
}

// Dialect implementation.

func (c *Compiler) QuoteKw() uint32       { return 1 }
func (c *Compiler) ApplyKw() uint32       { return 2 }
func (c *Compiler) SoftforkKw() uint32    { return 36 }
func (c *Compiler) Flags() clvm.Flags     { return c.flags }
func (c *Compiler) AllowUnknownOps() bool { return false }

func (c *Compiler) SoftforkExtension(ext uint32) clvm.OperatorSet {
	if ext == 0 {
		return clvm.OperatorSetBLS
	}
	return clvm.OperatorSetDefault
}

func (c *Compiler) Op(a *clvm.Allocator, op, args clvm.NodePtr, maxCost clvm.Cost, _ clvm.OperatorSet) (clvm.Reduction, error) {
	if done, r, err := c.runtimePrint(a, op, args); done || err != nil {
		return r, err
	}
	if !isPair(a, op) {
		var (
			n   clvm.NodePtr
			err error
		)
		handled := true
		name := string(a.Atom(op))
		if name == "com" || name == "opt" {
			if c.depth >= maxCompileDepth {
				return clvm.Reduction{}, compileError(args, "compilation nested too deeply (infinite macro expansion?)")
			}
			c.depth++
			defer func() { c.depth-- }()
		}
		switch name {
		case "_read":
			n, err = c.opRead(a, args)
		case "com":
			n, err = c.opCom(a, args)
		case "opt":
			n, err = c.opOpt(a, args)
		case "_set_symbol_table":
			n, err = c.opSetSymbolTable(a, args)
		case "_get_compile_filename", "_get_source_file":
			n, err = a.NewAtom([]byte(c.sourceFile()))
		case "_get_include_paths":
			n, err = c.opIncludePaths(a)
		case "_full_path_for_name":
			n, err = c.opFullPathForName(a, args)
		case "_symbols_extra_info":
			if c.ExtraSymbols {
				n = a.One()
			}
		default:
			handled = false
		}
		if handled {
			if err != nil {
				return clvm.Reduction{}, err
			}
			return clvm.Reduction{Cost: 1, Node: n}, nil
		}
	}
	version := c.version()
	if version == 0 && !isOriginalOp(a, op) {
		return clvm.Reduction{}, compileError(op, "unimplemented operator")
	}
	ext := [...]clvm.OperatorSet{clvm.OperatorSetDefault, clvm.OperatorSetBLS, clvm.OperatorSetKeccak}[version]
	return clvm.NewChiaDialect(clvm.NoUnknownOps).Op(a, op, args, maxCost, ext)
}

// maxCompileDepth bounds nested com and opt evaluations, so that a macro
// that expands into a call of itself fails instead of recursing forever
// (clvm_tools_rs overflows its stack).
const maxCompileDepth = 1000

// maxOptimizeDepth bounds the optimizer's recursion likewise.
const maxOptimizeDepth = 10000

// isOriginalOp reports operators of the original operator set, which
// clvm_tools_rs uses with --operators-version 0.
func isOriginalOp(a *clvm.Allocator, op clvm.NodePtr) bool {
	if isPair(a, op) {
		return false
	}
	b := a.Atom(op)
	if len(b) != 1 {
		return false
	}
	switch o := b[0]; {
	case o >= 3 && o <= 14, o >= 16 && o <= 27, o == 29, o == 30, o >= 32 && o <= 34:
		return true
	}
	return false
}

// PrintRecord is a value printed while running: by (debug_print SOURCE
// VALUE), Rue's print, or by (all "$print$" VALUES...), Chialisp's.
type PrintRecord struct {
	Source    string
	HasSource bool
	Value     string
}

func (p PrintRecord) String() string {
	if p.HasSource {
		return p.Source + ": " + p.Value
	}
	return p.Value
}

const (
	maxPrintRecords = 256
	maxPrintBytes   = 256 * 1024
)

// TakePrints returns and clears the values printed while running, and how
// many earlier ones were dropped to bound the memory used.
func (c *Compiler) TakePrints() ([]PrintRecord, int) {
	r, d := c.prints, c.printsDropped
	c.prints, c.printsDropped, c.printBytes = nil, 0, 0
	return r, d
}

func (c *Compiler) pushPrint(p PrintRecord) {
	size := len(p.Source) + len(p.Value)
	if size > maxPrintBytes {
		c.printsDropped++
		return
	}
	for len(c.prints) > 0 && (len(c.prints) >= maxPrintRecords || c.printBytes+size > maxPrintBytes) {
		c.printBytes -= len(c.prints[0].Source) + len(c.prints[0].Value)
		c.prints = c.prints[1:]
		c.printsDropped++
	}
	c.printBytes += size
	c.prints = append(c.prints, p)
}

// runtimePrint records prints. debug_print is handled here (it returns nil
// at no cost); a $print$ all is recorded and then run as usual.
func (c *Compiler) runtimePrint(a *clvm.Allocator, op, args clvm.NodePtr) (bool, clvm.Reduction, error) {
	if isPair(a, op) {
		return false, clvm.Reduction{}, nil
	}
	if string(a.Atom(op)) == "debug_print" {
		source, r, ok := a.Pair(args)
		if !ok {
			return true, clvm.Reduction{}, &clvm.EvalErr{Kind: clvm.KindInvalidNilTerminator, Node: args}
		}
		value, _, ok := a.Pair(r)
		if !ok {
			return true, clvm.Reduction{}, &clvm.EvalErr{Kind: clvm.KindInvalidNilTerminator, Node: r}
		}
		if isPair(a, source) {
			return true, clvm.Reduction{}, compileError(source, "debug_print source location must be an atom")
		}
		src := a.Atom(source)
		if !utf8.Valid(src) {
			return true, clvm.Reduction{}, compileError(source, "debug_print source location must be UTF-8")
		}
		c.pushPrint(PrintRecord{Source: string(src), HasSource: true, Value: Disassemble(a, value, OperatorsLatestVersion)})
		return true, clvm.Reduction{}, nil
	}
	if !atomIs(a, op, []byte{34}) {
		return false, clvm.Reduction{}, nil
	}
	marker, values, ok := a.Pair(args)
	if ok && atomIsString(a, marker, "$print$") {
		c.pushPrint(PrintRecord{Value: Disassemble(a, values, OperatorsLatestVersion)})
	}
	return false, clvm.Reduction{}, nil
}

func (c *Compiler) opRead(a *clvm.Allocator, args clvm.NodePtr) (clvm.NodePtr, error) {
	f, _, ok := a.Pair(args)
	if !ok {
		return clvm.Nil, compileError(clvm.Nil, "given a program that is an atom")
	}
	if isPair(a, f) {
		return clvm.Nil, compileError(clvm.Nil, "filename is not an atom")
	}
	name := string(a.Atom(f))
	if name == "*bitconst*" {
		return Assemble(a, "()")
	}
	content, err := os.ReadFile(name)
	if err != nil {
		return clvm.Nil, compileError(clvm.Nil, "Failed to read file "+name)
	}
	n, err := Assemble(a, string(content))
	if err != nil {
		return clvm.Nil, compileError(clvm.Nil, err.Error())
	}
	return n, nil
}

func (c *Compiler) opIncludePaths(a *clvm.Allocator) (clvm.NodePtr, error) {
	b := &builder{a: a}
	l := clvm.Nil
	for i := len(c.SearchPaths) - 1; i >= 0; i-- {
		l = b.pair(b.str(c.SearchPaths[i]), l)
	}
	return l, b.err
}

func (c *Compiler) opFullPathForName(a *clvm.Allocator, args clvm.NodePtr) (clvm.NodePtr, error) {
	f, _, ok := a.Pair(args)
	if !ok || isPair(a, f) {
		return clvm.Nil, compileError(args, "can't open file")
	}
	full, err := fullPathForFilename(args, string(a.Atom(f)), c.SearchPaths)
	if err != nil {
		return clvm.Nil, err
	}
	return a.NewAtom([]byte(full))
}

// fullPathForFilename finds filename in the search paths. Names starting
// with * (such as *standard-cl-21*) are returned as they are.
func fullPathForFilename(node clvm.NodePtr, filename string, searchPaths []string) (string, error) {
	if strings.HasPrefix(filename, "*") {
		return filename, nil
	}
	for _, dir := range searchPaths {
		p := filepath.Join(dir, filename)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	// clvm_tools says only "can't open file"; the name says which
	return "", compileError(node, "can't open file "+filename)
}

func (c *Compiler) opSetSymbolTable(a *clvm.Allocator, args clvm.NodePtr) (clvm.NodePtr, error) {
	l, ok := properList(a, args)
	if !ok || len(l) == 0 {
		return clvm.Nil, nil
	}
	table, ok := properList(a, l[0])
	if !ok {
		return clvm.Nil, nil
	}
	if c.Symbols == nil {
		c.Symbols = map[string]string{}
	}
	for _, kv := range table {
		h, name, ok := a.Pair(kv)
		if ok && !isPair(a, h) && !isPair(a, name) {
			c.Symbols[string(a.Atom(h))] = string(a.Atom(name))
		}
	}
	return clvm.Nil, nil
}

func (c *Compiler) gensym(name string) string {
	c.gensymCount++
	return name + "_$_" + strconv.Itoa(c.gensymCount)
}
