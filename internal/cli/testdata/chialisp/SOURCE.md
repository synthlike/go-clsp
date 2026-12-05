# chialisp module fixtures

`module/` is copied unchanged from
[chialisp](https://github.com/Chia-Network/chialisp) at tag `0.7.0`, commit
`b23b142a570e5eb86ec71df40578a61816a2246d`: `resources/tests/module/`. It is
licensed under the Apache License 2.0 (see LICENSE in this directory).

`modules_test.go` compiles each `module/*.clsp` and `module/programs/*.clsp`
with `run -i .` from `module/`, with and without `-O`. It leaves out two
sources that no upstream test uses, because chialisp 0.7.0's `run`
overflows its stack on them:

- `test-stable-constant-carrier-1.clsp`
- `programs/test-stable-constant-1.clsp`
