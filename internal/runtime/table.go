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
	// dirty tracks whether the table's entries, metatable, or frozen state were
	// mutated since creation or last RestoreFromTemplate. Fits in trailing padding
	// so TableHeaderSize is unchanged.
	dirty bool
}

func (t *Table) objectID() uint64 {
	return t.id
}

// Freeze marks the table read-only so Lua scripts cannot mutate its entries or metatable.
func (t *Table) Freeze() {
	t.dirty = true
	t.frozen = true
}

// IsFrozen reports whether the table is read-only.
func (t *Table) IsFrozen() bool {
	return t.frozen
}

// IsDirty reports whether the table was mutated since creation or last RestoreFromTemplate.
func (t *Table) IsDirty() bool {
	return t != nil && t.dirty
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
	t.dirty = true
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
	t.dirty = true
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
	if ok && t.setValue(i, v) {
		t.dirty = true
		return true
	}
	return false
}

// Set implements t[k] = v without checking nil/NaN keys, returning allocated growth bytes.
func (t *Table) Set(k, v Value) uint64 {
	t.dirty = true
	if v.IsNil() {
		t.remove(k)
		return 0
	}
	before := t.storage()
	t.insert(k, v)
	return t.mixedTable.storage().allocatedSince(before)
}

func (t *Table) setWithRuntime(r *Runtime, k, v Value) {
	t.dirty = true
	if v.IsNil() {
		t.removeWithRuntime(r, k)
		return
	}
	t.insertWithRuntime(r, k, v)
}

// InitStringField adds a unique string key to a fresh preallocated table.
// Small tables use a linear scan with no collision charges. Skip that scan
// for known-new keys, keeping the normal insertion order and CPU charge.
// Larger tables must still account for every collision probe.
func (r *Runtime) InitStringField(t *Table, key, value Value) {
	if len(t.slots) > smallHashTableSize || t.full() {
		r.SetTable(t, key, value)
		return
	}
	r.RequireCPU(1)
	t.dirty = true
	if !value.IsNil() {
		t.insertNewWithRuntime(r, key, value)
	}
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
	t.dirty = true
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

// TableGetHinted returns t[k] for a string key k using hint as a slot cache,
// charging CPU for hash collision probes.
func (r *Runtime) TableGetHinted(t *Table, k Value, hint *uint16) Value {
	if t == nil || len(t.slots) == 0 {
		return NilValue
	}
	if hint != nil {
		return hintedString(r, &t.hashTable, k, hint)
	}
	return t.getStringWithRuntime(r, k)
}

// TableEntryCount returns the total number of non-nil entries in t in O(1).
func (t *Table) TableEntryCount() int {
	if t == nil {
		return 0
	}
	return int(t.live) + int(t.itemCount())
}

// TableLen returns Lua's #t sequence length, charging CPU for border search probes.
func (r *Runtime) TableLen(t *Table) int64 {
	if t == nil {
		return 0
	}
	return t.lenWithRuntime(r)
}

// TableNext returns the key-value pair that comes after k in table t, charging
// CPU as holes or tombstones are skipped during the scan.
func (r *Runtime) TableNext(t *Table, k Value) (next Value, val Value, ok bool) {
	return t.nextWithRuntime(r, k)
}

// TableTemplate holds a pre-hashed hash-only table snapshot and the slot index
// of an optional self-referencing key (such as "_G") so callers can initialize
// or restore a reusable Table without re-hashing entries.
type TableTemplate struct {
	table    *Table
	selfSlot int
}

// NewTableTemplate wraps a hash-only table (with array == nil) as an immutable
// template, locating selfKey's slot if non-nil and present.
func NewTableTemplate(table *Table, selfKey Value) TableTemplate {
	selfSlot := -1
	if table != nil && !selfKey.IsNil() && len(table.slots) > 0 {
		if it, idx := findSlotWithRuntime(nil, table.slots, (uintptr(1)<<table.base)-1, selfKey, anyKey); it != nil {
			selfSlot = int(idx)
		}
	}
	return TableTemplate{
		table:    table,
		selfSlot: selfSlot,
	}
}

// HashSlotCount returns the number of hash slots in the template.
func (template TableTemplate) HashSlotCount() int {
	if template.table == nil {
		return 0
	}
	return len(template.table.slots)
}

// HashSlotCapacity returns the power-of-2 hash slot count allocated by
// NewTableWithCapacity(0, recordCount).
func HashSlotCapacity(recordCount int) int {
	if recordCount <= 0 {
		return 0
	}
	return 1 << uint(bits.Len(uint(recordCount-1)))
}

// Clone allocates a fresh Table initialized from template with dirty=false and
// selfSlot pointing to the new table.
func (template TableTemplate) Clone() *Table {
	destination := &Table{}
	destination.RestoreFromTemplate(template)
	return destination
}

// RestoreFromTemplate resets t to match template, reusing t's hash slot slice when
// its length matches, clearing array/meta/frozen/dirty, and pointing selfSlot to t.
func (t *Table) RestoreFromTemplate(template TableTemplate) {
	source := template.table
	if len(t.slots) != len(source.slots) {
		t.slots = make([]hashTableSlot, len(source.slots))
	}
	copy(t.slots, source.slots)
	t.nextFree = source.nextFree
	t.live = source.live
	t.base = source.base
	t.metaAbsent = source.metaAbsent
	t.array = nil
	t.meta = nil
	t.frozen = false
	t.dirty = false
	if template.selfSlot >= 0 {
		t.slots[template.selfSlot].value = TableValue(t)
	}
}

// PrepareReusedFromTemplate prepares a reusable table for a fresh call: if t is
// nil it clones template; if t was mutated it restores from template; otherwise it
// resets metaAbsent and assigns a fresh deterministic object ID from r.
func (r *Runtime) PrepareReusedFromTemplate(t *Table, template TableTemplate) *Table {
	if t == nil {
		t = template.Clone()
	} else if t.dirty {
		t.RestoreFromTemplate(template)
	} else {
		t.metaAbsent = template.table.metaAbsent
	}
	t.id = r.nextID()
	return t
}
