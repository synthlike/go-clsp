package clsp

import (
	clvm "github.com/synthlike/go-clvm"

	"github.com/synthlike/go-clsp/modern"
)

func init() {
	modern.DecodeHexHook = DecodeHex
	modern.ClassicOptimizeHook = func(a *clvm.Allocator, n clvm.NodePtr) (clvm.NodePtr, error) {
		return NewCompiler().optimizeSexp(a, n)
	}
	modern.ClassicCompileHook = func(searchPaths []string, filename, text string) (*modern.SExp, error) {
		a := clvm.NewAllocator()
		c := NewCompiler(searchPaths...)
		c.SourceFile = filename
		prog, err := Assemble(a, text)
		if err != nil {
			return nil, err
		}
		_, r, err := c.Run(a, prog, clvm.Nil, Stage2, 0)
		if err != nil {
			return nil, err
		}
		return modern.ConvertFromClvm(a, modern.StartOf(filename), r), nil
	}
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
