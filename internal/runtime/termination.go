package runtime

import "unsafe"

// Termination is a 'dead-end' continuation: it cannot be run.
type Termination struct {
	parent    Cont
	args      []Value
	pushIndex int
	etc       *[]Value
	inlineArg [1]Value
}

const terminationPoolSize = 16

type terminationPool struct {
	terms [terminationPoolSize]*Termination
	next  int
}

func (p *terminationPool) get() *Termination {
	if p.next == 0 {
		return nil
	}
	p.next--
	c := p.terms[p.next]
	p.terms[p.next] = nil
	return c
}

func (p *terminationPool) release(c *Termination) {
	c.parent = nil
	c.pushIndex = 0
	c.etc = nil
	c.inlineArg[0] = Value{}
	c.args = c.inlineArg[:]
	if p.next == terminationPoolSize {
		return
	}
	p.terms[p.next] = c
	p.next++
}

func (r *Runtime) getTermination1(parent Cont) *Termination {
	c := r.termPool.get()
	if c == nil {
		r.RequireSize(unsafe.Sizeof(Termination{}))
		c = new(Termination)
		c.args = c.inlineArg[:]
	}
	c.parent = parent
	return c
}

func (r *Runtime) releaseTermination1(c *Termination) {
	r.termPool.release(c)
}

var _ Cont = (*Termination)(nil)

// NewTermination returns a new pointer to Termination where the first len(args)
// values will be pushed into args and the remaining ones will be added to etc
// if it is non nil, dropped otherwise.
func NewTermination(parent Cont, args []Value, etc *[]Value) *Termination {
	return &Termination{parent: parent, args: args, etc: etc}
}

// NewTerminationWith creates a new Termination expecting nArgs args and
// possibly gathering extra args into an etc if hasEtc is true.
func NewTerminationWith(parent Cont, nArgs int, hasEtc bool) *Termination {
	var args []Value
	var etc *[]Value
	if nArgs > 0 {
		args = make([]Value, nArgs)
	}
	if hasEtc {
		etc = new([]Value)
	}
	return NewTermination(parent, args, etc)
}

// Push implements Cont.Push.  It just accumulates values into
// a slice.
func (c *Termination) Push(r *Runtime, v Value) {
	if c.pushIndex < len(c.args) {
		c.args[c.pushIndex] = v
		c.pushIndex++
	} else if c.etc != nil {
		r.RequireSize(unsafe.Sizeof(Value{}))
		*c.etc = append(*c.etc, v)
	}
}

// PushEtc implements Cont.PushEtc.
func (c *Termination) PushEtc(r *Runtime, etc []Value) {
	if c.pushIndex < len(c.args) {
		for i, v := range etc {
			c.args[c.pushIndex] = v
			c.pushIndex++
			if c.pushIndex == len(c.args) {
				etc = etc[i+1:]
				goto FillEtc
			}
		}
		return
	}
FillEtc:
	if c.etc == nil || len(etc) == 0 {
		return
	}
	r.RequireCPU(uint64(len(etc)))
	r.RequireArrSize(unsafe.Sizeof(Value{}), len(etc))
	*c.etc = append(*c.etc, etc...)
}

// RunInThread implements Cont.RunInThread. A termination exits
// immediately so it always returns nil.
func (c *Termination) RunInThread(t *Thread) (Cont, error) {
	return nil, nil
}

// Next implmements Cont.Next.
func (c *Termination) Next() Cont {
	return nil
}

func (c *Termination) Parent() Cont {
	if c.parent == nil {
		return nil
	}
	return c.parent.Parent()
}

// DebugInfo implements Cont.DebugInfo.
func (c *Termination) DebugInfo() *DebugInfo {
	if c.parent == nil {
		return nil
	}
	return c.parent.DebugInfo()
}

// Get returns the n-th arg pushed to the termination.
func (c *Termination) Get(n int) Value {
	if n >= c.pushIndex {
		return NilValue
	}
	return c.args[n]
}

// PushCount returns the number of positional args pushed into args.
func (c *Termination) PushCount() int {
	return c.pushIndex
}

// Etc returns all the extra args pushed to the termination.
func (c *Termination) Etc() []Value {
	if c.etc == nil {
		return nil
	}
	return *c.etc
}

// Reset erases all the args pushed to the termination.
func (c *Termination) Reset() {
	c.pushIndex = 0
	if c.etc != nil {
		c.etc = new([]Value)
	}
}
