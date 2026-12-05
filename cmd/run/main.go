// Command run compiles and runs classic Chialisp, like clvm_tools' run.
//
//	run [options] PATH_OR_CODE [ENV]
//
// PATH_OR_CODE and ENV are file names or literal code. A (mod ...) program
// prints its compiled form. With -s 0 the program is run as plain CLVM, like
// brun. Errors print as "FAIL: ..." and exit with status 0 unless
// --fail-on-error is given, as clvm_tools does.
package main

import (
	"os"

	"github.com/synthlike/go-clsp/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout))
}
