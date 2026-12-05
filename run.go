package clsp

import (
	"bytes"

	clvm "github.com/synthlike/go-clvm"
)

// DefaultMaxCost is the run tool's default cost limit.
const DefaultMaxCost = 11_000_000_000

// Stage selects what Run does with its program: Stage0 runs it as CLVM;
// Stage2 compiles it as classic Chialisp first.
type Stage int

const (
	Stage0 Stage = 0
	Stage2 Stage = 2
)

func (c *Compiler) runScript(a *clvm.Allocator, stage Stage) (clvm.NodePtr, error) {
	if stage == Stage0 {
		return Assemble(a, "(a 2 3)")
	}
	return Assemble(a, "(a (opt (com 2)) 3)")
}

// costOffset is the adjustment clvm_tools_rs makes so that reported costs
// match its historical test expectations: 53 minus the cost of the run
// script on an empty program.
func (c *Compiler) costOffset(a *clvm.Allocator, script clvm.NodePtr) int64 {
	b := &builder{a: a}
	env := b.list(clvm.Nil)
	if b.err != nil {
		return 53
	}
	r, err := c.runWith(a, script, env, 0, clvm.NoUnknownOps|clvm.EnableKeccakOpsOutsideGuard)
	if err != nil {
		return 53
	}
	return 53 - int64(r.Cost)
}

// Run does what clvm_tools_rs's run (stage 2) or brun (stage 0) does:
// it evaluates program on env, compiling it first at stage 2. A classic
// (mod ...) program run this way evaluates to its compiled form.
//
// maxCost is the cost limit as the run tool counts it (the tool's default
// is DefaultMaxCost); 0 or less is unlimited, where clvm_tools_rs's -m 0
// fails at once. The returned cost includes the run
// tool's cost offset, as its -c output does.
func (c *Compiler) Run(a *clvm.Allocator, program, env clvm.NodePtr, stage Stage, maxCost int64) (int64, clvm.NodePtr, error) {
	script, err := c.runScript(a, stage)
	if err != nil {
		return 0, clvm.Nil, err
	}
	offset := c.costOffset(a, script)
	var limit int64 // unlimited
	if maxCost > 0 {
		// clvm_tools_rs clamps at 0, which RunProgram reads as unlimited
		limit = max(maxCost-offset, 0)
	}
	input, err := a.NewPair(program, env)
	if err != nil {
		return 0, clvm.Nil, err
	}
	r, err := c.runWith(a, script, input, clvm.Cost(limit), runFlags(c.version()))
	if err != nil {
		return 0, clvm.Nil, err
	}
	cost := int64(r.Cost)
	if cost > 0 {
		cost += offset
	}
	return cost, r.Node, nil
}

// Compile compiles a classic Chialisp program given as source text, such
// as (mod (X) (+ X 1)), returning the CLVM program.
func (c *Compiler) Compile(a *clvm.Allocator, source string) (clvm.NodePtr, error) {
	prog, err := Assemble(a, source)
	if err != nil {
		return clvm.Nil, err
	}
	_, r, err := c.Run(a, prog, clvm.Nil, Stage2, 0)
	return r, err
}

// IsModernDialect reports whether a program asks for the modern compiler
// with an (include *standard-cl-NN*) form anywhere in it, which this
// package does not implement.
func IsModernDialect(a *clvm.Allocator, program clvm.NodePtr) bool {
	items, ok := properList(a, program)
	if !ok {
		return false
	}
	if len(items) == 2 && atomIsString(a, items[0], "include") && !isPair(a, items[1]) {
		name := a.Atom(items[1])
		if bytes.HasPrefix(name, []byte("*standard-cl-")) && bytes.HasSuffix(name, []byte("*")) {
			return true
		}
	}
	for _, item := range items {
		if IsModernDialect(a, item) {
			return true
		}
	}
	return false
}
