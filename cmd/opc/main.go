// Command opc assembles CLVM text into hex serialized CLVM, like
// clvm_tools' opc.
//
//	opc [-H] PATH_OR_CODE...
//
// Like clvm_tools, it prints a syntax error in place of the output and
// still exits with status 0.
package main

import (
	"os"

	"github.com/synthlike/go-clsp/internal/cli"
)

func main() {
	os.Exit(cli.Opc(os.Args[1:], os.Stdout, os.Stderr))
}
