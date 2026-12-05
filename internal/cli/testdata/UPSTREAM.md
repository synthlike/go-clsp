# Upstream reference outputs

go-clsp follows clvm_tools_rs, which was renamed to
[chialisp](https://github.com/Chia-Network/chialisp). The recorded
upstream outputs in this directory come from **chialisp 0.7.0**, tag
`0.7.0`, commit `b23b142a570e5eb86ec71df40578a61816a2246d`.

| File | Produced by |
| --- | --- |
| `modern_expected.jsonl` | `run`, one line per case in `modern_programs.txt`, run from a copy of `modern_include` |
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

This rewrites `modern_expected.jsonl`. It refuses to rewrite the file
with a `run` whose `--version` is not the pinned one. Without
`UPDATE_EXPECTED`, any `run` can be compared against go-clsp.

To check the classic overrides, from `clvm_tools`:

```console
$ diff <($CHIALISP/target/release/brun -s2 '(com (q . (list 1999 2 3))))' 2>&1) ../clvm_tools_rs/stage_2/exp-1.txt
$ diff <($CHIALISP/target/release/opc "(= x0 0x1abefg)" 2>&1) ../clvm_tools_rs/opc/invalid_hex_2.txt
```

## Checked differences between revisions

Built at clvm_tools_rs `7c9c9a21` (0.4.6-12), `run` gives other source
locations for the 91 `*strict-cl-21*` cases compiled with `-O` that fail
inside `*macros*`. For example, it prints `*macros*(3):7-*macros*(3):9`
where 0.7.0 prints `*macros*(7):3-*macros*(7):25`. Chialisp commit
`4f61b787` ("Preserve macro source origins and collapse curry wrapper
frames") lands between the two. go-clsp matches 0.7.0.
