# Module cases

Module-style Chialisp programs written for go-clsp. They cover imports,
exports and diagnostics that chialisp's own fixtures (`../chialisp/module`)
don't. `modules_test.go` compiles each one with
`run -i . -i ../chialisp/module`, with and without `-O`, from this
directory. The second search path supplies `std/prelude.clinc`, which every
module imports implicitly. `../modules_expected.jsonl` records what
chialisp 0.7.0's `run` printed and wrote for each case.

`lib/math.clinc` is the imported library, `lib/bad.clinc` a library with
an error and `lib/modern_prog.clsp` a plain modern program to import.
`lib/cyc_a.clinc` and `lib/cyc_b.clinc` import each other.

The upstream column summarizes chialisp 0.7.0's behavior. The recorded file
is authoritative.

| Case | Checks | Upstream |
| --- | --- | --- |
| `exposing` | `import ... exposing` | compiles |
| `exposing_as` | `exposing (double as twice)` | compiles, same program as `exposing` |
| `hiding` | `import ... hiding` | compiles |
| `hiding_used` | calling a hidden name | could not find helper |
| `import_all` | plain `import` exposes every name | compiles |
| `qualified` | `import qualified`, `lib.math.double`, `lib.math.TEN` | compiles |
| `qualified_as` | `import qualified ... as M`, `M.triple` | compiles |
| `qualified_unqual` | unqualified name from a qualified import | could not find helper |
| `std_prelude` | importing the prelude explicitly | compiles |
| `dialect22` ... `dialect26`, `strict21` | modules under other dialects | compile, same program as `exposing` (stepping 23) |
| `export_const_fn` | exporting a constant and a function | writes `_K`, `_K_hash`, `_F` and `_F_hash` hex files |
| `missing_module` | import of a file that doesn't exist | could not find `lib/nope.clinc` |
| `missing_name` | `exposing` a name the module doesn't define | compiles: no error |
| `undefined_fn` | calling an undefined function | could not find helper |
| `export_undefined` | exporting an undefined name | could not find helper |
| `export_dup` | the same named export twice | compiles, with one output |
| `export_malformed` | `(export (X) X X)` | Malformed export |
| `two_mains` | two main exports | got program, wanted fun |
| `main_and_named` | a main export and a named export | got program, wanted fun |
| `no_export` | no export | a module should have at least one export |
| `import_empty` | `(import)` | import must import a module |
| `import_modern_program` | importing a `*standard-cl-23*` `mod` program | compiles: `M.program` is its CLVM |
| `compile_file` | `compile-file` in a module | compiles |
| `import_bad_lib` | a library with a non-definition | `./lib/bad.clinc(2):1`: Namespaces must contain only definitions |
| `const_cycle` | constants defined in terms of each other | didn't reduce to a constant value |
| `defmacro_in_module` | `defmacro` | classic macros are deprecated in modules |
| `namespace` | a `namespace` form written in source | parses; `N.f` isn't found |
| `namespace_noname` | `(namespace)` | Namespace must have a name |
| `namespace_bad` | a non-definition in a namespace | unknown keyword in helper |
| `import_cycle` | two libraries that import each other | **not recorded**: `run` overflows its stack; go-clsp reports an import cycle (`TestModuleImportCycle`) |

The test also compiles one module given as source text on the command
line. Upstream writes its output to `*command*.hex`.
