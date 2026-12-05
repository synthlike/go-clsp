package cli

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestDifferential compiles and runs generated classic Chialisp programs
// with this package and with clvm_tools_rs's run, which must print the
// same. Set CLVM_TOOLS_RS_RUN to the run binary to enable it, DIFF_CASES
// to change the number of programs (default 500) and DIFF_SEED to vary
// them.
func TestDifferential(t *testing.T) {
	bin := os.Getenv("CLVM_TOOLS_RS_RUN")
	if bin == "" {
		t.Skip("set CLVM_TOOLS_RS_RUN to clvm_tools_rs's run binary")
	}
	n := 500
	if s := os.Getenv("DIFF_CASES"); s != "" {
		fmt.Sscan(s, &n)
	}
	t.Chdir(t.TempDir()) // clvm_tools_rs writes main.sym
	var seed uint64 = 1
	if s := os.Getenv("DIFF_SEED"); s != "" {
		fmt.Sscan(s, &seed)
	}
	r := rand.New(rand.NewPCG(seed, 2))
	fails, orderDependent := 0, 0
	for i := range n {
		g := &gen{r: r}
		prog, env := g.program()
		args := []string{prog, env}
		if r.IntN(4) == 0 {
			args = append([]string{"-c"}, args...)
		}
		out, err := exec.Command(bin, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", bin, err)
		}
		var got bytes.Buffer
		Run(args, &got)
		if strings.Contains(string(out), "FAIL") {
			fails++
		}
		if got.String() != string(out) && !rustCanPrint(t, bin, args, got.String()) {
			t.Errorf("case %d: run %q\n  go: %s  rs: %s", i, args, got.String(), out)
		} else if got.String() != string(out) {
			orderDependent++
		}
	}
	t.Logf("%d programs, %d failing in both, %d of those with an error clvm_tools_rs picks in HashMap order",
		n, fails, orderDependent)
}

// rustCanPrint reports whether clvm_tools_rs prints want in one of several
// more runs. Where a program has several failing constants or functions,
// clvm_tools_rs evaluates them in HashMap order, so which error it
// reports varies from run to run; this package goes in name order.
func rustCanPrint(t *testing.T, bin string, args []string, want string) bool {
	for range 50 {
		out, err := exec.Command(bin, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", bin, err)
		}
		if string(out) == want {
			return true
		}
	}
	return false
}

// gen generates classic Chialisp: a mod with constants, functions,
// inline functions and macros, or a bare expression.
type gen struct {
	r      *rand.Rand
	vars   []string
	funcs  []string // name of each function, which takes one argument
	depth  int
	consts []string
}

func (g *gen) pick(xs ...string) string { return xs[g.r.IntN(len(xs))] }

func (g *gen) atom() string {
	switch g.r.IntN(6) {
	case 0:
		return fmt.Sprint(g.r.IntN(300) - 50)
	case 1:
		return g.pick("()", "0x00", "0xff", "0x0100", `"hi"`, "-1", "128")
	case 2, 3:
		if len(g.vars) > 0 {
			return g.vars[g.r.IntN(len(g.vars))]
		}
	case 4:
		if len(g.consts) > 0 {
			return g.consts[g.r.IntN(len(g.consts))]
		}
	}
	return fmt.Sprint(g.r.IntN(10))
}

func (g *gen) expr() string {
	if g.depth > 4 || g.r.IntN(3) == 0 {
		return g.atom()
	}
	g.depth++
	defer func() { g.depth-- }()
	e := g.expr
	switch g.r.IntN(16) {
	case 0:
		return fmt.Sprintf("(+ %s %s)", e(), e())
	case 1:
		return fmt.Sprintf("(- %s %s)", e(), e())
	case 2:
		return fmt.Sprintf("(* %s %s)", e(), e())
	case 3:
		return fmt.Sprintf("(if %s %s %s)", e(), e(), e())
	case 4:
		return fmt.Sprintf("(list %s %s %s)", e(), e(), e())
	case 5:
		return fmt.Sprintf("(f %s)", e())
	case 6:
		return fmt.Sprintf("(r %s)", e())
	case 7:
		return fmt.Sprintf("(c %s %s)", e(), e())
	case 8:
		return fmt.Sprintf("(= %s %s)", e(), e())
	case 9:
		return fmt.Sprintf("(sha256 %s)", e())
	case 10:
		return fmt.Sprintf("(qq (%s (unquote %s)))", g.atom(), e())
	case 11:
		return fmt.Sprintf("(quote %s)", g.atom())
	case 12:
		if len(g.funcs) > 0 {
			return fmt.Sprintf("(%s %s)", g.funcs[g.r.IntN(len(g.funcs))], e())
		}
		return fmt.Sprintf("(l %s)", e())
	case 13:
		return fmt.Sprintf("(/ %s %s)", e(), e())
	case 14:
		return fmt.Sprintf("(a (q . %s) %s)", e(), e())
	default:
		return fmt.Sprintf("(logand %s %s)", e(), e())
	}
}

func (g *gen) program() (prog, env string) {
	if g.r.IntN(4) == 0 {
		// a bare expression, in a list so it cannot look like an option
		return fmt.Sprintf("(c %s %s)", g.expr(), g.expr()), g.pick("()", "(1 2 3)", "((4 5) 6)", "5")
	}
	params := g.pick("(A B)", "(A . B)", "((A . B) C)", "(@ all (A B))", "ARGS")
	switch params {
	case "(A B)", "(A . B)", "((A . B) C)":
		g.vars = []string{"A", "B"}
		if strings.Contains(params, "C") {
			g.vars = append(g.vars, "C")
		}
	case "(@ all (A B))":
		g.vars = []string{"all", "A", "B"}
	default:
		g.vars = []string{"ARGS"}
	}
	var decls []string
	for i := range g.r.IntN(5) {
		saved := g.vars
		switch g.r.IntN(5) {
		case 0:
			name := fmt.Sprintf("K%d", i)
			decls = append(decls, fmt.Sprintf("(defconstant %s %s)", name, g.atom()))
			g.consts = append(g.consts, name)
		case 1:
			name := fmt.Sprintf("D%d", i)
			g.vars = nil
			decls = append(decls, fmt.Sprintf("(defconst %s %s)", name, g.expr()))
			g.consts = append(g.consts, name)
		case 2:
			name := fmt.Sprintf("fun%d", i)
			g.vars = []string{"x"}
			decls = append(decls, fmt.Sprintf("(defun %s (x) %s)", name, g.expr()))
			g.funcs = append(g.funcs, name)
		case 3:
			name := fmt.Sprintf("inl%d", i)
			arg := g.pick("x", "(x . y)", "(@ w (x y))")
			g.vars = map[string][]string{"x": {"x"}, "(x . y)": {"x", "y"}, "(@ w (x y))": {"w", "x", "y"}}[arg]
			if arg == "x" {
				decls = append(decls, fmt.Sprintf("(defun-inline %s (x) %s)", name, g.expr()))
			} else {
				// destructuring inlines take their argument as one list
				decls = append(decls, fmt.Sprintf("(defun-inline %s (%s) %s)", name, arg, g.expr()))
			}
			g.funcs = append(g.funcs, name)
		default:
			name := fmt.Sprintf("mac%d", i)
			decls = append(decls, fmt.Sprintf("(defmacro %s (V) (qq (+ (unquote V) %d)))", name, g.r.IntN(9)))
			g.funcs = append(g.funcs, name)
		}
		g.vars = saved
	}
	body := g.expr()
	prog = fmt.Sprintf("(mod %s %s %s)", params, strings.Join(decls, " "), body)
	if g.r.IntN(2) == 0 {
		// run the compiled program too
		prog = fmt.Sprintf("(a %s %s)", prog, g.pick("(q 1 2)", "(q (3 . 4) 5)", "(q . 7)", "1"))
	}
	return prog, g.pick("()", "(1 2)", "((3 . 4) 5)")
}

// TestDifferentialModern compiles the programs in
// testdata/modern_programs.txt in every modern dialect, with and without
// -O, and compares the output with clvm_tools_rs's run. Set
// CLVM_TOOLS_RS_RUN to the run binary to enable it.
func TestDifferentialModern(t *testing.T) {
	bin := os.Getenv("CLVM_TOOLS_RS_RUN")
	if bin == "" {
		t.Skip("set CLVM_TOOLS_RS_RUN to clvm_tools_rs's run binary")
	}
	text, err := os.ReadFile("testdata/modern_programs.txt")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // clvm_tools_rs writes main.sym
	dialects := []string{"*standard-cl-21*", "*strict-cl-21*", "*standard-cl-22*", "*standard-cl-23*",
		"*standard-cl-23.1*", "*standard-cl-24*", "*standard-cl-25*", "*standard-cl-nc25*", "*standard-cl-26*"}
	n := 0
	for _, line := range strings.Split(string(text), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		for _, d := range dialects {
			for _, opt := range []bool{false, true} {
				args := []string{strings.Replace(line, "DIALECT", d, 1)}
				if opt {
					args = append([]string{"-O"}, args...)
				}
				out, err := exec.Command(bin, args...).CombinedOutput()
				if err != nil {
					t.Fatalf("%s: %v", bin, err)
				}
				var got bytes.Buffer
				Run(args, &got)
				if got.String() != string(out) {
					t.Errorf("run %q\n  go: %s\n  rs: %s", args, got.String(), out)
				}
				n++
			}
		}
	}
	t.Logf("%d compilations", n)
}
