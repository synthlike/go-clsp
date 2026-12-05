// Package modern is the modern Chialisp compiler (the *standard-cl-NN*
// dialects), ported from clvm_tools_rs's compiler module.
package modern

import "fmt"

// Until is where a source range ends.
type Until struct {
	Line, Col int
}

// Srcloc is a source location: a file, a 1-based line and column, and
// optionally where the range ends.
type Srcloc struct {
	File      string
	Line, Col int
	Until     *Until
}

func (s Srcloc) String() string {
	if s.Until == nil {
		return fmt.Sprintf("%s(%d):%d", s.File, s.Line, s.Col)
	}
	return fmt.Sprintf("%s(%d):%d-%s(%d):%d", s.File, s.Line, s.Col, s.File, s.Until.Line, s.Until.Col)
}

// StartOf is the first position of a file.
func StartOf(file string) Srcloc { return Srcloc{File: file, Line: 1, Col: 1} }

// internalLoc is the location given to forms the compiler makes up.
func internalLoc() Srcloc { return StartOf("*sym*") }

// Ending is the location where s ends.
func (s Srcloc) Ending() Srcloc {
	if s.Until != nil {
		return Srcloc{File: s.File, Line: s.Until.Line, Col: s.Until.Col}
	}
	return s
}

func (s Srcloc) length() (int, bool) {
	if s.Until == nil {
		return 1, true
	}
	if s.Until.Line != s.Line {
		return 0, false
	}
	return s.Until.Col - s.Col, true
}

// Overlap reports whether two locations overlap.
func (s Srcloc) Overlap(o Srcloc) bool {
	if s.File != o.File {
		return false
	}
	if s.Line == o.Line && s.Col == o.Col {
		return true
	}
	switch {
	case s.Until == nil && o.Until == nil:
		return false
	case s.Until == nil:
		return o.Overlap(s)
	case o.Until == nil:
		if s.Line < o.Line && s.Until.Line > o.Line {
			return true
		}
		if n, ok := s.length(); ok {
			return s.Line == o.Line && s.Col <= o.Col && s.Col+n >= o.Col
		}
		return s.Line == o.Line && s.Col <= o.Col || s.Until.Line == o.Line && s.Until.Col >= o.Col
	}
	selfStart := Srcloc{File: s.File, Line: s.Line, Col: s.Col}
	selfUntil := Srcloc{File: s.File, Line: s.Until.Line, Col: s.Until.Col}
	otherStart := Srcloc{File: s.File, Line: o.Line, Col: o.Col}
	otherUntil := Srcloc{File: s.File, Line: o.Until.Line, Col: o.Until.Col}
	return o.Overlap(selfStart) || o.Overlap(selfUntil) || s.Overlap(otherStart) || s.Overlap(otherUntil)
}

// Ext extends s to cover o, if they are in the same file.
func (s Srcloc) Ext(o Srcloc) Srcloc {
	if o.File != s.File {
		return s
	}
	switch {
	case s.Line < o.Line:
		return addOnto(s, o)
	case s.Line == o.Line:
		switch {
		case s.Col < o.Col:
			return addOnto(s, o)
		case s.Col == o.Col:
			return s
		}
	}
	return addOnto(o, s)
}

func locationMax(a Srcloc) (int, int) {
	if a.Until == nil {
		return a.Line, a.Col + 1
	}
	return a.Until.Line, a.Until.Col
}

func addOnto(x, y Srcloc) Srcloc {
	l, c := locationMax(y)
	return Srcloc{File: x.File, Line: x.Line, Col: x.Col, Until: &Until{l, c}}
}

// Advance moves past the character ch (tabs go to the next multiple of 8,
// as clvm_tools_rs computes it).
func (s Srcloc) Advance(ch byte) Srcloc {
	switch ch {
	case '\n':
		s.Line++
		s.Col = 1
	case '\t':
		s.Col = (s.Col + 8) &^ 7
	default:
		s.Col++
	}
	return s
}
