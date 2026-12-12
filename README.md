# go-clsp

A Go implementation of the Chialisp compilers, classic and modern, ported from
[clvm_tools](https://github.com/Chia-Network/clvm_tools) (Python) and
[clvm_tools_rs](https://github.com/Chia-Network/clvm_tools_rs) (Rust). It
compiles Chialisp to CLVM and runs on
[go-clvm](https://github.com/synthlike/go-clvm).

It follows clvm_tools_rs, which the Chia tools use today, and aims to give
the same compiled programs, results, costs and error text. It covers:

- the reader, assembler and disassembler (`opc`/`opd` text);
- `mod` with `defun`, `defun-inline` (including argument destructuring),
  `defmacro`, `defconstant`, `defconst`, `include` and `embed-file`;
- `qq`/`unquote`, `lambda`, `@` captures and the default macros (`list`,
  `if`, `function`, `/`, …);
- the optimizer, with clvm_tools_rs's passes, order and quirks;
- operator sets 0–2 (`--operators-version`) and runtime prints;
- modern Chialisp (`*standard-cl-21*` to `*standard-cl-26*`,
  `*strict-cl-21*`, `*standard-cl-nc25*`), with `let`, `assign`, lambdas,
  `defmac`, `compile-file`, strict mode and the stepping 22 and 23
  optimizers;
- module-style Chialisp: a main export or named exports (functions and
  constants, with their `_hash` companions), `import` of `.clinc`
  libraries and `.clsp` programs (`exposing`, `hiding`, `qualified`,
  `as`), the implicit `std.prelude`, the `.hex` output files and the
  module diagnostics.

[docs/chialisp.md](docs/chialisp.md) describes each Chialisp version and
the constructs it supports, with examples. The `*bitconst*` dialect is
not implemented yet.

## Library

Add go-clsp to a Go 1.27 or later module.

```console
$ go get github.com/synthlike/go-clsp@v0.3.0
```

```go
import (
	clsp "github.com/synthlike/go-clsp"
	clvm "github.com/synthlike/go-clvm"
)

a := clvm.NewAllocator()
c := clsp.NewCompiler("include") // include search paths
puzzle, err := c.Compile(a, `(mod (X) (defun square (n) (* n n)) (square (+ X 1)))`)
if err != nil {
	// a *clsp.SyntaxError, a *clvm.EvalErr from classic compilation, or a
	// *modern.CompileErr from modern compilation
}
fmt.Println(clsp.Disassemble(a, puzzle, clsp.OperatorsLatestVersion))
// (a (q 2 2 (c 2 (c (+ 5 (q . 1)) ()))) (c (q 18 5 5) 1))

env, _ := clsp.Assemble(a, "(4)")
res, _ := clvm.RunProgram(a, clvm.NewChiaDialect(0), puzzle, env, 0)
fmt.Println(clsp.Disassemble(a, res.Node, clsp.OperatorsLatestVersion)) // 25
```

`Compile` reads the program's dialect: one that includes a modern dialect,
such as `(include *standard-cl-23*)`, is compiled by the modern compiler.
Set `Compiler.Optimize` to optimize it as `run -O` does.

For module-style source, set `Compiler.SourceFile` to the input path and put
`std/prelude.clinc` on the include search path. `Compile` writes the
module's `.hex` files beside the source and returns a summary of the exports
and their tree hashes. See the [module examples](docs/chialisp.md#modules).

| Area | API |
| --- | --- |
| Compiling | `NewCompiler(searchPaths...)`, `Compile` (source text, classic or modern), `Run` (what the `run` tool does for classic programs, with its cost accounting); `Compiler.SourceFile`, `OperatorsVersion`, `ExtraSymbols`, `Optimize`, `WriteFile` |
| Results | `Compiler.Symbols` (tree hash to name for compiled functions and constants), `TakePrints` (runtime prints) |
| Text | `Assemble`, `Disassemble` (operator keywords for an operator version), `DisassembleData`, `KeywordToAtom`, `KeywordFromAtom` |
| Hex | `DecodeHex` (the classic tools' lenient hex reader) |
| Dialects | `Dialect` returns the dialect a program includes, or "" for classic; `IsModernDialect` |
| Modern | `Compiler.CompileModern(source, dialect, optimize)` returns the compiled program as the modern compiler's `*modern.SExp` (its `String` is what `run` prints); `modern.ToClvm` converts it to a node |

The `Compiler` is itself a go-clvm `Dialect`: compilation runs as CLVM, with
`com`, `opt` and the other compiler operators added to the Chia operators.

## Commands

`cmd/run`, `cmd/opc` and `cmd/opd` follow the clvm_tools commands:

```console
$ go build -o . ./cmd/run ./cmd/opc ./cmd/opd
$ ./run '(mod (X) (defun square (n) (* n n)) (square (+ X 1)))'
(a (q 2 2 (c 2 (c (+ 5 (q . 1)) ()))) (c (q 18 5 5) 1))
$ ./run '(a (mod (X) (defun square (n) (* n n)) (square (+ X 1))) (q 4))'
25
$ ./run -c -s 0 '(a (q 2 2 (c 2 (c (+ 5 (q . 1)) ()))) (c (q 18 5 5) 1))' '(4)'
cost = 2500
25
$ ./opc '(+ 2 (q . 1))'
ff10ff02ffff010180
$ ./opd ff10ff02ffff010180
(+ 2 (q . 1))
```

A program that includes a modern dialect is compiled by the modern
compiler; `run` prints its CLVM, or the error, as clvm_tools_rs does:

```console
$ ./run '(mod (X) (include *standard-cl-23*) (defun sq (n) (* n n)) (sq (+ X 1)))'
(2 (1 2 2 (4 2 (4 (16 5 (1 . 1)) ()))) (4 (1 18 5 5) 1))
```

`run -s 0` runs plain CLVM, like `brun`. `run` takes `-c`, `-d`, `-x`, `-n`,
`-i DIR`, `-m`, `-g`, `-O`, `--quiet`, `--operators-version` and
`--fail-on-error`; tracing (`-v`, `-t`, `-y`) is not implemented. Unlike
clvm_tools_rs, `run` writes a symbol table only with
`--symbol-output-file FILE`, and `-m 0` means no cost limit.

## Compatibility notes

go-clsp reproduces clvm_tools_rs's behavior where it is unusual:

- `(quote X)` is recognized anywhere in a list, including its tail.
- Negative path atoms, and atom size prefixes of four or more bytes in hex
  input, are read with clvm_tools_rs's byte order, which reads each 4-byte
  group little-endian.
- Hex input is read leniently: non-minimal length prefixes are accepted,
  trailing bytes ignored, and truncated input gives a partial value.

It differs where clvm_tools_rs is nondeterministic or crashes:

- With several failing `defconst`s or functions, clvm_tools_rs reports the
  error from whichever its HashMap visits first; go-clsp goes in name
  order.
- A macro that expands into a call of itself fails with "nested too
  deeply" instead of overflowing the stack.
- When `compile-file` or a module's import fails to compile a classic
  program, the error shows a node as `NodePtr(Pair, N)`. `N` is the node's
  place in the allocator, which differs from clvm_tools_rs's.
- The modern optimizer chooses which `let` bodies to inline in a fixed
  order. clvm_tools_rs does the same from stepping 25, but in 23 and 24
  goes in HashMap order, so its output for a program can vary between runs.

## Tests

```console
$ go test ./...
```

runs the unit tests, clvm_tools' command fixtures (vendored in
`internal/cli/testdata`), and the modern compiler on
`internal/cli/testdata/modern_programs.txt`: 102 programs in every modern
dialect, with and without `-O`, compared with clvm_tools_rs's output in
`modern_expected.jsonl` (`-short` checks a fifth of them). It also
compiles the module cases in `internal/cli/testdata/chialisp/module` and
`internal/cli/testdata/modules` and compares the output and the `.hex`
files with `modules_expected.jsonl` (`-short` leaves out the `-O`
variants). Two more suites run when pointed at external sources:

- `CHIA_BLOCKCHAIN=/path/to/chia-blockchain go test -run ChiaPuzzles .`
  compiles the checkout's puzzles and compares each with its `.clsp.hex`.
  The reference chia-blockchain revision is `b98219687`.
- `CLVM_TOOLS_RS_RUN=/path/to/chialisp/target/release/run go test
  -run Differential ./internal/cli` compares generated classic programs
  with clvm_tools_rs (`DIFF_CASES` and `DIFF_SEED` vary them), and the
  modern programs with clvm_tools_rs and go-clsp. With `UPDATE_EXPECTED=1`
  it rewrites `modern_expected.jsonl`, which is needed after adding a
  program. It also compiles the module cases
  (`internal/cli/testdata/chialisp/module` and `internal/cli/testdata/modules`)
  and checks them against `modules_expected.jsonl`, the output and the hex
  files clvm_tools_rs wrote.

The recorded upstream outputs come from chialisp 0.7.0 (clvm_tools_rs's
new name), commit `b23b142a`. The differential test rewrites
`modern_expected.jsonl` only with that version.
[`internal/cli/testdata/UPSTREAM.md`](internal/cli/testdata/UPSTREAM.md)
shows how to build the pinned tools and regenerate each recorded output.

## License

Apache License 2.0; see [LICENSE](LICENSE). This project is a port of
Apache-2.0 licensed code by Chia Network Inc. The vendored clvm_tools test
fixtures keep their own LICENSE file.
