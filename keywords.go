package clsp

// OperatorsLatestVersion is the newest operator set known to the compiler.
// Version 0 is the original set, 1 adds the BLS, coinid, modpow, % and secp
// operators, and 2 adds keccak256.
const OperatorsLatestVersion = 2

type keywordPair struct {
	atom    []byte
	name    string
	version int
}

// keywordPairs is clvm_tools_rs's operator keyword table.
var keywordPairs = []keywordPair{
	{[]byte{0x01}, "q", 0},
	{[]byte{0x02}, "a", 0},
	{[]byte{0x03}, "i", 0},
	{[]byte{0x04}, "c", 0},
	{[]byte{0x05}, "f", 0},
	{[]byte{0x06}, "r", 0},
	{[]byte{0x07}, "l", 0},
	{[]byte{0x08}, "x", 0},
	{[]byte{0x09}, "=", 0},
	{[]byte{0x0a}, ">s", 0},
	{[]byte{0x0b}, "sha256", 0},
	{[]byte{0x0c}, "substr", 0},
	{[]byte{0x0d}, "strlen", 0},
	{[]byte{0x0e}, "concat", 0},
	{[]byte{0x10}, "+", 0},
	{[]byte{0x11}, "-", 0},
	{[]byte{0x12}, "*", 0},
	{[]byte{0x13}, "/", 0},
	{[]byte{0x14}, "divmod", 0},
	{[]byte{0x15}, ">", 0},
	{[]byte{0x16}, "ash", 0},
	{[]byte{0x17}, "lsh", 0},
	{[]byte{0x18}, "logand", 0},
	{[]byte{0x19}, "logior", 0},
	{[]byte{0x1a}, "logxor", 0},
	{[]byte{0x1b}, "lognot", 0},
	{[]byte{0x1d}, "point_add", 0},
	{[]byte{0x1e}, "pubkey_for_exp", 0},
	{[]byte{0x20}, "not", 0},
	{[]byte{0x21}, "any", 0},
	{[]byte{0x22}, "all", 0},
	{[]byte{0x24}, "softfork", 0},
	{[]byte{0x30}, "coinid", 1},
	{[]byte{0x31}, "g1_subtract", 1},
	{[]byte{0x32}, "g1_multiply", 1},
	{[]byte{0x33}, "g1_negate", 1},
	{[]byte{0x34}, "g2_add", 1},
	{[]byte{0x35}, "g2_subtract", 1},
	{[]byte{0x36}, "g2_multiply", 1},
	{[]byte{0x37}, "g2_negate", 1},
	{[]byte{0x38}, "g1_map", 1},
	{[]byte{0x39}, "g2_map", 1},
	{[]byte{0x3a}, "bls_pairing_identity", 1},
	{[]byte{0x3b}, "bls_verify", 1},
	{[]byte{0x3c}, "modpow", 1},
	{[]byte{0x3d}, "%", 1},
	{[]byte{0x3e}, "keccak256", 2},
	{[]byte{0x13, 0xd6, 0x1f, 0x00}, "secp256k1_verify", 1},
	{[]byte{0x1c, 0x3a, 0x8f, 0x00}, "secp256r1_verify", 1},
}

var (
	keywordToAtom   [OperatorsLatestVersion + 1]map[string][]byte
	keywordFromAtom [OperatorsLatestVersion + 1]map[string]string
)

func init() {
	for v := range keywordToAtom {
		keywordToAtom[v] = map[string][]byte{}
		keywordFromAtom[v] = map[string]string{}
		for _, p := range keywordPairs {
			if p.version <= v {
				keywordToAtom[v][p.name] = p.atom
				keywordFromAtom[v][string(p.atom)] = p.name
			}
		}
	}
}

func clampVersion(v int) int {
	if v < 0 || v > OperatorsLatestVersion {
		return OperatorsLatestVersion
	}
	return v
}

// KeywordToAtom returns the opcode for an operator keyword in the given
// operator set version.
func KeywordToAtom(name string, version int) ([]byte, bool) {
	b, ok := keywordToAtom[clampVersion(version)][name]
	return b, ok
}

// KeywordFromAtom returns the keyword for an opcode in the given operator
// set version.
func KeywordFromAtom(atom []byte, version int) (string, bool) {
	s, ok := keywordFromAtom[clampVersion(version)][string(atom)]
	return s, ok
}
