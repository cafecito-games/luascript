package runtime

import (
	"io"
	"runtime"
	"testing"
)

// TestTableSetChargesWhatItAllocates checks that the memory Table.Set
// reports tracks what Go actually allocates as a table grows, for both the
// array part and the hash part.
func TestTableSetChargesWhatItAllocates(t *testing.T) {
	cases := []struct {
		name string
		key  func(i int) Value
	}{
		{"array", func(i int) Value { return IntValue(int64(i)) }},
		{"hash", func(i int) Value { return IntValue(int64(2*i + 1)) }},
	}
	for _, c := range cases {
		for _, n := range []int{1000, 100000} {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			tbl := NewTable()
			charged := TableHeaderSize
			for i := 1; i <= n; i++ {
				charged += tbl.Set(c.key(i), BoolValue(true))
			}
			runtime.ReadMemStats(&after)
			runtime.KeepAlive(tbl)
			actual := after.TotalAlloc - before.TotalAlloc
			ratio := float64(charged) / float64(actual)
			t.Logf("%s n=%d: charged %d, allocated %d (%.2f)", c.name, n, charged, actual, ratio)
			if ratio < 0.75 || ratio > 1.25 {
				t.Errorf("%s n=%d: charged %d bytes for %d allocated (ratio %.2f, want 0.75..1.25)", c.name, n, charged, actual, ratio)
			}
		}
	}
}

// TestTableSetChargesNothingWithoutGrowing checks that storing into a table
// that has room, or overwriting a key, is not charged.
func TestTableSetChargesNothingWithoutGrowing(t *testing.T) {
	tbl := NewTable()
	for i := int64(1); i <= 64; i++ {
		tbl.Set(IntValue(i), IntValue(i))
	}
	for i := int64(1); i <= 64; i++ {
		if n := tbl.Set(IntValue(i), IntValue(-i)); n != 0 {
			t.Fatalf("overwriting key %d charged %d bytes", i, n)
		}
	}
	if n := tbl.Set(StringValue("k"), NilValue); n != 0 {
		t.Fatalf("removing a key charged %d bytes", n)
	}
}

func TestSmallTableAllocsPerRun(t *testing.T) {
	idKey := StringValue("id")
	hpKey := StringValue("hp")
	var sink *Table

	emptyAllocations := testing.AllocsPerRun(100, func() {
		sink = NewTable()
	})
	if emptyAllocations > 1 {
		t.Fatalf("NewTable() allocated %.1f times per run, want <= 1", emptyAllocations)
	}

	recordAllocations := testing.AllocsPerRun(100, func() {
		table := NewTableWithCapacity(0, 2)
		table.Set(idKey, IntValue(1))
		table.Set(hpKey, IntValue(100))
		sink = table
	})
	if recordAllocations > 2 {
		t.Fatalf("small two-field table allocated %.1f times per run, want <= 2", recordAllocations)
	}
	runtime.KeepAlive(sink)

	instance := New(io.Discard)
	chunk, err := instance.CompileAndLoadLuaChunk("small_tables", []byte(`
		return function(count)
			local sum = 0
			for i = 1, count do
				local entry = {id = i, hp = i * 2}
				sum = sum + entry.id + entry.hp
			end
			return sum
		end
	`), TableValue(instance.GlobalEnv()))
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	buildTables, err := Call1(instance.MainThread(), FunctionValue(chunk))
	if err != nil {
		t.Fatalf("load chunk failed: %v", err)
	}

	const tableCount = 1000
	var lastResult Value
	luaAllocations := testing.AllocsPerRun(10, func() {
		var callErr error
		lastResult, callErr = Call1(instance.MainThread(), buildTables, IntValue(tableCount))
		if callErr != nil {
			t.Fatalf("call failed: %v", callErr)
		}
	})
	if got := lastResult.AsInt(); got != 3*tableCount*(tableCount+1)/2 {
		t.Fatalf("sum = %d, want %d", got, 3*tableCount*(tableCount+1)/2)
	}
	const maxLuaAllocations = 2*tableCount + 20
	if luaAllocations > maxLuaAllocations {
		t.Fatalf("constructing %d two-field tables in Lua allocated %.1f times, want <= %d", tableCount, luaAllocations, maxLuaAllocations)
	}
	t.Logf("allocs: empty=%.1f, record=%.1f, lua_%d_tables=%.1f (%.2f/table)",
		emptyAllocations, recordAllocations, tableCount, luaAllocations, luaAllocations/tableCount)
}
