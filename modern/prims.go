package modern

import "math/big"

// primNames are the operators the modern compiler knows by name, with
// their opcodes.
var primNames = []struct {
	name string
	op   int64
}{
	{"q", 1}, {"a", 2}, {"i", 3}, {"c", 4}, {"f", 5}, {"r", 6}, {"l", 7}, {"x", 8},
	{"=", 9}, {">s", 10}, {"sha256", 11}, {"substr", 12}, {"strlen", 13}, {"concat", 14},
	{"+", 16}, {"-", 17}, {"*", 18}, {"/", 19}, {"divmod", 20}, {">", 21}, {"ash", 22},
	{"lsh", 23}, {"logand", 24}, {"logior", 25}, {"logxor", 26}, {"lognot", 27},
	{"point_add", 29}, {"pubkey_for_exp", 30}, {"not", 32}, {"any", 33}, {"all", 34},
	{"softfork", 36}, {"coinid", 48}, {"g1_subtract", 49}, {"g1_multiply", 50},
	{"g1_negate", 51}, {"g2_add", 52}, {"g2_subtract", 53}, {"g2_multiply", 54},
	{"g2_negate", 55}, {"g1_map", 56}, {"g2_map", 57}, {"bls_pairing_identity", 58},
	{"bls_verify", 59}, {"modpow", 60}, {"%", 61}, {"keccak256", 62},
	{"secp256k1_verify", 0x13d61f00}, {"secp256r1_verify", 0x1c3a8f00},
}

var primIndex = func() map[string]int64 {
	m := make(map[string]int64, len(primNames))
	for _, p := range primNames {
		m[p.name] = p.op
	}
	return m
}()

func primLoc() Srcloc { return StartOf("*prims*") }

// primByName is the primitive's opcode as an integer located in *prims*.
func primByName(name string) (*SExp, bool) {
	op, ok := primIndex[name]
	if !ok {
		return nil, false
	}
	return NewInteger(primLoc(), big.NewInt(op)), true
}

func primquote(l Srcloc, a *SExp) *SExp { return NewCons(l, NewInt(l, 1), a) }

func primop2(l Srcloc, op int64, a, b *SExp) *SExp {
	return NewCons(l, NewInt(l, op), NewCons(l, a, NewCons(l, b, NewNil(l))))
}

func primcons(l Srcloc, a, b *SExp) *SExp   { return primop2(l, 4, a, b) }
func primapply(l Srcloc, a, b *SExp) *SExp  { return primop2(l, 2, a, b) }
func primexc(l Srcloc, a, b *SExp) *SExp    { return primop2(l, 8, a, b) }
func primop(l Srcloc, op, args *SExp) *SExp { return NewCons(l, op, args) }
