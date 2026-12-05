package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Module-style Chialisp (import, export, module constants) is tested by
// compiling module programs with run, in a copy of two trees:
//
//   - testdata/chialisp/module: chialisp's own module fixtures, unchanged
//     (see testdata/chialisp/SOURCE.md);
//   - testdata/modules: cases written for go-clsp (see its README.md),
//     which take upstream's std library from the first tree.
//
// run writes a .hex file beside the source for each export, so each case
// records run's output and every file it wrote. testdata/modules_expected.jsonl
// holds what the pinned clvm_tools_rs did (testdata/UPSTREAM.md).

const (
	modulesExpected = "testdata/modules_expected.jsonl"
	upstreamModules = "chialisp/module"
	localModules    = "modules"
)

// moduleTrees are copied, under these names, for every case.
var moduleTrees = []string{upstreamModules, localModules}

// moduleSkips are sources left out of the recorded cases, with the reason.
var moduleSkips = map[string]string{
	localModules + "/import_cycle.clsp":                       "clvm_tools_rs overflows its stack",
	upstreamModules + "/test-stable-constant-carrier-1.clsp":  "clvm_tools_rs overflows its stack; no upstream test uses it",
	upstreamModules + "/programs/test-stable-constant-1.clsp": "clvm_tools_rs overflows its stack; no upstream test uses it",
}

type moduleCase struct {
	Dir   string            `json:"dir"`
	Args  []string          `json:"args"`
	Out   string            `json:"out"`
	Files map[string]string `json:"files"`
}

// moduleCaseArgs lists every case as a directory under the copied trees
// and the run arguments to use there.
func moduleCaseArgs(t *testing.T) []moduleCase {
	var cases []moduleCase
	add := func(dir string, args ...string) {
		cases = append(cases,
			moduleCase{Dir: dir, Args: args},
			moduleCase{Dir: dir, Args: append([]string{"-O"}, args...)})
	}
	for _, pattern := range []string{"*.clsp", "programs/*.clsp"} {
		m, err := filepath.Glob(filepath.Join("testdata", upstreamModules, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range m {
			rel := filepath.ToSlash(strings.TrimPrefix(f, filepath.Join("testdata", upstreamModules)+string(filepath.Separator)))
			if _, ok := moduleSkips[upstreamModules+"/"+rel]; ok {
				continue
			}
			add(upstreamModules, "-i", ".", rel)
		}
	}
	m, err := filepath.Glob(filepath.Join("testdata", localModules, "*.clsp"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range m {
		name := filepath.Base(f)
		if _, ok := moduleSkips[localModules+"/"+name]; ok {
			continue
		}
		add(localModules, "-i", ".", "-i", "../"+upstreamModules, name)
	}
	// source on the command line: clvm_tools_rs names the output after
	// *command*
	add(localModules, "-i", ".", "-i", "../"+upstreamModules,
		"(include *standard-cl-23*) (import lib.math exposing double) (export (X) (double X))")
	if len(cases) < 100 {
		t.Fatalf("found only %d module cases", len(cases))
	}
	return cases
}

// copyModuleTrees copies the module trees into a new directory and
// returns it.
func copyModuleTrees(t *testing.T) string {
	root := t.TempDir()
	for _, tree := range moduleTrees {
		dst := filepath.Join(root, filepath.FromSlash(tree))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(dst, os.DirFS(filepath.Join("testdata", filepath.FromSlash(tree)))); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// writtenFiles returns the files under root that are not in the module
// trees, or differ from them, by slash-separated path from root. It leaves
// out main.sym, the symbol table run writes for every compilation.
func writtenFiles(t *testing.T, root string) map[string]string {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if path.Base(rel) == "main.sym" {
			return nil
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if orig, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(rel))); err == nil && bytes.Equal(orig, got) {
			return nil
		}
		files[rel] = string(got)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// runModuleCase runs c with run in fresh copies of the module trees and
// fills in its output and written files.
func runModuleCase(t *testing.T, c moduleCase, run func(args []string) string) moduleCase {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := copyModuleTrees(t)
	func() {
		if err := os.Chdir(filepath.Join(root, filepath.FromSlash(c.Dir))); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Chdir(wd); err != nil {
				panic(err)
			}
		}()
		c.Out = run(c.Args)
	}()
	c.Files = writtenFiles(t, root)
	return c
}

func readModulesExpected(t *testing.T) []moduleCase {
	f, err := os.Open(modulesExpected)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cases []moduleCase
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var c moduleCase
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

// compareModuleCase reports how got differs from want.
func compareModuleCase(t *testing.T, who string, got, want moduleCase) {
	if got.Out != want.Out {
		t.Errorf("%s: run %q in %s\n  got:  %s\n  want: %s", who, want.Args, want.Dir, got.Out, want.Out)
	}
	if !maps.Equal(got.Files, want.Files) {
		t.Errorf("%s: run %q in %s wrote\n  got:  %q\n  want: %q", who, want.Args, want.Dir, got.Files, want.Files)
	}
}

// checkModuleCaseList fails if the recorded cases are not the ones
// moduleCaseArgs makes.
func checkModuleCaseList(t *testing.T, want []moduleCase) {
	cases := moduleCaseArgs(t)
	if len(want) != len(cases) {
		t.Fatalf("%s has %d cases and the module trees make %d: regenerate it (see TestDifferentialModules)",
			modulesExpected, len(want), len(cases))
	}
	for i, c := range cases {
		if c.Dir != want[i].Dir || !slices.Equal(c.Args, want[i].Args) {
			t.Fatalf("case %d is %q in %s in %s but %q in %s from the module trees: regenerate it",
				i, want[i].Args, want[i].Dir, modulesExpected, c.Args, c.Dir)
		}
	}
}

// TestModulesExpected compiles the module cases and compares the output
// and written files with what clvm_tools_rs did. -O doesn't change how a
// module compiles, so -short leaves out the cases with -O.
func TestModulesExpected(t *testing.T) {
	want := readModulesExpected(t)
	checkModuleCaseList(t, want)
	for _, c := range want {
		if testing.Short() && slices.Contains(c.Args, "-O") {
			continue
		}
		compareModuleCase(t, "go-clsp", runModuleCase(t, c, runModernCLI), c)
	}
}

// TestDifferentialModules compiles the module cases with clvm_tools_rs's
// run and compares them with the recorded output and files. Set
// CLVM_TOOLS_RS_RUN to the run binary to enable it; with UPDATE_EXPECTED=1
// it rewrites testdata/modules_expected.jsonl, which it does only with the
// pinned version.
func TestDifferentialModules(t *testing.T) {
	bin := os.Getenv("CLVM_TOOLS_RS_RUN")
	if bin == "" {
		t.Skip("set CLVM_TOOLS_RS_RUN to clvm_tools_rs's run binary")
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	update := os.Getenv("UPDATE_EXPECTED") == "1"
	v, err := exec.Command(bin, "--version").Output()
	version := strings.TrimSpace(string(v))
	if update && (err != nil || version != pinnedUpstreamVersion) {
		t.Fatalf("%s is version %q (%v); %s records version %s (see testdata/UPSTREAM.md)",
			bin, version, err, modulesExpected, pinnedUpstreamVersion)
	}
	rs := func(args []string) string {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q: %v\n%s", bin, args, err, out)
		}
		return string(out)
	}
	var got []moduleCase
	for _, c := range moduleCaseArgs(t) {
		got = append(got, runModuleCase(t, c, rs))
	}
	if update {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		for _, c := range got {
			if err := enc.Encode(c); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(modulesExpected, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("recorded %d module cases", len(got))
		return
	}
	want := readModulesExpected(t)
	checkModuleCaseList(t, want)
	for i, c := range got {
		compareModuleCase(t, "clvm_tools_rs", c, want[i])
	}
}

// TestModuleImportCycle checks that two libraries that import each other
// give an error. clvm_tools_rs overflows its stack.
func TestModuleImportCycle(t *testing.T) {
	c := moduleCase{Dir: localModules, Args: []string{"-i", ".", "-i", "../" + upstreamModules, "import_cycle.clsp"}}
	got := runModuleCase(t, c, runModernCLI)
	want := "./lib/cyc_b.clinc(1):1-./lib/cyc_b.clinc(1):8: import cycle: module lib.cyc_a imports itself"
	if got.Out != want || len(got.Files) != 0 {
		t.Errorf("got %q, wrote %q; want %q", got.Out, got.Files, want)
	}
}
