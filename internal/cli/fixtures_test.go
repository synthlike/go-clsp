package cli

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestClvmToolsFixtures runs clvm_tools' command fixtures (see
// testdata/clvm_tools/SOURCE.md). Where clvm_tools_rs's output differs
// from the recorded Python output, testdata/clvm_tools_rs holds the
// clvm_tools_rs output, which is what this package follows.
func TestClvmToolsFixtures(t *testing.T) {
	root, err := filepath.Abs("testdata/clvm_tools")
	if err != nil {
		t.Fatal(err)
	}
	overrides, _ := filepath.Abs("testdata/clvm_tools_rs")
	var files []string
	for _, d := range []string{"stage_2", "cmd", "clvm_runtime", "opc", "opd"} {
		m, _ := filepath.Glob(filepath.Join(root, "tests", d, "*.txt"))
		files = append(files, m...)
	}
	if len(files) < 100 {
		t.Fatalf("found only %d fixtures", len(files))
	}
	t.Chdir(root)
	ran := 0
	for _, f := range files {
		rel, _ := filepath.Rel(filepath.Join(root, "tests"), f)
		cmd, want := readFixture(t, f)
		if b, err := os.ReadFile(filepath.Join(overrides, rel)); err == nil {
			want = string(b)
		}
		var got string
		skip := false
		for _, c := range strings.Split(cmd, ";") {
			args := shellSplit(c)
			if traced(args) {
				skip = true // tracing (-t, -v, -y) is not implemented
				break
			}
			got = runTool(args)
		}
		if skip {
			continue
		}
		ran++
		if strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
			t.Errorf("%s: %s\n got: %s\nwant: %s", rel, cmd, got, want)
		}
	}
	t.Logf("ran %d of %d fixtures", ran, len(files))
}

func readFixture(t *testing.T, path string) (cmd, expected string) {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var lines []string
	for {
		line, err := r.ReadString('\n')
		line = strings.TrimRight(line, " \t\r\n")
		if len(line) < 1 || line[0] != '#' {
			if strings.HasSuffix(line, `\`) {
				lines = append(lines, line[:len(line)-1])
				if err == nil {
					continue
				}
			} else {
				lines = append(lines, line)
			}
			break
		}
	}
	rest := new(bytes.Buffer)
	rest.ReadFrom(r)
	return strings.Join(lines, ""), rest.String()
}

func traced(args []string) bool {
	for _, a := range args {
		switch a {
		case "-t", "--table", "-v", "--verbose", "-y", "--symbol-table":
			return true
		}
	}
	return false
}

func runTool(args []string) string {
	var out bytes.Buffer
	switch args[0] {
	case "run":
		Run(args[1:], &out)
	case "brun":
		Run(append([]string{"-s", "0"}, args[1:]...), &out)
	case "opc":
		Opc(args[1:], &out, &out)
	case "opd":
		Opd(args[1:], &out, &out)
	default:
		return "unknown tool " + args[0]
	}
	return out.String()
}

// shellSplit splits a command line into words like a POSIX shell does for
// plain words and single and double quotes.
func shellSplit(s string) []string {
	var words []string
	var w strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			inWord = true
			for i++; i < len(s) && s[i] != '\''; i++ {
				w.WriteByte(s[i])
			}
		case c == '"':
			inWord = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				w.WriteByte(s[i])
			}
		case c == '\\' && i+1 < len(s):
			inWord = true
			i++
			w.WriteByte(s[i])
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, w.String())
				w.Reset()
				inWord = false
			}
		default:
			inWord = true
			w.WriteByte(c)
		}
	}
	if inWord {
		words = append(words, w.String())
	}
	return words
}
