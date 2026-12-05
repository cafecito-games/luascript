package runtime

import (
	"math/bits"
	"unsafe"
)

// Table implements a Lua table.
type Table struct {
	mixedTable

	id     uint64
	meta   *Table
	frozen bool
}

func (t *Table) objectID() uint64 {
	return t.id
}

// Freeze marks the table read-only so Lua scripts cannot mutate its entries or metatable.
func (t *Table) Freeze() {
	t.frozen = true
}

// IsFrozen reports whether the table is read-only.
func (t *Table) IsFrozen() bool {
	return t.frozen
}

// NewTable returns a new Table without memory accounting.
func NewTable() *Table {
	return &Table{}
}

// NewTable returns an empty table, charging its header to the current context.
func (r *Runtime) NewTable() *Table {
	r.RequireMem(TableHeaderSize)
	return &Table{id: r.nextID()}
}

// NewTableWithCapacity returns an empty table with preallocated array/hash capacity.
func (r *Runtime) NewTableWithCapacity(nvalues, nfields int) *Table {
	r.RequireMem(tableCapacityMem(nvalues, nfields))
	t := NewTableWithCapacity(nvalues, nfields)
	t.id = r.nextID()
	return t
}

func tableCapacityMem(nseq, nrec int) uint64 {
	mem := TableHeaderSize
	if nseq > 0 {
		arrMem := uint64(unsafe.Sizeof(array{}))
		valSize := uint64(unsafe.Sizeof(Value{}))
		n := uint64(nseq)
		if n > (^uint64(0)-arrMem)/valSize {
			return ^uint64(0)
		}
		add := arrMem + n*valSize
		if add > ^uint64(0)-mem {
			return ^uint64(0)
		}
		mem += add
	}
	if nrec > 0 {
		base := uint(bits.Len(uint(nrec - 1)))
		if base >= 64 {
			return ^uint64(0)
		}
		sz := uint64(1) << base
		slotSize := uint64(unsafe.Sizeof(hashTableSlot{}))
		if sz > ^uint64(0)/slotSize {
			return ^uint64(0)
		}
		add := sz * slotSize
		if add > ^uint64(0)-mem {
			return ^uint64(0)
		}
		mem += add
	}
	return mem
}

// NewTableFromSlice creates a table whose array part references the given slice.
func NewTableFromSlice(values []Value) *Table {
	return &Table{
		mixedTable: mixedTable{
			array: &array{
				values:   values,
				len:      uintptr(len(values)),
				external: true,
			},
		},
	}
}

// NewTableWithCapacity creates a table with preallocated capacity.
func NewTableWithCapacity(nseq, nrec int) *Table {
	return &Table{
		mixedTable: newMixedTableWithCapacity(nseq, nrec),
	}
}

// Metatable returns the table's metatable.
func (t *Table) Metatable() *Table {
	return t.meta
}

// SetMetatable sets the table's metatable.
func (t *Table) SetMetatable(m *Table) {
	t.meta = m
}

func (t *Table) metaField(r *Runtime, id metaID) Value {
	h := &t.hashTable
	if len(h.slots) == 0 || h.metaAbsent&(1<<id) != 0 {
		return NilValue
	}
	v, collided := h.findStringCheckCollision(r, metaNames[id])
	if v.IsNil() && !collided {
		h.metaAbsent |= 1 << id
	}
	return v
}

// Get returns t[k].
func (t *Table) Get(k Value) Value {
	return t.get(k)
}

func arraySlot(coll, k Value) *Value {
	tbl, ok := coll.TryTable()
	if !ok || tbl.array == nil {
		return nil
	}
	i, ok := k.TryInt()
	if !ok || uint64(i-1) >= uint64(len(tbl.values)) {
		return nil
	}
	return &tbl.values[i-1]
}

func (t *Table) getString(k Value) Value {
	return t.findString(k)
}

func (t *Table) getStringWithRuntime(r *Runtime, k Value) Value {
	return t.findStringWithRuntime(r, k)
}

func (t *Table) resetString(k, v Value) (wasSet bool) {
	return t.resetStringWithRuntime(nil, k, v)
}

func (t *Table) resetStringWithRuntime(r *Runtime, k, v Value) (wasSet bool) {
	if t.frozen {
		return false
	}
	if v.IsNil() {
		return t.removeWithRuntime(r, k)
	}
	return t.hashTable.resetStringWithRuntime(r, k, v)
}

func (t *Table) setInArrayRoom(r *Runtime, k, v Value) bool {
	if t.frozen || v.IsNil() || t.meta != nil && !t.meta.metaField(r, metaNewindex).IsNil() {
		return false
	}
	i, ok := ToIntNoString(k)
	return ok && t.setValue(i, v)
}

// Set implements t[k] = v without checking nil/NaN keys, returning allocated growth bytes.
func (t *Table) Set(k, v Value) uint64 {
	if v.IsNil() {
		t.remove(k)
		return 0
	}
	before := t.storage()
	t.insert(k, v)
	return t.mixedTable.storage().allocatedSince(before)
}

func (t *Table) setWithRuntime(r *Runtime, k, v Value) {
	if v.IsNil() {
		t.removeWithRuntime(r, k)
		return
	}
	t.insertWithRuntime(r, k, v)
}

// TableHeaderSize is the memory a new empty table takes.
const TableHeaderSize = uint64(unsafe.Sizeof(Table{}))

// Reset implements t[k] = v only if t[k] was already non-nil.
func (t *Table) Reset(k, v Value) (wasSet bool) {
	return t.resetWithRuntime(nil, k, v)
}

func (t *Table) resetWithRuntime(r *Runtime, k, v Value) (wasSet bool) {
	if t.frozen {
		return false
	}
	if v.IsNil() {
		return t.removeWithRuntime(r, k)
	}
	return t.mixedTable.resetWithRuntime(r, k, v)
}

// Len returns a length for t.
func (t *Table) Len() int64 {
	return t.len()
}

// Next returns the key-value pair that comes after k in table t.
func (t *Table) Next(k Value) (next Value, val Value, ok bool) {
	return t.next(k)
}

// TableGet returns t[k], charging CPU for hash collision probes.
func (r *Runtime) TableGet(t *Table, k Value) Value {
	if k.Type() == StringType {
		return t.getStringWithRuntime(r, k)
	}
	return t.getWithRuntime(r, k)
}

// TableNext returns the key-value pair that comes after k in table t, charging
// CPU as holes or tombstones are skipped during the scan.
func (r *Runtime) TableNext(t *Table, k Value) (next Value, val Value, ok bool) {
	return t.nextWithRuntime(r, k)
}
