// Command opc assembles CLVM text into hex serialized CLVM, like
// clvm_tools' opc.
//
//	opc [-H] PATH_OR_CODE...
//
// Like clvm_tools, it prints a syntax error in place of the output and
// still exits with status 0.
package main

import (
	"encoding/hex"
	"os"

	clsp "github.com/synthlike/go-clsp"
	"github.com/synthlike/go-clsp/internal/cli"
	clvm "github.com/synthlike/go-clvm"
)

func main() {
	os.Exit(cli.Main("opc", "Assemble CLVM text into hex serialized CLVM.", os.Args[1:], os.Stdout, os.Stderr,
		func(a *clvm.Allocator, text string, _ int) (clvm.NodePtr, string, error) {
			n, err := clsp.Assemble(a, text)
			if err != nil {
				return clvm.Nil, cli.Message(err), nil
			}
			b, err := clvm.NodeToBytes(a, n)
			if err != nil {
				return clvm.Nil, cli.Message(err), nil
			}
			return n, hex.EncodeToString(b), nil
		}))
}
