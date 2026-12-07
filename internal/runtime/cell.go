package runtime

import "errors"

// Cell is a box: a reference to a Value, which a function and the closures
// that capture one of its locals share.  Example:
//
//	local x
//	local function f() return x + 1 end
//	x = 3
//	f()
//
// The variable x is an upvalue in f, so when x is set to 3 the upvalue of f
// must be set to 3.  This is achieved by having x live in a Cell, which the
// function holds in a register and f holds as an upvalue; the load, store
// and newbox opcodes are the only ones that touch its contents.
type cellBox struct {
	val Value
	id  uint64
}

type Cell struct {
	box *cellBox
}

// NewCell returns a new Cell containing the given value.
func NewCell(v Value) Cell {
	return Cell{box: &cellBox{val: v}}
}

func newCellWithID(id uint64, v Value) Cell {
	return Cell{box: &cellBox{val: v, id: id}}
}

// get returns the value that the cell c contains.
func (c Cell) get() Value {
	return c.box.val
}

// Set updates the value contained by c to v.
func (c Cell) Set(v Value) {
	if c.box != nil {
		c.box.val = v
	}
}

// set sets the value contained by c to v.
func (c Cell) set(v Value) {
	c.box.val = v
}

func (c Cell) cellID() uint64 {
	if c.box == nil {
		return 0
	}
	return c.box.id
}

// BoxValue returns a Value holding the box c.  Such a value lives only in
// the registers the compiler gives boxes; it never reaches Lua code.
func BoxValue(c Cell) Value {
	return Value{iface: c}
}

var (
	errNotABox         = errors.New("register does not hold a box")
	errTooManyUpvalues = errors.New("closure upvalue capacity exceeded")
)
