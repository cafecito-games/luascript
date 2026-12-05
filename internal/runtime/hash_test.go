package runtime

import (
	"math"
	"math/bits"
	"testing"
)

// The hash table relies on: if a.Equals(b) then a.Hash() == b.Hash().
func TestValueHashConsistentWithEquals(t *testing.T) {
	tbl := NewTable()
	values := []Value{
		NilValue,
		IntValue(0), IntValue(1), IntValue(-1), IntValue(1 << 40), IntValue(math.MinInt64),
		FloatValue(0), FloatValue(math.Copysign(0, -1)), FloatValue(1.5), FloatValue(-1.5), FloatValue(math.Inf(1)),
		BoolValue(true), BoolValue(false),
		StringValue(""), StringValue("a"), StringValue("abcdefg"),
		StringValue("a slightly longer string used as a key"),
		TableValue(tbl),
	}
	for _, a := range values {
		for _, b := range values {
			if a.Equals(b) && a.Hash() != b.Hash() {
				t.Errorf("Equals(%v, %v) but hashes differ: %#x != %#x", a, b, a.Hash(), b.Hash())
			}
		}
	}
	// Re-constructing an equal value must give the same hash.
	for _, mk := range []func() Value{
		func() Value { return IntValue(1234567) },
		func() Value { return FloatValue(3.14159) },
		func() Value { return StringValue("short") },
		func() Value { return StringValue("a long string constant used as a table key") },
	} {
		if h1, h2 := mk().Hash(), mk().Hash(); h1 != h2 {
			t.Errorf("hash not stable for %v: %#x != %#x", mk(), h1, h2)
		}
	}
}

// The seed must actually influence the result, so that seeding it later (for
// hash-flooding protection) has an effect.
func TestHashScalarSeeded(t *testing.T) {
	for _, x := range []uint64{0, 1, 0xdeadbeef, 1 << 40} {
		if hashScalar(x, 0) == hashScalar(x, 1) {
			t.Errorf("hashScalar(%#x, 0) == hashScalar(%#x, 1)", x, x)
		}
	}
}

// hashScalar should have decent avalanche behaviour: flipping a single input
// bit should change roughly half the output bits on average. The output is a
// uintptr, so half is 32 bits on 64-bit platforms and 16 on 32-bit ones.
func TestHashScalarAvalanche(t *testing.T) {
	const samples = 4096
	var total, count int
	for i := range samples {
		x := uint64(i) * 0x9e3779b97f4a7c15
		h := uint64(hashScalar(x, 0))
		for b := range 64 {
			h2 := uint64(hashScalar(x^(1<<b), 0))
			total += bits.OnesCount64(h ^ h2)
			count++
		}
	}
	avg := float64(total) / float64(count)
	half := float64(bits.UintSize) / 2
	if avg < half*7/8 || avg > half*9/8 {
		t.Errorf("poor avalanche: average %.2f changed bits (want ~%.0f)", avg, half)
	}
}

// Low bits (the ones actually used for bucketing) should be well distributed
// for the kinds of keys Lua programs use most: small consecutive integers.
func TestHashScalarBucketing(t *testing.T) {
	const n = 1 << 16
	const buckets = 1 << 8
	var counts [buckets]int
	for i := range n {
		counts[hashScalar(uint64(i), 0)&(buckets-1)]++
	}
	const expected = n / buckets
	for b, c := range counts {
		if c < expected/2 || c > expected*3/2 {
			t.Errorf("bucket %d got %d keys, expected ~%d", b, c, expected)
		}
	}
}

func TestClosureTableKeyHashEqualsContract(t *testing.T) {
	r := New(nil)
	codeBlock := &Code{id: r.nextID(), RegCount: 1, UpvalueCount: 1, UpNames: []string{"x"}}
	sharedBox := newCellWithID(r.nextID(), IntValue(42))
	otherBox := newCellWithID(r.nextID(), IntValue(42))

	f1 := NewClosure(r, codeBlock)
	f1.AddUpvalue(sharedBox)
	f2 := NewClosure(r, codeBlock)
	f2.AddUpvalue(sharedBox)
	f3 := NewClosure(r, codeBlock)
	f3.AddUpvalue(otherBox)

	if !f1.Equals(f2) {
		t.Fatal("expected f1.Equals(f2) to be true")
	}
	if FunctionValue(f1).Hash() != FunctionValue(f2).Hash() {
		t.Fatalf("equal closures hashed differently: %#x != %#x", FunctionValue(f1).Hash(), FunctionValue(f2).Hash())
	}
	if f1.Equals(f3) {
		t.Fatal("expected f1.Equals(f3) to be false for distinct upvalue cells")
	}

	// Verify table lookup in a large (> smallHashTableSize) hash table.
	tbl := NewTable()
	for i := range 32 {
		tbl.Set(IntValue(int64(100+i)), IntValue(int64(i)))
	}
	tbl.Set(FunctionValue(f1), StringValue("found"))
	if got := tbl.Get(FunctionValue(f2)); got != StringValue("found") {
		t.Fatalf("tbl[f2] = %v, want \"found\"", got)
	}
	if got := tbl.Get(FunctionValue(f3)); !got.IsNil() {
		t.Fatalf("tbl[f3] = %v, want nil", got)
	}

	// Nil closure comparison and hashing must not panic.
	if !FunctionValue((*Closure)(nil)).Equals(FunctionValue((*Closure)(nil))) {
		t.Fatal("nil closure should equal nil closure")
	}
	if FunctionValue((*Closure)(nil)).Equals(FunctionValue(f1)) {
		t.Fatal("nil closure should not equal non-nil closure")
	}
	_ = FunctionValue((*Closure)(nil)).Hash()
}

func TestZeroScalarHashesDistinctAndAllocFree(t *testing.T) {
	zeros := []Value{
		NilValue,
		IntValue(0),
		FloatValue(0),
		BoolValue(false),
		StringValue(""),
	}
	seen := make(map[uintptr]Value, len(zeros))
	for _, val := range zeros {
		h := val.Hash()
		if prev, dup := seen[h]; dup {
			t.Errorf("zero values %v and %v collided on hash %#x", prev, val, h)
		}
		seen[h] = val
	}
	if FloatValue(0).Hash() != FloatValue(math.Copysign(0, -1)).Hash() {
		t.Fatal("+0.0 and -0.0 must have identical hashes")
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = IntValue(0).Hash()
		_ = FloatValue(0).Hash()
		_ = FloatValue(math.Copysign(0, -1)).Hash()
		_ = BoolValue(false).Hash()
		_ = StringValue("").Hash()
	})
	if allocs != 0 {
		t.Errorf("zero scalar hashing allocated %.2f times per run, want 0", allocs)
	}
}

func TestSetEnvGoFuncAssignsDistinctDeterministicIDs(t *testing.T) {
	r := New(nil)
	env := r.GlobalEnv()
	fn1 := r.SetEnvGoFunc(env, "alpha", func(_ *Thread, c *GoCont) (Cont, error) { return c.Next(), nil }, 0, false)
	fn2 := r.SetEnvGoFunc(env, "beta", func(_ *Thread, c *GoCont) (Cont, error) { return c.Next(), nil }, 0, false)
	if fn1.id == 0 || fn2.id == 0 || fn1.id == fn2.id {
		t.Fatalf("expected distinct non-zero IDs, got %d and %d", fn1.id, fn2.id)
	}
	if FunctionValue(fn1).Hash() == FunctionValue(fn2).Hash() {
		t.Fatalf("expected distinct hashes for distinct GoFunctions")
	}
}

func TestClosureHashIndependentOfObjectIDOffsetAtLoad(t *testing.T) {
	const src = `
		local key = function() return 1 end
		local t = {a=nil,b=nil,c=nil,d=nil,e=nil,f=nil,g=nil,h=nil,first=2}
		t[key] = 1
		return key, t
	`
	loadAndRun := func(idOffset uint64) (uintptr, Value) {
		r := New(nil)
		r.ResetObjectIDs(idOffset)
		chunk, err := r.CompileAndLoadLuaChunk("chunk", []byte(src), TableValue(r.GlobalEnv()))
		if err != nil {
			t.Fatal(err)
		}
		term := NewTerminationWith(nil, 2, false)
		if err := Call(r.MainThread(), FunctionValue(chunk), nil, term); err != nil {
			t.Fatal(err)
		}
		key := term.Get(0)
		tbl := term.Get(1).AsTable()
		_, firstVal, ok := tbl.Next(NilValue)
		if !ok {
			t.Fatal("Next(nil) failed")
		}
		return key.Hash(), firstVal
	}

	h1, v1 := loadAndRun(1 << 20)
	h2, v2 := loadAndRun((1 << 20) + 17)
	if h1 != h2 {
		t.Fatalf("closure hash depended on load-time object ID counter: %#x != %#x", h1, h2)
	}
	if v1 != v2 {
		t.Fatalf("table iteration order depended on load-time object ID counter: %v != %v", v1, v2)
	}

	// Closures capturing _ENV and chunks with different diagnostic source labels
	// must also hash identically across load-time ID offsets and source renames.
	const envCaptureSrc = `return function() return foo end`
	hashWith := func(source string, loadOffset uint64) uintptr {
		r := New(nil)
		r.ResetObjectIDs(loadOffset)
		chunk, err := r.CompileAndLoadLuaChunk(source, []byte(envCaptureSrc), TableValue(r.GlobalEnv()))
		if err != nil {
			t.Fatal(err)
		}
		r.ResetObjectIDs(2 << 20)
		term := NewTerminationWith(nil, 1, false)
		if err := Call(r.MainThread(), FunctionValue(chunk), nil, term); err != nil {
			t.Fatal(err)
		}
		return term.Get(0).Hash()
	}
	if hA, hB := hashWith("a.lua", 1<<20), hashWith("b.lua", (1<<20)+17); hA != hB {
		t.Fatalf("_ENV-capturing closure hash depended on load ID offset or source label: %#x != %#x", hA, hB)
	}
}
