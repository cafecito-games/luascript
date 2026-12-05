package runtime

import (
	"errors"
	"unsafe"
)

// varargN is the key used to store the element count in a vararg table.
var varargN = StringValue("n")

var errBadVarargN = errors.New("vararg table has no proper 'n'")

// maxVarargN is the maximum allowed value for a vararg table's n field.
// Matches reference Lua 5.5's limit (values >= 2^30 are rejected).
const maxVarargN = 1<<30 - 1

// newVarargTable creates a vararg table (Lua 5.5) from a slice.
// The table's array part references the slice directly, and t.n is set to the length.
func (r *Runtime) newVarargTable(values []Value) *Table {
	// The backing slice is already accounted for by the varargs. Only the
	// table and its new array wrapper are allocated here.
	r.RequireMem(TableHeaderSize + uint64(unsafe.Sizeof(array{})))
	length := len(values)
	for length > 0 && values[length-1].IsNil() {
		length--
	}
	var count uintptr
	for _, value := range values[:length] {
		if !value.IsNil() {
			count++
		}
	}
	t := &Table{
		id: r.nextID(),
		mixedTable: &mixedTable{
			array: &array{
				values: values,
				len:    uintptr(length),
				count:  count,
			},
		},
	}
	t.setWithRuntime(r, varargN, IntValue(int64(len(values))))
	return t
}

// expandVarargs converts a vararg value (either a raw []Value slice or a
// vararg *Table) into a []Value slice. For a raw slice it returns it directly.
// For a table, it validates t.n and returns the elements t[1]..t[n].
// When the table's underlying array is large enough, it returns a sub-slice
// of that array to avoid allocation. Otherwise it charges t the CPU and memory
// for n values before it allocates them and returns the charged memory size so
// the caller can release it once the transient slice is consumed.
func expandVarargs(t *Thread, v Value) ([]Value, uint64, error) {
	tbl, ok := v.TryTable()
	if !ok {
		return v.AsArray(), 0, nil
	}
	n, err := varargTableN(tbl)
	if err != nil {
		return nil, 0, err
	}
	if n == 0 {
		return nil, 0, nil
	}
	// Fast path: if the table's array part covers all n elements,
	// return a sub-slice directly (no allocation).
	if tbl.array != nil && int64(len(tbl.values)) >= n {
		return tbl.values[:n], 0, nil
	}
	// Slow path: some elements are in the hash part, build a new slice.
	t.RequireCPU(uint64(n))
	mem := t.RequireArrSize(unsafe.Sizeof(Value{}), int(n))
	vals := make([]Value, n)
	for i := int64(1); i <= n; i++ {
		vals[i-1] = tbl.getWithRuntime(t.Runtime, IntValue(i))
	}
	return vals, mem, nil
}

// varargTableN reads and validates the n field from a vararg table.
// Returns the count or an error if n is not a non-negative integer.
func varargTableN(tbl *Table) (int64, error) {
	n, ok := tbl.Get(varargN).TryInt()
	if !ok || n < 0 || n > maxVarargN {
		return 0, errBadVarargN
	}
	return n, nil
}
