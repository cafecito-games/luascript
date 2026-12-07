package runtime

import (
	"errors"
	"io"
)

// A Runtime is a Lua runtime. It contains all global state for a single-threaded
// Lua execution environment.
type Runtime struct {
	globalEnv *Table // The global table

	stringMeta *Table // Metatable for all string values
	numberMeta *Table // Metatable for all numeric values
	boolMeta   *Table // Metatable for all boolean values
	nilMeta    *Table // Metatable for nil

	Stdout        io.Writer // Optional output writer
	mainThread    *Thread   // Initialized main thread
	runningThread *Thread   // Currently executing thread (starts as mainThread)
	registry      *Table    // Runtime-local registry table

	totalRunContinuationDepth int
	totalGoFunctionCallDepth  int
	coroutineResumeDepth      int

	reservedGlobal    bool      // When true, "global" is a reserved keyword
	uncheckedBytecode bool      // When true, non-binary verified code uses unchecked accessors
	objectCounter     uint64    // Monotonic deterministic ID generator for reference values
	resetGeneration   uint64    // Incremented on thread or root resets to invalidate per-runtime caches
	randomState       [4]uint64 // xoshiro256** PRNG state owned by this runtime

	runtimeContextManager

	// Object pools used to minimize Go allocation overhead across calls.
	regPool     valuePool       // Reuses register arrays ([]Value).
	argsPool    valuePool       // Reuses argument arrays ([]Value).
	luaContPool luaContPool     // Reuses Lua continuations.
	goContPool  goContPool      // Reuses Go continuations.
	termPool    terminationPool // Reuses single-result Termination continuations.
	closurePool closurePool     // Reuses per-call Closure structs when enabled.
}

type runtimeOptions struct {
	regPoolSize       uint
	reservedGlobal    bool
	uncheckedBytecode bool
	closurePool       bool
	runtimeContextDef *RuntimeContextDef
}

var defaultRuntimeOptions = runtimeOptions{
	regPoolSize: regPoolSize,
}

// A RuntimeOption configures a Runtime.
type RuntimeOption func(*runtimeOptions)

// WithRegPoolSize sets how many released register and argument slices of the
// smallest size class a new Runtime keeps for reuse.
func WithRegPoolSize(sz uint) RuntimeOption {
	return func(rtOpts *runtimeOptions) {
		rtOpts.regPoolSize = sz
	}
}

// WithRuntimeContext pushes an initial quota context onto the new Runtime.
func WithRuntimeContext(def RuntimeContextDef) RuntimeOption {
	return func(rtOpts *runtimeOptions) {
		rtOpts.runtimeContextDef = &def
	}
}

// WithReservedGlobal makes "global" a reserved keyword in the scanner.
func WithReservedGlobal() RuntimeOption {
	return func(rtOpts *runtimeOptions) {
		rtOpts.reservedGlobal = true
	}
}

// WithUncheckedBytecode enables the unchecked run loop for verified,
// in-process compiled bytecode (binary-loaded chunks always stay checked).
func WithUncheckedBytecode() RuntimeOption {
	return func(rtOpts *runtimeOptions) {
		rtOpts.uncheckedBytecode = true
	}
}

// WithClosurePool enables per-call Closure pooling on the Runtime.
// Callers enabling this option must invoke ResetClosurePool only after all
// closures created during the prior execution are no longer reachable.
func WithClosurePool() RuntimeOption {
	return func(rtOpts *runtimeOptions) {
		rtOpts.closurePool = true
	}
}

// New returns a new pointer to a Runtime with the given stdout writer.
func New(stdout io.Writer, opts ...RuntimeOption) *Runtime {
	rtOpts := defaultRuntimeOptions
	for _, opt := range opts {
		opt(&rtOpts)
	}
	r := &Runtime{
		Stdout:            stdout,
		reservedGlobal:    rtOpts.reservedGlobal,
		uncheckedBytecode: rtOpts.uncheckedBytecode,
		regPool:           mkValuePool(rtOpts.regPoolSize),
		argsPool:          mkValuePool(rtOpts.regPoolSize),
		closurePool:       closurePool{enabled: rtOpts.closurePool},
	}
	r.globalEnv = &Table{id: r.nextID()}
	r.registry = &Table{id: r.nextID()}

	mainThread := NewThread(r)
	mainThread.status = ThreadOK
	r.mainThread = mainThread
	r.runningThread = mainThread

	r.initRoot()
	r.SeedRandom(0, 0)

	if rtOpts.runtimeContextDef != nil {
		r.PushContext(*rtOpts.runtimeContextDef)
	}

	return r
}

func (r *Runtime) nextID() uint64 {
	r.objectCounter++
	return r.objectCounter
}

// ResetObjectIDs resets the deterministic object ID counter to a known base.
func (r *Runtime) ResetObjectIDs(base uint64) {
	r.objectCounter = base
}

// ObjectIDCounter returns the current value of the monotonic object ID counter.
func (r *Runtime) ObjectIDCounter() uint64 {
	return r.objectCounter
}

// AdvanceObjectID increments the deterministic object ID counter by one.
func (r *Runtime) AdvanceObjectID() {
	r.objectCounter++
}

// ResetClosurePool clears and reclaims pooled Closure slots for reuse.
// Callers must ensure no closures from prior executions remain reachable.
func (r *Runtime) ResetClosurePool() {
	r.closurePool.reset()
}

// maxRetainedCloseStackCap bounds the closeStack backing array retained by ResetThread.
const maxRetainedCloseStackCap = 64

// ResetThread resets transient main-thread state between pooled executions.
func (r *Runtime) ResetThread() {
	r.resetGeneration++
	r.totalRunContinuationDepth = 0
	r.totalGoFunctionCallDepth = 0
	r.coroutineResumeDepth = 0
	r.resetActiveCoroutines()
	t := r.mainThread
	t.status = ThreadOK
	t.currentCont = nil
	t.caller = nil
	t.resumeCont = nil
	t.endCont = nil
	t.savedCont = nil
	t.deadErr = nil
	t.goFunctionCallDepth = 0
	t.runContinuationDepth = 0
	t.noYieldDepth = 0
	t.protectedCallDepth = 0
	t.metacallChainDepth = 0
	t.DebugHooks = DebugHooks{}
	t.truncateCloseStack(0)
	if cap(t.stack) > maxRetainedCloseStackCap {
		t.stack = nil
	}
}

func (r *Runtime) resetActiveCoroutines() {
	for cur := r.runningThread; cur != nil && cur != r.mainThread; {
		next := cur.caller
		cur.truncateCloseStack(0)
		cur.caller = nil
		cur.resumeCont = nil
		cur.savedCont = nil
		cur.currentCont = nil
		cur.status = ThreadDead
		cur = next
	}
	r.runningThread = r.mainThread
	r.coroutineResumeDepth = 0
	if r.mainThread != nil {
		r.mainThread.status = ThreadOK
		r.mainThread.caller = nil
		r.mainThread.resumeCont = nil
	}
}

// ResetGeneration returns a counter incremented whenever the runtime's thread or
// root context is reset, allowing per-runtime caches to invalidate across resets.
func (r *Runtime) ResetGeneration() uint64 {
	return r.resetGeneration + r.rootResetGeneration
}

// GlobalEnv returns the global environment of the runtime.
func (r *Runtime) GlobalEnv() *Table {
	return r.globalEnv
}

// SetGlobalEnv replaces the runtime's global environment table.
func (r *Runtime) SetGlobalEnv(env *Table) {
	r.globalEnv = env
}

// Registry returns the Value associated with key in the runtime's registry.
func (r *Runtime) Registry(key Value) Value {
	return r.registry.Get(key)
}

// SetRegistry sets the value associated with key k to v in the registry.
func (r *Runtime) SetRegistry(k, v Value) {
	r.SetTable(r.registry, k, v)
}

// MainThread returns the runtime's main thread.
func (r *Runtime) MainThread() *Thread {
	return r.mainThread
}

// RunningThread returns the thread currently executing on this runtime.
func (r *Runtime) RunningThread() *Thread {
	return r.runningThread
}

// SetStringMeta sets the runtime's string metatable.
func (r *Runtime) SetStringMeta(meta *Table) {
	r.stringMeta = meta
}

// RawMetatable returns the raw metatable for a value (ignoring '__metatable').
func (r *Runtime) RawMetatable(v Value) *Table {
	if v.IsNil() {
		return r.nilMeta
	}
	switch v.Type() {
	case StringType:
		return r.stringMeta
	case FloatType, IntType:
		return r.numberMeta
	case BoolType:
		return r.boolMeta
	case TableType:
		return v.AsTable().Metatable()
	case UserDataType:
		return v.AsUserData().Metatable()
	default:
		return nil
	}
}

// SetRawMetatable sets the metatable for value v to meta.
func (r *Runtime) SetRawMetatable(v Value, meta *Table) error {
	if v.IsNil() {
		r.nilMeta = meta
		return nil
	}
	switch v.Type() {
	case StringType:
		r.stringMeta = meta
	case FloatType, IntType:
		r.numberMeta = meta
	case BoolType:
		r.boolMeta = meta
	case TableType:
		tbl := v.AsTable()
		if tbl.frozen {
			return errTableIsReadOnly
		}
		tbl.SetMetatable(meta)
	case UserDataType:
		v.AsUserData().SetMetatable(meta)
	}
	return nil
}

// Metatable returns the metatable of v (respecting '__metatable').
func (r *Runtime) Metatable(v Value) Value {
	meta := r.RawMetatable(v)
	if meta == nil {
		return NilValue
	}
	metam := RawGet(meta, metaNames[metaMetatable])
	if !metam.IsNil() {
		return metam
	}
	return TableValue(meta)
}

// SetTable sets k => v in table t, charging CPU and any growth memory.
func (r *Runtime) SetTable(t *Table, k, v Value) {
	r.RequireCPU(1)
	t.setWithRuntime(r, k, v)
}

var (
	errTableIndexIsNil = errors.New("table index is nil")
	errTableIndexIsNaN = errors.New("table index is NaN")
	errTableIsReadOnly = errors.New("attempt to modify a read-only table")
)

// SetTableCheck sets k => v in table t, returning an error if t is frozen or k is nil/NaN.
func (r *Runtime) SetTableCheck(t *Table, k, v Value) error {
	if t.frozen {
		return errTableIsReadOnly
	}
	if k.IsNil() {
		return errTableIndexIsNil
	}
	if k.IsNaN() {
		return errTableIndexIsNaN
	}
	r.SetTable(t, k, v)
	return nil
}

func (r *Runtime) metaGetS(v Value, k string) Value {
	if id, ok := metaIDs[k]; ok {
		return r.metaGet(v, id)
	}
	meta := r.RawMetatable(v)
	if meta == nil {
		return NilValue
	}
	return meta.getStringWithRuntime(r, StringValue(k))
}

func (r *Runtime) metaGet(v Value, id metaID) Value {
	meta := r.RawMetatable(v)
	if meta == nil {
		return NilValue
	}
	return meta.metaField(r, id)
}
