# Chialisp in go-clsp

This guide lists the Chialisp versions go-clsp compiles and the language
constructs each one offers, with small examples. Every example's output
below comes from go-clsp's `run`, and clvm_tools_rs prints the same.

- [Two compilers](#two-compilers)
- [Versions](#versions)
- [Trying the examples](#trying-the-examples)
- [Language constructs](#language-constructs)
  - [Program shape](#program-shape)
  - [Values](#values)
  - [Operators](#operators)
  - [Conditions and failure](#conditions-and-failure)
  - [Functions](#functions)
  - [Constants](#constants)
  - [Local bindings](#local-bindings)
  - [Lambdas](#lambdas)
  - [Macros](#macros)
  - [Including files](#including-files)
  - [Programs inside programs](#programs-inside-programs)
- [What changes from version to version](#what-changes-from-version-to-version)
- [Not supported](#not-supported)

## Two compilers

Chialisp has two compilers, and the first lines of a program choose
between them:

- **Classic Chialisp** is the original compiler, from clvm_tools. A `mod`
  that includes no dialect uses it. Most of chia-blockchain's puzzles are
  classic.
- **Modern Chialisp** is the newer compiler, from clvm_tools_rs. A `mod`
  that includes a dialect name uses it, and the name picks the version:

  ```lisp
  (mod (X)
    (include *standard-cl-23*)
    (+ X 1)
  )
  ```

Both compilers produce CLVM. Modern Chialisp adds local bindings, lambdas
with captures, compile-time macros written in Chialisp, a strict mode that
catches misspelled names, and a stronger optimizer.

## Versions

| `include` | Compiler | Strict | Optimizer | `*chialisp-version*` |
| --- | --- | --- | --- | --- |
| *(none)* | classic | no | classic | — |
| `*standard-cl-21*` | modern | no | off unless `-O` | 21 |
| `*strict-cl-21*` | modern | yes | off unless `-O` | 22 |
| `*standard-cl-22*` | modern | no | front-end | 22 |
| `*standard-cl-23*` | modern | yes | full | 23 |
| `*standard-cl-23.1*` | modern | yes | full, value fix | 23 |
| `*standard-cl-24*` | modern | yes | full, value fix | 24 |
| `*standard-cl-25*` | modern | yes | full, value fix | 25 |
| `*standard-cl-nc25*` | modern | yes | full, value fix, new number syntax | 25 |
| `*standard-cl-26*` | modern | yes | full, value fix | 26 |

What the columns mean:

- **Strict**: a name that is not a variable, function, constant or macro
  is an error. Non-strict dialects quietly treat it as a quoted atom
  instead (see [Values](#values)). Strict dialects also let `if` take more
  than three arguments.
- **Optimizer**: "front-end" is the stepping 22 optimizer, which folds
  constant expressions. "Full" is the stepping 23 optimizer: constant
  folding, common subexpression elimination, choosing whether each `let`
  body becomes a separate function, and shorter environment paths. `-O` turns optimization on for
  21 and 22, and in every dialect also runs the classic optimizer over the
  result.
- **Value fix**: when the compiler evaluates code at compile time (a
  `defconst`, a folded constant), the result is converted back to code.
  Before 23.1 that conversion loses some atoms: the one-byte atom `0x00`
  comes back as `()`. From 23.1 the conversion is exact. See
  [What changes](#what-changes-from-version-to-version).
- **New number syntax**: `0b101` (binary), `0o17` (octal) and `0XFF`
  (upper-case hex prefix) are numbers in `*standard-cl-nc25*` only.
- **`*chialisp-version*`** is a constant every modern program can use.
  `*strict-cl-21*` reports 22, as it does in clvm_tools_rs.

Which version to use: chia-blockchain's modern puzzles use
`*standard-cl-21*`, and build them with `-O`. For new code,
`*standard-cl-23.1*` or later gives strict checking, the full optimizer
and exact values.

## Trying the examples

```console
$ go build ./cmd/run
$ ./run '(mod (X) (include *standard-cl-23*) (defun sq (n) (* n n)) (sq (+ X 1)))'
(2 (1 2 2 (4 2 (4 (16 5 (1 . 1)) ()))) (4 (1 18 5 5) 1))
$ ./run -s 0 '(2 (1 2 2 (4 2 (4 (16 5 (1 . 1)) ()))) (4 (1 18 5 5) 1))' '(4)'
25
```

`run` prints a modern program's CLVM with numeric operators (`16` is `+`,
`2` is `a`, `1` is `q`). `run -s 0 PROGRAM ENV` runs compiled CLVM.
`-i DIR` adds a directory to search for included files, and `-O` asks for
optimization. From Go, `Compiler.CompileModern` compiles a modern program
(see the [README](../README.md#library)).

The examples below use `*standard-cl-23*` unless they say otherwise. To
save space they show only the body of the `mod`.

## Language constructs

Availability: **C** means classic, **M** means every modern dialect, and
**strict** means the strict modern dialects only.

### Program shape

| Construct | Where | Meaning |
| --- | --- | --- |
| `(mod ARGS BODY...)` | C, M | A program. `ARGS` names the parts of the environment it is run with. |
| `(mod ((A . B) C) ...)` | C, M | Arguments can destructure pairs and lists. |
| `(mod ARGS ...)` with a single atom | C, M | `ARGS` names the whole environment. |
| `@` | C, M | The whole environment, as a value. |

```lisp
(mod ((A . B) C) (include *standard-cl-23*) (+ A B C))
```
```
(16 4 6 5)
```

Each argument becomes a path into the environment: `A` is `4`, the first
of the first argument.

### Values

| Form | Where | Meaning |
| --- | --- | --- |
| `42`, `-7` | C, M | Integers. |
| `0xff` | C, M | Bytes, in hex. |
| `"text"` | C, M | A string atom. |
| `(q . X)`, `(quote X)` | C, M | `X` itself, not evaluated. |
| `(qq X)` with `(unquote E)` | C, M | `X` as a template: the `unquote` parts are evaluated. |
| a bare name like `foo` | non-strict | If it names nothing, the atom `"foo"`. |
| a bare name like `foo` | strict | If it names nothing, an error. |

```lisp
(c X foo)
```

| Dialect | Output |
| --- | --- |
| `*standard-cl-21*` | `(2 (1 4 5 (1 . foo)) (4 (1) 1))` |
| `*standard-cl-23*` | `Unbound use of foo as a variable name` |

```lisp
(qq (a (unquote X)))
```
```
(4 (1 . a) (4 2 ()))
```

The template builds the list `(a X)` at run time.

### Operators

All CLVM operators are available by name in every dialect: `+ - * /
divmod`, `= >`, `>s`, `sha256`, `concat`, `strlen`, `substr`, `logand`,
`logior`, `logxor`, `lognot`, `ash`, `lsh`, `not`, `any`, `all`, `c f r
l`, `point_add`, `pubkey_for_exp`, the BLS and secp operators, `keccak256`,
`coinid`, `modpow`, `%`, `softfork`, `a`, `i` and `x`.

| Construct | Where | Meaning |
| --- | --- | --- |
| `(list A B ...)` | C, M | Builds a list from its arguments. |
| `(/ A B)` | C, M | Floor division (the first element of `divmod`). |

Chia's `and`, `or` and `assert` are not built in. They are macros in
chia-blockchain's `utility_macros.clib`, which a program includes.

```lisp
(list 1 2 3)
```
```
(4 (1 . 1) (4 (1 . 2) (4 (1 . 3) ())))
```

### Conditions and failure

| Construct | Where | Meaning |
| --- | --- | --- |
| `(if C A B)` | C, M | `A` if `C` is not `()`, else `B`. Only the chosen branch runs. |
| `(if C1 A C2 B ... ELSE)` | strict | Chained conditions. |
| `(i C A B)` | C, M | The CLVM operator: evaluates both branches first. |
| `(x ...)` | C, M | Fails with its arguments. |

```lisp
(if (= X 1) "one" (= X 2) "two" "many")
```
```
(2 (3 (9 2 (1 . 1)) (1 1 . "one") (1 2 (3 (9 2 (1 . 2)) (1 1 . "two") (1 1 . "many")) 1)) 1)
```

In the non-strict dialects `if` reads exactly three arguments, and
ignores any more.

### Functions

| Construct | Where | Meaning |
| --- | --- | --- |
| `(defun NAME ARGS BODY)` | C, M | A function, compiled once and called by path. It can recurse. |
| `(defun-inline NAME ARGS BODY)` | C, M | A function whose body is copied into each call. |
| `(defun NAME ((A . B)) ...)` | C, M | Arguments can destructure. |
| `(defun NAME (&rest L) ...)` | M | `L` is the list of all remaining arguments. |
| `(NAME &rest L)` | M | Call with `L` as the remaining arguments. |

```lisp
(defun sum (&rest L) (if L (+ (f L) (sum &rest (r L))) 0))
(sum X Y Z)
```
```
(2 (1 2 2 (4 2 (4 5 (4 11 (4 23 ()))))) (4 (1 2 (3 11 (1 16 19 (2 2 (4 2 27))) (1 1)) 1) 1))
```

From stepping 23, a call whose arguments are all constants is evaluated at
compile time:

```lisp
(defun fact (A) (if A (* A (fact (- A 1))) 1))
(fact 5)
```
```
(1 . 120)
```

### Constants

| Construct | Where | Meaning |
| --- | --- | --- |
| `(defconstant NAME EXPR)` | C, M | `EXPR` as written, not evaluated. |
| `(defconst NAME EXPR)` | C, M | `EXPR` evaluated at compile time; it can use other constants and functions. |

```lisp
(defconstant K (sha256 "a"))    ; K is the list (sha256 "a")
(defconst K (sha256 "a"))       ; K is the 32-byte hash
```

### Local bindings

These are all modern only.

| Construct | Meaning |
| --- | --- |
| `(let ((A E1) (B E2)) BODY)` | Bindings that cannot see each other. |
| `(let* ((A E1) (B E2)) BODY)` | Each binding sees the ones before it. |
| `(assign A E1 B E2 ... BODY)` | Bindings in any order; each sees the ones it uses. Names can destructure: `(assign (A . B) P ...)`. |
| `(assign-lambda ...)` | `assign` whose body is always a separate function. |
| `(assign-inline ...)` | `assign` whose body is always copied in. |

```lisp
(mod (P) (include *standard-cl-23*)
  (assign (A . B) P
          S (+ A B)
    (* S S)))
```
```
(2 (1 2 2 (4 2 (4 3 (4 5 ())))) (4 (1 18 (16 19 27) (16 19 27)) 1))
```

With plain `let` and `assign`, the compiler decides whether the body
becomes a function: from stepping 23 it picks whichever gives the smaller
program.

### Lambdas

| Construct | Where | Meaning |
| --- | --- | --- |
| `(lambda (ARGS) BODY)` | M | A function value. |
| `(lambda ((& V1 V2) ARGS) BODY)` | M | A function value that captures `V1` and `V2` from where it is made. |
| `(a F (list ARGS))` | C, M | Calls a function value. |
| `(lambda ...)`, `(function ...)` | C | Classic: the compiled body, quoted. |

A modern lambda sees the program's functions and constants, its own
arguments, and the local names it captures with `&`. Using any other
local name is an error.

```lisp
(mod (X L) (include *standard-cl-23*)
  (defun map (F L) (if L (c (a F (list (f L))) (map F (r L))) ()))
  (map (lambda ((& X) Y) (+ X Y)) L))
```

This adds `X` to each element of `L`.

### Macros

| Construct | Where | Meaning |
| --- | --- | --- |
| `(defmacro NAME ARGS BODY)` | C, M | A macro whose body builds code, usually with `qq` and `unquote`. |
| `(defmac NAME ARGS BODY)` | M | A macro written in Chialisp: its body is evaluated at compile time, can call the program's functions, and has extra built-ins. |

The built-ins a `defmac` body can use are `string?`, `number?`,
`symbol?`, `string->symbol`, `symbol->string`, `string->number`,
`number->string`, `string-append`, `string-length` and `substring`.

```lisp
(defmacro twice (A) (qq (+ (unquote A) (unquote A))))
(twice X)
```
```
(16 2 2)
```

```lisp
(defun helper (A) (string-append A "!"))
(defmac shout (S) (helper (symbol->string S)))
(shout hi)
```
```
(1 . "hi!")
```

### Including files

| Construct | Where | Meaning |
| --- | --- | --- |
| `(include FILE)` | C, M | Adds the definitions in `FILE`, a list of `defun`, `defconstant` and similar forms (`.clib` by convention). |
| `(embed-file NAME bin FILE)` | C, M | `NAME` is a constant holding the file's bytes. |
| `(embed-file NAME hex FILE)` | C, M | `NAME` is the CLVM program the hex file serializes. |
| `(embed-file NAME sexp FILE)` | C, M | `NAME` is the s-expression the file contains. |
| `(compile-file NAME FILE)` | M | `NAME` is a constant holding `FILE` compiled: a classic or modern program, compiled as the dialect it includes asks, and optimized if this program is. A module gives its summary. |

Files are found in the directories given with `-i` (or `searchPaths` in
the library). Modern programs do not search the current directory unless
it is given.

```lisp
;; util.clib
(
  (defconstant ONE 1)
  (defun double (N) (* N 2))
)
```
```lisp
(mod (X) (include *standard-cl-23*) (include util.clib) (+ ONE (double X)))
```
```
(2 (1 16 (1 . 1) (2 2 (4 2 (4 5 ())))) (4 (1 18 5 (1 . 2)) 1))
```

`compile-file` embeds a compiled program, here a classic one:

```lisp
;; times13.clsp
(mod (X) (* X 13))
```
```lisp
(mod () (include *standard-cl-23*) (compile-file p times13.clsp) p)
```
```
(2 (1 . 2) (4 (1 18 2 (1 . 13)) 1))
```

If the program fails to compile, the error is clvm_tools_rs's: `Subcompile
failed:` and the failure as Rust prints it for debugging. A modern
program's locations name the file of the program that compiles it.

### Programs inside programs

| Construct | Where | Meaning |
| --- | --- | --- |
| `(mod ARGS BODY)` inside a body | C, M | The compiled inner program, as a quoted value. |
| `(com EXPR)` | C, M | `EXPR` compiled, as a quoted value. |

```lisp
(mod (X) (include *standard-cl-23*) (mod (Y) (+ Y 1)))
```
```
(1 16 2 (1 . 1))
```

### Modules

A file with no `mod`, made of `include`, `import`, `export` and
definitions, is a module. clvm_tools_rs compiles it at stepping 26 at
least, whatever dialect it includes. `run` writes each
output to a `.hex` file beside the source and prints each output's name
and tree hash.

| Construct | Meaning |
| --- | --- |
| `(export (ARGS) BODY)` | The module's one program, written to `FILE.hex` and reported as `program`. |
| `(export NAME)`, `(export NAME as ALIAS)` | A function or constant as an output: `FILE_NAME.hex`, with its hash in `FILE_NAME_hash.hex`. A module has one program or any number of named exports. |
| `(import a.b)` | Every definition in `a/b.clinc`, or the outputs of `a/b.clsp`. |
| `(import a.b exposing F (G as H))` | Only `F` and `G`, with `G` named `H`. |
| `(import a.b hiding F)` | Everything except `F`. |
| `(import qualified a.b)`, `(import qualified a.b as M)` | Names used as `a.b.F`, or `M.F`. |

A `.clinc` library is a list of definitions, not wrapped in parentheses.
Importing a `.clsp` program compiles it and binds its outputs as
constants: `program` and `program_hash`, or each named export with its
`_hash`. Every module imports `std.prelude` implicitly, so `std/prelude.clinc`
must be on the search path. This repository has chialisp's copy in
`internal/cli/testdata/chialisp/module/std`.

```lisp
;; lib/math.clinc
(defconst TEN 10)
(defun double (N) (* N 2))
```
```lisp
;; main.clsp
(include *standard-cl-23*)
(import lib.math exposing double)
(export (X) (double X))
```
```console
$ ./run -i . -i internal/cli/testdata/chialisp/module main.clsp
((program . 0xdf641f7dc54b724f2368462acabba2cd76da2f8ddde622f87230fa7c153e1aad))
```

`main.hex` holds `(a (q 2 2 (c 2 (c 5 ()))) (c (q 18 5 (q . 2)) 1))`.

Named exports, and a module that imports them:

```lisp
;; named.clsp
(include *standard-cl-23*)
(defun inc (X) (+ X 1))
(defconst K (* 6 7))
(export inc)
(export K)
```
```lisp
;; user.clsp
(include *standard-cl-23*)
(import qualified named as N)
(export (X) (a N.inc (list (+ X N.K))))
```

Compiling `named.clsp` writes `named_inc.hex`, `named_inc_hash.hex`,
`named_K.hex` (`42`) and `named_K_hash.hex`. Compiling `user.clsp`
compiles `named.clsp` again, writing the same files, then `user.hex`;
run with `(5)`, it gives `48`.

## What changes from version to version

| From | Change |
| --- | --- |
| 21 | The first modern dialect: local bindings, lambdas, `defmac`, `&rest`. Not strict and not optimized unless `-O` is given. |
| strict-cl-21 | Strict names and chained `if`. |
| 22 | Constant folding at the front end; constants are stored in the environment. |
| 23 | Strict by default. The full optimizer: compile-time function calls, common subexpressions bound once, each `let` body made a separate function or copied in, whichever is smaller, shorter paths such as `(f (r (r X)))` becoming one path. |
| 23.1 | Exact conversion of compile-time values (the "value fix"). The same programs compile as in 23 except where a value such as `0x00` is computed at compile time. |
| 24 | No change in compiled code from 23.1. |
| 25 | clvm_tools_rs makes the let-body decisions (inline or separate function) in a fixed order instead of a random one. go-clsp always uses that fixed order, so in 23 and 24 it can pick a different (equally small) program than a given clvm_tools_rs run. |
| nc25 | 25 with `0b`, `0o` and `0X` numbers. |
| 26 | Environment paths are no longer cut to 64 bits, and common subexpressions are handled in source order rather than hash order. clvm_tools_rs compiles [modules](#modules) as 26. |

The value fix in one example:

```lisp
(defconst Z (concat 0x00)) Z
```

| Dialect | Output with `-O` |
| --- | --- |
| `*standard-cl-23*` | `()` |
| `*standard-cl-23.1*` | `(1 . 0x00)` |

## Not supported

go-clsp does not yet support these clvm_tools_rs features:

- **`*bitconst*`**, the classic compiler with the new number syntax.
- **Tracing** (`run -v`, `-t`, `-y`) and the `cldb` debugger.
