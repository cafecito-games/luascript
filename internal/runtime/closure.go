package runtime

import "unsafe"

// Closure is the data structure that represents a Lua function.  It is simply a
// reference to a Code instance and a set of upvalues.
type Closure struct {
	*Code
	id           uint64
	Upvalues     []Cell
	upvalueIndex int
}

func (c *Closure) objectID() uint64 {
	return c.id
}

var _ Callable = (*Closure)(nil)

const (
	closureInlineUpvalues = 2
	closurePoolChunkSize  = 16
	closurePoolMaxChunks  = 4
)

type closureSlot struct {
	closure  Closure
	upvalues [closureInlineUpvalues]Cell
}

type closurePool struct {
	chunks  [closurePoolMaxChunks]*[closurePoolChunkSize]closureSlot
	used    int
	enabled bool
}

func (p *closurePool) acquire(upvalueCount int) (*Closure, []Cell) {
	const maxPooled = closurePoolChunkSize * closurePoolMaxChunks
	if p.used >= maxPooled {
		return nil, nil
	}
	chunkIndex := p.used / closurePoolChunkSize
	slotIndex := p.used % closurePoolChunkSize
	chunk := p.chunks[chunkIndex]
	if chunk == nil {
		chunk = new([closurePoolChunkSize]closureSlot)
		p.chunks[chunkIndex] = chunk
	}
	p.used++
	slot := &chunk[slotIndex]
	var upvalues []Cell
	if upvalueCount > 0 {
		if upvalueCount <= closureInlineUpvalues {
			upvalues = slot.upvalues[:upvalueCount]
		} else {
			upvalues = make([]Cell, upvalueCount)
		}
	}
	return &slot.closure, upvalues
}

func (p *closurePool) reset() {
	if p.used == 0 {
		return
	}
	remaining := p.used
	for chunkIndex := range closurePoolMaxChunks {
		if remaining <= 0 {
			break
		}
		chunk := p.chunks[chunkIndex]
		if chunk == nil {
			break
		}
		count := min(remaining, closurePoolChunkSize)
		clear(chunk[:count])
		if chunkIndex > 0 {
			p.chunks[chunkIndex] = nil
		}
		remaining -= count
	}
	p.used = 0
}

// NewClosure returns a pointer to a new Closure instance for the given code.
func NewClosure(r *Runtime, c *Code) *Closure {
	r.RequireSize(unsafe.Sizeof(Closure{}))
	upvalueCount := int(c.UpvalueCount)
	if upvalueCount > 0 {
		r.RequireArrSize(unsafe.Sizeof(Cell{}), upvalueCount)
	}
	var closure *Closure
	var upvalues []Cell
	if r.closurePool.enabled {
		closure, upvalues = r.closurePool.acquire(upvalueCount)
	}
	if closure == nil {
		if upvalueCount > 0 && upvalueCount <= closureInlineUpvalues {
			slot := new(closureSlot)
			closure = &slot.closure
			upvalues = slot.upvalues[:upvalueCount]
		} else {
			closure = new(Closure)
			if upvalueCount > 0 {
				upvalues = make([]Cell, upvalueCount)
			}
		}
	}
	closure.Code = c
	closure.id = r.nextID()
	closure.Upvalues = upvalues
	closure.upvalueIndex = 0
	return closure
}

// Equals returns a true if it can assert that c and c1 implement the same
// function.
func (c *Closure) Equals(c1 *Closure) bool {
	if c == c1 {
		return true
	}
	if c == nil || c1 == nil {
		return false
	}
	if c.Code != c1.Code || len(c.Upvalues) != len(c1.Upvalues) {
		return false
	}
	for i, upv := range c.Upvalues {
		if c1.Upvalues[i] != upv {
			return false
		}
	}
	return true
}

// AddUpvalue append a new upvalue to the closure.
func (c *Closure) AddUpvalue(cell Cell) {
	c.Upvalues[c.upvalueIndex] = cell
	c.upvalueIndex++
}

// Continuation implements Callable.Continuation.
func (c *Closure) Continuation(t *Thread, next Cont) Cont {
	return NewLuaCont(t, c, next)
}

// GetUpvalue returns the upvalue for c at index n.
func (c *Closure) GetUpvalue(n int) Value {
	return c.Upvalues[n].get()
}

// SetUpvalue sets the upvalue for c at index n to v.
func (c *Closure) SetUpvalue(n int, val Value) {
	c.Upvalues[n].set(val)
}
