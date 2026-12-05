package runtime

import (
	"errors"
	"unsafe"
)

// ThreadStatus is the status of a Lua thread.
type ThreadStatus uint

// Available statuses for threads.
const (
	ThreadOK        ThreadStatus = 0 // Running thread
	ThreadSuspended ThreadStatus = 1 // Thread is suspended
	ThreadDead      ThreadStatus = 3 // Thread has finished
)

const maxGoFunctionCallDepth = 1000
const maxRunContinuationDepth = 1000

// Thread is a single-threaded synchronous Lua execution thread.
type Thread struct {
	*Runtime
	id          uint64
	status      ThreadStatus
	currentCont Cont

	goFunctionCallDepth  int
	runContinuationDepth int
	noYieldDepth         int
	protectedCallDepth   int
	metacallChainDepth   int

	DebugHooks
	closeStack
}

func (t *Thread) objectID() uint64 {
	return t.id
}

// NewThread creates a new Thread bound to r.
func NewThread(r *Runtime) *Thread {
	r.RequireSize(unsafe.Sizeof(Thread{}))
	return &Thread{
		id:      r.nextID(),
		status:  ThreadSuspended,
		Runtime: r,
	}
}

// CurrentCont returns the continuation currently running in the thread.
func (t *Thread) CurrentCont() Cont {
	return t.currentCont
}

// IsMain returns true if the thread is the runtime's main thread.
func (t *Thread) IsMain() bool {
	return t == t.mainThread
}

// Status returns the status of the thread.
func (t *Thread) Status() ThreadStatus {
	return t.status
}

const maxErrorsInMessageHandler = 10

var errErrorInMessageHandler = StringValue("error in error handling")

// RunContinuation runs the continuation c in the thread until completion or error.
func (t *Thread) RunContinuation(c Cont) error {
	return t.runContinuation(c, true)
}

func (t *Thread) runContinuation(c Cont, isCall bool) (err error) {
	if t.runContinuationDepth >= maxRunContinuationDepth {
		return errors.New("stack overflow")
	}

	current := t.currentCont
	t.runContinuationDepth++
	defer func() {
		t.runContinuationDepth--
		t.currentCont = current
	}()

	var next Cont
	if isCall {
		_ = t.triggerCall(t, c)
	}
	for c != nil {
		t.currentCont = c
		next, err = c.RunInThread(t)
		if err != nil {
			next, err = t.contAfterError(c, err, current)
			if err != nil {
				return err
			}
		}
		c = next
	}
	return nil
}

func (t *Thread) contAfterError(c Cont, err error, outer Cont) (Cont, error) {
	rtErr := ToError(err)
	if !rtErr.Handled() {
		rtErr = rtErr.addNearestLuaContext(t.Runtime, c)
		handler, handlerDepth := t.messageHandlerFor(c)
		switch {
		case handlerDepth >= maxErrorsInMessageHandler:
			rtErr = newHandledError(errErrorInMessageHandler)
		case handler == nil:
			next := newMessageHandlerCont(c)
			next.Push(t.Runtime, ErrorValue(rtErr))
			return next, nil
		default:
			next := handler.Continuation(t, newMessageHandlerCont(c))
			next.Push(t.Runtime, ErrorValue(rtErr))
			return next, nil
		}
	}
	if p := protectedCallFor(c); p != nil {
		releaseUnwoundConts(t.Runtime, c, p)
		return p.caught(t, rtErr), nil
	}
	rtErr.captureTraceback(c)
	stop := firstSharedCont(c, outer)
	releaseUnwoundConts(t.Runtime, c, stop)
	return nil, rtErr
}

func stepUnwindCont(c Cont) Cont {
	if mhc, ok := c.(*messageHandlerCont); ok {
		return mhc.c
	}
	return c.Next()
}

func unwindChainLen(c Cont) int {
	n := 0
	for c != nil {
		n++
		c = stepUnwindCont(c)
	}
	return n
}

func sameCont(a, b Cont) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch x := a.(type) {
	case *LuaCont:
		y, ok := b.(*LuaCont)
		return ok && x == y
	case *GoCont:
		y, ok := b.(*GoCont)
		return ok && x == y
	case *protectedCall:
		y, ok := b.(*protectedCall)
		return ok && x == y
	case *Termination:
		y, ok := b.(*Termination)
		return ok && x == y
	case *messageHandlerCont:
		y, ok := b.(*messageHandlerCont)
		return ok && x == y
	default:
		return false
	}
}

// firstSharedCont returns the first continuation shared by the unwind chains of
// from and outer, or nil if they are disjoint.  A nested runContinuation stops
// releasing at this boundary so frames still referenced by an outer caller are
// not recycled before the error propagates.
func firstSharedCont(from, outer Cont) Cont {
	if outer == nil {
		return nil
	}
	lenFrom := unwindChainLen(from)
	lenOuter := unwindChainLen(outer)
	a, b := from, outer
	for lenFrom > lenOuter {
		a = stepUnwindCont(a)
		lenFrom--
	}
	for lenOuter > lenFrom {
		b = stepUnwindCont(b)
		lenOuter--
	}
	for a != nil && b != nil {
		if sameCont(a, b) {
			return a
		}
		a = stepUnwindCont(a)
		b = stepUnwindCont(b)
	}
	return nil
}

func releaseUnwoundConts(r *Runtime, from Cont, stop Cont) {
	for cur := from; cur != nil && !sameCont(cur, stop); {
		switch cont := cur.(type) {
		case *messageHandlerCont:
			cur = cont.c
		case *LuaCont:
			next := cont.Next()
			cont.releaseUnwound(r)
			cur = next
		case *GoCont:
			next := cont.Next()
			cont.release(r)
			cur = next
		default:
			cur = cur.Next()
		}
	}
}

func releaseCont(r *Runtime, c Cont) {
	switch cont := c.(type) {
	case *LuaCont:
		cont.releaseUnwound(r)
	case *GoCont:
		cont.release(r)
	}
}

// CallContext pushes a quota context, executes f, and tears down to-be-closed values on exit.
func (t *Thread) CallContext(def RuntimeContextDef, f func() error) (ctx RuntimeContext, err error) {
	t.PushContext(def)
	t.inCallContext = true
	c, h := t.CurrentCont(), t.size()
	t.startCont = c
	protectedCallDepth := t.protectedCallDepth
	defer func() {
		t.protectedCallDepth = protectedCallDepth
		if r := recover(); r != nil {
			t.truncateCloseStack(h)
			ctx = t.PopContext()
			termErr, ok := r.(ContextTerminationError)
			if !ok {
				panic(r)
			}
			err = termErr
			return
		}
		ctx = t.PopContext()
	}()
	err = f()
	if t.Runtime.Status() == StatusKilled {
		t.truncateCloseStack(h)
		err = t.termErr
		return
	}
	err = t.cleanupCloseStack(c, h, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return
}

type closeStack struct {
	stack []Value
}

func (s closeStack) size() int {
	return len(s.stack)
}

func (s *closeStack) push(v Value) {
	s.stack = append(s.stack, v)
}

func (s *closeStack) pop() (Value, bool) {
	sz := len(s.stack)
	if sz == 0 {
		return NilValue, false
	}
	sz--
	v := s.stack[sz]
	s.stack[sz] = NilValue
	s.stack = s.stack[:sz]
	return v, true
}

func (s *closeStack) truncate(h int) int {
	sz := len(s.stack)
	if sz > h {
		clear(s.stack[h:sz])
		s.stack = s.stack[:h]
		return sz - h
	}
	return 0
}

func (t *Thread) truncateCloseStack(h int) {
	if removed := t.truncate(h); removed > 0 {
		t.ReleaseArrSize(unsafe.Sizeof(Value{}), removed)
	}
}

func (t *Thread) pushToBeClosed(v Value) error {
	if Truth(v) {
		if t.metaGet(v, metaClose).IsNil() {
			return errors.New("to be closed value missing a __close metamethod")
		}
	}
	t.RequireSize(unsafe.Sizeof(Value{}))
	t.push(v)
	return nil
}

func (t *Thread) cleanupCloseStack(c Cont, h int, err error) error {
	closeStack := &t.closeStack
	for closeStack.size() > h {
		v, _ := closeStack.pop()
		t.ReleaseSize(unsafe.Sizeof(Value{}))
		if Truth(v) {
			var args []Value
			if err == nil {
				args = []Value{v}
			} else {
				args = []Value{v, ErrorValue(err)}
			}
			closeErr, ok := metacall(t, v, metaClose, args, NewTerminationWith(c, 0, false))
			if !ok {
				err = errors.New("to be closed value missing a __close metamethod")
			} else if closeErr != nil {
				err = closeErr
			}
		}
	}
	return err
}

type messageHandlerCont struct {
	c    Cont
	err  Value
	done bool
}

func newMessageHandlerCont(c Cont) *messageHandlerCont {
	return &messageHandlerCont{c: c}
}

var _ Cont = (*messageHandlerCont)(nil)

func (c *messageHandlerCont) DebugInfo() *DebugInfo {
	return c.c.DebugInfo()
}

func (c *messageHandlerCont) Next() Cont {
	return c.c.Next()
}

func (c *messageHandlerCont) Parent() Cont {
	return c.Next()
}

func (c *messageHandlerCont) Push(_ *Runtime, v Value) {
	if !c.done {
		c.done = true
		c.err = v
	}
}

func (c *messageHandlerCont) PushEtc(r *Runtime, etc []Value) {
	if c.done || len(etc) == 0 {
		return
	}
	c.Push(r, etc[0])
}

func (c *messageHandlerCont) RunInThread(_ *Thread) (Cont, error) {
	return nil, newHandledError(c.err)
}
