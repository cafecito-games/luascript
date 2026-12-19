//go:build !noquotas

package runtime

import (
	"io"
	"testing"
	"unsafe"
)

func TestNewTableChargesHeader(t *testing.T) {
	r := New(io.Discard)
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Memory: 1 << 20}})
	defer r.PopContext()
	r.NewTable()
	if got := r.UsedResources().Memory; got != TableHeaderSize {
		t.Fatalf("charged %d bytes, want %d", got, TableHeaderSize)
	}
}

func TestNewTableChecksLimitFirst(t *testing.T) {
	r := New(io.Discard)
	var tbl *Table
	def := RuntimeContextDef{HardLimits: RuntimeResources{Memory: TableHeaderSize - 1}}
	_, err := r.MainThread().CallContext(def, func() error {
		tbl = r.NewTable()
		return nil
	})
	if err == nil {
		t.Fatal("context was not killed")
	}
	if tbl != nil {
		t.Fatal("table created although the limit was exceeded")
	}
}

func TestNewVarargTableChargesHeaderAndN(t *testing.T) {
	values := []Value{IntValue(1), IntValue(2), IntValue(3)}
	// The slice is borrowed from the varargs, so the new allocations are the
	// table, its array part and the storage for n.
	want := TableHeaderSize + uint64(unsafe.Sizeof(array{})) + NewTableFromSlice(values).Set(varargN, IntValue(3))
	r := New(io.Discard)
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Memory: 1 << 20}})
	defer r.PopContext()
	r.newVarargTable(values)
	if got := r.UsedResources().Memory; got != want {
		t.Fatalf("charged %d bytes, want %d", got, want)
	}
}

func TestNewTableWithCapacityChecksLimitBeforeAllocating(t *testing.T) {
	r := New(io.Discard)
	var tbl *Table
	def := RuntimeContextDef{HardLimits: RuntimeResources{Memory: 1024}}
	_, err := r.MainThread().CallContext(def, func() error {
		// Huge capacity that would OOM if allocated before checking quota.
		tbl = r.NewTableWithCapacity(1<<28, 1<<28)
		return nil
	})
	if err == nil {
		t.Fatal("expected memory limit termination")
	}
	if tbl != nil {
		t.Fatal("table created despite exceeding memory limit")
	}
}

func TestVarargTableTrimsTrailingNilsAndAssignsID(t *testing.T) {
	r := New(io.Discard)
	tbl := r.newVarargTable([]Value{IntValue(1), NilValue})
	if tbl.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", tbl.Len())
	}
	if n := tbl.Get(varargN); n != IntValue(2) {
		t.Fatalf("t.n = %v, want 2", n)
	}
	if tbl.id == 0 {
		t.Fatal("expected non-zero deterministic object ID for vararg table")
	}
	str, _ := TableValue(tbl).ToString()
	if str == "table: 0x0" {
		t.Fatalf("vararg table formatted as %q", str)
	}
}

func TestInitStringFieldMatchesSetTable(t *testing.T) {
	for _, size := range []int{0, 1, 2, 4, 7, 8, 9, 16, 33} {
		r := New(io.Discard)
		build := func(set func(*Table, Value, Value)) (*Table, RuntimeResources) {
			r.ResetRoot(RuntimeResources{Cpu: 10000, Memory: 1 << 20}, 0)
			tbl := r.NewTableWithCapacity(0, size)
			for i := range size {
				set(tbl, StringValue("skip"+string(rune('A'+i))), NilValue)
				set(tbl, StringValue("long key "+string(rune('A'+i))), IntValue(int64(i)))
			}
			set(tbl, StringValue("tail"), NilValue)
			return tbl, r.UsedResources()
		}
		want, cost := build(r.SetTable)
		got, usage := build(r.InitStringField)
		if cost != usage || !got.IsDirty() {
			t.Fatalf("size %d: got %+v, want %+v, dirty %v", size, usage, cost, got.IsDirty())
		}
		key := NilValue
		for i := 0; i <= size; i++ {
			k, v, ok := got.Next(key)
			wk, wv, wok := want.Next(key)
			if ok != wok || !k.Equals(wk) || !v.Equals(wv) || k.IsNil() != (i == size) {
				t.Fatalf("size %d: different entry at %d", size, i)
			}
			key = k
		}
	}
}
