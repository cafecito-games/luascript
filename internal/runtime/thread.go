package runtime

import (
	"errors"
	"reflect"
	"strings"
	"unsafe"
)

// ThreadStatus is the status of a Lua thread.
type ThreadStatus uint

// Available statuses for threads.
const (
	ThreadOK        ThreadStatus = 0 // Running thread
	ThreadSuspended ThreadStatus = 1 // Thread is suspended
	ThreadNormal    ThreadStatus = 2 // Thread resumed another coroutine and is waiting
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

	caller     *Thread
	resumeCont *resumeCont
	endCont    *coroutineEndCont
	savedCont  Cont
	deadErr    error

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

// IsYieldable reports whether the thread can currently yield.
func (t *Thread) IsYieldable() bool {
	return !t.IsMain() && t.noYieldDepth == 0 && t.runContinuationDepth == 0
}

func isProtectedCont(c Cont) bool {
	switch x := c.(type) {
	case *protectedCall, *protectedCallErrorCont:
		return true
	case *Termination:
		return x.parent != nil && isProtectedCont(x.parent)
	default:
		return false
	}
}

// IsProtectedError reports whether an error raised at continuation c on thread t
// will be caught by a pcall/xpcall frame or coroutine.resume boundary rather than
// escaping uncaught to the top-level caller.
func (t *Thread) IsProtectedError(c Cont) bool {
	currentThread := t
	currentCont := c
	for currentThread != nil && currentCont != nil {
		for cursor := currentCont.Parent(); cursor != nil; cursor = cursor.Parent() {
			if isProtectedCont(cursor) {
				return true
			}
		}
		if currentThread.resumeCont == nil {
			return !currentThread.IsMain()
		}
		if !currentThread.resumeCont.isWrap {
			return true
		}
		currentCont = currentThread.resumeCont
		currentThread = currentThread.caller
	}
	return false
}

const maxErrorsInMessageHandler = 10

var errErrorInMessageHandler = StringValue("error in error handling")

// ErrBudgetSuspended is returned by RunContinuationResumable when a resumable
// execution pauses at a safe point after reaching its execution-unit slice budget.
var ErrBudgetSuspended = errors.New("execution suspended at budget boundary")

// CanSuspend reports whether the runtime is at a safe suspension point where no
// Go call frames sit below the outermost continuation loop.
func (t *Thread) CanSuspend() bool {
	return t.resumable && t.totalRunContinuationDepth == 1 && t.totalGoFunctionCallDepth == 0
}

// RunContinuation runs the continuation c in the thread until completion or error.
func (t *Thread) RunContinuation(c Cont) error {
	_, err := t.runContinuation(c, true)
	return err
}

// RunContinuationResumable runs the continuation c in the thread until completion,
// safe-point budget suspension, or error.
func (t *Thread) RunContinuationResumable(c Cont, isCall bool) (Cont, error) {
	return t.runContinuation(c, isCall)
}

func (t *Thread) runContinuation(c Cont, isCall bool) (suspended Cont, err error) {
	if t.runContinuationDepth >= maxRunContinuationDepth {
		return nil, errors.New("stack overflow")
	}

	current := t.currentCont
	var stop Cont
	if current != nil && c != nil {
		stop = c.Next()
	}
	savedGoDepth := t.goFunctionCallDepth
	savedTotalGoDepth := t.totalGoFunctionCallDepth
	savedNoYieldDepth := t.noYieldDepth
	var activeThread *Thread
	var activeGoDepth int
	var activeNoYieldDepth int
	t.runContinuationDepth++
	t.totalRunContinuationDepth++
	defer func() {
		if r := recover(); r != nil {
			t.goFunctionCallDepth = savedGoDepth
			t.totalGoFunctionCallDepth = savedTotalGoDepth
			t.noYieldDepth = savedNoYieldDepth
			if activeThread != nil && activeThread != t {
				activeThread.goFunctionCallDepth = activeGoDepth
				activeThread.noYieldDepth = activeNoYieldDepth
			}
			t.runContinuationDepth--
			t.totalRunContinuationDepth--
			if termErr, ok := r.(ContextTerminationError); ok {
				activeCont := t.currentCont
				if t.runningThread != nil && t.runningThread.currentCont != nil {
					activeCont = t.runningThread.currentCont
				}
				termErr = attachTerminationLocation(termErr, activeCont)
				t.currentCont = current
				panic(termErr)
			}
			t.currentCont = current
			panic(r)
		}
		t.runContinuationDepth--
		t.totalRunContinuationDepth--
		t.currentCont = current
	}()

	var next Cont
	if isCall {
		_ = t.triggerCall(t, c)
	}
	for c != nil {
		active := t.runningThread
		active.currentCont = c
		if active != t {
			activeThread = active
			activeGoDepth = active.goFunctionCallDepth
			activeNoYieldDepth = active.noYieldDepth
		} else {
			activeThread = nil
		}
		if active.resumable && active.ShouldSuspend() && active.CanSuspend() {
			active.CheckCanceled()
			return c, ErrBudgetSuspended
		}
		next, err = c.RunInThread(active)
		if err != nil {
			if errors.Is(err, ErrBudgetSuspended) {
				return next, ErrBudgetSuspended
			}
			next, err = active.contAfterError(c, err, stop)
			if err != nil {
				return nil, err
			}
		}
		c = next
	}
	return nil, nil
}

func (t *Thread) contAfterError(c Cont, err error, stop Cont) (Cont, error) {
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
		t.currentCont = p
		releaseUnwoundConts(t.Runtime, c, p)
		return p.caught(t, rtErr), nil
	}
	if t.resumeCont != nil && t.runContinuationDepth == 0 {
		rtErr.captureTraceback(c)
		releaseUnwoundConts(t.Runtime, c, t.endCont)
		rc := t.resumeCont
		caller := t.caller
		rtErr = ToError(t.cleanupCloseStack(t.endCont, 0, rtErr))
		t.resumeCont = nil
		t.caller = nil
		t.status = ThreadDead
		t.deadErr = rtErr
		t.savedCont = nil
		t.currentCont = nil
		t.coroutineResumeDepth--
		caller.status = ThreadOK
		t.runningThread = caller
		if rc.isWrap {
			propagated := &Error{
				message: rtErr.message,
				lineno:  rtErr.lineno,
				source:  rtErr.source,
				trace:   rtErr.trace,
			}
			if propagated.lineno == 0 {
				propagated.lineno = -1
			}
			return caller.contAfterError(rc, propagated, stop)
		}
		next := rc.next
		rc.release(caller.Runtime)
		next.Push(caller.Runtime, BoolValue(false))
		next.Push(caller.Runtime, ErrorValue(rtErr))
		return next, nil
	}
	rtErr.captureTraceback(c)
	releaseUnwoundConts(t.Runtime, c, stop)
	return nil, rtErr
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
	case *resumeCont:
		y, ok := b.(*resumeCont)
		return ok && x == y
	case *coroutineEndCont:
		y, ok := b.(*coroutineEndCont)
		return ok && x == y
	default:
		ta := reflect.TypeOf(a)
		return ta == reflect.TypeOf(b) && ta.Comparable() && a == b
	}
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
		case *protectedCall:
			next := cont.Next()
			cont.release(r)
			cur = next
		case *resumeCont:
			next := cont.Next()
			cont.release(r)
			cur = next
		case *coroutineEndCont:
			next := cont.Next()
			cont.releaseResults(r)
			cur = next
		default:
			cur = cur.Next()
		}
	}
}

// ReleaseContChain releases all pooled continuations reachable from c.
func (r *Runtime) ReleaseContChain(c Cont) {
	releaseUnwoundConts(r, c, nil)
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
			termErr, ok := r.(ContextTerminationError)
			if ok {
				activeCont := t.CurrentCont()
				if t.runningThread != nil && t.runningThread.currentCont != nil {
					activeCont = t.runningThread.currentCont
				}
				termErr = attachTerminationLocation(termErr, activeCont)
			}
			t.resetActiveCoroutines()
			t.truncateCloseStack(h)
			ctx = t.PopContext()
			if !ok {
				panic(r)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		ctx = t.PopContext()
	}()
	err = f()
	if t.Runtime.Status() == StatusKilled {
		termErr := attachTerminationLocation(t.termErr, t.CurrentCont())
		t.truncateCloseStack(h)
		err = termErr
		return
	}
	err = t.cleanupCloseStack(c, h, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return
}

// CallContextUsage is like CallContext, but returns only the popped context's
// total used resources without allocating a detached RuntimeContext snapshot.
func (t *Thread) CallContextUsage(definition RuntimeContextDef, fn func() error) (used RuntimeResources, err error) {
	t.PushContext(definition)
	t.inCallContext = true
	startCont, closeStackHeight := t.CurrentCont(), t.size()
	t.startCont = startCont
	protectedCallDepth := t.protectedCallDepth
	defer func() {
		t.protectedCallDepth = protectedCallDepth
		if recovered := recover(); recovered != nil {
			termErr, ok := recovered.(ContextTerminationError)
			if ok {
				activeCont := t.CurrentCont()
				if t.runningThread != nil && t.runningThread.currentCont != nil {
					activeCont = t.runningThread.currentCont
				}
				termErr = attachTerminationLocation(termErr, activeCont)
			}
			t.resetActiveCoroutines()
			t.truncateCloseStack(closeStackHeight)
			used, _ = t.PopContextUsage()
			if !ok {
				panic(recovered)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		used, _ = t.PopContextUsage()
	}()
	err = fn()
	if t.Runtime.Status() == StatusKilled {
		termErr := attachTerminationLocation(t.termErr, t.CurrentCont())
		t.truncateCloseStack(closeStackHeight)
		err = termErr
		return
	}
	err = t.cleanupCloseStack(startCont, closeStackHeight, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return
}

// CallRootContextUsage is a single-frame fast path for CallContextUsage when
// executing directly on a clean unlimited root context. It configures and
// restores the root frame in place without pushing onto or popping from the
// parent context stack, falling back to CallContextUsage otherwise.
func (t *Thread) CallRootContextUsage(definition RuntimeContextDef, fn func() error) (used RuntimeResources, err error) {
	if len(t.parents) != 0 || t.view != nil ||
		t.hardLimits != (RuntimeResources{}) || t.softLimits != (RuntimeResources{}) ||
		t.requiredFlags != 0 || t.stopLevel != 0 || t.Runtime.status != StatusLive {
		return t.CallContextUsage(definition, fn)
	}
	t.beginRootCallContext(definition)
	startCont, closeStackHeight := t.CurrentCont(), t.size()
	t.startCont = startCont
	protectedCallDepth := t.protectedCallDepth
	defer func() {
		t.protectedCallDepth = protectedCallDepth
		if recovered := recover(); recovered != nil {
			termErr, ok := recovered.(ContextTerminationError)
			if ok {
				activeCont := t.CurrentCont()
				if t.runningThread != nil && t.runningThread.currentCont != nil {
					activeCont = t.runningThread.currentCont
				}
				termErr = attachTerminationLocation(termErr, activeCont)
			}
			t.resetActiveCoroutines()
			t.truncateCloseStack(closeStackHeight)
			used = t.endRootCallContext()
			if !ok {
				panic(recovered)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		used = t.endRootCallContext()
	}()
	err = fn()
	if t.Runtime.Status() == StatusKilled {
		termErr := attachTerminationLocation(t.termErr, t.CurrentCont())
		t.truncateCloseStack(closeStackHeight)
		err = termErr
		return
	}
	err = t.cleanupCloseStack(startCont, closeStackHeight, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return
}

// StartCallContext pushes a quota context and runs f. If f returns ErrBudgetSuspended,
// the quota context, close stack, and protected call depth remain live so execution
// can be resumed via ResumeCallContext or abandoned by resetting the runtime.
func (t *Thread) StartCallContext(
	def RuntimeContextDef,
	f func() (Cont, error),
) (suspended Cont, ctx RuntimeContext, err error) {
	t.PushContext(def)
	t.inCallContext = true
	c, h := t.CurrentCont(), t.size()
	t.startCont = c
	protectedCallDepth := t.protectedCallDepth
	isSuspended := false
	defer func() {
		if isSuspended {
			return
		}
		t.protectedCallDepth = protectedCallDepth
		if r := recover(); r != nil {
			t.resetActiveCoroutines()
			t.truncateCloseStack(h)
			ctx = t.PopContext()
			termErr, ok := r.(ContextTerminationError)
			if !ok {
				panic(r)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		ctx = t.PopContext()
	}()
	suspended, err = f()
	if errors.Is(err, ErrBudgetSuspended) && t.Runtime.Status() != StatusKilled {
		isSuspended = true
		return suspended, nil, ErrBudgetSuspended
	}
	if t.Runtime.Status() == StatusKilled {
		t.truncateCloseStack(h)
		err = t.termErr
		return nil, nil, err
	}
	err = t.cleanupCloseStack(c, h, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return nil, nil, err
}

// ResumeCallContext refreshes the active resumable context's CPU slice budget and
// continues executing cont. If execution suspends again, the context remains live.
func (t *Thread) ResumeCallContext(
	sliceBudget uint64,
	cont Cont,
	onComplete func() error,
) (suspended Cont, ctx RuntimeContext, err error) {
	c := t.startCont
	isSuspended := false
	defer func() {
		if isSuspended {
			return
		}
		t.protectedCallDepth = 0
		if r := recover(); r != nil {
			t.resetActiveCoroutines()
			t.truncateCloseStack(0)
			ctx = t.PopContext()
			termErr, ok := r.(ContextTerminationError)
			if !ok {
				panic(r)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		ctx = t.PopContext()
	}()
	t.RefreshCPUForResume(sliceBudget)
	t.CheckCanceled()
	suspended, err = t.RunContinuationResumable(cont, false)
	if errors.Is(err, ErrBudgetSuspended) && t.Runtime.Status() != StatusKilled {
		isSuspended = true
		return suspended, nil, ErrBudgetSuspended
	}
	if t.Runtime.Status() == StatusKilled {
		t.truncateCloseStack(0)
		err = t.termErr
		return nil, nil, err
	}
	err = t.cleanupCloseStack(c, 0, err)
	if err == nil && onComplete != nil {
		err = onComplete()
	}
	if err != nil {
		t.setStatus(StatusError)
	}
	return nil, nil, err
}

// StartCallContextUsage is like StartCallContext, but returns only the popped
// context's total used resources when the call completes without suspending.
func (t *Thread) StartCallContextUsage(
	definition RuntimeContextDef,
	fn func() (Cont, error),
) (suspended Cont, used RuntimeResources, err error) {
	t.PushContext(definition)
	t.inCallContext = true
	startCont, closeStackHeight := t.CurrentCont(), t.size()
	t.startCont = startCont
	protectedCallDepth := t.protectedCallDepth
	isSuspended := false
	defer func() {
		if isSuspended {
			return
		}
		t.protectedCallDepth = protectedCallDepth
		if recovered := recover(); recovered != nil {
			t.resetActiveCoroutines()
			t.truncateCloseStack(closeStackHeight)
			used, _ = t.PopContextUsage()
			termErr, ok := recovered.(ContextTerminationError)
			if !ok {
				panic(recovered)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		used, _ = t.PopContextUsage()
	}()
	suspended, err = fn()
	if errors.Is(err, ErrBudgetSuspended) && t.Runtime.Status() != StatusKilled {
		isSuspended = true
		return suspended, RuntimeResources{}, ErrBudgetSuspended
	}
	if t.Runtime.Status() == StatusKilled {
		t.truncateCloseStack(closeStackHeight)
		err = t.termErr
		return nil, RuntimeResources{}, err
	}
	err = t.cleanupCloseStack(startCont, closeStackHeight, err)
	if err != nil {
		t.setStatus(StatusError)
	}
	return nil, RuntimeResources{}, err
}

// ResumeCallContextUsage is like ResumeCallContext, but returns only the popped
// context's total used resources when the resumed call completes.
func (t *Thread) ResumeCallContextUsage(
	sliceBudget uint64,
	cont Cont,
	onComplete func() error,
) (suspended Cont, used RuntimeResources, err error) {
	c := t.startCont
	isSuspended := false
	defer func() {
		if isSuspended {
			return
		}
		t.protectedCallDepth = 0
		if r := recover(); r != nil {
			t.resetActiveCoroutines()
			t.truncateCloseStack(0)
			used, _ = t.PopContextUsage()
			termErr, ok := r.(ContextTerminationError)
			if !ok {
				panic(r)
			}
			err = termErr
			return
		}
		if t.runningThread != t.mainThread {
			t.resetActiveCoroutines()
		}
		used, _ = t.PopContextUsage()
	}()
	t.RefreshCPUForResume(sliceBudget)
	t.CheckCanceled()
	suspended, err = t.RunContinuationResumable(cont, false)
	if errors.Is(err, ErrBudgetSuspended) && t.Runtime.Status() != StatusKilled {
		isSuspended = true
		return suspended, RuntimeResources{}, ErrBudgetSuspended
	}
	if t.Runtime.Status() == StatusKilled {
		t.truncateCloseStack(0)
		err = t.termErr
		return nil, RuntimeResources{}, err
	}
	err = t.cleanupCloseStack(c, 0, err)
	if err == nil && onComplete != nil {
		err = onComplete()
	}
	if err != nil {
		t.setStatus(StatusError)
	}
	return nil, RuntimeResources{}, err
}

func attachTerminationLocation(termErr ContextTerminationError, c Cont) ContextTerminationError {
	if c == nil || termErr.source != "" || termErr.traceback != "" {
		return termErr
	}
	for cursor := c; cursor != nil; {
		if luaCont, ok := cursor.(*LuaCont); ok {
			if info := luaCont.DebugInfo(); info != nil {
				termErr.source = shortSource(info.Source)
				termErr.function = info.Name
				if info.CurrentLine > 0 {
					termErr.line = int(info.CurrentLine)
				}
			}
			break
		}
		switch cont := cursor.(type) {
		case *Termination:
			cursor = cont.parent
		case *messageHandlerCont:
			cursor = cont.c
		default:
			cursor = cursor.Parent()
		}
	}

	const maxFrames = 32
	var trace strings.Builder
	cursor := c
	for range maxFrames {
		if cursor == nil {
			break
		}
		if info := cursor.DebugInfo(); info != nil {
			if trace.Len() > 0 {
				trace.WriteByte('\n')
			}
			trace.WriteString(formatTraceFrame(info))
		}
		cursor = cursor.Parent()
	}
	if cursor != nil {
		trace.WriteString("\n...")
	}
	termErr.traceback = trace.String()
	return termErr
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
	if c.err.IsNil() {
		return nil, newHandledError(StringValue("<no error object>"))
	}
	return nil, newHandledError(c.err)
}
