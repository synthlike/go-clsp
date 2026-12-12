package clsp

import (
	"errors"

	clvm "github.com/synthlike/go-clvm"

	"github.com/synthlike/go-clsp/modern"
)

func init() {
	modern.DecodeHexHook = DecodeHex
	modern.ClassicOptimizeHook = func(a *clvm.Allocator, n clvm.NodePtr) (clvm.NodePtr, error) {
		return NewCompiler().optimizeSexp(a, n)
	}
	modern.ClassicCompileHook = func(a *clvm.Allocator, searchPaths []string, filename, text string) (clvm.NodePtr, error) {
		c := NewCompiler(searchPaths...)
		c.SourceFile = filename
		prog, err := Assemble(a, text)
		if err != nil {
			return clvm.Nil, classicCompileError(err)
		}
		_, r, err := c.Run(a, prog, clvm.Nil, Stage2, 0)
		if err != nil {
			return clvm.Nil, classicCompileError(err)
		}
		return r, nil
	}
}

// nodePtrIndexMask selects a NodePtr's index, below its type bits, as
// clvm_rs's NodePtr::index does.
const nodePtrIndexMask = 1<<26 - 1

// classicCompileError is err as clvm_tools_rs's CompileError::Classic
// holds it: the node the error names (nil for a read error) and its text.
func classicCompileError(err error) *modern.ClassicCompileError {
	var e *clvm.EvalErr
	if !errors.As(err, &e) {
		return &modern.ClassicCompileError{NodeType: "SmallAtom", Msg: err.Error()}
	}
	types := map[clvm.ObjectType]string{clvm.Pair: "Pair", clvm.Bytes: "Bytes", clvm.SmallAtom: "SmallAtom"}
	msg := e.Error()
	if e.Kind == clvm.KindInternal {
		msg = e.Msg
	}
	return &modern.ClassicCompileError{NodeType: types[e.Node.Type()], Index: uint32(e.Node) & nodePtrIndexMask, Msg: msg}
}

// IsModernDialect reports whether dialect (as Dialect returns it) selects
// the modern compiler.
func IsModernDialect(dialect string) bool {
	d, ok := modern.DialectByName(dialect)
	return ok && d.Stepping != 0
}

// CompileModern compiles source, a program in a modern dialect (as Dialect
// returns it, such as *standard-cl-23*), as clvm_tools_rs's run does.
// optimize asks for optimization (run -O), which steppings above 22 always
// have. The result is the modern compiler's s-expression; its String is
// what run prints, and modern.ToClvm converts it. The symbol table goes to
// c.Symbols.
func (c *Compiler) CompileModern(source, dialect string, optimize bool) (*modern.SExp, error) {
	d, ok := modern.DialectByName(dialect)
	if !ok || d.Stepping == 0 {
		return nil, &SyntaxError{Msg: "not a modern dialect: " + dialect}
	}
	opts := modern.NewOpts(c.sourceFile()).WithIncludeDirs(c.SearchPaths)
	if c.WriteFile != nil {
		opts = opts.WithWriteFile(c.WriteFile)
	}
	opts = modern.OptsForDialect(opts, d, optimize)
	symbols := map[string]string{}
	res, err := modern.CompileFile(opts, source, symbols, optimize)
	if err != nil {
		return nil, err
	}
	modern.BuildSymbolTable(symbols, res)
	if c.Symbols == nil {
		c.Symbols = map[string]string{}
	}
	for k, v := range symbols {
		c.Symbols[k] = v
	}
	return res, nil
}
