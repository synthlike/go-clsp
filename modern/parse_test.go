package modern

import "testing"

func TestParseSexp(t *testing.T) {
	cases := []struct {
		in, out string
		flags   int
	}{
		{in: "(a b c)", out: "(a b c)"},
		{in: "(a . b)", out: "(a . b)"},
		{in: "(a b . c)", out: "(a b . c)"},
		{in: "(a . (b c))", out: "(a b c)"},
		{in: "(1 0 -0 007 -12)", out: "(1 () () 7 -12)"},
		{in: `("hi" 'it\'s')`, out: `("hi" "it\'s")`}, // escaped with the original quote
		{in: "0x0102", out: "0x0102"},
		{in: "0x102", out: "0x0102"},
		{in: "0x", out: `""`},
		{in: "0x6869", out: `"hi"`},
		{in: "0xzz12", out: "0x0000"},
		{in: "(#q #a #foo # )", out: "(1 2 foo #)"},
		{in: "#(a b c d)", out: "((a . b) c . d)"},
		{in: "#(a b c)", out: "(a b . c)"},
		{in: "(a ; comment\n b)", out: "(a b)"},
		{in: "(a)\n(b)", out: "(a)\n(b)"},
		{in: "(a) b", out: "b"}, // clvm_tools_rs keeps only a trailing word
		{in: "0b101", out: "0b101"},
		{in: "0b101", out: "0x05", flags: NewBitConstants},
		{in: "0o777", out: "0x01ff", flags: NewBitConstants},
		{in: "0X1F", out: "0x1f", flags: NewBitConstants},
		{in: "(a(b)c)", out: "c)"}, // "a(b" is one word
	}
	for _, c := range cases {
		forms, err := ParseSexp(StartOf("t"), []byte(c.in), c.flags)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		got := ""
		for i, f := range forms {
			if i > 0 {
				got += "\n"
			}
			got += f.String()
		}
		if got != c.out {
			t.Errorf("%q: got %q, want %q", c.in, got, c.out)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct{ in, err string }{
		{")", "t(1):1: Too many close parens"},
		{"(. a)", "t(1):2: Dot can't appear directly after begin paren"},
		{"(a . . c)", "t(1):6: Multiple dots in list notation are illegal"},
		{"(a . b . c)", "t(1):8: Illegal state during term list."},
		{"(a . b c)", "t(1):8: Illegal state during term list."},
		{"(a b", "t(1):1-t(1):5: Unterminated mid list"},
		{`"abc`, "t(1):1: unterminated quoted string"},
		{"#(a . b)", "t(1):5: Dot expressions disallowed in structured lists"},
		{"0q12", ""},
		{"0q12", "t(1):1-t(1):5: Constant value with wrong radix selection: 0q12"},
	}
	for i, c := range cases {
		flags := 0
		if i == len(cases)-1 {
			flags = NewBitConstants
		}
		_, err := ParseSexp(StartOf("t"), []byte(c.in), flags)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.err {
			t.Errorf("%q: got %q, want %q", c.in, got, c.err)
		}
	}
}
