package clsp

import (
	"math/big"
	"testing"
)

func TestComposePaths(t *testing.T) {
	cases := []struct{ p0, p1, want int64 }{
		{9, 10, 81}, // right, left, left then left, right, left
		{1, 5, 5},
		{2, 2, 4},
		{3, 2, 5},
		{2, 3, 6},
		{0, 2, 2},
	}
	for _, c := range cases {
		got := composePaths(big.NewInt(c.p0), big.NewInt(c.p1))
		if got.Int64() != c.want {
			t.Errorf("composePaths(%d, %d) = %s, want %d", c.p0, c.p1, got, c.want)
		}
	}
}

func TestNodePath(t *testing.T) {
	if b := topPath.first().rest().bytes(); len(b) != 1 || b[0] != 5 {
		t.Errorf("1.first.rest = %x, want 05", b)
	}
	// a negative index is reinterpreted as its two's complement bytes
	if b := newNodePath(big.NewInt(-1)).bytes(); len(b) != 1 || b[0] != 0xff {
		t.Errorf("path(-1) = %x, want ff", b)
	}
	if b := newNodePath(new(big.Int)).bytes(); len(b) != 0 {
		t.Errorf("path(0) = %x, want empty", b)
	}
	if b := newNodePath(big.NewInt(128)).bytes(); len(b) != 1 || b[0] != 0x80 {
		t.Errorf("path(128) = %x, want 80", b)
	}
}

func TestClassicUnsigned(t *testing.T) {
	cases := []struct {
		b    []byte
		want int64
	}{
		{[]byte{}, 0},
		{[]byte{0x80}, 128},
		{[]byte{0x01, 0x02, 0x03}, 0x010203},
		{[]byte{0x80, 0, 0, 0}, 128}, // a 4-byte group reads little-endian
		{[]byte{0x01, 0x02, 0x03, 0x04}, 0x04030201},
		{[]byte{0xff, 0x01, 0x02, 0x03, 0x04}, 0xff04030201},
	}
	for _, c := range cases {
		if got := classicUnsigned(c.b); got.Int64() != c.want {
			t.Errorf("classicUnsigned(%x) = %x, want %x", c.b, got, c.want)
		}
	}
	// so the path of a negative 4-byte atom is its bytes reversed
	if b := newNodePath(big.NewInt(-1 << 31)).bytes(); len(b) != 1 || b[0] != 0x80 {
		t.Errorf("path(-2^31) = %x, want 80", b)
	}
}
