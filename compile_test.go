package clsp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	clvm "github.com/synthlike/go-clvm"

	"github.com/synthlike/go-clsp/modern"
)

// runText runs src on env as the run tool does and renders the result or
// the error the way the tool prints it.
func runText(t *testing.T, src, env string) string {
	t.Helper()
	a := clvm.NewAllocator()
	prog, err := Assemble(a, src)
	if err != nil {
		t.Fatal(err)
	}
	args, err := Assemble(a, env)
	if err != nil {
		t.Fatal(err)
	}
	_, r, err := NewCompiler().Run(a, prog, args, Stage2, DefaultMaxCost)
	if err != nil {
		e := err.(*clvm.EvalErr)
		msg := e.Error()
		if e.Kind == clvm.KindInternal {
			msg = e.Msg
		}
		return "FAIL: " + msg + " " + Disassemble(a, e.Node, OperatorsLatestVersion)
	}
	return Disassemble(a, r, OperatorsLatestVersion)
}

// Expected values are clvm_tools_rs run output.
func TestCompile(t *testing.T) {
	cases := []struct{ src, want string }{
		{"(mod (X) (+ X 1))", "(+ 2 (q . 1))"},
		{"(mod (X Y) (defun sq (n) (* n n)) (sq (+ X Y)))", "(a (q 2 2 (c 2 (c (+ 5 11) ()))) (c (q 18 5 5) 1))"},
		{"(mod (A) (defconstant B 5) (defun-inline f (x) (+ x B)) (f A))", "(+ 2 (q . 5))"},
		{"(mod ((A . B) C) (list A B C))", "(c 4 (c 6 (c 5 ())))"},
		{"(mod (A) (defun-inline g ((x . y)) (+ x y)) (g A))", "(+ 4 6)"},
		{"(mod (A) (defun-inline g ((x y) z) (+ x y z)) (g A 1))", "(+ 4 10 (q . 1))"},
		{"(mod (A) (defun-inline g (@ w (x y)) (list w x y)) (g A 1))", "(c (c 2 (q 1)) (c 2 (q 1)))"},
		{"(mod (@ all (A B)) (list all A B))", "(c 1 (c 2 (c 5 ())))"},
		{"(mod (N) (defun fact (K) (if (= K 1) 1 (* K (fact (- K 1))))) (fact N))",
			"(a (q 2 2 (c 2 (c 5 ()))) (c (q 2 (i (= 5 (q . 1)) (q 1 . 1) (q 18 5 (a 2 (c 2 (c (- 5 (q . 1)) ()))))) 1) 1))"},
		{"(mod (X) (defconst C (sha256 1 2)) (defconst D (+ C 1)) (list C D X))",
			"(a (q 4 4 (c 6 (c 5 ()))) (c (q 0xa12871fee210fb8619291eaea194581cbd2531e4b23759d225f6806923f63222 . 0xa12871fee210fb8619291eaea194581cbd2531e4b23759d225f6806923f63223) 1))"},
		{"(mod (X) (defmacro twice (V) (qq (+ (unquote V) (unquote V)))) (twice X))", "(+ 2 2)"},
		{"(mod (X) (/ X 3))", "(f (divmod 2 (q . 3)))"},
		{"(mod (X) (f (c X 2)))", "2"},
		{"(a (mod (X) (+ X 1)) (q 5))", "6"},
		{"(qq (1 (unquote (+ 2 3)) (qq (unquote (unquote (+ 1 1))))))", `(q 5 (29041 ("unquote" 2)))`},
		{"(lambda (x) (* x x))", "(* 2 2)"},
		{`(sha256 "hello" "world")`, "0x936a185caaa266bb9cbe981e9e05cb78cd732b0b3280eb944412bb6f8f8f07af"},
		{"(if (q . 1) (q . 2) (q . 3))", "2"},
		{"(x 1)", "FAIL: clvm raise 1"},
		{"(mod (X) (quote 1 2))", `FAIL: Compilation error while compiling [("quote" 1 2)]. quote takes exactly one argument. ("quote" 1 2)`},
		{"(mod (X) (foo X))", `FAIL: can't compile ("foo" 88), unknown operator ("foo" 88)`},
		{"(mod (X) (defun g (a) a) (defun g (b) b) (g X))", `FAIL: symbol "g" redefined ("defun" 103 (98) 98)`},
		{"(mod (X) (defconst A B) (defconst B A) A)", "FAIL: got stuck untangling defconst dependencies ()"},
		{"(mod (X) (blah 1 2) X)", `FAIL: expected defun, defmacro, defconst, compile-file or defconstant ("blah" 1 2)`},
	}
	for _, c := range cases {
		if got := runText(t, c.src, "()"); got != c.want {
			t.Errorf("run %s\n got %s\nwant %s", c.src, got, c.want)
		}
	}
}

func TestRunawayMacroFails(t *testing.T) {
	// The inline's own name f is the f operator its destructuring expands
	// into, so it expands forever; clvm_tools_rs overflows its stack.
	got := runText(t, "(mod (A) (defun-inline f ((x . y)) (+ x y)) (f A))", "()")
	if !strings.HasPrefix(got, "FAIL: optimization nested too deeply") {
		t.Errorf("got %.100s", got)
	}
}

func TestCompileAPI(t *testing.T) {
	a := clvm.NewAllocator()
	n, err := NewCompiler().Compile(a, "(mod (X) (* X 2))")
	if err != nil {
		t.Fatal(err)
	}
	if got := Disassemble(a, n, OperatorsLatestVersion); got != "(* 2 (q . 2))" {
		t.Errorf("Compile = %s", got)
	}
}

func TestMissingInclude(t *testing.T) {
	a := clvm.NewAllocator()
	c := NewCompiler()
	c.SearchPaths = []string{t.TempDir()}
	_, err := c.Compile(a, "(mod (X) (include cat_truths.clib) X)")
	if err == nil || !strings.Contains(err.Error(), "can't open file cat_truths.clib") {
		t.Errorf("error %v, want one naming cat_truths.clib", err)
	}
}

func TestCompileModern(t *testing.T) {
	a := clvm.NewAllocator()
	c := NewCompiler()
	src := "(mod (X) (include *standard-cl-23*) (defun sq (n) (* n n)) (sq (+ X 1)))"
	n, err := c.Compile(a, src)
	if err != nil {
		t.Fatal(err)
	}
	if got := Disassemble(a, n, OperatorsLatestVersion); got != "(a (q 2 2 (c 2 (c (+ 5 (q . 1)) ()))) (c (q 18 5 5) 1))" {
		t.Errorf("Compile = %s", got)
	}
	env, _ := Assemble(a, "(4)")
	res, err := clvm.RunProgram(a, clvm.NewChiaDialect(0), n, env, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := Disassemble(a, res.Node, OperatorsLatestVersion); got != "25" {
		t.Errorf("result = %s", got)
	}
	if len(c.Symbols) == 0 {
		t.Error("no symbols recorded")
	}

	_, err = c.Compile(a, "(mod (X) (include *standard-cl-23*) (+ X Y))")
	var ce *modern.CompileErr
	if !errors.As(err, &ce) || ce.Msg != "Unbound use of Y as a variable name" {
		t.Errorf("unbound variable: %v", err)
	}
	_, err = c.Compile(a, "(mod (X) (include *bitconst*) X)")
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Errorf("*bitconst*: %v", err)
	}
}

func TestDebugPrint(t *testing.T) {
	a := clvm.NewAllocator()
	prog, _ := Assemble(a, `(c (debug_print (q . "here") (q 1 2)) (q . 3))`)
	c := NewCompiler()
	_, r, err := c.Run(a, prog, clvm.Nil, Stage0, 0)
	if err != nil {
		t.Fatal(err)
	}
	prints, dropped := c.TakePrints()
	if got := Disassemble(a, r, 2); got != "(() . 3)" || len(prints) != 1 || prints[0].String() != "here: (q 2)" || dropped != 0 {
		t.Errorf("got %s, prints %v", got, prints)
	}
}

func TestConcurrentModernCompile(t *testing.T) {
	dialects := []string{"*standard-cl-21*", "*standard-cl-23*", "*standard-cl-25*"}
	var wg sync.WaitGroup
	for _, d := range dialects {
		wg.Add(1)
		go func(dialect string) {
			defer wg.Done()
			src := "(mod (X) (include " + dialect + ") (+ X 0))"
			for range 5 {
				a := clvm.NewAllocator()
				c := NewCompiler()
				res, err := c.CompileModern(src, dialect, false)
				if err != nil {
					t.Errorf("%s: %v", dialect, err)
					return
				}
				_ = modern.Sha256tree(res)
				n, err := modern.ToClvm(a, res)
				if err != nil {
					t.Errorf("%s ToClvm: %v", dialect, err)
					return
				}
				_ = modern.ConvertFromClvm(a, modern.StartOf("test"), n)
			}
		}(d)
	}
	wg.Wait()
}

func TestDefconstFunctionNoOverflow(t *testing.T) {
	a := clvm.NewAllocator()
	c := NewCompiler()
	_, err := c.Compile(a, "(mod () (include *standard-cl-23*) (defun F (A) A) (defconst C F) C)")
	var ce *modern.CompileErr
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "circular constant definition C") {
		t.Errorf("got %v, want circular constant definition error", err)
	}
}

func TestCompilerWriteFile(t *testing.T) {
	inc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(inc, "std"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inc, "std", "prelude.clinc"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	written := map[string]string{}
	a := clvm.NewAllocator()
	c := NewCompiler(inc)
	c.SourceFile = filepath.Join(inc, "main.clsp")
	c.WriteFile = func(path string, data []byte) error {
		written[path] = string(data)
		return nil
	}
	if _, err := c.Compile(a, "(include *standard-cl-23*) (export (X) (+ X 1))"); err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(inc, "main.hex")
	if _, ok := written[wantPath]; !ok {
		t.Fatalf("expected WriteFile for %s, got %v", wantPath, written)
	}
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("expected %s not to be written to disk", wantPath)
	}
}
