// Command opd disassembles hex serialized CLVM into text, like
// clvm_tools' opd.
//
//	opd [-H] [--operators-version N] PATH_OR_CODE...
//
// Like clvm_tools, a decoding error stops it and is printed to stderr,
// with exit status 0.
package main

import (
	"os"

	"github.com/synthlike/go-clsp/internal/cli"
)

func main() {
	os.Exit(cli.Opd(os.Args[1:], os.Stdout, os.Stderr))
}
