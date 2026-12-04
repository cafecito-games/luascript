package runtime

import (
	"math"
	"testing"
)

func v(i any) Value {
	return AsValue(i)
}

func TestHashTable(t *testing.T) {
	var ht *hashTable
	if !ht.full() {
		t.Error("Expected nil hashTable to be full")
	}
	ht = ht.grow()
	if ht.full() {
		t.Error("Expected growed hashTable not to be full")
	}
	ht.set(v("hello"), v(123))
	if ht.find(v("hello")) != v(123) {
		t.Error("expected hello => 123")
	}
	if !ht.full() {
		t.Error("should be full")
	}
}

// TestMixedTableWithNonPowerOf2Capacity tests that tables created with
// non-power-of-2 capacity hints work correctly. The capacity should be
// rounded up to a power of 2 to ensure consistent behavior with the
// grow() logic which uses power-of-2 bucket classification.
func TestMixedTableWithNonPowerOf2Capacity(t *testing.T) {
	// Create table with non-power-of-2 capacity (e.g., 5)
	mt := newMixedTableWithCapacity(5, 0)

	// Insert some values
	for i := 1; i <= 5; i++ {
		mt.insert(v(i), v(i*10))
	}

	// Verify values
	for i := 1; i <= 5; i++ {
		if mt.get(v(i)) != v(i*10) {
			t.Errorf("Expected mt[%d] = %d, got %v", i, i*10, mt.get(v(i)))
		}
	}

	// Verify the array length was updated correctly
	if mt.getLen() != 5 {
		t.Errorf("Expected array len 5, got %d", mt.getLen())
	}

	// Now modify and iterate - this would panic before the fix
	mt.insert(v(6), v(60))
	mt.insert(v(7), v(70))

	if mt.getLen() != 7 {
		t.Errorf("Expected array len 7, got %d", mt.getLen())
	}

	// Iterate with next() to verify no panic
	// Note: next() returns (key, val, ok) where ok indicates whether the iteration
	// can continue. Iteration is done when key is NilValue.
	count := 0
	key := NilValue
	for {
		var val Value
		key, val, _ = mt.next(key)
		if key.IsNil() {
			break
		}
		if val.IsNil() {
			t.Errorf("Expected non-nil value during iteration, key=%v", key)
		}
		count++
		if count > 100 {
			t.Fatal("Iteration seems infinite")
		}
	}

	if count != 7 {
		t.Errorf("Expected 7 items, got %d", count)
	}
}

// TestMixedTableGrowWithCapacityHint tests that tables created with capacity
// hints can grow correctly when more elements are inserted than the hint.
func TestMixedTableGrowWithCapacityHint(t *testing.T) {
	// Create table with capacity hint 5 (rounds to 8)
	mt := newMixedTableWithCapacity(5, 0)

	// Fill up the array beyond the original hint to force grow
	for i := 1; i <= 10; i++ {
		mt.insert(v(i), v(i*10))
	}

	// Verify all values are correct
	for i := 1; i <= 10; i++ {
		got := mt.get(v(i))
		if got != v(i*10) {
			t.Errorf("After grow: mt[%d] = %v, want %d", i, got, i*10)
		}
	}

	// The array should have grown to accommodate all elements
	if mt.getLen() != 10 {
		t.Errorf("Expected array len 10, got %d", mt.getLen())
	}

	// Iterate to verify no issues after grow
	count := 0
	key := NilValue
	for {
		key, _, _ = mt.next(key)
		if key.IsNil() {
			break
		}
		count++
		if count > 100 {
			t.Fatal("Iteration seems infinite after grow")
		}
	}

	if count != 10 {
		t.Errorf("Expected 10 items after grow, got %d", count)
	}
}

// TestMixedTableSize15WithLargeKeys tests the specific bug scenario:
// table.create(15) with keys all > 15 (so they go to hashtable).
// When the hashtable fills and grow() is called, it would decide to grow
// the array from 15 to 16, but no items could be moved (all keys > 16).
// The fix ensures the hashtable grows in this case.
func TestMixedTableSize15WithLargeKeys(t *testing.T) {
	mt := newMixedTableWithCapacity(15, 0)

	// Insert many keys that are all > 15, so they go to the hashtable
	for i := 50; i <= 100; i++ {
		mt.insert(v(i), v(i*10))
	}

	// Verify all values are present
	for i := 50; i <= 100; i++ {
		got := mt.get(v(i))
		if got != v(i*10) {
			t.Errorf("mt[%d] = %v, want %d", i, got, i*10)
		}
	}

	// Iterate to verify no issues
	count := 0
	key := NilValue
	for {
		key, _, _ = mt.next(key)
		if key.IsNil() {
			break
		}
		count++
		if count > 200 {
			t.Fatal("Iteration seems infinite")
		}
	}

	if count != 51 {
		t.Errorf("Expected 51 items, got %d", count)
	}
}

// TestMixedTableArbitraryCapacity verifies that arbitrary capacity hints
// are supported (not rounded to power of 2). The grow() logic handles
// non-power-of-2 array sizes correctly.
func TestMixedTableArbitraryCapacity(t *testing.T) {
	testCases := []int{1, 2, 3, 5, 7, 9, 15, 100, 1000}

	for _, hint := range testCases {
		mt := newMixedTableWithCapacity(hint, 0)
		if int(mt.size()) != hint {
			t.Errorf("Capacity hint %d: expected array size %d, got %d",
				hint, hint, mt.size())
		}
	}
}

func TestMixedTable1To20(t *testing.T) {
	var mt = new(mixedTable)
	const n = 20
	for i := 1; i <= n; i++ {
		mt.insert(v(i), v(i+2))
	}
	for i := 1; i <= n; i++ {
		mti := mt.get(v(i))
		if mti != v(i+2) {
			t.Errorf("Expected mt[%d] to be %d, got %v", i, i+2, mti)
		}
	}
	asz := mt.size()
	if asz != 32 {
		t.Errorf("expected array size to be 32, got %d", asz)
	}
	alen := mt.getLen()
	if alen != 20 {
		t.Errorf("Expected array length to be 20, got %d", alen)
	}
	mtlen := mt.len()
	if mtlen != 20 {
		t.Errorf("Expected mt to have length 20, got %d", mtlen)
	}
}

func TestMixedTableRemove(t *testing.T) {
	mt := new(mixedTable)
	for i := 1; i <= 5; i++ {
		mt.insert(v(i), v(i))
	}
	mt.remove(v(5))
	mt.remove(v(4))
	alen := mt.getLen()
	if alen != 3 {
		t.Errorf("Expected array length to be 3, got %d", alen)
	}
	mtlen := mt.len()
	if mtlen != 3 {
		t.Errorf("Expected mt length to be 3, got %d", mtlen)
	}
}

// TestNonPowerOf2ArrayGrowth verifies that tables with non-power-of-2 array
// sizes don't unnecessarily grow when keys outside the array are added.
func TestNonPowerOf2ArrayGrowth(t *testing.T) {
	// Create table with array hint of 15 (not a power of 2)
	mt := newMixedTableWithCapacity(15, 0)

	// Verify initial array size is 15
	if mt.size() != 15 {
		t.Errorf("Expected initial array size 15, got %d", mt.size())
	}

	// Fill array with values 1-15
	for i := 1; i <= 15; i++ {
		mt.insert(v(i), v(i))
	}

	// Add a few keys that are way outside the array (sparse)
	// These should go to hashtable, not trigger array growth
	mt.insert(v(100), v(100))
	mt.insert(v(200), v(200))

	// Array should still be size 15 (no unnecessary growth)
	if mt.size() != 15 {
		t.Errorf("Array grew unnecessarily to %d, expected 15", mt.size())
	}

	// All values should be retrievable
	for i := 1; i <= 15; i++ {
		if mt.get(v(i)) != v(i) {
			t.Errorf("Lost value at index %d", i)
		}
	}
	if mt.get(v(100)) != v(100) {
		t.Error("Lost value at index 100")
	}
	if mt.get(v(200)) != v(200) {
		t.Error("Lost value at index 200")
	}
}

// TestNonPowerOf2ArrayDenseGrowth verifies that when enough dense keys are
// added to justify growth, the array grows appropriately.
func TestNonPowerOf2ArrayDenseGrowth(t *testing.T) {
	// Create table with array hint of 15
	mt := newMixedTableWithCapacity(15, 0)

	// Fill array
	for i := 1; i <= 15; i++ {
		mt.insert(v(i), v(i))
	}

	// Add dense keys 16-30 (enough to justify doubling)
	for i := 16; i <= 30; i++ {
		mt.insert(v(i), v(i))
	}

	// Array should have grown to accommodate dense keys
	// With relative bucketing, keys 16-30 are in bucket 1 for arrSize=15
	// After growth, array should be at least 30
	if mt.size() < 30 {
		t.Errorf("Array should have grown to at least 30, got %d", mt.size())
	}

	// All values should be retrievable
	for i := 1; i <= 30; i++ {
		if mt.get(v(i)) != v(i) {
			t.Errorf("Lost value at index %d", i)
		}
	}
}

// TestMixedTablePowerOfTwoKeys inserts the keys 2^i for i = 61 down to 0,
// like the reference suite's "attack on table length" test. Growing the table
// classifies every integer key; on 32-bit platforms keys above 2^31 used to
// produce a bucket index one past the end and panic.
func TestMixedTablePowerOfTwoKeys(t *testing.T) {
	mt := &mixedTable{}
	for i := 61; i >= 0; i-- {
		mt.insert(IntValue(1<<i), BoolValue(true))
	}
	for i := 0; i <= 61; i++ {
		if got := mt.get(IntValue(1 << i)); got != BoolValue(true) {
			t.Errorf("mt[2^%d] = %v, want true", i, got)
		}
	}
}

// Appending puts values in the array part, which doubles to take them.
func TestAppendFillsArrayPart(t *testing.T) {
	tbl := NewTable()
	for i := int64(1); i <= 1000; i++ {
		tbl.Set(IntValue(i), IntValue(i))
	}
	if sz := tbl.size(); sz != 1024 {
		t.Errorf("array part of %d values, want 1024", sz)
	}
	if tbl.hashTable != nil {
		t.Errorf("appending made a hash part of %d slots", len(tbl.slots))
	}
	if l := tbl.Len(); l != 1000 {
		t.Errorf("length %d, want 1000", l)
	}
}

// A queue is written at one end and emptied at the other: the array part
// must grow by what the table holds, not by where it is written.
func TestQueueDoesNotGrowArrayPart(t *testing.T) {
	tbl := NewTable()
	for i := int64(1); i <= 100000; i++ {
		tbl.Set(IntValue(i), IntValue(i))
		if i > 4 {
			tbl.Set(IntValue(i-4), NilValue)
		}
	}
	if sz := tbl.size(); sz > 64 {
		t.Errorf("array part of %d values for a queue of 4", sz)
	}
	for i := int64(99997); i <= 100000; i++ {
		if v := tbl.Get(IntValue(i)); v.AsInt() != i {
			t.Errorf("t[%d] = %v", i, v)
		}
	}
}

func TestMixedTableNextDeleteDuringIteration(t *testing.T) {
	tbl := NewTable()
	tbl.Set(IntValue(1), StringValue("a"))
	tbl.Set(IntValue(2), StringValue("b"))
	tbl.Set(IntValue(3), StringValue("c"))
	tbl.Set(StringValue("hashKey"), IntValue(99))

	seen := map[Value]Value{}
	k := NilValue
	for {
		var val Value
		var ok bool
		k, val, ok = tbl.Next(k)
		if !ok {
			t.Fatalf("Next failed during deletion iteration at key %v", k)
		}
		if k.IsNil() {
			break
		}
		seen[k] = val
		// Delete current element while iterating (including shrinking a.len on last array key).
		tbl.Set(k, NilValue)
	}
	if len(seen) != 4 {
		t.Fatalf("saw %d entries, want 4: %v", len(seen), seen)
	}
	if seen[StringValue("hashKey")] != IntValue(99) {
		t.Fatalf("hash entry missed after array deletion: %v", seen)
	}
}

func TestMixedTableNextNonPositiveFloatKeys(t *testing.T) {
	tbl := NewTable()
	tbl.Set(IntValue(0), StringValue("zero"))
	tbl.Set(IntValue(-1), StringValue("minusOne"))
	tbl.Set(StringValue("other"), IntValue(7))

	for _, key := range []Value{
		FloatValue(0.0),
		FloatValue(math.Copysign(0, -1)),
		FloatValue(-1.0),
	} {
		_, _, ok := tbl.Next(key)
		if !ok {
			t.Errorf("Next(%v) failed; expected normalized integer key lookup", key)
		}
	}
}

func TestHashTableChurnCompaction(t *testing.T) {
	tbl := NewTable()
	for i := int64(1); i <= 10000; i++ {
		key := StringValue("key_" + string(rune('a'+i%26)) + "_" + IntValue(i).StringForTest())
		tbl.Set(key, IntValue(i))
		tbl.Set(key, NilValue)
	}
	if tbl.hashTable != nil && len(tbl.slots) > 8 {
		t.Fatalf("hash table grew to %d slots under 1-key churn, expected compaction", len(tbl.slots))
	}
}

func TestHashTableUpdateExistingKeyDuringIterationDoesNotRehash(t *testing.T) {
	tbl := NewTableWithCapacity(0, 4)
	for _, k := range []string{"k1", "k2", "k3", "k4"} {
		tbl.Set(StringValue(k), IntValue(1))
	}
	for _, k := range []string{"k1", "k2", "k3", "k4"} {
		tbl.Set(StringValue(k), NilValue)
	}
	tbl.Set(StringValue("a"), IntValue(1))
	tbl.Set(StringValue("b"), IntValue(2))

	firstKey, _, ok := tbl.Next(NilValue)
	if !ok || firstKey.IsNil() {
		t.Fatalf("Next(nil) = (%v, _, %v)", firstKey, ok)
	}
	otherKey := StringValue("b")
	if firstKey == otherKey {
		otherKey = StringValue("a")
	}
	// Delete current key and update the other existing key via Set (rawset).
	tbl.Set(firstKey, NilValue)
	if alloc := tbl.Set(otherKey, IntValue(99)); alloc != 0 {
		t.Fatalf("updating existing key allocated %d bytes (triggered rehash)", alloc)
	}
	secondKey, secondVal, ok := tbl.Next(firstKey)
	if !ok || secondKey != otherKey || secondVal != IntValue(99) {
		t.Fatalf("Next(%v) = (%v, %v, %v), want (%v, 99, true)", firstKey, secondKey, secondVal, ok, otherKey)
	}

	// Updating an existing integer key at arraySize+1 in the hash part during
	// iteration must update in place rather than growing the array and skipping it.
	mixed := NewTableWithCapacity(2, 2)
	mixed.Set(IntValue(3), IntValue(3))
	mixed.Set(IntValue(4), IntValue(4))
	mixed.Set(IntValue(1), IntValue(1))
	mixed.Set(IntValue(4), IntValue(40))

	seen := map[int64]int64{}
	for k, val, ok := mixed.Next(NilValue); ok && !k.IsNil(); k, val, ok = mixed.Next(k) {
		seen[k.AsInt()] = val.AsInt()
		if k == IntValue(4) {
			if alloc := mixed.Set(IntValue(3), IntValue(30)); alloc != 0 {
				t.Fatalf("updating existing hash key 3 allocated %d bytes", alloc)
			}
		}
	}
	if len(seen) != 3 || seen[1] != 1 || seen[3] != 30 || seen[4] != 40 {
		t.Fatalf("traversal saw %v, want {1:1, 3:30, 4:40}", seen)
	}
}

func (v Value) StringForTest() string {
	s, _ := v.ToString()
	return s
}

func TestMixedTableLenBinarySearchHashPart(t *testing.T) {
	// Populate 10,000 sequential integer keys directly in the hash part.
	mt := &mixedTable{}
	for i := int64(1); i <= 10000; i++ {
		if mt.full() {
			mt.hashTable = mt.hashTable.grow()
		}
		mt.set(IntValue(i), IntValue(i))
	}
	if got := mt.len(); got != 10000 {
		t.Fatalf("mt.len() = %d, want 10000", got)
	}
	// Remove a middle key; len() must still return a valid Lua border.
	mt.removeKey(IntValue(5000))
	border := mt.len()
	if border > 0 && mt.get(IntValue(border)).IsNil() {
		t.Fatalf("invalid border %d: t[%d] is nil", border, border)
	}
	if !mt.get(IntValue(border + 1)).IsNil() {
		t.Fatalf("invalid border %d: t[%d] is non-nil", border, border+1)
	}
}

func TestArrayRemoveBoundedScanAndBorder(t *testing.T) {
	tbl := NewTableWithCapacity(10000, 0)
	tbl.Set(IntValue(1), IntValue(10))
	tbl.Set(IntValue(10000), IntValue(20))

	// Removing tail over a large nil hole must remain O(1) and preserve valid border semantics.
	for range 200 {
		tbl.Set(IntValue(10000), NilValue)
		border := tbl.Len()
		if border != 1 {
			t.Fatalf("after removing tail, Len() = %d, want 1", border)
		}
		if tbl.itemCount() != 1 {
			t.Fatalf("itemCount() = %d, want 1", tbl.itemCount())
		}
		tbl.Set(IntValue(10000), IntValue(20))
		if tbl.Len() != 10000 {
			t.Fatalf("after restoring tail, Len() = %d, want 10000", tbl.Len())
		}
	}
}

func TestTableNextChargesCPUAndIsDeterministicAcrossCalls(t *testing.T) {
	r := New(nil)
	tbl := r.NewTableWithCapacity(500, 0)
	r.SetTable(tbl, IntValue(500), StringValue("tail"))
	tbl.Freeze()

	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100000}})
	beforeFirst := r.UsedResources().Cpu
	k, val, ok := r.TableNext(tbl, NilValue)
	afterFirst := r.UsedResources().Cpu
	r.PopContext()
	if !ok || k != IntValue(500) || val != StringValue("tail") {
		t.Fatalf("first TableNext = (%v, %v, %v), want (500, tail, true)", k, val, ok)
	}
	if afterFirst-beforeFirst != 499 {
		t.Fatalf("expected 499 CPU units for 499 skipped holes, got %d", afterFirst-beforeFirst)
	}

	// Unmetered Table.Next read between contexts must not alter subsequent metered CPU usage.
	_, _, _ = tbl.Next(NilValue)

	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100000}})
	beforeSecond := r.UsedResources().Cpu
	k2, val2, ok2 := r.TableNext(tbl, NilValue)
	afterSecond := r.UsedResources().Cpu
	r.PopContext()
	if !ok2 || k2 != IntValue(500) || val2 != StringValue("tail") {
		t.Fatalf("second TableNext = (%v, %v, %v), want (500, tail, true)", k2, val2, ok2)
	}
	if afterSecond-beforeSecond != afterFirst-beforeFirst {
		t.Fatalf("CPU charge changed across calls: first=%d, second=%d", afterFirst-beforeFirst, afterSecond-beforeSecond)
	}
}

func TestNewTableFromSliceReflectsExternalUpdates(t *testing.T) {
	backing := []Value{IntValue(1), NilValue}
	tbl := NewTableFromSlice(backing)
	if tbl.Len() != 1 {
		t.Fatalf("initial Len() = %d, want 1", tbl.Len())
	}

	// Mutating the backing slice directly must remain visible to Get, Len, and Next.
	backing[1] = IntValue(2)
	if got := tbl.Get(IntValue(2)); got != IntValue(2) {
		t.Fatalf("Get(2) = %v, want 2", got)
	}
	if tbl.Len() != 2 {
		t.Fatalf("Len() after external update = %d, want 2", tbl.Len())
	}
	seen := map[int64]Value{}
	for k, val, ok := tbl.Next(NilValue); ok && !k.IsNil(); k, val, ok = tbl.Next(k) {
		seen[k.AsInt()] = val
	}
	if len(seen) != 2 || seen[1] != IntValue(1) || seen[2] != IntValue(2) {
		t.Fatalf("Next() saw %v, want {1:1, 2:2}", seen)
	}

	// Deleting key 2, restoring it through the backing slice, growing via key 3,
	// and deleting keys 1 and 3 must keep key 2 visible to Next().
	tbl.Set(IntValue(2), NilValue)
	backing[1] = IntValue(2)
	tbl.Set(IntValue(3), IntValue(3))
	tbl.Set(IntValue(1), NilValue)
	tbl.Set(IntValue(3), NilValue)
	k, val, ok := tbl.Next(NilValue)
	if !ok || k != IntValue(2) || val != IntValue(2) {
		t.Fatalf("after grow+deletes, Next(nil) = (%v, %v, %v), want (2, 2, true)", k, val, ok)
	}
}

func TestTableNextEnforcesCPULimitDuringScan(t *testing.T) {
	r := New(nil)
	tbl := r.NewTableWithCapacity(100000, 0)
	r.SetTable(tbl, IntValue(100000), IntValue(1))
	tbl.Freeze()

	_, err := r.MainThread().CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 2},
	}, func() error {
		r.TableNext(tbl, NilValue)
		return nil
	})
	if err == nil {
		t.Fatal("expected CPU limit termination during TableNext scan")
	}

	// An unmetered Table.Next read must not prevent a subsequent identical metered call from hitting the same CPU limit.
	_, _, _ = tbl.Next(NilValue)

	_, err2 := r.MainThread().CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 2},
	}, func() error {
		r.TableNext(tbl, NilValue)
		return nil
	})
	if err2 == nil {
		t.Fatal("expected identical CPU limit termination after intermediate Table.Next read")
	}
}
