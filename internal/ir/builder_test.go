package ir

import (
	"slices"
	"testing"
)

// Closing a scope clears the cells of its captured locals in register order,
// so the same source always compiles to the same code.
func TestPopContextOrder(t *testing.T) {
	names := []Name{"a", "b", "c", "d", "e", "f", "g", "h"}
	for range 20 {
		c := NewCodeBuilder("test", NewConstantPool())
		c.PushContext()
		for _, name := range names {
			c.DeclareLocal(name, c.GetFreeRegister())
			c.context.getRegister(name, regHasUpvalue) // captured by a closure
		}
		start := len(c.code)
		c.PopContext()
		var cleared []Register
		for _, instr := range c.code[start:] {
			if in, ok := instr.(ClearReg); ok {
				cleared = append(cleared, in.Dst)
			}
		}
		if len(cleared) != len(names) || !slices.IsSorted(cleared) {
			t.Fatalf("cleared %v, want all %d registers in order", cleared, len(names))
		}
	}
}

func TestEmitJumpPreservesJumpLine(t *testing.T) {
	c := NewCodeBuilder("test", NewConstantPool())
	c.DeclareGotoLabel("done", 10)
	if !c.EmitJump("done", 42) {
		t.Fatal("expected EmitJump to find label")
	}
	if len(c.lines) != 1 || c.lines[0] != 42 {
		t.Fatalf("got jump line %v, want [42]", c.lines)
	}
}

func TestGlobalShadowsOuterLocalAcrossNestedFunctions(t *testing.T) {
	outer := NewCodeBuilder("outer", NewConstantPool())
	outerReg := outer.GetFreeRegister()
	outer.DeclareLocal("x", outerReg)

	inner := outer.NewChild("inner")
	inner.DeclareGlobal("x", MutableGlobal)
	if _, ok := inner.GetRegister("x"); ok {
		t.Fatal("expected global x in inner function to shadow outer local x")
	}
	if outer.IsCellReg(outerReg) {
		t.Fatal("outer local x must not be marked as captured cell when shadowed by global")
	}

	grandchild := inner.NewChild("grandchild")
	if _, ok := grandchild.GetRegister("x"); ok {
		t.Fatal("expected global x in inner function to shadow outer local x for nested closures")
	}
	if outer.IsCellReg(outerReg) {
		t.Fatal("outer local x must not be captured through grandchild when shadowed by inner global")
	}
}

func TestOuterExplicitGlobalPrecedesInnerFunctionWildcard(t *testing.T) {
	outer := NewCodeBuilder("outer", NewConstantPool())
	outer.DeclareGlobal("X", MutableGlobal)

	inner := outer.NewChild("inner")
	inner.SetGlobalWildcard(ConstGlobal)

	if got := inner.GetGlobalDeclType("X"); got != MutableGlobal {
		t.Fatalf("GetGlobalDeclType(X) = %v, want MutableGlobal", got)
	}
	if got := inner.GetGlobalDeclType("Y"); got != ConstGlobal {
		t.Fatalf("GetGlobalDeclType(Y) = %v, want ConstGlobal", got)
	}
}

func TestManySequentialLocalScopes(t *testing.T) {
	c := NewCodeBuilder("many", NewConstantPool())
	c.DeclareGlobal("G", MutableGlobal)
	const depth = 2000
	regs := make([]Register, depth)
	for i := range depth {
		c.PushContext()
		reg := c.GetFreeRegister()
		regs[i] = reg
		c.DeclareLocal("x", reg)
		if i%100 == 0 {
			c.PushCloseAction(reg)
		}
		got, ok := c.GetRegister("x")
		if !ok || got != reg {
			t.Fatalf("depth %d: got (%v, %v), want (%v, true)", i, got, ok, reg)
		}
	}
	if got := c.GetGlobalDeclType("G"); got != MutableGlobal {
		t.Fatalf("GetGlobalDeclType(G) = %v, want MutableGlobal", got)
	}
	for i := depth - 1; i >= 0; i-- {
		got, ok := c.GetRegister("x")
		if !ok || got != regs[i] {
			t.Fatalf("unwind %d: got (%v, %v), want (%v, true)", i, got, ok, regs[i])
		}
		c.PopContext()
	}
	if _, ok := c.GetRegister("x"); ok {
		t.Fatal("expected x to be unbound after popping all scopes")
	}
}

func TestEmitJumpClearsCapturedLocalsAcrossScopes(t *testing.T) {
	c := NewCodeBuilder("jump", NewConstantPool())
	c.DeclareGotoLabel("target", 1)

	c.PushContext()
	outerCaptured := c.GetFreeRegister()
	c.DeclareLocal("a", outerCaptured)
	c.context.getRegister("a", regHasUpvalue)

	c.PushContext()
	uncaptured := c.GetFreeRegister()
	c.DeclareLocal("b", uncaptured)

	c.PushContext()
	innerCaptured := c.GetFreeRegister()
	c.DeclareLocal("c", innerCaptured)
	c.context.getRegister("c", regHasUpvalue)

	start := len(c.code)
	if !c.EmitJump("target", 10) {
		t.Fatal("expected EmitJump to succeed")
	}
	var cleared []Register
	for _, instr := range c.code[start:] {
		if cl, ok := instr.(ClearReg); ok {
			cleared = append(cleared, cl.Dst)
		}
	}
	want := []Register{outerCaptured, innerCaptured}
	if !slices.Equal(cleared, want) {
		t.Fatalf("cleared = %v, want %v", cleared, want)
	}
}
