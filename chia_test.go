package clsp

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clvm "github.com/synthlike/go-clvm"
)

// TestChiaPuzzles compiles the Chialisp puzzles (classic and modern) of a
// chia-blockchain checkout and compares each with its published
// .clsp.hex. Set CHIA_BLOCKCHAIN to the checkout to run it.
func TestChiaPuzzles(t *testing.T) {
	root := os.Getenv("CHIA_BLOCKCHAIN")
	if root == "" {
		t.Skip("set CHIA_BLOCKCHAIN to a chia-blockchain checkout")
	}
	include := []string{
		filepath.Join(root, "chia/wallet/puzzles"),
		filepath.Join(root, "chia/wallet/cat_wallet/puzzles"),
	}
	var hexFiles []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".clsp.hex") {
			hexFiles = append(hexFiles, p)
		}
		return nil
	})
	compiled, modernCount := 0, 0
	for _, hexFile := range hexFiles {
		src := strings.TrimSuffix(hexFile, ".hex")
		text, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		want, err := os.ReadFile(hexFile)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, src)
		a := clvm.NewAllocator()
		prog, err := Assemble(a, string(text))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		c := NewCompiler(append([]string{filepath.Dir(src)}, include...)...)
		c.SourceFile = src
		c.Optimize = true // chia builds its modern puzzles with -O
		out, err := c.Compile(a, string(text))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		b, err := clvm.NodeToBytes(a, out)
		if err != nil {
			t.Fatal(err)
		}
		if got := hex.EncodeToString(b); got != strings.Join(strings.Fields(string(want)), "") {
			t.Errorf("%s: compiled to %.60s..., not the published hex", rel, got)
		}
		if Dialect(a, prog) != "" {
			modernCount++
		} else {
			compiled++
		}
	}
	if compiled == 0 {
		t.Fatal("no classic puzzles found")
	}
	t.Logf("compiled %d classic and %d modern puzzles", compiled, modernCount)
}
