// Package cli holds what opc and opd share: clvm_tools_rs's call_tool.
package cli

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	clsp "github.com/synthlike/go-clsp"
	clvm "github.com/synthlike/go-clvm"
)

// Convert turns one program argument into a node and its text.
type Convert func(a *clvm.Allocator, text string, opVersion int) (clvm.NodePtr, string, error)

// Main runs a tool over its PATH_OR_CODE arguments. As clvm_tools_rs does,
// it prints all outputs concatenated with one final newline; a conversion
// error stops it and is printed to stderr instead. With -H it prints each
// program's tree hash.
func Main(name, desc string, args []string, stdout, stderr io.Writer, conv Convert) int {
	hash := false
	opVersion := clsp.OperatorsLatestVersion
	var programs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintf(stdout, "usage: %s [-H] [--operators-version N] PATH_OR_CODE...\n\n%s\n\n  -H, --script-hash      show only the sha256 tree hash of each program\n  --operators-version N  operator keywords: 0, 1 or 2 (default 2)\n", name, desc)
			return 0
		case arg == "-H" || arg == "--script-hash":
			hash = true
		case arg == "--operators-version" || strings.HasPrefix(arg, "--operators-version="):
			v, ok := strings.CutPrefix(arg, "--operators-version=")
			if !ok {
				if i+1 >= len(args) {
					fmt.Fprintf(stdout, "Error: %s requires a value\n", arg)
					return 0
				}
				i++
				v = args[i]
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				fmt.Fprintf(stdout, "expected number 0-%d but found %s\n", clsp.OperatorsLatestVersion, v)
				return 0
			}
			opVersion = n
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stdout, "Error: Unknown option: %s\n", arg)
			return 0
		default:
			programs = append(programs, arg)
		}
	}
	var out strings.Builder
	a := clvm.NewAllocator()
	for _, p := range programs {
		text := p
		if b, err := os.ReadFile(p); err == nil {
			text = string(b)
		}
		n, s, err := conv(a, text, opVersion)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 0
		}
		if hash {
			h := clvm.TreeHash(a, n)
			fmt.Fprintf(&out, "%x", h[:])
		} else {
			out.WriteString(s)
		}
	}
	if out.Len() > 0 {
		fmt.Fprintln(stdout, out.String())
	}
	return 0
}

// Message is an error's text as the classic tools print it.
func Message(err error) string {
	if e, ok := err.(*clvm.EvalErr); ok && e.Kind == clvm.KindInternal {
		return e.Msg
	}
	return err.Error()
}

// Opc is the opc command: it assembles CLVM text into hex.
func Opc(args []string, stdout, stderr io.Writer) int {
	return Main("opc", "Assemble CLVM text into hex serialized CLVM.", args, stdout, stderr,
		func(a *clvm.Allocator, text string, _ int) (clvm.NodePtr, string, error) {
			n, err := clsp.Assemble(a, text)
			if err != nil {
				return clvm.Nil, Message(err), nil
			}
			b, err := clvm.NodeToBytes(a, n)
			if err != nil {
				return clvm.Nil, Message(err), nil
			}
			return n, hex.EncodeToString(b), nil
		})
}

// Opd is the opd command: it disassembles hex into CLVM text.
func Opd(args []string, stdout, stderr io.Writer) int {
	return Main("opd", "Disassemble hex serialized CLVM into text.", args, stdout, stderr,
		func(a *clvm.Allocator, text string, opVersion int) (clvm.NodePtr, string, error) {
			n, err := clsp.DecodeHex(a, text)
			if err != nil {
				return clvm.Nil, "", errors.New(Message(err))
			}
			return n, clsp.Disassemble(a, n, opVersion), nil
		})
}
