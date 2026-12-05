package tablelib

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strings"
	"unsafe"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

var (
	indexMetaName    = rt.StringValue("__index")
	newindexMetaName = rt.StringValue("__newindex")
	lenMetaName      = rt.StringValue("__len")
	callMetaName     = rt.StringValue("__call")

	errInvalidOrder = errors.New("invalid order function for sorting")
)

type tableAccess uint8

const (
	tableRead tableAccess = 1 << iota
	tableWrite
	tableLen

	tableReadWrite    = tableRead | tableWrite
	tableReadLen      = tableRead | tableLen
	tableReadWriteLen = tableRead | tableWrite | tableLen
)

// Load creates and returns the Lua table standard library.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(pkg, "concat", concat, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "create", create, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "insert", insert, 3, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "move", move, 5, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "pack", pack, 0, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "remove", remove, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "sort", sortf, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "unpack", unpack, 3, false, rt.NoYieldAcross),
	)

	pkg.Freeze()
	return pkg
}

func chargeStringConversionCPU(t *rt.Thread, value rt.Value) {
	if s, ok := value.TryString(); ok {
		t.RequireCPU(uint64(len(s)/64 + 1))
	}
}

func intArg(t *rt.Thread, c *rt.GoCont, index int) (int64, error) {
	chargeStringConversionCPU(t, c.Arg(index))
	return c.IntArg(index)
}

func checkTable(t *rt.Thread, c *rt.GoCont, argIndex int, access tableAccess) (*rt.Table, error) {
	value := c.Arg(argIndex)
	if table, ok := value.TryTable(); ok {
		return table, nil
	}
	meta := t.RawMetatable(value)
	if meta != nil &&
		(access&tableRead == 0 || !rt.RawGet(meta, indexMetaName).IsNil()) &&
		(access&tableWrite == 0 || !rt.RawGet(meta, newindexMetaName).IsNil()) &&
		(access&tableLen == 0 || !rt.RawGet(meta, lenMetaName).IsNil()) {
		return nil, nil
	}
	return nil, fmt.Errorf("#%d must be a table", argIndex+1)
}

const maxCallChainLength = 15

func isCallable(t *rt.Thread, value rt.Value) bool {
	for depth := 0; depth <= maxCallChainLength; depth++ {
		if _, ok := value.TryCallable(); ok {
			return true
		}
		if depth == maxCallChainLength {
			return false
		}
		meta := t.RawMetatable(value)
		if meta == nil {
			return false
		}
		value = rt.RawGet(meta, callMetaName)
		if value.IsNil() {
			return false
		}
	}
	return false
}

func concat(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	table, err := checkTable(t, c, 0, tableReadLen)
	if err != nil {
		return nil, err
	}
	tableValue := c.Arg(0)
	last, err := rt.IntLen(t, tableValue)
	if err != nil {
		return nil, err
	}
	var (
		separator string
		first     int64 = 1
	)
	argCount := c.NArgs()
	if argCount >= 2 && !c.Arg(1).IsNil() {
		separator, err = c.StringArg(1)
		if err != nil {
			return nil, err
		}
	}
	if argCount >= 3 && !c.Arg(2).IsNil() {
		first, err = intArg(t, c, 2)
		if err != nil {
			return nil, err
		}
	}
	if argCount >= 4 && !c.Arg(3).IsNil() {
		last, err = intArg(t, c, 3)
		if err != nil {
			return nil, err
		}
	}
	if first > last {
		return c.PushingNext1(t.Runtime, rt.StringValue("")), nil
	}
	var builder strings.Builder
	if table != nil && table.Metatable() == nil {
		totalBytes := 0
		allStrings := true
		for index := first; ; index++ {
			t.RequireCPU(1)
			str, ok := table.Get(rt.IntValue(index)).TryString()
			if !ok {
				allStrings = false
				break
			}
			if index > first {
				if len(separator) > math.MaxInt-totalBytes {
					return nil, errors.New("string length overflow")
				}
				totalBytes += len(separator)
			}
			if len(str) > math.MaxInt-totalBytes {
				return nil, errors.New("string length overflow")
			}
			totalBytes += len(str)
			if index == last {
				break
			}
		}
		if allStrings {
			t.RequireBytes(totalBytes)
			t.RequireCPU(uint64(totalBytes/64 + 1))
			builder.Grow(totalBytes)
			for index := first; ; index++ {
				if index > first {
					builder.WriteString(separator)
				}
				builder.WriteString(table.Get(rt.IntValue(index)).AsString())
				if index == last {
					break
				}
			}
			return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
		}
	}
	item, err := rt.Index(t, tableValue, rt.IntValue(first))
	if err != nil {
		return nil, err
	}
	s, ok := item.ToString()
	if !ok {
		return nil, errInvalidConcatValue(item, first)
	}
	builderMem := t.RequireBytes(len(s))
	t.RequireCPU(uint64(len(s)/64 + 1))
	builder.WriteString(s)
	for first != math.MaxInt64 {
		first++
		if first > last {
			break
		}
		builderMem += t.RequireBytes(len(separator))
		t.RequireCPU(uint64(len(separator)/64 + 1))
		builder.WriteString(separator)
		item, err = rt.Index(t, tableValue, rt.IntValue(first))
		if err != nil {
			t.ReleaseMem(builderMem)
			return nil, err
		}
		s, ok = item.ToString()
		if !ok {
			t.ReleaseMem(builderMem)
			return nil, errInvalidConcatValue(item, first)
		}
		builderMem += t.RequireBytes(len(s))
		t.RequireCPU(uint64(len(s)/64 + 1))
		builder.WriteString(s)
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
}

func errInvalidConcatValue(value rt.Value, index int64) error {
	return fmt.Errorf("invalid value (%s) at index %d in table for 'concat'", value.TypeName(), index)
}

func insert(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	if c.NArgs() < 2 || len(c.Etc()) > 0 {
		return nil, errors.New("wrong number of arguments to 'insert'")
	}
	if _, err := checkTable(t, c, 0, tableReadWriteLen); err != nil {
		return nil, err
	}
	tableValue := c.Arg(0)
	tableLength, err := rt.IntLen(t, tableValue)
	if err != nil {
		return nil, err
	}
	if tableLength == math.MaxInt64 {
		return nil, errors.New("position out of bounds")
	}
	endIndex := tableLength + 1
	var (
		value    rt.Value
		position int64
	)
	if c.NArgs() == 3 {
		position, err = intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
		if position < 1 || position > endIndex {
			return nil, errors.New("#2 out of range")
		}
		value = c.Arg(2)
	} else {
		position = endIndex
		value = c.Arg(1)
	}
	for index := endIndex; index > position; index-- {
		// rt.Index and rt.SetIndex charge CPU on every iteration.
		element, err := rt.Index(t, tableValue, rt.IntValue(index-1))
		if err != nil {
			return nil, err
		}
		if err := rt.SetIndex(t, tableValue, rt.IntValue(index), element); err != nil {
			return nil, err
		}
	}
	if err := rt.SetIndex(t, tableValue, rt.IntValue(position), value); err != nil {
		return nil, err
	}
	return c.Next(), nil
}

func move(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(4); err != nil {
		return nil, err
	}
	hasDestination := c.NArgs() >= 5 && !c.Arg(4).IsNil()
	sourceAccess := tableReadWrite
	if hasDestination {
		sourceAccess = tableRead
	}
	if _, err := checkTable(t, c, 0, sourceAccess); err != nil {
		return nil, err
	}
	sourceValue := c.Arg(0)
	sourceStart, err := intArg(t, c, 1)
	if err != nil {
		return nil, err
	}
	sourceEnd, err := intArg(t, c, 2)
	if err != nil {
		return nil, err
	}
	destinationStart, err := intArg(t, c, 3)
	if err != nil {
		return nil, err
	}
	destinationValue := sourceValue
	if hasDestination {
		if _, err := checkTable(t, c, 4, tableWrite); err != nil {
			return nil, err
		}
		destinationValue = c.Arg(4)
	}
	if sourceStart <= sourceEnd {
		if sourceStart <= 0 && sourceStart+math.MaxInt64 <= sourceEnd {
			return nil, errors.New("interval too large")
		}
		offset := sourceEnd - sourceStart // 0 <= offset < math.MaxInt64
		if destinationStart > math.MaxInt64-offset {
			return nil, errors.New("destination would wrap around")
		}
		if destinationStart >= sourceStart {
			// Move in descending order to avoid overwriting unread elements even when
			// source and destination are distinct proxies over shared backing storage.
			destinationEnd := destinationStart + offset
			for sourceEnd >= sourceStart {
				// rt.Index and rt.SetIndex charge CPU on every iteration.
				value, err := rt.Index(t, sourceValue, rt.IntValue(sourceEnd))
				if err == nil {
					err = rt.SetIndex(t, destinationValue, rt.IntValue(destinationEnd), value)
				}
				if err != nil {
					return nil, err
				}
				if sourceEnd == math.MinInt64 {
					break
				}
				sourceEnd--
				destinationEnd--
			}
		} else {
			// Move in ascending order.
			for sourceStart <= sourceEnd {
				// rt.Index and rt.SetIndex charge CPU on every iteration.
				value, err := rt.Index(t, sourceValue, rt.IntValue(sourceStart))
				if err == nil {
					err = rt.SetIndex(t, destinationValue, rt.IntValue(destinationStart), value)
				}
				if err != nil {
					return nil, err
				}
				if sourceStart == math.MaxInt64 {
					break
				}
				sourceStart++
				destinationStart++
			}
		}
	}
	return c.PushingNext1(t.Runtime, destinationValue), nil
}

func pack(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	values := c.Etc()
	table := t.NewTableWithCapacity(len(values), 1)
	// We can use t.SetTable() because table has no metatable.
	for index, value := range values {
		// SetTable always consumes CPU so the loop is protected.
		t.SetTable(table, rt.IntValue(int64(index+1)), value)
	}
	t.SetTable(table, rt.StringValue("n"), rt.IntValue(int64(len(values))))
	return c.PushingNext1(t.Runtime, rt.TableValue(table)), nil
}

func remove(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	if _, err := checkTable(t, c, 0, tableReadWriteLen); err != nil {
		return nil, err
	}
	tableValue := c.Arg(0)
	tableLength, err := rt.IntLen(t, tableValue)
	if err != nil {
		return nil, err
	}
	position := tableLength
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		position, err = intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
	}
	if position != tableLength {
		valid := position >= 1 && (position <= tableLength || (tableLength < math.MaxInt64 && position == tableLength+1))
		if !valid {
			return nil, errors.New("#2 out of range")
		}
	}
	removed, err := rt.Index(t, tableValue, rt.IntValue(position))
	if err != nil {
		return nil, err
	}
	for ; position < tableLength; position++ {
		// rt.Index and rt.SetIndex charge CPU on every iteration.
		nextValue, err := rt.Index(t, tableValue, rt.IntValue(position+1))
		if err != nil {
			return nil, err
		}
		if err := rt.SetIndex(t, tableValue, rt.IntValue(position), nextValue); err != nil {
			return nil, err
		}
	}
	if err := rt.SetIndex(t, tableValue, rt.IntValue(position), rt.NilValue); err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, removed), nil
}

const maxSortSize = 1 << 40

type tableSorter struct {
	thread        *rt.Thread
	table         *rt.Table
	tableValue    rt.Value
	hasComparator bool
	comparator    rt.Value
	termination   *rt.Termination
}

func (s *tableSorter) get(index int) (rt.Value, error) {
	if s.table != nil && s.table.Metatable() == nil {
		s.thread.RequireCPU(1)
		return s.table.Get(rt.IntValue(int64(index + 1))), nil
	}
	return rt.Index(s.thread, s.tableValue, rt.IntValue(int64(index+1)))
}

func (s *tableSorter) set(index int, value rt.Value) error {
	key := rt.IntValue(int64(index + 1))
	if s.table != nil && s.table.Metatable() == nil {
		if !s.table.IsFrozen() {
			s.thread.RequireCPU(1)
			if s.table.Reset(key, value) {
				return nil
			}
			s.thread.RequireMem(s.table.Set(key, value))
			return nil
		}
		return s.thread.SetTableCheck(s.table, key, value)
	}
	return rt.SetIndex(s.thread, s.tableValue, key, value)
}

func (s *tableSorter) swap(first, second int) error {
	if first == second {
		return nil
	}
	firstValue, err := s.get(first)
	if err != nil {
		return err
	}
	secondValue, err := s.get(second)
	if err != nil {
		return err
	}
	if err := s.set(first, secondValue); err != nil {
		return err
	}
	return s.set(second, firstValue)
}

func (s *tableSorter) less(first, second int) (bool, error) {
	firstValue, err := s.get(first)
	if err != nil {
		return false, err
	}
	secondValue, err := s.get(second)
	if err != nil {
		return false, err
	}
	if s.hasComparator {
		s.termination.Reset()
		callCont, err := rt.Continue(s.thread, s.comparator, s.termination)
		if err != nil {
			return false, err
		}
		s.thread.Push1(callCont, firstValue)
		s.thread.Push1(callCont, secondValue)
		if err := s.thread.RunContinuation(callCont); err != nil {
			return false, err
		}
		return rt.Truth(s.termination.Get(0)), nil
	}
	return rt.Lt(s.thread, firstValue, secondValue)
}

func (s *tableSorter) orderTwo(first, second int) error {
	smaller, err := s.less(second, first)
	if err != nil {
		return err
	}
	if smaller {
		return s.swap(first, second)
	}
	return nil
}

func (s *tableSorter) partition(low, high int) (int, error) {
	middle := low + (high-low)/2
	if err := s.orderTwo(low, high); err != nil {
		return 0, err
	}
	if err := s.orderTwo(low, middle); err != nil {
		return 0, err
	}
	if err := s.orderTwo(middle, high); err != nil {
		return 0, err
	}

	pivotIndex := high - 1
	if err := s.swap(middle, pivotIndex); err != nil {
		return 0, err
	}

	left := low
	right := pivotIndex
	for {
		for {
			left++
			if left == pivotIndex {
				// Avoid comparing the pivot with itself so plain entries without __lt
				// remain sortable against entries that provide __lt; verify the high
				// sentinel instead.
				smaller, err := s.less(high, pivotIndex)
				if err != nil {
					return 0, err
				}
				if smaller {
					return 0, errInvalidOrder
				}
				break
			}
			smaller, err := s.less(left, pivotIndex)
			if err != nil {
				return 0, err
			}
			if !smaller {
				break
			}
		}
		for {
			right--
			smaller, err := s.less(pivotIndex, right)
			if err != nil {
				return 0, err
			}
			if !smaller {
				break
			}
			if right == low {
				return 0, errInvalidOrder
			}
		}
		if right < left {
			break
		}
		if err := s.swap(left, right); err != nil {
			return 0, err
		}
	}
	if err := s.swap(pivotIndex, left); err != nil {
		return 0, err
	}
	return left, nil
}

func (s *tableSorter) siftDown(base, root, count int) error {
	for {
		child := 2*root + 1
		if child >= count {
			return nil
		}
		if child+1 < count {
			smaller, err := s.less(base+child, base+child+1)
			if err != nil {
				return err
			}
			if smaller {
				child++
			}
		}
		smaller, err := s.less(base+root, base+child)
		if err != nil {
			return err
		}
		if !smaller {
			return nil
		}
		if err := s.swap(base+root, base+child); err != nil {
			return err
		}
		root = child
	}
}

func (s *tableSorter) heapSort(low, high int) error {
	count := high - low + 1
	for start := count/2 - 1; start >= 0; start-- {
		if err := s.siftDown(low, start, count); err != nil {
			return err
		}
	}
	for end := count - 1; end > 0; end-- {
		if err := s.swap(low, low+end); err != nil {
			return err
		}
		if err := s.siftDown(low, 0, end); err != nil {
			return err
		}
	}
	return nil
}

func (s *tableSorter) sortRange(low, high, depthLimit int) error {
	for low < high {
		if high-low == 1 {
			smaller, err := s.less(high, low)
			if err != nil {
				return err
			}
			if smaller {
				if err := s.swap(low, high); err != nil {
					return err
				}
				reverse, err := s.less(high, low)
				if err != nil {
					return err
				}
				if reverse {
					return errInvalidOrder
				}
			}
			return nil
		}
		if depthLimit == 0 {
			return s.heapSort(low, high)
		}
		depthLimit--

		pivot, err := s.partition(low, high)
		if err != nil {
			return err
		}
		if pivot-low < high-pivot {
			if err := s.sortRange(low, pivot-1, depthLimit); err != nil {
				return err
			}
			low = pivot + 1
		} else {
			if err := s.sortRange(pivot+1, high, depthLimit); err != nil {
				return err
			}
			high = pivot - 1
		}
	}
	return nil
}

func sortf(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	table, err := checkTable(t, c, 0, tableReadWriteLen)
	if err != nil {
		return nil, err
	}
	tableValue := c.Arg(0)
	length, err := rt.IntLen(t, tableValue)
	if err != nil {
		return nil, err
	}
	// The second bound only matters where int is 32 bits: a length from a
	// __len metamethod can exceed it, and a plain int(length) would wrap it.
	if length >= maxSortSize || length > math.MaxInt {
		return nil, errors.New("too big to sort")
	}
	hasComparator := c.NArgs() >= 2 && !c.Arg(1).IsNil()
	var comparator rt.Value
	if hasComparator {
		comparator = c.Arg(1)
		if !isCallable(t, comparator) {
			return nil, errors.New("#2 must be a callable")
		}
	}
	if length <= 1 {
		return c.Next(), nil
	}
	size := int(length)
	sorter := tableSorter{
		thread:        t,
		table:         table,
		tableValue:    tableValue,
		hasComparator: hasComparator,
		comparator:    comparator,
	}
	if hasComparator {
		sorter.termination = rt.NewTerminationWith(c, 1, false)
	}
	if hasComparator {
		reflexive, err := sorter.less(0, 0)
		if err != nil {
			return nil, err
		}
		if reflexive {
			return nil, errInvalidOrder
		}
	}
	maxDepth := 2 * bits.Len(uint(size))
	if err := sorter.sortRange(0, size-1, maxDepth); err != nil {
		return nil, err
	}
	return c.Next(), nil
}

// Maximum number of values that can be unpacked from a table. The manual
// doesn't specify it. The reference implementation is limited by the size of
// its stack, about a million values, and programs rely on unpacking a few
// thousand (fasta passes 2047 values to string.char). The values are charged
// to the memory quota as they are pushed.
const maxUnpackSize = 1000000

func unpack(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	argCount := c.NArgs()
	hasExplicitLast := argCount >= 3 && !c.Arg(2).IsNil()
	access := tableReadLen
	if hasExplicitLast {
		access = tableRead
	}
	if _, err := checkTable(t, c, 0, access); err != nil {
		return nil, err
	}
	tableValue := c.Arg(0)
	var (
		first int64 = 1
		last  int64
		err   error
	)
	if argCount >= 2 && !c.Arg(1).IsNil() {
		first, err = intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
	}
	if hasExplicitLast {
		last, err = intArg(t, c, 2)
	} else {
		last, err = rt.IntLen(t, tableValue)
	}
	if err != nil {
		return nil, err
	}
	if first <= last && uint64(last)-uint64(first) >= maxUnpackSize {
		return nil, errors.New("too many values to unpack")
	}
	next := c.Next()
	for ; first <= last; first++ {
		// rt.Index consumes CPU so the loop is protected.
		value, err := rt.Index(t, tableValue, rt.IntValue(first))
		if err != nil {
			return nil, err
		}
		t.Push1(next, value)
		if first == math.MaxInt64 {
			break
		}
	}
	return next, nil
}

// Maximum table size allowed by table.create (matches reference Lua 5.5).
const maxTableCreateSize = 1 << 30

// Maximum per-part capacity preallocated by table.create. Keeping empty
// preallocated backing slices bounded to 64 slots ensures subsequent next()
// and sparse array removal scans stay within a single metered CPU unit.
const maxTablePreallocSlots = 64

// Exact backing storage sizes matching internal/runtime's mixedTable layout so
// memory quotas are enforced before NewTableWithCapacity allocates.
var (
	arrayHeaderBytes = uint64(unsafe.Sizeof([]rt.Value{}) + unsafe.Sizeof(uintptr(0)))
	valueSlotBytes   = uint64(unsafe.Sizeof(rt.Value{}))
	hashHeaderBytes  = uint64(5 * unsafe.Sizeof(uintptr(0)))
	hashSlotBytes    = uint64(2*unsafe.Sizeof(rt.Value{}) + unsafe.Sizeof(uintptr(0)))
)

func estimateTableCreateMemory(sequenceCapacity, recordCapacity int64) (estimatedBytes uint64, hashSlots uint64, overflow bool) {
	estimatedBytes = rt.TableHeaderSize
	if sequenceCapacity > 0 {
		estimatedBytes += arrayHeaderBytes + uint64(sequenceCapacity)*valueSlotBytes
	}
	if recordCapacity > 0 {
		shift := uint(bits.Len64(uint64(recordCapacity - 1)))
		if shift >= 63 {
			return 0, 0, true
		}
		hashSlots = uint64(1) << shift
		if hashSlots > uint64(math.MaxInt) {
			return 0, 0, true
		}
		estimatedBytes += hashHeaderBytes + hashSlots*hashSlotBytes
	}
	return estimatedBytes, hashSlots, false
}

func create(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	sequenceCapacity, err := intArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	if sequenceCapacity < 0 {
		return nil, errors.New("#1 out of range")
	}

	recordCapacity := int64(0)
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		recordCapacity, err = intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
		if recordCapacity < 0 {
			return nil, errors.New("#2 out of range")
		}
	}

	if sequenceCapacity > maxTableCreateSize || recordCapacity > maxTableCreateSize ||
		sequenceCapacity > int64(math.MaxInt) || recordCapacity > int64(math.MaxInt) {
		return nil, errors.New("table overflow")
	}

	estimatedBytes, _, overflow := estimateTableCreateMemory(sequenceCapacity, recordCapacity)
	if overflow {
		return nil, errors.New("table overflow")
	}
	// Pre-check memory quota for the requested capacity before allocating so
	// oversized requests fail cleanly without allocating host memory, then
	// release the reservation so NewTableWithCapacity records the exact charge.
	t.RequireMem(estimatedBytes)
	t.ReleaseMem(estimatedBytes)

	preallocSequence := min(sequenceCapacity, maxTablePreallocSlots)
	preallocRecord := min(recordCapacity, maxTablePreallocSlots)
	if preallocSequence > 0 || preallocRecord > 0 {
		t.RequireCPU(1)
	}

	table := t.NewTableWithCapacity(int(preallocSequence), int(preallocRecord))
	return c.PushingNext1(t.Runtime, rt.TableValue(table)), nil
}
