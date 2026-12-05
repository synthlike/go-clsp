package clsp

import (
	"math/big"

	clvm "github.com/synthlike/go-clvm"
)

// Paths number the nodes of a tree from the root (1); a path's bits, read
// from the least significant, say left (0) or right (1), and the highest set
// bit ends the path. So 2 is first, 3 is rest and 5 is the first of the rest.

var (
	bigOne = big.NewInt(1)
	bigTwo = big.NewInt(2)
)

// nodePath is a 1-based tree path.
type nodePath struct{ index *big.Int }

var (
	topPath   = nodePath{big.NewInt(1)}
	leftPath  = nodePath{big.NewInt(2)}
	rightPath = nodePath{big.NewInt(3)}
)

// newNodePath makes a path from an index. As in clvm_tools_rs, a negative
// index is replaced by its two's complement bytes read back as unsigned
// with classicUnsigned.
func newNodePath(index *big.Int) nodePath {
	if index.Sign() < 0 {
		return nodePath{classicUnsigned(clvm.NumberToBytes(index))}
	}
	return nodePath{index}
}

// classicUnsigned reads b as an unsigned number the way clvm_tools_rs's
// bigint_from_bytes and int_from_bytes do: the leading len(b)%4 bytes
// big-endian, then each 4-byte group little-endian (the groups themselves
// in big-endian order). So 80000000 reads as 128, not 2^31.
func classicUnsigned(b []byte) *big.Int {
	r := new(big.Int)
	remain := len(b) % 4
	for _, x := range b[:remain] {
		r.Lsh(r, 8)
		r.Or(r, big.NewInt(int64(x)))
	}
	for i := remain; i < len(b); i += 4 {
		group := uint32(b[i]) | uint32(b[i+1])<<8 | uint32(b[i+2])<<16 | uint32(b[i+3])<<24
		r.Lsh(r, 32)
		r.Or(r, new(big.Int).SetUint64(uint64(group)))
	}
	return r
}

// composePaths returns the path that follows p0 and then p1.
func composePaths(p0, p1 *big.Int) *big.Int {
	n := 0
	if p0.Cmp(bigOne) > 0 {
		n = p0.BitLen() - 1
	}
	mask := new(big.Int).Sub(new(big.Int).Lsh(bigOne, uint(n)), bigOne)
	r := new(big.Int).Lsh(p1, uint(n))
	return r.Or(r, new(big.Int).And(p0, mask))
}

func (p nodePath) add(other nodePath) nodePath {
	return newNodePath(composePaths(p.index, other.index))
}

func (p nodePath) first() nodePath {
	return nodePath{new(big.Int).Lsh(p.index, 1)}
}

func (p nodePath) rest() nodePath {
	r := new(big.Int).Lsh(p.index, 1)
	return nodePath{r.Or(r, bigOne)}
}

// bytes returns the path as an unsigned big-endian atom (0 is empty).
func (p nodePath) bytes() []byte {
	return p.index.Bytes()
}

// numberFromAtom reads an atom as a signed integer.
func numberFromAtom(b []byte) *big.Int {
	return clvm.NumberFromBytes(b)
}
