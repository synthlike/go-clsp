// Command opd disassembles hex serialized CLVM into text, like
// clvm_tools' opd.
//
//	opd [-H] [--operators-version N] PATH_OR_CODE...
//
// Like clvm_tools, a decoding error stops it and is printed to stderr,
// with exit status 0.
package main

import (
	"errors"
	"os"

	clsp "github.com/synthlike/go-clsp"
	"github.com/synthlike/go-clsp/internal/cli"
	clvm "github.com/synthlike/go-clvm"
)

func main() {
	os.Exit(cli.Main("opd", "Disassemble hex serialized CLVM into text.", os.Args[1:], os.Stdout, os.Stderr,
		func(a *clvm.Allocator, text string, opVersion int) (clvm.NodePtr, string, error) {
			n, err := clsp.DecodeHex(a, text)
			if err != nil {
				return clvm.Nil, "", errors.New(cli.Message(err))
			}
			return n, clsp.Disassemble(a, n, opVersion), nil
		}))
}
