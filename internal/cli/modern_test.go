package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The modern compiler is tested on the programs in
// testdata/modern_programs.txt, each compiled in every modern dialect, with
// and without -O. testdata/modern_expected.jsonl holds what clvm_tools_rs's
// run prints for each: TestModernExpected checks this package against it,
// and TestDifferentialModern checks clvm_tools_rs itself and can rewrite
// the file. The programs run in testdata/modern_include, which holds the
// files they include and embed. testdata/UPSTREAM.md names the pinned
// upstream version and how to build it.

const (
	// pinnedUpstreamVersion is what the pinned chialisp run prints for
	// --version
	pinnedUpstreamVersion = "0.7.0"

	modernPrograms = "testdata/modern_programs.txt"
	modernExpected = "testdata/modern_expected.jsonl"
	modernInclude  = "testdata/modern_include"
)

var modernDialects = []string{"*standard-cl-21*", "*strict-cl-21*", "*standard-cl-22*", "*standard-cl-23*",
	"*standard-cl-23.1*", "*standard-cl-24*", "*standard-cl-25*", "*standard-cl-nc25*", "*standard-cl-26*"}

type modernCase struct {
	Args []string `json:"args"`
	Out  string   `json:"out"`
}

// modernCases is the run argument lists for the programs file.
func modernCases(t *testing.T) [][]string {
	text, err := os.ReadFile(modernPrograms)
	if err != nil {
		t.Fatal(err)
	}
	var cases [][]string
	for _, line := range strings.Split(string(text), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		for _, d := range modernDialects {
			prog := strings.Replace(line, "DIALECT", d, 1)
			cases = append(cases, []string{"-i", ".", prog}, []string{"-i", ".", "-O", prog})
		}
	}
	return cases
}

func readModernExpected(t *testing.T) []modernCase {
	f, err := os.Open(modernExpected)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cases []modernCase
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var c modernCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return cases
}

func runModernCLI(args []string) string {
	var out bytes.Buffer
	Run(args, &out)
	return out.String()
}

// TestModernExpected compiles the modern programs and compares the output
// with what clvm_tools_rs printed for them. -short checks a fifth of them.
func TestModernExpected(t *testing.T) {
	want := readModernExpected(t)
	cases := modernCases(t)
	if len(want) != len(cases) {
		t.Fatalf("%s has %d cases and %s makes %d: regenerate it (see TestDifferentialModern)",
			modernExpected, len(want), modernPrograms, len(cases))
	}
	for i, c := range cases {
		if !slices.Equal(c, want[i].Args) {
			t.Fatalf("case %d is %q in %s but %q in %s: regenerate it", i, want[i].Args, modernExpected, c, modernPrograms)
		}
	}
	t.Chdir(modernInclude)
	for i, c := range want {
		if testing.Short() && i%5 != 0 {
			continue
		}
		if got := runModernCLI(c.Args); got != c.Out {
			t.Errorf("run %q\n  got:  %s\n  want: %s", c.Args, got, c.Out)
		}
	}
}

// TestDifferentialModern compiles the modern programs with clvm_tools_rs's
// run and with this package, which must print the same. Set
// CLVM_TOOLS_RS_RUN to the run binary to enable it; with UPDATE_EXPECTED=1
// it also rewrites testdata/modern_expected.jsonl from clvm_tools_rs's
// output.
func TestDifferentialModern(t *testing.T) {
	bin := os.Getenv("CLVM_TOOLS_RS_RUN")
	if bin == "" {
		t.Skip("set CLVM_TOOLS_RS_RUN to clvm_tools_rs's run binary")
	}
	update := os.Getenv("UPDATE_EXPECTED") == "1"
	v, err := exec.Command(bin, "--version").Output()
	version := strings.TrimSpace(string(v))
	switch {
	case err != nil && update:
		t.Fatalf("%s --version: %v", bin, err)
	case version != pinnedUpstreamVersion && update:
		t.Fatalf("%s is version %q; modern_expected.jsonl records version %s (see testdata/UPSTREAM.md)",
			bin, version, pinnedUpstreamVersion)
	case version != pinnedUpstreamVersion:
		t.Logf("%s is version %q, not the pinned %s", bin, version, pinnedUpstreamVersion)
	}
	cases := modernCases(t)
	expectedPath, err := filepath.Abs(modernExpected)
	if err != nil {
		t.Fatal(err)
	}
	// clvm_tools_rs writes main.sym, so run in a copy of the include
	// directory
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(modernInclude)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	var expected bytes.Buffer
	enc := json.NewEncoder(&expected)
	enc.SetEscapeHTML(false)
	for _, args := range cases {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v", bin, err)
		}
		if got := runModernCLI(args); got != string(out) {
			t.Errorf("run %q\n  go: %s\n  rs: %s", args, got, out)
		}
		if err := enc.Encode(modernCase{Args: args, Out: string(out)}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d compilations", len(cases))
	if update {
		if err := os.WriteFile(expectedPath, expected.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunOptions(t *testing.T) {
	prog := "(mod (X) (include *standard-cl-23*) (+ X 1))"
	if got := runModernCLI([]string{"-d", prog}); got != "ff10ff02ffff010180\n" {
		t.Errorf("run -d modern = %q, want %q", got, "ff10ff02ffff010180\n")
	}
	if got := runModernCLI([]string{"--quiet", prog}); got != "" {
		t.Errorf("run --quiet modern = %q, want empty", got)
	}
	if got := runModernCLI([]string{"-s", "1", "(+ 1 2)"}); !strings.Contains(got, "FAIL: unsupported stage: 1") {
		t.Errorf("run -s 1 = %q, want unsupported stage error", got)
	}
}
