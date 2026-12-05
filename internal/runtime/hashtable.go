package runtime

import (
	"math"
	"math/bits"
	"unsafe"
)

// Number of bits in an uintptr.
const uintptrLen = 8 * unsafe.Sizeof(uintptr(0))

//
// Implementation for Lua table.  It is made of two parts, a hash table and an
// array, the latter containing only values with positive integer keys.
//
// The Value type needs to satisfy the interface {
//     Hash() uintptr
//     IsNil() bool
//     Equals(Value) bool
// }

type mixedTable struct {
	*hashTable
	*array
}

// tableStorage identifies the memory a mixedTable currently holds: its
// hash and array parts and their backing slices.  Comparing two snapshots
// tells what was allocated in between.
type tableStorage struct {
	hash   *hashTable
	slots  *hashTableSlot
	nSlots int
	arr    *array
	values *Value
	nVals  int
}

func (t *mixedTable) storage() (s tableStorage) {
	if s.hash = t.hashTable; s.hash != nil && len(s.hash.slots) > 0 {
		s.slots, s.nSlots = &s.hash.slots[0], len(s.hash.slots)
	}
	if s.arr = t.array; s.arr != nil && len(s.arr.values) > 0 {
		s.values, s.nVals = &s.arr.values[0], len(s.arr.values)
	}
	return
}

// allocatedSince returns the bytes allocated to go from storage before to
// storage s: new hash or array parts, and every new backing slice (growing
// copies the old slice into a new one, so the whole new slice is counted).
func (s tableStorage) allocatedSince(before tableStorage) (n uint64) {
	if s.hash != before.hash {
		n += uint64(unsafe.Sizeof(hashTable{}))
	}
	if s.slots != before.slots {
		n += uint64(s.nSlots) * uint64(unsafe.Sizeof(hashTableSlot{}))
	}
	if s.arr != before.arr {
		n += uint64(unsafe.Sizeof(array{}))
	}
	if s.values != before.values {
		n += uint64(s.nVals) * uint64(unsafe.Sizeof(Value{}))
	}
	return n
}

// newMixedTableWithCapacity creates a mixedTable with preallocated capacity.
// nseq: capacity hint for array part (sequence elements)
// nrec: capacity hint for hash part (record/key-value pairs)
func newMixedTableWithCapacity(nseq, nrec int) *mixedTable {
	var arr *array
	if nseq > 0 {
		// Array can have arbitrary size. The grow() logic handles non-power-of-2
		// sizes by checking if items can actually be moved from hashtable to array.
		arr = &array{
			values: make([]Value, nseq),
			len:    0, // Table is empty, just preallocated
		}
	}

	var hash *hashTable
	if nrec > 0 {
		// Hash table size must be power of 2
		base := uint8(bits.Len(uint(nrec - 1)))
		sz := 1 << base
		hash = &hashTable{
			slots:    make([]hashTableSlot, sz),
			nextFree: uintptr(sz - 1),
			base:     base,
		}
	}

	return &mixedTable{
		array:     arr,
		hashTable: hash,
	}
}

// Return v such that k => v, else return nil.
func (t *mixedTable) get(k Value) Value {
	return t.getWithRuntime(nil, k)
}

func (t *mixedTable) getWithRuntime(r *Runtime, k Value) Value {
	i, ok := ToIntNoString(k)
	if ok {
		if v, ok := t.array.get(i); ok {
			return v
		}
		k = IntValue(i)
	}
	return t.findWithRuntime(r, k)
}

// Set k => v.
func (t *mixedTable) insert(k, v Value) {
	t.insertWithRuntime(nil, k, v)
}

func (t *mixedTable) insertWithRuntime(r *Runtime, k, v Value) {
	i, ok := ToIntNoString(k)
	if ok {
		if t.setValue(i, v) {
			return
		}
		k = IntValue(i)
	}
	if t.hashTable != nil {
		if it, _ := findSlotWithRuntime(r, t.slots, (uintptr(1)<<t.base)-1, k, anyKey); it != nil {
			wasNil := it.value.IsNil()
			it.value = v
			if wasNil && !v.IsNil() {
				t.metaAbsent = 0
				t.live++
			} else if !wasNil && v.IsNil() {
				t.live--
			}
			return
		}
	}
	// Appending: the key is the one after the last that the array part has
	// room for.  The array part doubles to take it, rather than the value
	// going to the hash part to be moved to the array part when that fills
	// up.  That is only right for an array that is in use: when less than
	// half of it holds values (a queue, say, filled at one end and emptied
	// at the other) the key goes the ordinary way, which grows the array
	// part by what the table holds, not by where it is written.
	if sz := t.size(); ok && uint64(i) == uint64(sz)+1 && 2*t.itemCount() >= sz {
		t.growArrayAndCleanup(r, max(2*sz, minArraySize), false, NilValue, NilValue)
		t.setValue(i, v)
		return
	}
	if t.full() {
		t.growAndInsertWithRuntime(r, k, v, i, ok)
		return
	}
	t.insertNewWithRuntime(r, k, v)
}

// Set k => v only if there is already v1 such that k => v1.  Returns true if
// that is the case.
func (t *mixedTable) resetWithRuntime(r *Runtime, k, v Value) (wasSet bool) {
	i, ok := ToIntNoString(k)
	if ok {
		ok, wasSet = t.resetValue(i, v)
		if ok {
			return
		}
	}
	if ok {
		k = IntValue(i)
	}
	return t.hashTable.resetWithRuntime(r, k, v)
}

// Set k => nil, return true if there was v such that k => v.
func (t *mixedTable) remove(k Value) (wasSet bool) {
	return t.removeWithRuntime(nil, k)
}

func (t *mixedTable) removeWithRuntime(r *Runtime, k Value) (wasSet bool) {
	i, ok := ToIntNoString(k)
	if ok {
		if ok, wasSet = t.array.remove(i); ok {
			return
		}
		k = IntValue(i)
	}

	return t.removeKeyWithRuntime(r, k)
}

// Return the "length" of the table, which is a non-negative integer b such that
// either b == 0 and t[1] == nil, or b > 0, t[b] != nil, and t[b+1] == nil.
func (t *mixedTable) len() int64 {
	return t.lenWithRuntime(nil)
}

func (t *mixedTable) lenWithRuntime(r *Runtime) int64 {
	var l uintptr
	if a := t.array; a != nil && a.len > 0 {
		if a.values[a.len-1].IsNil() {
			// Array has trailing holes beyond the bounded remove scan: find a
			// valid Lua border in a.values[:a.len] via O(log N) binary search.
			lo, hi := uintptr(0), a.len
			for hi-lo > 1 {
				mid := lo + (hi-lo)/2
				if a.values[mid-1].IsNil() {
					hi = mid
				} else {
					lo = mid
				}
			}
			return int64(lo)
		}
		l = a.len
		if l < uintptr(len(a.values)) || t.hashTable == nil {
			return int64(l)
		}
	}
	if t.hashTable == nil || t.live == 0 {
		return int64(l)
	}
	// Fast check: if l+1 is absent in the hash part, l is a valid border.
	if uint64(l) >= math.MaxInt64 || t.hashTable.findWithRuntime(r, IntValue(int64(l+1))).IsNil() {
		return int64(l)
	}
	// Exponential search in the hash part to bracket a border in O(log N).
	// Invariant: t[i] != nil (with i >= l+1).
	i := uint64(l) + 1
	j := i
	for {
		if j >= math.MaxInt64/2 {
			j = math.MaxInt64
			if !t.hashTable.findWithRuntime(r, IntValue(int64(j))).IsNil() {
				return int64(j)
			}
			break
		}
		j *= 2
		if t.hashTable.findWithRuntime(r, IntValue(int64(j))).IsNil() {
			break
		}
		i = j
	}
	// Binary search in (i, j]: invariant t[i] != nil and t[j] == nil.
	for j-i > 1 {
		mid := i + (j-i)/2
		if t.hashTable.findWithRuntime(r, IntValue(int64(mid))).IsNil() {
			j = mid
		} else {
			i = mid
		}
	}
	return int64(i)
}

// Return the next key-value after k in the table if it exists (in which case ok
// is true).  If k is nil, return the first key-value in the table.
//
// Provided no new key is inserted between successive calls of next(), then the
// following code will iterate through all the key-value pairs in the table.
//
//	var k Value
//	for {
//	    k, v, ok = t.next(k)
//	    if !ok {
//	        break
//	    }
//	}
func (t *mixedTable) next(k Value) (next Value, v Value, ok bool) {
	return t.nextWithRuntime(nil, k)
}

func (t *mixedTable) nextWithRuntime(r *Runtime, k Value) (next Value, v Value, ok bool) {
	var i int64
	var isInt bool
	if k.IsNil() {
		if t.array == nil {
			return t.hashTable.nextWithRuntime(r, k)
		}
		// If there is an array, we pretend that k == 0
		isInt = true
	} else {
		i, isInt = ToIntNoString(k)
		if isInt && i <= 0 {
			return t.hashTable.nextWithRuntime(r, IntValue(i))
		}
	}
	if isInt {
		j, v, ok := t.array.nextWithRuntime(r, i)
		if ok {
			if j > 0 {
				return IntValue(j), v, true
			}
			// In this case we have run out of values in the array, so start the
			// hash table.
			return t.hashTable.nextWithRuntime(r, NilValue)
		}
		k = IntValue(i)
	}
	return t.hashTable.nextWithRuntime(r, k)
}

// Grow the table - either the hash table part or the array part.
//
// The array part grows if there are enough integer keys to justify it.
// When arrSize=0, uses absolute bucketing; when arrSize>0, uses relative
// bucketing. This allows non-power-of-2 array sizes to work correctly.
//
// If the array part doesn't grow, then the hash table part grows by a factor of
// 2.
//
// After growing the array it is guaranteed that there is at least one free slot
// in the hash table part.
func (t *mixedTable) growAndInsertWithRuntime(r *Runtime, k, v Value, intKey int64, isInt bool) {
	var idxCountByBucket [uintptrLen]uintptr
	arrSize := t.size() // 0 if nil

	// Classify the keys in the hashtable
	idxCount := t.classifyIndicesWithRuntime(r, &idxCountByBucket, arrSize)

	// If there are no possible index values, just grow the hash table and insert k=>v atomically.
	if idxCount == 0 {
		t.hashTable = t.hashTable.growAndInsertWithRuntime(r, k, v)
		return
	}

	// Calculate optimal new array size
	arrayItems := t.itemCount()
	newSize := calculateNewArraySize(&idxCountByBucket, arrSize, arrayItems)

	if newSize == 0 {
		t.hashTable = t.hashTable.growAndInsertWithRuntime(r, k, v)
		return
	}

	if isInt && 1 <= intKey && uint64(intKey) <= uint64(newSize) {
		t.growArrayAndCleanup(r, newSize, false, NilValue, NilValue)
		t.setValue(intKey, v)
		return
	}
	t.growArrayAndCleanup(r, newSize, true, k, v)
}

// minArraySize is the size an array part starts at when it is appended to.
const minArraySize = 4

func addSaturating(a, b uint64) uint64 {
	if a > ^uint64(0)-b {
		return ^uint64(0)
	}
	return a + b
}

// growArrayAndCleanup grows the array part to sz values and migrates matching
// integer keys out of the hash part, rebuilding the hash slots if any keys
// moved.  When insertHash is true, it also inserts (insertK, insertV) into the
// rebuilt hash slots before committing.  All CPU/memory checks and new
// hash-slot construction finish before mutating t.array or t.hashTable so a
// quota termination leaves existing keys and active iterators intact.
func (t *mixedTable) growArrayAndCleanup(r *Runtime, sz uintptr, insertHash bool, insertK, insertV Value) {
	if r != nil {
		var cpu uint64
		if t.array != nil {
			cpu += uint64(len(t.values))
		}
		if t.hashTable != nil {
			cpu += uint64(len(t.slots))
		}
		if cpu > 0 {
			r.RequireCPU(cpu)
		}
	}

	var willMove bool
	if h := t.hashTable; h != nil {
		for i := range h.slots {
			it := &h.slots[i]
			if !it.value.IsNil() {
				if j, ok := it.key.TryInt(); ok && 1 <= j && uint64(j) <= uint64(sz) {
					willMove = true
					break
				}
			}
		}
	}

	if r != nil {
		var hdr uintptr
		if t.array == nil {
			hdr = unsafe.Sizeof(array{})
		}
		mem := checkedSliceBytes(unsafe.Sizeof(Value{}), sz, hdr)
		if willMove {
			if len(t.slots) > 0 {
				r.RequireCPU(uint64(len(t.slots)))
			}
			mem = addSaturating(mem, checkedSliceBytes(unsafe.Sizeof(hashTableSlot{}), uintptr(len(t.slots)), 0))
		}
		r.RequireMem(mem)
	}

	var (
		newSlots    []hashTableSlot
		newNextFree uintptr
		newLive     uintptr
	)
	if willMove {
		h := t.hashTable
		mask := uintptr(len(h.slots) - 1)
		newSlots = make([]hashTableSlot, len(h.slots))
		newNextFree = mask
		for i := range h.slots {
			it := &h.slots[i]
			if it.value.IsNil() {
				continue
			}
			if j, ok := it.key.TryInt(); ok && 1 <= j && uint64(j) <= uint64(sz) {
				continue
			}
			if insertNewKeyValueWithRuntime(r, newSlots, mask, it.key, it.value, newNextFree) {
				newNextFree = updateNextFree(newSlots, newNextFree)
			}
			newLive++
		}
		if insertHash {
			if insertNewKeyValueWithRuntime(r, newSlots, mask, insertK, insertV, newNextFree) {
				newNextFree = updateNextFree(newSlots, newNextFree)
			}
			if !insertV.IsNil() {
				newLive++
			}
		}
	}

	arr := t.growUnmetered(sz)
	if willMove {
		h := t.hashTable
		for i := range h.slots {
			it := &h.slots[i]
			if it.value.IsNil() {
				continue
			}
			if j, ok := it.key.TryInt(); ok && 1 <= j && uint64(j) <= uint64(sz) {
				arr.setValue(j, it.value)
			}
		}
		h.slots = newSlots
		h.nextFree = newNextFree
		h.live = newLive
		h.metaAbsent = 0
	}
	t.array = arr
}

//
// Hash table implementation
//

// A hashTable contains an array of slots, `S_1, ... S_N` which contain
// key-value pairs.  Each slot can also point at (at most) another slot, which
// we represent as `S_i -> S_j`.
//
// By following the arrow we can form sequences of slots which we call "chains".
//
// There is a function that maps each key `k` to a given slot `S(k)` (in
// practice we use hash(k) % N).  Let's call this slot the "primary slot" of
// `k`.
//
// As we populate the hash table, we keep the following invariants:
//
// (I1) All chains are finite (no cycles).
//
// (I2) All items in a chain have the same primary slot.
//
// (I3) The first item in a chain is in its primary slot.
//
// Having those invariants mean that it is easy to find a key `k` in the table:
// just start at its primary slot and follow the chain until you find a slot
// containing `k` or reach the end of the chain.
//
// To insert a new key-value pair k => v into the table, consider the primary
// slot `S` of `k`.  There are 3 possibilities.
//
// (1) Slot `S` is free.  This is simple: just put (k, v) in this slot.
//
// (2) Slot `S` already contains an item `J` for which it is the primary slot.
// Move it to the next free slot `F` and put the new key-value pair in `S`, so
// that the chain `S -> S'...` becomes `S -> F -> S'...`
//
// (3) Slot `S` contains an item `J` not in its primary position.  Because of
// (I2) there is a chain `...S' -> S -> S”...`.  We move `J` to the next free
// slot `F`, adjusting the chain as `...S' -> F -> S”...`.  That frees slot
// `S`, which means we can put the new item in it.
//
// It is easy to check that in the 3 cases all invariants (I1), (I2) and (I3)
// are preserved.
type hashTable struct {
	slots    []hashTableSlot
	nextFree uintptr
	live     uintptr
	base     uint8

	// metaAbsent says which metamethods, by metaID, the table is known
	// not to have, when it is used as a metatable (see Table.metaField).
	// It fits in padding the struct had anyway.  Adding a key clears it.
	metaAbsent uint32
}

type hashTableSlot struct {
	key, value Value
	next       uintptr // Where to look next for colliding keys (and flags)
}

const (
	hasNextFlag uintptr = 1 // flags that another item is chained after this one
	chainedFlag uintptr = 2 // flags that this item is chained (thus not in primary position)
	nextFlags           = hasNextFlag | chainedFlag
)

const noNextFree uintptr = 1<<uintptrLen - 1

// Small hash tables are treated differently (we bypass hashing the keys).
const smallHashTableSize = 8

func (it hashTableSlot) hasNext() bool {
	return it.next&hasNextFlag != 0
}

func (it hashTableSlot) nextIndex() uintptr {
	return it.next >> 2
}

func (it hashTableSlot) isChained() bool {
	return it.next&chainedFlag != 0
}

func (it hashTableSlot) isEmpty() bool {
	return it.key.IsNil()
}

func (it *hashTableSlot) setNext(next uintptr, flags uintptr) {
	it.next = next<<2 | flags
}

func (it *hashTableSlot) nextFlags() uintptr {
	return it.next & nextFlags
}

func checkedSliceBytes(elemSize uintptr, count uintptr, headerSize uintptr) uint64 {
	hi, lo := bits.Mul64(uint64(elemSize), uint64(count))
	if hi != 0 || lo > ^uint64(0)-uint64(headerSize) {
		return ^uint64(0)
	}
	return lo + uint64(headerSize)
}

func (t *hashTable) set(k, v Value) {
	t.metaAbsent = 0
	mask := (uintptr(1) << t.base) - 1
	if it, _ := findSlotWithRuntime(nil, t.slots, mask, k, anyKey); it != nil {
		wasNil := it.value.IsNil()
		it.value = v
		if wasNil && !v.IsNil() {
			t.live++
		} else if !wasNil && v.IsNil() {
			t.live--
		}
		return
	}
	if insertNewKeyValueWithRuntime(nil, t.slots, mask, k, v, t.nextFree) {
		t.nextFree = updateNextFree(t.slots, t.nextFree)
	}
	if !v.IsNil() {
		t.live++
	}
}

// insertNewWithRuntime inserts k => v where k is already known not to exist in t.
func (t *hashTable) insertNewWithRuntime(r *Runtime, k, v Value) {
	mask := (uintptr(1) << t.base) - 1
	if insertNewKeyValueWithRuntime(r, t.slots, mask, k, v, t.nextFree) {
		t.nextFree = updateNextFree(t.slots, t.nextFree)
	}
	t.metaAbsent = 0
	if !v.IsNil() {
		t.live++
	}
}

// keyKind says what a lookup knows about its key.
type keyKind bool

const (
	anyKey    keyKind = false // nothing: compare keys with Equals
	stringKey keyKind = true  // the key is a string: compare with equalsString
)

func (t *hashTable) resetWithRuntime(r *Runtime, k, v Value) bool {
	if t == nil {
		return false
	}
	wasSet := resetKeyValue(r, t.slots, (1<<t.base)-1, k, v, anyKey)
	if wasSet && v.IsNil() {
		t.live--
	}
	return wasSet
}

// resetStringWithRuntime is reset for a key known to be a string.
func (t *hashTable) resetStringWithRuntime(r *Runtime, k, v Value) bool {
	if t == nil {
		return false
	}
	wasSet := resetKeyValue(r, t.slots, (1<<t.base)-1, k, v, stringKey)
	if wasSet && v.IsNil() {
		t.live--
	}
	return wasSet
}

func (t *hashTable) find(k Value) Value {
	return t.findWithRuntime(nil, k)
}

func (t *hashTable) findWithRuntime(r *Runtime, k Value) Value {
	if t == nil {
		return NilValue
	}
	it, _ := findSlotWithRuntime(r, t.slots, (1<<t.base)-1, k, anyKey)
	if it == nil {
		return NilValue
	}
	return it.value
}

// findString is find for a key known to be a string.
func (t *hashTable) findString(k Value) Value {
	return t.findStringWithRuntime(nil, k)
}

func (t *hashTable) findStringWithRuntime(r *Runtime, k Value) Value {
	if t == nil {
		return NilValue
	}
	it, _ := findSlotWithRuntime(r, t.slots, (1<<t.base)-1, k, stringKey)
	if it == nil {
		return NilValue
	}
	return it.value
}

func (t *hashTable) findStringCheckCollision(r *Runtime, k Value) (Value, bool) {
	if t == nil {
		return NilValue, false
	}
	it, _, collided := findSlotWithProbes(r, t.slots, (1<<t.base)-1, k, stringKey)
	if it == nil {
		return NilValue, collided
	}
	return it.value, collided
}

func (t *hashTable) removeKey(k Value) (wasSet bool) {
	return t.removeKeyWithRuntime(nil, k)
}

func (t *hashTable) removeKeyWithRuntime(r *Runtime, k Value) (wasSet bool) {
	if t == nil {
		return false
	}
	wasSet = removeKeyWithRuntime(r, t.slots, (1<<t.base)-1, k)
	if wasSet {
		t.live--
	}
	return wasSet
}

func (t *hashTable) full() bool {
	return t == nil || t.nextFree == noNextFree
}

func (t *hashTable) grow() *hashTable {
	if t == nil {
		return &hashTable{
			slots: make([]hashTableSlot, 1),
		}
	}
	var base uint8
	if t.live > 0 {
		base = uint8(bits.Len(uint(2*t.live - 1)))
	}
	sz := uintptr(1) << base
	mask := sz - 1
	items := make([]hashTableSlot, sz)
	t.nextFree = copyItemsWithRuntime(nil, items, t.slots, mask, mask)
	t.base = base
	t.slots = items
	t.metaAbsent = 0
	return t
}

func (t *hashTable) growAndInsertWithRuntime(r *Runtime, k, v Value) *hashTable {
	if t == nil {
		if r != nil {
			r.RequireMem(uint64(unsafe.Sizeof(hashTable{})) + uint64(unsafe.Sizeof(hashTableSlot{})))
		}
		h := &hashTable{
			slots:    []hashTableSlot{{key: k, value: v}},
			nextFree: noNextFree,
		}
		if !v.IsNil() {
			h.live = 1
		}
		return h
	}
	// Size the table to the smallest power of two >= 2*live (or 1 when empty)
	// so key churn compacts tombstones instead of doubling unboundedly while
	// keeping amortized insertion cost O(1).
	var base uint8
	if t.live > 0 {
		base = uint8(bits.Len(uint(2*t.live - 1)))
	}
	var (
		sz   uintptr = 1 << base
		mask         = sz - 1
	)
	if r != nil {
		if len(t.slots) > 0 {
			r.RequireCPU(uint64(len(t.slots)))
		}
		r.RequireMem(checkedSliceBytes(unsafe.Sizeof(hashTableSlot{}), sz, 0))
	}
	items := make([]hashTableSlot, sz)

	// Populate the new table and insert (k, v) before mutating t so a quota
	// failure leaves t's slots and active iterators unchanged.
	nextFree := copyItemsWithRuntime(r, items, t.slots, mask, mask)
	if insertNewKeyValueWithRuntime(r, items, mask, k, v, nextFree) {
		nextFree = updateNextFree(items, nextFree)
	}
	t.nextFree = nextFree
	t.base = base
	t.slots = items
	t.metaAbsent = 0
	if !v.IsNil() {
		t.live++
	}
	return t
}

func (t *hashTable) nextWithRuntime(r *Runtime, k Value) (next Value, v Value, ok bool) {
	if t == nil {
		return NilValue, NilValue, k.IsNil()
	}

	// Find the starting point
	var i uintptr
	if !k.IsNil() {
		var it *hashTableSlot
		it, i = findSlotWithRuntime(r, t.slots, (1<<t.base)-1, k, anyKey)
		if it == nil {
			return NilValue, NilValue, false
		}
		if t.live == 0 {
			return NilValue, NilValue, true
		}
		i++
	} else if t.live == 0 {
		return NilValue, NilValue, true
	}

	// Iterate to the next item
	var nextIt hashTableSlot
	for {
		if int(i) >= len(t.slots) {
			return NilValue, NilValue, true
		}
		nextIt = t.slots[i]
		if !nextIt.value.IsNil() {
			return nextIt.key, nextIt.value, true
		}
		if r != nil {
			r.RequireCPU(1)
		}
		i++
	}
}

// Maximum index considered for array storage. Indices beyond this are always
// stored in the hashtable. This prevents overflow in capacity calculations
// and avoids considering impractically large arrays (2^40 = ~1 trillion slots).
const maxArrayIndex = 1 << 40

// classifyIndices buckets positive integer keys from the hashtable.
//
// When arrSize=0 (no array exists), uses absolute bucketing:
//   - Bucket 0: index 1
//   - Bucket 1: index 2
//   - Bucket b: indices [2^(b-1)+1, 2^b]
//
// When arrSize>0, uses relative bucketing (indices > arrSize only):
//   - Bucket 0: indices [arrSize+1, 2*arrSize]
//   - Bucket 1: indices [2*arrSize+1, 4*arrSize]
//   - Bucket b: indices [arrSize*2^b+1, arrSize*2^(b+1)]
//
// Indices beyond maxArrayIndex are ignored (kept in hashtable).
func (t *hashTable) classifyIndicesWithRuntime(r *Runtime, idxCountByBucket *[uintptrLen]uintptr, arrSize uintptr) (idxCount uintptr) {
	if t == nil {
		return
	}
	if r != nil && len(t.slots) > 0 {
		r.RequireCPU(uint64(len(t.slots)))
	}
	for _, it := range t.slots {
		if it.value.IsNil() {
			continue
		}
		// The i-1 <= math.MaxInt bound only matters where int is 32 bits:
		// there maxArrayIndex does not fit in a uint, and the bit length of a
		// truncated i-1 could equal uintptrLen, one past the last bucket.
		if i, ok := it.key.TryInt(); ok && i > 0 && i <= maxArrayIndex && i-1 <= math.MaxInt {
			var bucket int
			if arrSize == 0 {
				bucket = bits.Len(uint(i - 1))
			} else {
				bucket = bits.Len(uint((i-1)/int64(arrSize))) - 1
			}
			idxCountByBucket[bucket]++
			idxCount++
		}
	}
	return
}

func copyItemsWithRuntime(r *Runtime, items, from []hashTableSlot, mask uintptr, nextFree uintptr) uintptr {
	for _, it := range from {
		if !it.value.IsNil() {
			if insertNewKeyValueWithRuntime(r, items, mask, it.key, it.value, nextFree) {
				nextFree = updateNextFree(items, nextFree)
			}
		}
	}
	return nextFree
}

func resetKeyValue(r *Runtime, items []hashTableSlot, mask uintptr, k, v Value, kind keyKind) (wasSet bool) {
	it, _ := findSlotWithRuntime(r, items, mask, k, kind)
	wasSet = it != nil && !it.value.IsNil()
	if wasSet {
		it.value = v
	}
	return
}

func insertNewKeyValueWithRuntime(r *Runtime, items []hashTableSlot, mask uintptr, k, v Value, nextFree uintptr) bool {
	it := hashTableSlot{key: k, value: v}

	// Just fill a small table, it's faster than calculating hashes.
	if mask < smallHashTableSize {
		items[nextFree] = it
		return true
	}
	var (
		i   = k.Hash() & mask // primary position for the new item
		cit = items[i]        // item currently at primary position
	)
	switch {
	case cit.isEmpty():
		// The simple case.
		items[i] = it
		return i == nextFree
	case cit.isChained():
		// Move new item into primary position, move colliding item into free position.
		pidx := cit.key.Hash() & mask
		pit := &items[pidx]
		for nidx := pit.nextIndex(); nidx != i; nidx = pit.nextIndex() {
			if r != nil {
				r.RequireCPU(1)
			}
			pidx = nidx
			pit = &items[pidx]
		}
		items[nextFree] = cit
		items[i] = it
		pit.setNext(nextFree, pit.nextFlags()|hasNextFlag)
		return true
	default:
		// Colliding item is in primary position, put new item into free position.
		cit.next |= chainedFlag
		items[nextFree] = cit
		it.setNext(nextFree, hasNextFlag)
		items[i] = it
		return true
	}
}

func updateNextFree(slots []hashTableSlot, nextFree uintptr) uintptr {
	for nextFree != noNextFree && !slots[nextFree].isEmpty() {
		nextFree--
	}
	return nextFree
}

// findSlotWithRuntime returns the slot holding k, or nil.  With kind stringKey
// the keys are compared with equalsString, which needs no call; both
// comparisons are written out so that they inline.
func findSlotWithRuntime(r *Runtime, slots []hashTableSlot, mask uintptr, k Value, kind keyKind) (it *hashTableSlot, i uintptr) {
	it, i, _ = findSlotWithProbes(r, slots, mask, k, kind)
	return
}

// findSlotWithProbes is like findSlotWithRuntime and also reports whether the
// lookup followed at least one collision link past the primary slot.
func findSlotWithProbes(r *Runtime, slots []hashTableSlot, mask uintptr, k Value, kind keyKind) (it *hashTableSlot, i uintptr, collided bool) {
	// For a small table, it's cheaper not to calculate the hash
	if mask < smallHashTableSize {
		for j := int(mask); j >= 0; j-- {
			it = &slots[j]
			if (kind == stringKey && it.key.equalsString(k)) || (kind == anyKey && it.key.Equals(k)) {
				i = uintptr(j)
				return
			}
		}
		return nil, 0, false
	}
	i = k.Hash() & mask
	it = &slots[i]
	if it.isChained() {
		return nil, 0, false
	}
	for (kind != stringKey || !it.key.equalsString(k)) && (kind != anyKey || !it.key.Equals(k)) {
		if !it.hasNext() {
			return nil, 0, collided
		}
		collided = true
		if r != nil {
			r.RequireCPU(1)
		}
		i = it.nextIndex()
		it = &slots[i]
	}
	return
}

func removeKeyWithRuntime(r *Runtime, slots []hashTableSlot, mask uintptr, k Value) (wasSet bool) {
	if it, _ := findSlotWithRuntime(r, slots, mask, k, anyKey); it != nil {
		wasSet = !it.value.IsNil()
		it.value = NilValue
	}
	return
}

//
// array implemetation
//

// maxArrayRemoveScan bounds the backward nil-hole scan in array.remove so
// removing the tail of a sparse array remains O(1). Any remaining trailing
// holes are resolved in O(log N) by mixedTable.len().
const maxArrayRemoveScan = 16

type array struct {
	values   []Value
	len      uintptr
	count    uintptr
	external bool
}

func (a *array) get(i int64) (v Value, ok bool) {
	ok = a != nil && 1 <= i && i <= int64(len(a.values))
	if ok {
		v = a.values[i-1]
	}
	return
}

func (a *array) setValue(i int64, v Value) (ok bool) {
	ok = a != nil && 1 <= i && i <= int64(len(a.values))
	if ok {
		idx := uintptr(i - 1)
		wasNil := a.values[idx].IsNil()
		a.values[idx] = v
		if !a.external {
			if wasNil && !v.IsNil() {
				a.count++
			} else if !wasNil && v.IsNil() {
				a.count--
			}
		}
		if !v.IsNil() && a.len < uintptr(i) {
			a.len = uintptr(i)
		}
	}
	return
}

func (a *array) resetValue(i int64, v Value) (ok bool, wasSet bool) {
	ok = a != nil && 1 <= i && i <= int64(len(a.values))
	if ok {
		wasSet = !a.values[i-1].IsNil()
		if wasSet {
			a.values[i-1] = v
			if !a.external && v.IsNil() {
				a.count--
			}
		}
	}
	return
}

func (a *array) remove(i int64) (ok bool, wasSet bool) {
	ok = a != nil && 1 <= i && i <= int64(len(a.values))
	if !ok {
		return
	}
	wasSet = int64(a.len) >= i && !a.values[i-1].IsNil()
	if !wasSet {
		return
	}
	a.values[i-1] = NilValue
	if !a.external {
		a.count--
		if a.count == 0 {
			a.len = 0
			return
		}
	}
	l := uintptr(i)
	if a.len == l {
		for scanned := 0; l >= 1 && a.values[l-1].IsNil() && scanned < maxArrayRemoveScan; scanned++ {
			l--
		}
		a.len = l
	}
	return
}

func (a *array) size() uintptr {
	if a == nil {
		return 0
	}
	return uintptr(len(a.values))
}

func (a *array) getLen() uintptr {
	if a == nil {
		return 0
	}
	return a.len
}

func (a *array) nextWithRuntime(r *Runtime, i int64) (next int64, v Value, ok bool) {
	ok = a != nil && 0 <= i && i <= int64(len(a.values))
	if !ok {
		return
	}
	if (!a.external && a.count == 0) || i >= int64(a.len) {
		return
	}
	for i < int64(a.len) {
		v = a.values[i]
		i++
		if !v.IsNil() {
			next = i
			return
		}
		if r != nil {
			r.RequireCPU(1)
		}
	}
	return
}

func (a *array) growUnmetered(sz uintptr) *array {
	values := make([]Value, sz)
	if a == nil {
		return &array{values: values}
	}
	oldLen := len(a.values)
	copy(values, a.values)
	a.values = values
	if a.external {
		a.external = false
		var count, maxLen uintptr
		for idx, v := range a.values[:oldLen] {
			if !v.IsNil() {
				count++
				maxLen = uintptr(idx + 1)
			}
		}
		a.count = count
		a.len = maxLen
	}
	return a
}

// itemCount returns the number of non-nil items in the array.
func (a *array) itemCount() uintptr {
	if a == nil {
		return 0
	}
	if a.external {
		var count uintptr
		for _, v := range a.values[:a.len] {
			if !v.IsNil() {
				count++
			}
		}
		return count
	}
	return a.count
}

// calculateNewArraySize determines the optimal array size based on index distribution.
// Returns 0 if no array should be created/grown, otherwise returns the new size.
//
// arrayItems is the count of non-nil items currently in the array.
// idxCountByBucket contains only hashtable items (indices outside current array).
//
// When arrSize=0 (absolute mode):
//   - Bucket b covers indices up to 2^b, so capacity = 2^b
//   - Threshold for 50% density = 2^(b-1), or 1 for b=0
//
// When arrSize>0 (relative mode):
//   - Bucket b covers indices up to arrSize * 2^(b+1), so capacity = arrSize * 2^(b+1)
//   - Threshold for 50% density = arrSize * 2^b
func calculateNewArraySize(idxCountByBucket *[uintptrLen]uintptr, arrSize, arrayItems uintptr) uintptr {
	var newSize uintptr
	idxCount := arrayItems

	for b, c := range idxCountByBucket {
		idxCount += c
		if c == 0 {
			continue
		}

		var threshold, capacity uintptr
		if arrSize == 0 {
			// Absolute: capacity = 2^b, threshold = 2^(b-1) (or 1 for b=0)
			capacity = 1 << b
			if b == 0 {
				threshold = 1
			} else {
				threshold = 1 << (b - 1)
			}
		} else {
			// Relative: capacity = arrSize * 2^(b+1), threshold = arrSize * 2^b
			capacity = arrSize << (b + 1)
			threshold = arrSize << b
		}

		// Only grow if density threshold is met
		if idxCount >= threshold {
			newSize = capacity
		}
	}
	return newSize
}
