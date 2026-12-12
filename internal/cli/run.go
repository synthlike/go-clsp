package cli

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	clsp "github.com/synthlike/go-clsp"
	"github.com/synthlike/go-clsp/modern"
	clvm "github.com/synthlike/go-clvm"
)

var errHelp = fmt.Errorf("help")

const usage = `usage: run [options] PATH_OR_CODE [ENV]

Compile and run a Chialisp program (or plain CLVM with -s 0). A program
that includes a modern dialect, such as *standard-cl-23*, prints its
compiled form.

options:
  -s, --stage N              0 runs plain CLVM; 2 (default) compiles Chialisp
  -x, --hex                  read PATH_OR_CODE and ENV as hex serialized CLVM
  -c, --cost                 print the cost
  -d, --dump                 print the result as hex serialized CLVM
  -n, --no-keywords          print operators as numbers
      --quiet                print no result
  -i, --include DIR          add DIR to the include search path (repeatable)
  -m, --max-cost N           cost limit (default 11000000000; 0 is unlimited)
  -g, --extra-syms           add argument details to the symbol table
      --symbol-output-file F write the symbol table of compiled mods to F
      --operators-version N  operator set: 0, 1 or 2 (default 2)
      --fail-on-error        exit with status 1 after printing FAIL
  -O, --optimize             optimize modern Chialisp
`

type options struct {
	stage        int
	hex          bool
	cost         bool
	dump         bool
	noKeywords   bool
	quiet        bool
	include      []string
	maxCost      int64
	extraSyms    bool
	symbolOutput string
	opVersion    int
	failOnError  bool
	optimize     bool
	positional   []string
}

func parseArgs(args []string) (*options, error) {
	o := &options{stage: 2, maxCost: clsp.DefaultMaxCost, opVersion: clsp.OperatorsLatestVersion}
	// split attached short option values: -s2 is -s 2
	var split []string
	for _, arg := range args {
		if len(arg) > 2 && arg[0] == '-' && arg[1] != '-' && strings.ContainsRune("sim", rune(arg[1])) {
			split = append(split, arg[:2], arg[2:])
			continue
		}
		split = append(split, arg)
	}
	args = split
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() (string, error) {
			if j := strings.IndexByte(arg, '='); strings.HasPrefix(arg, "--") && j > 0 {
				return arg[j+1:], nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("argument %s: expected one argument", arg)
			}
			i++
			return args[i], nil
		}
		name := arg
		if j := strings.IndexByte(arg, '='); strings.HasPrefix(arg, "--") && j > 0 {
			name = arg[:j]
		}
		var err error
		var v string
		switch name {
		case "-h", "--help":
			return nil, errHelp
		case "-s", "--stage":
			if v, err = value(); err == nil {
				switch v {
				case "0", "2":
					o.stage, _ = strconv.Atoi(v)
				case "1":
					err = fmt.Errorf("unsupported stage: %s", v)
				default:
					err = fmt.Errorf("Unknown stage: %s", v)
				}
			}
		case "-x", "--hex":
			o.hex = true
		case "-c", "--cost":
			o.cost = true
		case "-d", "--dump":
			o.dump = true
		case "-n", "--no-keywords":
			o.noKeywords = true
		case "--quiet":
			o.quiet = true
		case "-i", "--include":
			if v, err = value(); err == nil {
				o.include = append(o.include, v)
			}
		case "-m", "--max-cost":
			if v, err = value(); err == nil {
				if o.maxCost, err = strconv.ParseInt(v, 10, 64); err != nil {
					err = fmt.Errorf("argument %s: invalid number %s", name, v)
				}
			}
		case "-g", "--extra-syms":
			o.extraSyms = true
		case "--symbol-output-file":
			o.symbolOutput, err = value()
		case "--operators-version":
			if v, err = value(); err == nil {
				if o.opVersion, err = strconv.Atoi(v); err != nil {
					err = fmt.Errorf("expected number 0-%d but found %s", clsp.OperatorsLatestVersion, v)
				}
			}
		case "--fail-on-error":
			o.failOnError = true
		case "-O", "--optimize":
			o.optimize = true
		case "--strict":
			// unknown operators are always errors
		default:
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return o, fmt.Errorf("unsupported option %s", arg)
			}
			o.positional = append(o.positional, arg)
		}
		if err != nil {
			return o, err
		}
	}
	switch {
	case len(o.positional) == 0:
		return o, fmt.Errorf("the following arguments are required: path_or_code")
	case len(o.positional) > 2:
		return o, fmt.Errorf("unrecognized arguments: %s", strings.Join(o.positional[2:], " "))
	}
	return o, nil
}

// pathOrCode returns the contents of the named file if there is one, and
// the name (the code itself) otherwise.
func pathOrCode(arg string) (text string, file string) {
	if b, err := os.ReadFile(arg); err == nil {
		return string(b), arg
	}
	return arg, ""
}

func parseInput(a *clvm.Allocator, text string, hexInput bool, def string) (clvm.NodePtr, error) {
	if hexInput {
		if text == "" {
			text = def
		}
		return clsp.DecodeHex(a, text)
	}
	return clsp.Assemble(a, text)
}

// Run is the run command: it compiles and runs a classic Chialisp program
// as clvm_tools_rs's run does, writing its output to out.
func Run(args []string, out io.Writer) int {
	o, err := parseArgs(args)
	if err == errHelp {
		fmt.Fprint(out, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(out, "FAIL: %s\n", err)
		if o != nil && o.failOnError {
			return 1
		}
		return 0
	}
	fail := func(msg string) int {
		fmt.Fprintf(out, "FAIL: %s\n", msg)
		if o.failOnError {
			return 1
		}
		return 0
	}

	a := clvm.NewAllocator()
	progText, progFile := pathOrCode(o.positional[0])
	program, err := parseInput(a, progText, o.hex, "")
	if err != nil {
		return fail(inputError(err))
	}
	envText := "()"
	if o.hex {
		envText = "80"
	}
	if len(o.positional) > 1 {
		envText, _ = pathOrCode(o.positional[1])
	}
	env, err := parseInput(a, envText, o.hex, "80")
	if err != nil {
		return fail(inputError(err))
	}
	c := clsp.NewCompiler(o.include...)
	c.OperatorsVersion = o.opVersion
	c.ExtraSymbols = o.extraSyms
	if progFile != "" {
		c.SourceFile = progFile
	}
	if d := clsp.Dialect(a, program); o.stage != 0 && d != "" {
		if !clsp.IsModernDialect(d) {
			return fail("the " + d + " dialect is not supported")
		}
		return runModern(c, o, progText, d, out)
	}
	stage := clsp.Stage2
	if o.stage == 0 {
		stage = clsp.Stage0
	}
	keywords := o.opVersion
	if o.noKeywords {
		keywords = -1
	}
	cost, result, runErr := c.Run(a, program, env, stage, o.maxCost)

	var output string
	if runErr == nil {
		if o.cost {
			fmt.Fprintf(out, "cost = %d\n", cost)
		}
		switch {
		case o.dump:
			b, err := clvm.NodeToBytes(a, result)
			if err != nil {
				runErr = err
			} else {
				output = hex.EncodeToString(b)
			}
		case o.quiet:
		default:
			output = disassemble(a, result, keywords)
		}
	}
	prints, dropped := c.TakePrints()
	if dropped > 0 {
		fmt.Fprintf(out, "print: <%d earlier message(s) omitted>\n", dropped)
	}
	for _, p := range prints {
		fmt.Fprintf(out, "print: %s\n", p)
	}
	if runErr != nil {
		msg := runErr.Error()
		node := clvm.Nil
		if e, ok := runErr.(*clvm.EvalErr); ok {
			node = e.Node
			if e.Kind == clvm.KindInternal {
				msg = e.Msg
			}
		}
		output = fmt.Sprintf("FAIL: %s %s", msg, disassemble(a, node, keywords))
	}
	writeSymbols(c, o)
	fmt.Fprintln(out, output)
	if runErr != nil && o.failOnError {
		return 1
	}
	return 0
}

// runModern compiles a modern Chialisp program as clvm_tools_rs's run
// does: it prints the compiled program, or the error, with no newline.
func runModern(c *clsp.Compiler, o *options, source, dialect string, out io.Writer) int {
	res, err := c.CompileModern(source, dialect, o.optimize)
	if err != nil {
		fmt.Fprint(out, err.Error())
		if o.failOnError {
			return 1
		}
		return 0
	}
	writeSymbols(c, o)
	switch {
	case o.dump:
		a := clvm.NewAllocator()
		n, err := modern.ToClvm(a, res)
		if err != nil {
			fmt.Fprintf(out, "FAIL: %s\n", err)
			if o.failOnError {
				return 1
			}
			return 0
		}
		b, err := clvm.NodeToBytes(a, n)
		if err != nil {
			fmt.Fprintf(out, "FAIL: %s\n", err)
			if o.failOnError {
				return 1
			}
			return 0
		}
		fmt.Fprintln(out, hex.EncodeToString(b))
	case o.quiet:
	default:
		fmt.Fprint(out, res.String())
	}
	return 0
}

func writeSymbols(c *clsp.Compiler, o *options) {
	if o.symbolOutput != "" && len(c.Symbols) > 0 {
		if b, err := json.Marshal(c.Symbols); err == nil {
			if err := os.WriteFile(o.symbolOutput, b, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "run: %v\n", err)
			}
		}
	}
}

func disassemble(a *clvm.Allocator, n clvm.NodePtr, keywords int) string {
	if keywords < 0 {
		return clsp.DisassembleData(a, n)
	}
	return clsp.Disassemble(a, n, keywords)
}

// inputError renders a failure to read the program or environment as
// clvm_tools_rs does, in Rust's debug format.
func inputError(err error) string {
	switch e := err.(type) {
	case *clsp.SyntaxError:
		return "SyntaxErr { msg: " + rustQuote(e.Msg) + " }"
	case *clvm.EvalErr:
		if e.Kind == clvm.KindInternal {
			return "InternalError(NodePtr(SmallAtom, 0), " + rustQuote(e.Msg) + ")"
		}
	}
	return err.Error()
}

// rustQuote quotes s like Rust's Debug for strings.
func rustQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\0`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
