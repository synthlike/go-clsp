# clvm_tools test fixtures

Copied from [clvm_tools](https://github.com/Chia-Network/clvm_tools) at
commit 89b418484ca0c634f1cb940ae6fd36ab5a1caaa8: `clvm_runtime/` and
`tests/{stage_2,cmd,clvm_runtime,opc,opd}/`, unchanged. They are licensed
under the Apache License 2.0 (see LICENSE in this directory).

Each fixture's first line is a command (continued by a trailing
backslash; `;` separates commands, of which the last one's output counts)
and the rest is the expected output. The commands expect to run from this
directory. Where clvm_tools_rs prints something other than the Python
clvm_tools output recorded here, the test expects clvm_tools_rs's output.
