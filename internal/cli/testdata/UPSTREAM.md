# Upstream reference outputs

go-clsp follows clvm_tools_rs, which was renamed to
[chialisp](https://github.com/Chia-Network/chialisp). The recorded
upstream outputs in this directory come from **chialisp 0.7.0**, tag
`0.7.0`, commit `b23b142a570e5eb86ec71df40578a61816a2246d`.

| File | Produced by |
| --- | --- |
| `modern_expected.jsonl` | `run`, one line per case in `modern_programs.txt`, run from a copy of `modern_include` |
| `modules_expected.jsonl` | `run` on the module cases in `chialisp/module` and `modules`: output and the files written, except `main.sym` |
| `clvm_tools_rs/stage_2/exp-1.txt` | `brun -s2 '(com (q . (list 1999 2 3))))'` |
| `clvm_tools_rs/opc/invalid_hex_2.txt` | `opc "(= x0 0x1abefg)"` |

The two `clvm_tools_rs` files replace the Python clvm_tools output
recorded in `clvm_tools/tests` where the Rust tools print something else.
Each one is the output of the fixture's command, run from `clvm_tools`.

## Building the pinned tools

```console
$ git clone --branch 0.7.0 --depth 1 https://github.com/Chia-Network/chialisp
$ cd chialisp
$ cargo build --release --locked --bin run --bin brun --bin opc
$ ./target/release/run --version
0.7.0
```

## Regenerating

From the repository root, with `CHIALISP=/path/to/chialisp`:

```console
$ CLVM_TOOLS_RS_RUN=$CHIALISP/target/release/run UPDATE_EXPECTED=1 \
    go test -count=1 -run Differential ./internal/cli
```

This rewrites `modern_expected.jsonl` and `modules_expected.jsonl`. It
refuses to rewrite them with a `run` whose `--version` is not the pinned
one. Without `UPDATE_EXPECTED`, any `run` can be compared: the modern
programs against go-clsp, and the module cases against the recorded
file. The module cases take about 45 seconds. Two runs recorded the same
file.

`chialisp/module` is chialisp's `resources/tests/module` at the same tag.
After changing the pin, copy it again and record its `SOURCE.md`.

To check the classic overrides, from `clvm_tools`:

```console
$ diff <($CHIALISP/target/release/brun -s2 '(com (q . (list 1999 2 3))))' 2>&1) ../clvm_tools_rs/stage_2/exp-1.txt
$ diff <($CHIALISP/target/release/opc "(= x0 0x1abefg)" 2>&1) ../clvm_tools_rs/opc/invalid_hex_2.txt
```

## Upstream crashes

These inputs are left out of the recorded cases. `run` 0.7.0 overflows its
stack on them and aborts:

- `modules/import_cycle.clsp`: two libraries that import each other.
- `chialisp/module/test-stable-constant-carrier-1.clsp` and
  `chialisp/module/programs/test-stable-constant-1.clsp`: the second one
  has `(defconst C F)` with `F` a function and `(shatree C)`, and the first
  one imports it. No upstream test uses either.

## Checked differences between revisions

Built at clvm_tools_rs `7c9c9a21` (0.4.6-12), `run` gives other source
locations for the 91 `*strict-cl-21*` cases compiled with `-O` that fail
inside `*macros*`. For example, it prints `*macros*(3):7-*macros*(3):9`
where 0.7.0 prints `*macros*(7):3-*macros*(7):25`. Chialisp commit
`4f61b787` ("Preserve macro source origins and collapse curry wrapper
frames") lands between the two. go-clsp matches 0.7.0.
