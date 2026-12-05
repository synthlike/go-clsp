package clsp

import (
	"encoding/hex"
	"testing"

	clvm "github.com/synthlike/go-clvm"
)

func assembleHex(t *testing.T, src string) string {
	t.Helper()
	a := clvm.NewAllocator()
	n, err := Assemble(a, src)
	if err != nil {
		return "error: " + err.Error()
	}
	b, err := clvm.NodeToBytes(a, n)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// Expected values are clvm_tools_rs opc output. Note 'it''s' reads as two
// strings, and an odd-length hex token is padded before decoding, so the
// error position counts the padding digit.
func TestAssemble(t *testing.T) {
	cases := []struct{ src, want string }{
		{"(= 0x01009f 0x1009f)", "ff09ff8301009fff8301009f80"},
		{"(= x0 x10038k)", "ff09ff827830ff877831303033386b80"},
		{"(= x0 x)", "ff09ff827830ff0880"},
		{")", "29"},
		{"(foo bar)", "ff83666f6fff8362617280"},
		{"(-9999999999999999999999)", "ff8afde1e61f36454dc0000180"},
		{"", "80"},
		{"   ; only a comment", "80"},
		{"(q . 9)", "ff0109"},
		{"(#q . #a)", "ff0102"},
		{"(1_000 +5 -0 _1 5_)", "ff8203e8ff05ff80ff825f31ff0580"},
		{`("a\"b" 'it''s')`, "ff83612262ff826974ff7380"},
		{"(a .b)", "ff0262"},
		{"(coinid keccak256 secp256k1_verify)", "ff30ff3eff8413d61f0080"},
		{"(0x 0X1 0x1)", "ff823078ff01ff0180"},
		{"(equal x0 100", "error: missing )"},
		{"(a . b c)", "error: missing )"},
		{"(\"abc", "error: unterminated string starting at 1: \"abc"},
		{"(= x0 0x1abefg)", "error: Invalid character 'g' at position 5 in '1abefg'"},
	}
	for _, c := range cases {
		if got := assembleHex(t, c.src); got != c.want {
			t.Errorf("Assemble(%q) = %s, want %s", c.src, got, c.want)
		}
	}
}

// Expected values are clvm_tools_rs opd output: keywords apply only to the
// first element of a list, and 0x00ff prints as 255 because only redundant
// sign bytes force hex.
func TestDisassemble(t *testing.T) {
	cases := []struct{ hex, want string }{
		{"ff0109", "(q . 9)"},
		{"ff02ffff0102ff0180", "(a (q . 2) 1)"},
		{"ff01ff02ff0380", "(q 2 3)"},
		{"ff8413d61f00ff0180", "(0x13d61f00 1)"},
		{"ff30ff3eff3e80", "(coinid 62 62)"},
		{"ff83666f6fff83626172ff8200ff80", `("foo" "bar" 255)`},
		{"00", "0x00"},
		{"80", "()"},
		{"8200ff", "255"},
		{"ff01", "error"},
	}
	for _, c := range cases {
		a := clvm.NewAllocator()
		n, err := decodeHexProgram(a, c.hex)
		got := "error"
		if err == nil {
			got = Disassemble(a, n, OperatorsLatestVersion)
		}
		if got != c.want {
			t.Errorf("Disassemble(%s) = %s, want %s", c.hex, got, c.want)
		}
	}
}
