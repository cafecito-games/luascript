package runtime

import (
	"errors"
	"unsafe"
)

const maxCoroutineResumeDepth = 1000

// resumeCont sits on the caller's continuation chain while a resumed coroutine executes.
type resumeCont struct {
	rt     *Runtime
	caller *Thread
	callee *Thread
	next   Cont
	isWrap bool
}

var _ Cont = (*resumeCont)(nil)

func (rc *resumeCont) Push(*Runtime, Value) {}

func (rc *resumeCont) PushEtc(*Runtime, []Value) {}

func (rc *resumeCont) RunInThread(*Thread) (Cont, error) {
	return rc.next, nil
}

func (rc *resumeCont) Next() Cont {
	return rc.next
}

func (rc *resumeCont) Parent() Cont {
	return rc.next
}

func (rc *resumeCont) DebugInfo() *DebugInfo {
	name := "resume"
	if rc.isWrap {
		name = "wrap"
	}
	return &DebugInfo{
		Source: "[Go]",
		Name:   name,
	}
}

func (rc *resumeCont) release(r *Runtime) {
	if rc.rt == nil {
		return
	}
	rc.rt = nil
	r.ReleaseSize(unsafe.Sizeof(resumeCont{}))
}

// coroutineEndCont sits at the bottom of a coroutine's continuation chain and
// receives its final return values.
type coroutineEndCont struct {
	thread  *Thread
	results []Value
}

var _ Cont = (*coroutineEndCont)(nil)

func (c *coroutineEndCont) Push(r *Runtime, v Value) {
	r.RequireSize(unsafe.Sizeof(Value{}))
	c.results = append(c.results, v)
}

func (c *coroutineEndCont) PushEtc(r *Runtime, etc []Value) {
	if len(etc) == 0 {
		return
	}
	r.RequireCPU(uint64(len(etc)))
	r.RequireArrSize(unsafe.Sizeof(Value{}), len(etc))
	c.results = append(c.results, etc...)
}

func (c *coroutineEndCont) releaseResults(r *Runtime) {
	if len(c.results) > 0 {
		r.ReleaseArrSize(unsafe.Sizeof(Value{}), len(c.results))
		c.results = nil
	}
}

func (c *coroutineEndCont) RunInThread(t *Thread) (Cont, error) {
	if closeErr := t.cleanupCloseStack(c, 0, nil); closeErr != nil {
		c.releaseResults(t.Runtime)
		return nil, closeErr
	}
	rc := t.resumeCont
	caller := t.caller
	t.status = ThreadDead
	t.caller = nil
	t.resumeCont = nil
	t.savedCont = nil
	t.currentCont = nil
	t.coroutineResumeDepth--
	caller.status = ThreadOK
	t.runningThread = caller

	next := rc.next
	isWrap := rc.isWrap
	rc.release(caller.Runtime)
	if isWrap {
		next.PushEtc(caller.Runtime, c.results)
	} else {
		next.Push(caller.Runtime, BoolValue(true))
		next.PushEtc(caller.Runtime, c.results)
	}
	c.releaseResults(caller.Runtime)
	return next, nil
}

func (c *coroutineEndCont) Next() Cont {
	if c.thread == nil || c.thread.resumeCont == nil {
		return nil
	}
	return c.thread.resumeCont
}

func (c *coroutineEndCont) Parent() Cont {
	return nil
}

func (c *coroutineEndCont) DebugInfo() *DebugInfo {
	return nil
}

// NewCoroutine creates a suspended coroutine thread that will execute fn on its first resume.
func NewCoroutine(t *Thread, fn Callable) (*Thread, error) {
	co := NewThread(t.Runtime)
	t.RequireSize(unsafe.Sizeof(coroutineEndCont{}))
	endCont := &coroutineEndCont{thread: co}
	co.endCont = endCont
	co.savedCont = fn.Continuation(co, endCont)
	co.status = ThreadSuspended
	return co, nil
}

// ResumeCoroutine transfers execution from caller to coroutine co in the same continuation loop.
func ResumeCoroutine(caller *Thread, co *Thread, args []Value, next Cont, isWrap bool) (Cont, error) {
	if co.status != ThreadSuspended {
		msg := "cannot resume non-suspended coroutine"
		if co.status == ThreadDead {
			msg = "cannot resume dead coroutine"
		}
		if isWrap {
			return nil, errors.New(msg)
		}
		next.Push(caller.Runtime, BoolValue(false))
		next.Push(caller.Runtime, StringValue(msg))
		return next, nil
	}
	if caller.coroutineResumeDepth >= maxCoroutineResumeDepth {
		const msg = "stack overflow"
		if isWrap {
			return nil, errors.New(msg)
		}
		next.Push(caller.Runtime, BoolValue(false))
		next.Push(caller.Runtime, StringValue(msg))
		return next, nil
	}

	caller.RequireSize(unsafe.Sizeof(resumeCont{}))
	rc := &resumeCont{
		rt:     caller.Runtime,
		caller: caller,
		callee: co,
		next:   next,
		isWrap: isWrap,
	}

	caller.status = ThreadNormal
	co.status = ThreadOK
	co.caller = caller
	co.resumeCont = rc
	caller.coroutineResumeDepth++
	caller.runningThread = co

	entry := co.savedCont
	co.savedCont = nil
	entry.PushEtc(caller.Runtime, args)
	return entry, nil
}

// YieldCoroutine suspends the currently running coroutine t and transfers control back to its caller.
func YieldCoroutine(t *Thread, yieldCont Cont, args []Value) (Cont, error) {
	if t.IsMain() {
		return nil, errors.New("attempt to yield from outside a coroutine")
	}
	if !t.IsYieldable() {
		return nil, errors.New("attempt to yield across a Go-call boundary")
	}

	rc := t.resumeCont
	caller := t.caller
	t.savedCont = yieldCont.Next()
	t.status = ThreadSuspended
	t.caller = nil
	t.resumeCont = nil
	t.currentCont = nil
	t.coroutineResumeDepth--
	caller.status = ThreadOK
	t.runningThread = caller

	next := rc.next
	isWrap := rc.isWrap
	rc.release(caller.Runtime)
	if isWrap {
		next.PushEtc(caller.Runtime, args)
	} else {
		next.Push(caller.Runtime, BoolValue(true))
		next.PushEtc(caller.Runtime, args)
	}
	return next, nil
}

// CloseCoroutine closes a dead or suspended coroutine, running any pending to-be-closed variables.
func CloseCoroutine(caller *Thread, co *Thread) (ok bool, errVal Value, callErr error) {
	if co == caller || co.status == ThreadOK {
		return false, NilValue, errors.New("cannot close a running coroutine")
	}
	if co.status == ThreadNormal {
		return false, NilValue, errors.New("cannot close a normal coroutine")
	}
	if co.status == ThreadDead {
		if co.deadErr != nil {
			deadErr := co.deadErr
			co.deadErr = nil
			return false, ErrorValue(deadErr), nil
		}
		return true, NilValue, nil
	}

	prevRunning := co.runningThread
	co.runningThread = co
	co.status = ThreadOK
	var closeErr error
	func() {
		defer func() {
			co.runningThread = prevRunning
		}()
		closeErr = co.cleanupCloseStack(co.savedCont, 0, nil)
	}()

	releaseUnwoundConts(co.Runtime, co.savedCont, co.endCont)
	co.savedCont = nil
	co.currentCont = nil
	co.status = ThreadDead
	if closeErr != nil {
		return false, ErrorValue(closeErr), nil
	}
	return true, NilValue, nil
}
