package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"unsafe"

	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib"
)

const (
	perCallObjectIDBase         uint64 = 1 << 20
	maxValueDepth                      = 32
	maxCompiledCodeCacheEntries        = 256
	maxResultSliceCacheCap             = 64
)

var (
	// ErrExecutionLimitExceeded indicates a run exhausted its execution unit budget.
	ErrExecutionLimitExceeded = errors.New("execution unit limit exceeded")
	// ErrMemoryLimitExceeded indicates a run exhausted its metered memory budget.
	ErrMemoryLimitExceeded = errors.New("memory limit exceeded")
	// ErrNotCallable indicates a chunk did not return a callable Lua function.
	ErrNotCallable = errors.New("chunk did not return a function")
	// ErrNestingTooDeep indicates a Go-to-Lua or Lua-to-Go value exceeded nesting depth limits.
	ErrNestingTooDeep = errors.New("value nesting depth exceeded")
	// ErrReentrantCall indicates a Machine was invoked or reset while already executing.
	ErrReentrantCall = errors.New("reentrant VM call is not allowed")
	// ErrNilUnit indicates a nil compiled unit was passed for execution.
	ErrNilUnit = errors.New("compiled unit must not be nil")
	// ErrCanceled indicates execution was stopped because the call context was canceled.
	ErrCanceled = errors.New("execution canceled")
	// ErrVMSuspended indicates a call was attempted while a suspended execution is active.
	ErrVMSuspended = errors.New("VM has an active suspended call")
	// ErrSuspendedClosed indicates Resume was called on an inactive suspended handle.
	ErrSuspendedClosed = errors.New("suspended call is no longer active")

	globalEnvKey = rt.StringValue("_G")
)

// CanceledError wraps ErrCanceled and the underlying context.Cause.
type CanceledError struct {
	Cause error
}

func (canceledErr *CanceledError) Error() string {
	if canceledErr.Cause == nil {
		return ErrCanceled.Error()
	}
	return fmt.Sprintf("%s: %v", ErrCanceled.Error(), canceledErr.Cause)
}

func (canceledErr *CanceledError) Unwrap() []error {
	if canceledErr.Cause == nil {
		return []error{ErrCanceled}
	}
	return []error{ErrCanceled, canceledErr.Cause}
}

// LimitError reports a quota breach along with the Lua source location where execution stopped.
type LimitError struct {
	Kind      rt.TerminationKind
	Detail    string
	Source    string
	Function  string
	Line      int
	Traceback string
}

func (limitErr *LimitError) Error() string {
	base := limitErr.Unwrap()
	if base == nil {
		return limitErr.Detail
	}
	if limitErr.Source != "" && limitErr.Line > 0 {
		if limitErr.Detail != "" {
			return fmt.Sprintf("%s at %s:%d: %s", base.Error(), limitErr.Source, limitErr.Line, limitErr.Detail)
		}
		return fmt.Sprintf("%s at %s:%d", base.Error(), limitErr.Source, limitErr.Line)
	}
	if limitErr.Detail != "" {
		return fmt.Sprintf("%s: %s", base.Error(), limitErr.Detail)
	}
	return base.Error()
}

func (limitErr *LimitError) Unwrap() error {
	switch limitErr.Kind {
	case rt.TerminationCPULimit:
		return ErrExecutionLimitExceeded
	case rt.TerminationMemoryLimit:
		return ErrMemoryLimitExceeded
	default:
		return nil
	}
}

// Limits defines the per-execution resource bounds for a VM run.
type Limits struct {
	MaxSourceBytes    int
	MaxExecutionUnits uint64
	MaxMemoryBytes    uint64
}

// Usage records the metered resources consumed during a VM run.
type Usage struct {
	ExecutionUnits uint64
	MemoryBytes    uint64
}

// RuntimeError carries a Lua execution error message, traceback, and original error value.
type RuntimeError struct {
	Message   string
	Traceback string
	Value     rt.Value
}

func (runtimeErr *RuntimeError) Error() string {
	if runtimeErr.Traceback != "" {
		return fmt.Sprintf("%s\n%s", runtimeErr.Message, runtimeErr.Traceback)
	}
	return runtimeErr.Message
}

// PanicError carries a Go panic value and stack trace recovered from a host callback.
type PanicError struct {
	Value any
	Stack []byte
}

func (panicErr *PanicError) Error() string {
	return fmt.Sprintf("host callback panic: %v", panicErr.Value)
}

// HostCall provides bounded access to arguments and quota charging for host Go callbacks.
// A HostCall is valid only for the duration of the callback invocation; charges made after
// the callback returns are ignored.
type HostCall struct {
	runtime    *rt.Runtime
	machine    *Machine
	generation uint64
	ctx        context.Context
	arguments  []rt.Value
}

// NewHostCall creates a HostCall bound to runtimeInstance and arguments.
func NewHostCall(runtimeInstance *rt.Runtime, arguments []rt.Value) HostCall {
	return HostCall{
		runtime:   runtimeInstance,
		ctx:       context.Background(),
		arguments: arguments,
	}
}

// NewHostCall creates a HostCall bound to this machine's active call generation.
func (machine *Machine) NewHostCall(runtimeInstance *rt.Runtime, arguments []rt.Value) HostCall {
	ctx := machine.activeCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return HostCall{
		runtime:    runtimeInstance,
		machine:    machine,
		generation: machine.callGeneration,
		ctx:        ctx,
		arguments:  arguments,
	}
}

// Invalidate marks the HostCall as expired so subsequent quota charges are ignored.
func (call *HostCall) Invalidate() {
	if call == nil {
		return
	}
	call.runtime = nil
	call.machine = nil
	call.generation = 0
	call.ctx = nil
	call.arguments = nil
}

// Context returns the context.Context associated with the active VM call,
// or context.Background() if none was provided or the HostCall has expired.
func (call *HostCall) Context() context.Context {
	if !call.IsValid() || call.ctx == nil {
		return context.Background()
	}
	return call.ctx
}

// IsValid reports whether the HostCall is still bound to an active VM call.
func (call *HostCall) IsValid() bool {
	if call == nil || call.runtime == nil {
		return false
	}
	if call.machine != nil && (!call.machine.running || call.machine.callGeneration != call.generation) {
		return false
	}
	return true
}

// Arguments returns a detached copy of the raw runtime arguments passed by Lua.
func (call *HostCall) Arguments() []rt.Value {
	if call == nil || len(call.arguments) == 0 {
		return nil
	}
	return slices.Clone(call.arguments)
}

// ChargeExecution charges execution units to the active VM quota context.
// Charges on an expired HostCall are ignored.
func (call *HostCall) ChargeExecution(units uint64) {
	if !call.IsValid() || units == 0 {
		return
	}
	call.runtime.RequireCPU(units)
}

// ChargeMemory charges guest memory bytes to the active VM quota context.
// Charges on an expired HostCall are ignored.
func (call *HostCall) ChargeMemory(bytes uint64) {
	if !call.IsValid() || bytes == 0 {
		return
	}
	call.runtime.RequireMem(bytes)
}

// Renew resets the active execution-unit and memory budget counters for the
// current call while preserving cumulative resource usage.
// Calls on an expired HostCall are ignored.
func (call *HostCall) Renew() {
	if !call.IsValid() {
		return
	}
	call.runtime.RenewResources()
}

// HostFunc is an internal callback signature bridged into Lua GoFunctions.
type HostFunc func(call *HostCall) ([]rt.Value, error)

// ModuleLoader resolves a module name passed to Lua's require(name) into a
// precompiled compiler.Unit.
type ModuleLoader func(name string) (*compiler.Unit, error)

type machineConfig struct {
	moduleLoader      ModuleLoader
	maxModules        int
	maxRequireDepth   int
	uncheckedBytecode bool
}

// Option configures optional Machine capabilities.
type Option func(*machineConfig)

// WithModuleLoader enables Lua's require(name) global backed by loader,
// bounded by maxModules distinct modules per call and maxRequireDepth nested calls.
func WithModuleLoader(loader ModuleLoader, maxModules, maxRequireDepth int) Option {
	return func(config *machineConfig) {
		config.moduleLoader = loader
		config.maxModules = maxModules
		config.maxRequireDepth = maxRequireDepth
	}
}

type moduleCacheEntry struct {
	loading bool
	value   rt.Value
}

type baseEnvEntry struct {
	name  string
	key   rt.Value
	value rt.Value
}

type errorObserver struct {
	machine *Machine
}

func (observer *errorObserver) Continuation(_ *rt.Thread, next rt.Cont) rt.Cont {
	return &errorObserverCont{
		machine: observer.machine,
		next:    next,
	}
}

type errorObserverCont struct {
	machine *Machine
	next    rt.Cont
	errVal  rt.Value
	pushed  bool
}

func (cont *errorObserverCont) Push(_ *rt.Runtime, val rt.Value) {
	if !cont.pushed {
		cont.pushed = true
		cont.errVal = val
	}
}

func (cont *errorObserverCont) PushEtc(runtimeInstance *rt.Runtime, etc []rt.Value) {
	if !cont.pushed && len(etc) > 0 {
		cont.Push(runtimeInstance, etc[0])
	}
}

func (cont *errorObserverCont) RunInThread(thread *rt.Thread) (rt.Cont, error) {
	cont.machine.observeUncaughtError(cont.errVal, cont.next)
	cont.next.Push(thread.Runtime, cont.errVal)
	return cont.next, nil
}

func (cont *errorObserverCont) Next() rt.Cont            { return cont.next }
func (cont *errorObserverCont) Parent() rt.Cont          { return cont.next }
func (cont *errorObserverCont) DebugInfo() *rt.DebugInfo { return nil }

type callPhaseCont struct {
	machine        *Machine
	next           rt.Cont
	buildArguments func(buffer []rt.Value) ([]rt.Value, error)
	fnVal          rt.Value
	gotFn          bool
}

var _ rt.Cont = (*callPhaseCont)(nil)

func (cont *callPhaseCont) Push(_ *rt.Runtime, val rt.Value) {
	if !cont.gotFn {
		cont.gotFn = true
		cont.fnVal = val
	}
}

func (cont *callPhaseCont) PushEtc(runtimeInstance *rt.Runtime, etc []rt.Value) {
	if !cont.gotFn && len(etc) > 0 {
		cont.Push(runtimeInstance, etc[0])
	}
}

func (cont *callPhaseCont) RunInThread(thread *rt.Thread) (rt.Cont, error) {
	if _, ok := cont.fnVal.TryCallable(); !ok {
		cont.machine.activeHostError = ErrNotCallable
		return nil, nil
	}
	arguments, argErr := cont.buildArguments(cont.machine.argumentBuffer[:0])
	if argErr != nil {
		cont.machine.activeHostError = argErr
		return nil, nil
	}
	cont.machine.resultValues = cont.machine.resultValues[:0]
	calleeCont, err := rt.Continue(thread, cont.fnVal, cont.next)
	if err != nil {
		return nil, err
	}
	thread.Push(calleeCont, arguments...)
	return calleeCont, nil
}

func (cont *callPhaseCont) Next() rt.Cont            { return cont.next }
func (cont *callPhaseCont) Parent() rt.Cont          { return cont.next }
func (cont *callPhaseCont) DebugInfo() *rt.DebugInfo { return nil }

type suspendedState struct {
	cont           rt.Cont
	consumeResults func(results []rt.Value) error
}

func saturatingAddUint64(left, right uint64) uint64 {
	if sum := left + right; sum >= left {
		return sum
	}
	return ^uint64(0)
}

// Machine is a reusable, single-threaded, deterministic, quota-enforced Lua VM.
type Machine struct {
	runtime                    *rt.Runtime
	codeLoader                 *rt.Runtime
	stdlib                     *stdlib.Bundle
	baseEnvEntries             []baseEnvEntry
	baseEnvKeySet              map[string]struct{}
	baseEnvTemplate            rt.TableTemplate
	baseEnvCPU                 uint64
	baseEnvMem                 uint64
	reusableEnv                *rt.Table
	usedReusableEnv            bool
	envCell                    rt.Cell
	limits                     Limits
	moduleLoader               ModuleLoader
	maxModules                 int
	maxRequireDepth            int
	activeEnv                  *rt.Table
	activeModules              map[string]moduleCacheEntry
	requireStack               []string
	compiledCode               map[*compiler.Unit]*rt.Code
	compiledCodeOrder          []*compiler.Unit
	compiledCodeNext           int
	chunkResultBuffer          [1]rt.Value
	result1Buffer              [1]rt.Value
	argumentBuffer             [8]rt.Value
	chunkTermination           *rt.Termination
	result1Termination         *rt.Termination
	resultValues               []rt.Value
	resultTermination          *rt.Termination
	observer                   errorObserver
	runInContext               func() error
	pendingArgError            bool
	lastUncaughtWasArgError    bool
	observedArgErrorMessage    string
	pendingReturnError         error
	lastUncaughtReturnError    error
	observedReturnErrorMessage string
	observedReturnCont         rt.Cont
	observedReturnTraceback    string
	hasObservedError           bool
	needsFullReset             bool
	chunkResultDirty           bool
	result1Dirty               bool
	envCellDirty               bool
	argumentBufferUsed         int
	activeCodeBlock            *rt.Code
	activeEnvCapacity          int
	activeSkipBase             func(name string) bool
	activeBuildGlobals         func(env *rt.Table) error
	activeBuildArguments       func(buffer []rt.Value) ([]rt.Value, error)
	activeConsumeResults       func(results []rt.Value) error
	activeConsumeResult1       func(result rt.Value, hasResult bool) error
	activeHostError            error
	activeCtx                  context.Context
	activeProfiler             *callProfiler
	capturedProfile            []ProfileEntry
	capturedUsage              Usage
	callGeneration             uint64
	running                    bool
	callPhase                  callPhaseCont
	suspended                  *suspendedState
	suspendGeneration          uint64
	persistentObjectID         uint64
}

// WithUncheckedBytecode enables the unchecked run loop for verified,
// in-process compiled chunks. Binary-loaded chunks always stay bounds-checked.
func WithUncheckedBytecode(enabled bool) Option {
	return func(config *machineConfig) {
		config.uncheckedBytecode = enabled
	}
}

// New creates a new Machine with frozen standard libraries and validated limits.
func New(limits Limits) *Machine {
	return NewWithOptions(limits)
}

// NewWithOptions creates a new Machine with frozen standard libraries, validated limits,
// and optional capabilities such as module loading and runtime settings.
func NewWithOptions(limits Limits, options ...Option) *Machine {
	var config machineConfig
	for _, option := range options {
		if option != nil {
			option(&config)
		}
	}

	runtimeOptions := []rt.RuntimeOption{rt.WithClosurePool()}
	if config.uncheckedBytecode {
		runtimeOptions = append(runtimeOptions, rt.WithUncheckedBytecode())
	}
	runtimeInstance := rt.New(io.Discard, runtimeOptions...)
	bundle := stdlib.NewBundle(runtimeInstance)

	baseEnvEntries := make([]baseEnvEntry, 0, 25)
	baseEnvKeySet := make(map[string]struct{}, 25)
	for key, value, ok := bundle.BaseEnv.Next(rt.NilValue); ok && !key.IsNil(); key, value, ok = bundle.BaseEnv.Next(key) {
		keyName, isString := key.TryString()
		if isString && keyName == "_G" {
			continue
		}
		baseEnvEntries = append(baseEnvEntries, baseEnvEntry{
			name:  keyName,
			key:   key,
			value: value,
		})
		if isString {
			baseEnvKeySet[keyName] = struct{}{}
		}
	}

	machine := &Machine{
		runtime:         runtimeInstance,
		stdlib:          bundle,
		limits:          limits,
		moduleLoader:    config.moduleLoader,
		maxModules:      config.maxModules,
		maxRequireDepth: config.maxRequireDepth,
		compiledCode:    make(map[*compiler.Unit]*rt.Code),
	}
	if config.moduleLoader != nil {
		requireFunc := runtimeInstance.NewGoFunction(
			machine.requireImpl,
			"require",
			1,
			false,
			rt.NoYieldAcross,
		)
		requireFunc.SolemnlyDeclareCompliance(
			rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
		)
		baseEnvEntries = append(baseEnvEntries, baseEnvEntry{
			name:  "require",
			key:   rt.StringValue("require"),
			value: rt.FunctionValue(requireFunc),
		})
		baseEnvKeySet["require"] = struct{}{}
		machine.activeModules = make(map[string]moduleCacheEntry)
	}
	slices.SortFunc(baseEnvEntries, func(left, right baseEnvEntry) int {
		return strings.Compare(left.name, right.name)
	})
	machine.baseEnvEntries = baseEnvEntries
	machine.baseEnvKeySet = baseEnvKeySet

	savedObjectID := runtimeInstance.ObjectIDCounter()
	runtimeInstance.ResetRoot(rt.RuntimeResources{Cpu: math.MaxUint64, Memory: math.MaxUint64}, 0)
	templateTable := runtimeInstance.NewTableWithCapacity(0, len(baseEnvEntries)+1)
	for _, entry := range baseEnvEntries {
		runtimeInstance.SetTable(templateTable, entry.key, entry.value)
	}
	runtimeInstance.SetTable(templateTable, globalEnvKey, rt.TableValue(templateTable))
	baseEnvUsage := runtimeInstance.TotalUsedResources()
	machine.baseEnvCPU = baseEnvUsage.Cpu
	machine.baseEnvMem = baseEnvUsage.Memory
	machine.baseEnvTemplate = rt.NewTableTemplate(templateTable, globalEnvKey)
	machine.reusableEnv = machine.baseEnvTemplate.Clone()
	machine.envCell = rt.NewCell(rt.NilValue)
	runtimeInstance.ResetObjectIDs(savedObjectID)

	machine.observer.machine = machine
	machine.runInContext = machine.executeInContext
	machine.chunkTermination = rt.NewTermination(nil, machine.chunkResultBuffer[:], nil)
	machine.result1Termination = rt.NewTermination(nil, machine.result1Buffer[:], nil)
	machine.resultTermination = rt.NewTermination(nil, nil, &machine.resultValues)
	machine.persistentObjectID = runtimeInstance.ObjectIDCounter()
	machine.Reset(limits)
	return machine
}

func (machine *Machine) observeUncaughtError(errVal rt.Value, continuation rt.Cont) {
	machine.hasObservedError = true
	if machine.pendingArgError {
		machine.lastUncaughtWasArgError = true
		machine.observedArgErrorMessage, _ = errVal.ToString()
	} else {
		machine.lastUncaughtWasArgError = false
		machine.observedArgErrorMessage = ""
	}
	machine.pendingArgError = false

	if machine.pendingReturnError != nil {
		machine.lastUncaughtReturnError = machine.pendingReturnError
		machine.observedReturnErrorMessage, _ = errVal.ToString()
		machine.observedReturnCont = continuation
		machine.observedReturnTraceback = ""
	} else {
		machine.lastUncaughtReturnError = nil
		machine.observedReturnErrorMessage = ""
		machine.observedReturnCont = nil
		machine.observedReturnTraceback = ""
	}
	machine.pendingReturnError = nil
}

func captureInnerTrace(continuation rt.Cont) string {
	const (
		maxFrames      = 32
		maxShortSource = 59
	)
	var outermostNested *rt.Termination
	for cursor := continuation; cursor != nil; cursor = cursor.Parent() {
		if term, isTerm := cursor.(*rt.Termination); isTerm && term.DebugInfo() != nil {
			outermostNested = term
		}
	}
	if outermostNested == nil {
		return ""
	}
	var trace strings.Builder
	frames := 0
	for cursor := continuation; cursor != nil && cursor != outermostNested; cursor = cursor.Parent() {
		if frames >= maxFrames {
			trace.WriteString("\n...")
			break
		}
		if info := cursor.DebugInfo(); info != nil {
			if trace.Len() > 0 {
				trace.WriteByte('\n')
			}
			source := formatShortSource(info.Source, maxShortSource)
			if info.CurrentLine > 0 {
				source = fmt.Sprintf("%s:%d", source, info.CurrentLine)
			}
			fmt.Fprintf(&trace, "in function %s (file %s)", info.Name, source)
			frames++
		}
	}
	return trace.String()
}

func formatShortSource(source string, limit int) string {
	switch {
	case strings.HasPrefix(source, "="):
		name := source[1:]
		if len(name) > limit {
			name = name[:limit]
		}
		return name
	case strings.HasPrefix(source, "@"):
		name := source[1:]
		if len(name) > limit {
			const dots = "..."
			name = dots + name[len(name)-(limit-len(dots)):]
		}
		return name
	default:
		return source
	}
}

// BaseGlobalCount returns the number of built-in standard library globals
// (excluding _G) installed in each fresh call environment.
func (machine *Machine) BaseGlobalCount() int {
	return len(machine.baseEnvEntries)
}

// HasBaseGlobal reports whether name is a built-in standard library global
// (excluding _G) installed in each fresh call environment.
func (machine *Machine) HasBaseGlobal(name string) bool {
	_, ok := machine.baseEnvKeySet[name]
	return ok
}

// MarkPendingArgError marks that the error being returned from the active host
// callback is an uncaught host argument decoding error.
func (machine *Machine) MarkPendingArgError() {
	machine.pendingArgError = true
}

// MarkPendingReturnError marks that the error being returned from the active host
// callback is an uncaught return-value marshaling sentinel error.
func (machine *Machine) MarkPendingReturnError(err error) {
	machine.pendingReturnError = err
}

// MatchesObservedArgError reports whether err is the exact uncaught Lua runtime
// error observed for MarkPendingArgError (not replaced by a later Lua error,
// non-callable close failure, quota error, or host panic).
func (machine *Machine) MatchesObservedArgError(err error) bool {
	if !machine.lastUncaughtWasArgError {
		return false
	}
	var runtimeErr *RuntimeError
	if !errors.As(err, &runtimeErr) {
		return false
	}
	return runtimeErr.Traceback != "" && runtimeErr.Message == machine.observedArgErrorMessage
}

// MatchesObservedReturnError reports whether err is the exact uncaught Lua runtime
// error observed for MarkPendingReturnError, returning any inner nested-call
// traceback frames captured before the nested boundary and the preserved sentinel
// error (nil if not matched).
func (machine *Machine) MatchesObservedReturnError(err error) (string, error) {
	if machine.lastUncaughtReturnError == nil {
		return "", nil
	}
	var runtimeErr *RuntimeError
	if !errors.As(err, &runtimeErr) {
		return "", nil
	}
	if runtimeErr.Traceback == "" || runtimeErr.Message != machine.observedReturnErrorMessage {
		return "", nil
	}
	return machine.observedReturnTraceback, machine.lastUncaughtReturnError
}

// Limits returns the machine's active resource limits.
func (machine *Machine) Limits() Limits {
	return machine.limits
}

// IsRunning reports whether the machine is currently inside an active execution.
func (machine *Machine) IsRunning() bool {
	return machine.running
}

// IsSuspended reports whether the machine currently owns an active suspended call.
func (machine *Machine) IsSuspended() bool {
	return machine.suspended != nil
}

// IsSuspendedGeneration reports whether generation matches the currently active suspended call.
func (machine *Machine) IsSuspendedGeneration(generation uint64) bool {
	return machine.suspended != nil && machine.suspendGeneration == generation
}

// SuspendedUsage returns the cumulative metered usage for the active suspended call
// matching generation, or zero if not active.
func (machine *Machine) SuspendedUsage(generation uint64) Usage {
	if machine.suspended == nil || machine.suspendGeneration != generation {
		return Usage{}
	}
	used := machine.runtime.TotalUsedResources()
	return Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
}

// DiscardSuspended abandons the active suspended call matching generation and
// resets per-call runtime state. It is a no-op if the handle is no longer active
// or the machine is currently executing.
func (machine *Machine) DiscardSuspended(generation uint64) {
	if machine.running || machine.suspended == nil || machine.suspendGeneration != generation {
		return
	}
	machine.discardSuspended()
}

func (machine *Machine) discardSuspended() {
	if machine.suspended != nil {
		if machine.suspended.cont != nil {
			machine.runtime.ReleaseContChain(machine.suspended.cont)
		}
		machine.suspended = nil
	}
	machine.suspendGeneration++
	machine.clearPerCallState()
	machine.cleanupCallResources(false)
	machine.runtime.ResetThread()
	machine.runtime.ResetObjectIDs(perCallObjectIDBase)
	machine.runtime.ResetRoot(rt.RuntimeResources{}, 0)
}

func (machine *Machine) cleanupCallResources(detachOnError bool) {
	if detachOnError {
		if machine.usedReusableEnv {
			machine.reusableEnv = nil
		}
		machine.usedReusableEnv = false
		machine.envCell = rt.NewCell(rt.NilValue)
		machine.envCellDirty = false
		return
	}
	if machine.usedReusableEnv {
		if machine.reusableEnv != nil && machine.reusableEnv.IsDirty() {
			machine.reusableEnv.RestoreFromTemplate(machine.baseEnvTemplate)
		}
		machine.usedReusableEnv = false
	}
	if machine.envCellDirty {
		machine.envCell.Set(rt.NilValue)
		machine.envCellDirty = false
	}
	machine.runtime.ResetClosurePool()
}

func (machine *Machine) clearPerCallState() {
	machine.pendingArgError = false
	machine.pendingReturnError = nil
	machine.observedReturnCont = nil
	machine.activeCodeBlock = nil
	machine.activeEnv = nil
	if len(machine.activeModules) > 0 {
		clear(machine.activeModules)
	}
	if len(machine.requireStack) > 0 {
		machine.requireStack = machine.requireStack[:0]
	}
	machine.activeEnvCapacity = 0
	machine.activeSkipBase = nil
	machine.activeBuildGlobals = nil
	machine.activeBuildArguments = nil
	machine.activeConsumeResults = nil
	machine.activeConsumeResult1 = nil
	machine.activeHostError = nil
	machine.callPhase = callPhaseCont{}
	clear(machine.chunkResultBuffer[:])
	machine.chunkResultDirty = false
	clear(machine.result1Buffer[:])
	machine.result1Dirty = false
	clear(machine.argumentBuffer[:])
	machine.argumentBufferUsed = 0
	if len(machine.resultValues) > 0 {
		clear(machine.resultValues)
		if cap(machine.resultValues) > maxResultSliceCacheCap {
			machine.resultValues = nil
		} else {
			machine.resultValues = machine.resultValues[:0]
		}
	}
}

// Reset clears transient VM state, discards any active suspended call, resets
// deterministic IDs, and applies new resource limits.
// It is a no-op if the machine is currently executing.
func (machine *Machine) Reset(limits Limits) {
	if machine.running {
		return
	}
	if machine.suspended != nil {
		machine.discardSuspended()
	}
	machine.limits = limits
	machine.activeEnv = nil
	if len(machine.activeModules) > 0 {
		clear(machine.activeModules)
	}
	if len(machine.requireStack) > 0 {
		machine.requireStack = machine.requireStack[:0]
	}
	machine.cleanupCallResources(false)
	machine.runtime.ResetThread()
	machine.runtime.ResetObjectIDs(perCallObjectIDBase)
	machine.runtime.ResetRoot(rt.RuntimeResources{}, 0)
	machine.needsFullReset = false
}

// Runtime exposes the underlying internal runtime for value marshaling.
func (machine *Machine) Runtime() *rt.Runtime {
	return machine.runtime
}

// PersistentObjectIDRemaining returns how many object IDs remain in the
// reserved pre-call space below perCallObjectIDBase.
func (machine *Machine) PersistentObjectIDRemaining() uint64 {
	if machine.persistentObjectID >= perCallObjectIDBase {
		return 0
	}
	return perCallObjectIDBase - machine.persistentObjectID
}

// WithPersistentObjectIDs executes fn with the runtime's deterministic object ID
// counter switched to the reserved pre-call space below perCallObjectIDBase,
// then saves the updated persistent counter and restores the previous counter.
func (machine *Machine) WithPersistentObjectIDs(fn func()) {
	savedCounter := machine.runtime.ObjectIDCounter()
	machine.runtime.ResetObjectIDs(machine.persistentObjectID)
	defer func() {
		machine.persistentObjectID = machine.runtime.ObjectIDCounter()
		machine.runtime.ResetObjectIDs(savedCounter)
	}()
	fn()
}

// NewGoFunction wraps a runtime continuation callback as a compliant, no-yield-across Lua GoFunction.
func (machine *Machine) NewGoFunction(
	name string,
	callback func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error),
	opts ...rt.GoFunctionOption,
) *rt.GoFunction {
	var goFunction *rt.GoFunction
	if len(opts) == 0 {
		goFunction = machine.runtime.NewGoFunction(
			callback,
			name,
			0,
			true,
			rt.NoYieldAcross,
		)
	} else {
		allOpts := make([]rt.GoFunctionOption, 0, len(opts)+1)
		allOpts = append(allOpts, rt.NoYieldAcross)
		allOpts = append(allOpts, opts...)
		goFunction = machine.runtime.NewGoFunction(
			callback,
			name,
			0,
			true,
			allOpts...,
		)
	}
	goFunction.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
	)
	return goFunction
}

// CaptureUsage snapshots the active runtime context's metered resource usage.
// Host function wrappers call this before re-panicking so recovered panics retain
// accurate usage even when raised during to-be-closed cleanup.
func (machine *Machine) CaptureUsage() {
	used := machine.runtime.TotalUsedResources()
	machine.capturedUsage = Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
}

func (machine *Machine) captureProfile() {
	if machine.activeProfiler != nil {
		machine.capturedProfile = machine.activeProfiler.finish()
		machine.activeProfiler = nil
	}
}

// NewHostFunction wraps a HostFunc as a compliant, no-yield-across Lua GoFunction.
func (machine *Machine) NewHostFunction(name string, callback HostFunc) *rt.GoFunction {
	return machine.NewGoFunction(name, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		call := machine.NewHostCall(thread.Runtime, continuation.Etc())
		defer func() {
			call.Invalidate()
			if recovered := recover(); recovered != nil {
				machine.CaptureUsage()
				if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
					panic(recovered)
				}
				if _, isHostPanic := recovered.(*PanicError); isHostPanic {
					panic(recovered)
				}
				panic(&PanicError{
					Value: recovered,
					Stack: debug.Stack(),
				})
			}
		}()
		results, err := callback(&call)
		call.Invalidate()
		thread.CheckCanceledSync()
		if err != nil {
			return nil, err
		}
		switch len(results) {
		case 0:
			return continuation.Next(), nil
		case 1:
			return continuation.PushingNext1(thread.Runtime, results[0]), nil
		default:
			return continuation.PushingNext(thread.Runtime, results...), nil
		}
	})
}

// Eval executes a compiled chunk in a fresh call environment with optional globals.
func (machine *Machine) Eval(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	profile bool,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	consumeResults func(results []rt.Value) error,
) (usage Usage, profileEntries []ProfileEntry, err error) {
	return machine.executeGuarded(ctx, unit, randomSeed, profile, envCapacity, skipBase, buildGlobals, nil, consumeResults, nil)
}

// Call executes a compiled chunk to obtain its returned Lua function and invokes
// that function with the arguments produced by buildArguments, all within a single
// fresh environment and metered quota budget.
func (machine *Machine) Call(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	profile bool,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
) (usage Usage, profileEntries []ProfileEntry, err error) {
	return machine.executeGuarded(ctx, unit, randomSeed, profile, envCapacity, skipBase, buildGlobals, buildArguments, consumeResults, nil)
}

// Call1 executes a compiled chunk to obtain its returned Lua function and invokes
// that function with the arguments produced by buildArguments, delivering only the
// first return value (if any) to consumeResult1 without accumulating a result slice.
func (machine *Machine) Call1(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResult1 func(result rt.Value, hasResult bool) error,
) (err error) {
	_, _, err = machine.executeGuarded(ctx, unit, randomSeed, false, envCapacity, skipBase, buildGlobals, buildArguments, nil, consumeResult1)
	return err
}

func (machine *Machine) executeGuarded(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	profile bool,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
	consumeResult1 func(result rt.Value, hasResult bool) error,
) (usage Usage, profileEntries []ProfileEntry, err error) {
	if machine.running {
		return Usage{}, nil, ErrReentrantCall
	}
	if machine.suspended != nil {
		return Usage{}, nil, ErrVMSuspended
	}
	if unit == nil {
		return Usage{}, nil, ErrNilUnit
	}
	if ctx != nil && ctx.Err() != nil {
		return Usage{}, nil, &CanceledError{Cause: context.Cause(ctx)}
	}

	codeBlock, err := machine.loadOrGetCode(unit)
	if err != nil {
		return Usage{}, nil, err
	}

	// Reset per-call state right before entering the metered call.
	if machine.needsFullReset {
		machine.Reset(machine.limits)
	} else {
		machine.runtime.ResetObjectIDs(perCallObjectIDBase)
	}
	machine.runtime.SeedRandom(randomSeed, 0)
	var stopAfter func() bool
	if ctx != nil && ctx.Done() != nil {
		flag := new(atomic.Bool)
		machine.runtime.SetCancelContext(ctx, flag)
		stopAfter = context.AfterFunc(ctx, func() { flag.Store(true) })
	}
	machine.activeCtx = ctx
	machine.activeProfiler = nil
	machine.capturedProfile = nil
	machine.capturedUsage = Usage{}
	if profile {
		profiler := newCallProfiler(machine.runtime)
		machine.activeProfiler = profiler
		machine.runtime.MainThread().SetupHooks(rt.DebugHooks{
			DebugHookFlags: rt.HookFlagLine,
			LineObserver:   profiler.onLine,
		})
	}
	if machine.hasObservedError {
		machine.lastUncaughtWasArgError = false
		machine.observedArgErrorMessage = ""
		machine.lastUncaughtReturnError = nil
		machine.observedReturnErrorMessage = ""
		machine.observedReturnCont = nil
		machine.observedReturnTraceback = ""
		machine.hasObservedError = false
	}
	machine.pendingArgError = false
	machine.pendingReturnError = nil
	machine.activeCodeBlock = codeBlock
	machine.activeEnv = nil
	machine.activeSkipBase = skipBase
	machine.activeBuildGlobals = buildGlobals
	machine.activeBuildArguments = buildArguments
	machine.activeConsumeResults = consumeResults
	machine.activeConsumeResult1 = consumeResult1
	machine.activeHostError = nil
	machine.callGeneration++
	machine.running = true

	if codeBlock.UpvalueCount > 0 || buildGlobals != nil {
		capacity := envCapacity
		if skipBase == nil {
			capacity = max(capacity, len(machine.baseEnvEntries)+1)
		} else if capacity < 0 {
			capacity = 0
		}
		machine.activeEnvCapacity = capacity
	} else {
		machine.activeEnvCapacity = 0
	}

	defer func() {
		if stopAfter != nil {
			stopAfter()
			machine.runtime.ClearCancelContext()
		}
		if profile {
			machine.runtime.MainThread().SetupHooks(rt.DebugHooks{})
			machine.activeProfiler = nil
		}
		machine.activeCtx = nil
		machine.running = false
		machine.callGeneration++
		machine.pendingArgError = false
		machine.pendingReturnError = nil
		machine.observedReturnCont = nil
		machine.activeCodeBlock = nil
		machine.activeEnv = nil
		if len(machine.activeModules) > 0 {
			clear(machine.activeModules)
		}
		if len(machine.requireStack) > 0 {
			machine.requireStack = machine.requireStack[:0]
		}
		machine.activeEnvCapacity = 0
		machine.activeSkipBase = nil
		machine.activeBuildGlobals = nil
		machine.activeBuildArguments = nil
		machine.activeConsumeResults = nil
		machine.activeConsumeResult1 = nil
		machine.activeHostError = nil
		if machine.chunkResultDirty {
			machine.chunkResultBuffer[0] = rt.NilValue
			machine.chunkResultDirty = false
		}
		if machine.result1Dirty {
			machine.result1Buffer[0] = rt.NilValue
			machine.result1Dirty = false
		}
		if machine.argumentBufferUsed > 0 {
			clear(machine.argumentBuffer[:machine.argumentBufferUsed])
			machine.argumentBufferUsed = 0
		}
		if len(machine.resultValues) > 0 {
			clear(machine.resultValues)
			if cap(machine.resultValues) > maxResultSliceCacheCap {
				machine.resultValues = nil
			} else {
				machine.resultValues = machine.resultValues[:0]
			}
		}
		if recovered := recover(); recovered != nil {
			machine.needsFullReset = true
			machine.hasObservedError = false
			machine.lastUncaughtWasArgError = false
			machine.lastUncaughtReturnError = nil
			machine.observedReturnTraceback = ""
			usage = machine.capturedUsage
			profileEntries = machine.capturedProfile
			err = translatePanic(recovered)
		} else if err != nil {
			machine.needsFullReset = true
		}
		machine.cleanupCallResources(err != nil)
		machine.capturedProfile = nil
		machine.capturedUsage = Usage{}
	}()

	contextDefinition := rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    machine.limits.MaxExecutionUnits,
			Memory: machine.limits.MaxMemoryBytes,
		},
		RequiredFlags:  rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
		MessageHandler: &machine.observer,
	}

	used, callErr := machine.runtime.MainThread().CallRootContextUsage(contextDefinition, machine.runInContext)
	hostError := machine.activeHostError
	profileEntries = machine.capturedProfile

	usage = Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
	if callErr != nil {
		if machine.lastUncaughtReturnError != nil && machine.observedReturnCont != nil {
			machine.observedReturnTraceback = captureInnerTrace(machine.observedReturnCont)
			machine.observedReturnCont = nil
		}
		translated := translateRuntimeError(callErr)
		return usage, profileEntries, translated
	}
	if hostError != nil {
		return usage, profileEntries, hostError
	}
	return usage, profileEntries, nil
}

// StartEval starts executing a compiled chunk in resumable mode.
func (machine *Machine) StartEval(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	consumeResults func(results []rt.Value) error,
) (usage Usage, generation uint64, suspended bool, err error) {
	return machine.startResumable(ctx, unit, randomSeed, envCapacity, skipBase, buildGlobals, nil, consumeResults)
}

// StartCall starts executing a chunk-returned function in resumable mode.
func (machine *Machine) StartCall(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
) (usage Usage, generation uint64, suspended bool, err error) {
	return machine.startResumable(ctx, unit, randomSeed, envCapacity, skipBase, buildGlobals, buildArguments, consumeResults)
}

func (machine *Machine) startResumable(
	ctx context.Context,
	unit *compiler.Unit,
	randomSeed uint64,
	envCapacity int,
	skipBase func(name string) bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
) (usage Usage, generation uint64, suspended bool, err error) {
	if machine.running {
		return Usage{}, 0, false, ErrReentrantCall
	}
	if machine.suspended != nil {
		return Usage{}, 0, false, ErrVMSuspended
	}
	if unit == nil {
		return Usage{}, 0, false, ErrNilUnit
	}
	if ctx != nil && ctx.Err() != nil {
		return Usage{}, 0, false, &CanceledError{Cause: context.Cause(ctx)}
	}

	codeBlock, err := machine.loadOrGetCode(unit)
	if err != nil {
		return Usage{}, 0, false, err
	}

	machine.Reset(machine.limits)
	machine.runtime.SeedRandom(randomSeed, 0)
	var stopAfter func() bool
	if ctx != nil && ctx.Done() != nil {
		flag := new(atomic.Bool)
		machine.runtime.SetCancelContext(ctx, flag)
		stopAfter = context.AfterFunc(ctx, func() { flag.Store(true) })
	}
	machine.activeCtx = ctx
	machine.capturedUsage = Usage{}
	machine.pendingArgError = false
	machine.lastUncaughtWasArgError = false
	machine.observedArgErrorMessage = ""
	machine.pendingReturnError = nil
	machine.lastUncaughtReturnError = nil
	machine.observedReturnErrorMessage = ""
	machine.observedReturnCont = nil
	machine.observedReturnTraceback = ""
	machine.activeCodeBlock = codeBlock
	machine.activeEnv = nil
	if len(machine.activeModules) > 0 {
		clear(machine.activeModules)
	}
	machine.requireStack = machine.requireStack[:0]
	machine.activeSkipBase = skipBase
	machine.activeBuildGlobals = buildGlobals
	machine.activeBuildArguments = buildArguments
	machine.activeConsumeResults = consumeResults
	machine.activeHostError = nil
	machine.callGeneration++
	machine.running = true

	if codeBlock.UpvalueCount > 0 || buildGlobals != nil {
		capacity := envCapacity
		if skipBase == nil {
			capacity = max(capacity, len(machine.baseEnvEntries)+1)
		} else if capacity < 0 {
			capacity = 0
		}
		machine.activeEnvCapacity = capacity
	} else {
		machine.activeEnvCapacity = 0
	}

	isSuspended := false
	defer func() {
		if stopAfter != nil {
			stopAfter()
		}
		machine.runtime.ClearCancelContext()
		machine.activeCtx = nil
		machine.running = false
		machine.callGeneration++
		if recovered := recover(); recovered != nil {
			isSuspended = false
			machine.lastUncaughtWasArgError = false
			machine.lastUncaughtReturnError = nil
			machine.observedReturnTraceback = ""
			usage = machine.capturedUsage
			generation = 0
			suspended = false
			err = translatePanic(recovered)
		}
		if !isSuspended {
			machine.needsFullReset = true
			machine.clearPerCallState()
			machine.cleanupCallResources(err != nil)
		}
		machine.capturedUsage = Usage{}
	}()

	sliceBudget := machine.limits.MaxExecutionUnits
	hardCPU := saturatingAddUint64(sliceBudget, sliceBudget)
	contextDefinition := rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    hardCPU,
			Memory: machine.limits.MaxMemoryBytes,
		},
		RequiredFlags:    rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
		MessageHandler:   &machine.observer,
		Resumable:        true,
		SuspendCPUBudget: sliceBudget,
	}

	suspendedCont, used, callErr := machine.runtime.MainThread().StartCallContextUsage(contextDefinition, machine.startInContext)
	hostError := machine.activeHostError

	if errors.Is(callErr, rt.ErrBudgetSuspended) {
		isSuspended = true
		machine.suspendGeneration++
		machine.suspended = &suspendedState{
			cont:           suspendedCont,
			consumeResults: consumeResults,
		}
		liveUsed := machine.runtime.TotalUsedResources()
		usage = Usage{
			ExecutionUnits: liveUsed.Cpu,
			MemoryBytes:    liveUsed.Memory,
		}
		return usage, machine.suspendGeneration, true, nil
	}

	usage = Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
	if callErr != nil {
		if machine.lastUncaughtReturnError != nil && machine.observedReturnCont != nil {
			machine.observedReturnTraceback = captureInnerTrace(machine.observedReturnCont)
			machine.observedReturnCont = nil
		}
		return usage, 0, false, translateRuntimeError(callErr)
	}
	if hostError != nil {
		return usage, 0, false, hostError
	}
	return usage, 0, false, nil
}

func (machine *Machine) startInContext() (rt.Cont, error) {
	defer machine.CaptureUsage()

	var env *rt.Table
	if machine.activeCodeBlock.UpvalueCount > 0 || machine.activeBuildGlobals != nil {
		env = machine.buildCallEnv(machine.activeEnvCapacity, machine.activeSkipBase)
		machine.activeEnv = env
		if machine.activeBuildGlobals != nil {
			if err := machine.activeBuildGlobals(env); err != nil {
				machine.activeHostError = err
				return nil, nil
			}
		}
	}

	chunkClosure := rt.NewClosure(machine.runtime, machine.activeCodeBlock)
	if machine.activeCodeBlock.UpvalueCount > 0 {
		machine.envCell.Set(rt.TableValue(env))
		machine.envCellDirty = true
		chunkClosure.AddUpvalue(machine.envCell)
	}

	thread := machine.runtime.MainThread()
	var nextCont rt.Cont
	if machine.activeBuildArguments == nil {
		machine.resultValues = machine.resultValues[:0]
		nextCont = machine.resultTermination
	} else {
		machine.callPhase = callPhaseCont{
			machine:        machine,
			next:           machine.resultTermination,
			buildArguments: machine.activeBuildArguments,
		}
		nextCont = &machine.callPhase
	}

	entryCont, err := rt.Continue(thread, rt.FunctionValue(chunkClosure), nextCont)
	if err != nil {
		return nil, err
	}
	suspendedCont, err := thread.RunContinuationResumable(entryCont, true)
	if err != nil {
		return suspendedCont, err
	}
	if machine.activeHostError != nil {
		return nil, nil
	}
	if machine.activeConsumeResults != nil {
		if err := machine.activeConsumeResults(machine.resultValues); err != nil {
			machine.activeHostError = err
			return nil, nil
		}
	}
	return nil, nil
}

// Resume continues an active suspended execution with a fresh CPU slice budget.
// When done is false and err is nil, execution suspended again.
func (machine *Machine) Resume(
	ctx context.Context,
	generation uint64,
	sliceBudget uint64,
) (usage Usage, done bool, err error) {
	if machine.running {
		return Usage{}, false, ErrReentrantCall
	}
	if machine.suspended == nil || machine.suspendGeneration != generation {
		return Usage{}, true, ErrSuspendedClosed
	}
	if ctx != nil && ctx.Err() != nil {
		used := machine.runtime.TotalUsedResources()
		usage = Usage{
			ExecutionUnits: used.Cpu,
			MemoryBytes:    used.Memory,
		}
		machine.discardSuspended()
		return usage, true, &CanceledError{Cause: context.Cause(ctx)}
	}
	if sliceBudget == 0 {
		sliceBudget = machine.limits.MaxExecutionUnits
	}

	var stopAfter func() bool
	if ctx != nil && ctx.Done() != nil {
		flag := new(atomic.Bool)
		machine.runtime.SetCancelContext(ctx, flag)
		stopAfter = context.AfterFunc(ctx, func() { flag.Store(true) })
	}
	machine.activeCtx = ctx
	machine.capturedUsage = Usage{}
	machine.activeHostError = nil
	machine.callGeneration++
	machine.running = true

	stillSuspended := false
	defer func() {
		if stopAfter != nil {
			stopAfter()
		}
		machine.runtime.ClearCancelContext()
		machine.activeCtx = nil
		machine.running = false
		machine.callGeneration++
		if recovered := recover(); recovered != nil {
			stillSuspended = false
			machine.lastUncaughtWasArgError = false
			machine.lastUncaughtReturnError = nil
			machine.observedReturnTraceback = ""
			usage = machine.capturedUsage
			done = true
			err = translatePanic(recovered)
		}
		if !stillSuspended {
			machine.needsFullReset = true
			machine.suspended = nil
			machine.suspendGeneration++
			machine.clearPerCallState()
			machine.cleanupCallResources(err != nil)
		}
		machine.capturedUsage = Usage{}
	}()

	state := machine.suspended
	nextCont, used, callErr := machine.runtime.MainThread().ResumeCallContextUsage(
		sliceBudget,
		state.cont,
		func() error {
			if state.consumeResults != nil && machine.activeHostError == nil {
				if consumeErr := state.consumeResults(machine.resultValues); consumeErr != nil {
					machine.activeHostError = consumeErr
				}
			}
			return nil
		},
	)
	hostError := machine.activeHostError

	if errors.Is(callErr, rt.ErrBudgetSuspended) {
		stillSuspended = true
		state.cont = nextCont
		liveUsed := machine.runtime.TotalUsedResources()
		usage = Usage{
			ExecutionUnits: liveUsed.Cpu,
			MemoryBytes:    liveUsed.Memory,
		}
		return usage, false, nil
	}

	usage = Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
	if callErr != nil {
		if machine.lastUncaughtReturnError != nil && machine.observedReturnCont != nil {
			machine.observedReturnTraceback = captureInnerTrace(machine.observedReturnCont)
			machine.observedReturnCont = nil
		}
		return usage, true, translateRuntimeError(callErr)
	}
	if hostError != nil {
		return usage, true, hostError
	}
	return usage, true, nil
}

func (machine *Machine) executeInContext() error {
	if machine.activeProfiler != nil {
		defer func() {
			machine.CaptureUsage()
			machine.captureProfile()
		}()
	}

	var env *rt.Table
	if machine.activeCodeBlock.UpvalueCount > 0 || machine.activeBuildGlobals != nil {
		env = machine.buildCallEnv(machine.activeEnvCapacity, machine.activeSkipBase)
		machine.activeEnv = env
		if machine.activeBuildGlobals != nil {
			if err := machine.activeBuildGlobals(env); err != nil {
				machine.activeHostError = err
				return nil
			}
		}
	}

	thread := machine.runtime.MainThread()
	if machine.activeBuildArguments == nil {
		chunkClosure := rt.NewClosure(machine.runtime, machine.activeCodeBlock)
		if machine.activeCodeBlock.UpvalueCount > 0 {
			machine.envCell.Set(rt.TableValue(env))
			machine.envCellDirty = true
			chunkClosure.AddUpvalue(machine.envCell)
		}
		machine.resultValues = machine.resultValues[:0]
		if err := rt.Call(thread, rt.FunctionValue(chunkClosure), nil, machine.resultTermination); err != nil {
			return err
		}
		if machine.activeConsumeResults != nil {
			if err := machine.activeConsumeResults(machine.resultValues); err != nil {
				machine.activeHostError = err
				return nil
			}
		}
		return nil
	}

	var functionValue rt.Value
	if target := machine.activeCodeBlock.StatelessCallTarget(); target != nil &&
		machine.activeProfiler == nil &&
		machine.runtime.HasHeadroom(target.OuterCPU, target.OuterPeakMem) {
		machine.runtime.RequireMem(target.OuterClosureMem + target.OuterFrameMem)
		machine.runtime.AdvanceObjectID()
		machine.runtime.RequireCPU(target.OuterCPU)
		innerClosure := rt.NewClosure(machine.runtime, target.Inner)
		if target.NeedsEnvUpvalue {
			machine.envCell.Set(rt.TableValue(env))
			machine.envCellDirty = true
			innerClosure.AddUpvalue(machine.envCell)
		}
		machine.runtime.ReleaseMem(target.OuterFrameMem)
		functionValue = rt.FunctionValue(innerClosure)
	} else {
		chunkClosure := rt.NewClosure(machine.runtime, machine.activeCodeBlock)
		if machine.activeCodeBlock.UpvalueCount > 0 {
			machine.envCell.Set(rt.TableValue(env))
			machine.envCellDirty = true
			chunkClosure.AddUpvalue(machine.envCell)
		}
		machine.chunkTermination.Reset()
		machine.chunkResultDirty = true
		if err := rt.Call(thread, rt.FunctionValue(chunkClosure), nil, machine.chunkTermination); err != nil {
			return err
		}
		functionValue = machine.chunkTermination.Get(0)
		if _, ok := functionValue.TryCallable(); !ok {
			machine.activeHostError = ErrNotCallable
			return nil
		}
	}

	arguments, argErr := machine.activeBuildArguments(machine.argumentBuffer[:0])
	if argErr != nil {
		clear(machine.argumentBuffer[:])
		machine.activeHostError = argErr
		return nil
	}
	if len(arguments) > 0 && &arguments[0] == &machine.argumentBuffer[0] {
		machine.argumentBufferUsed = len(arguments)
	}

	if machine.activeConsumeResult1 != nil {
		machine.result1Termination.Reset()
		if err := rt.Call(thread, functionValue, arguments, machine.result1Termination); err != nil {
			return err
		}
		hasResult := machine.result1Termination.PushCount() > 0
		var resultVal rt.Value
		if hasResult {
			resultVal = machine.result1Buffer[0]
			machine.result1Dirty = true
		}
		if err := machine.activeConsumeResult1(resultVal, hasResult); err != nil {
			machine.activeHostError = err
			return nil
		}
		return nil
	}

	machine.resultValues = machine.resultValues[:0]
	if err := rt.Call(thread, functionValue, arguments, machine.resultTermination); err != nil {
		return err
	}
	if machine.activeConsumeResults != nil {
		if err := machine.activeConsumeResults(machine.resultValues); err != nil {
			machine.activeHostError = err
			return nil
		}
	}
	return nil
}

func (machine *Machine) buildCallEnv(recordCount int, skipBase func(name string) bool) *rt.Table {
	if skipBase == nil && rt.HashSlotCapacity(recordCount) == machine.baseEnvTemplate.HashSlotCount() {
		machine.runtime.RequireMem(machine.baseEnvMem)
		machine.runtime.RequireCPU(machine.baseEnvCPU)
		env := machine.runtime.PrepareReusedFromTemplate(machine.reusableEnv, machine.baseEnvTemplate)
		machine.reusableEnv = env
		machine.usedReusableEnv = true
		return env
	}
	env := machine.runtime.NewTableWithCapacity(0, recordCount)
	if skipBase == nil {
		for _, entry := range machine.baseEnvEntries {
			machine.runtime.SetTable(env, entry.key, entry.value)
		}
		machine.runtime.SetTable(env, globalEnvKey, rt.TableValue(env))
		return env
	}
	for _, entry := range machine.baseEnvEntries {
		if !skipBase(entry.name) {
			machine.runtime.SetTable(env, entry.key, entry.value)
		}
	}
	if !skipBase("_G") {
		machine.runtime.SetTable(env, globalEnvKey, rt.TableValue(env))
	}
	return env
}

func (machine *Machine) loadOrGetCode(unit *compiler.Unit) (codeBlock *rt.Code, err error) {
	if unit == nil {
		return nil, ErrNilUnit
	}
	if cached, ok := machine.compiledCode[unit]; ok {
		return cached, nil
	}

	// Load and verify the immutable bytecode unit once in an isolated loader runtime
	// so it never consumes per-call quota or perturbs per-call deterministic object IDs.
	if machine.codeLoader == nil {
		machine.codeLoader = rt.New(io.Discard)
	}
	machine.codeLoader.ResetRoot(rt.RuntimeResources{}, 0)
	machine.codeLoader.ResetObjectIDs(1)
	defer func() {
		if recovered := recover(); recovered != nil {
			codeBlock = nil
			err = fmt.Errorf("failed to load compiled unit %q: %v", unit.Name, recovered)
		}
	}()

	closure := machine.codeLoader.LoadLuaUnitWithOrigin(unit.Code, rt.NilValue, unit.FromBinary)
	machine.cacheCompiledCode(unit, closure.Code)
	return closure.Code, nil
}

func (machine *Machine) resolveModule(name string) (unit *compiler.Unit, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			machine.CaptureUsage()
			if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
				panic(recovered)
			}
			if _, isHostPanic := recovered.(*PanicError); isHostPanic {
				panic(recovered)
			}
			panic(&PanicError{
				Value: recovered,
				Stack: debug.Stack(),
			})
		}
	}()
	return machine.moduleLoader(name)
}

func (machine *Machine) requireImpl(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
	if err := continuation.Check1Arg(); err != nil {
		return nil, err
	}
	name, err := continuation.StringArg(0)
	if err != nil {
		return nil, err
	}
	thread.RequireCPU(1 + uint64(len(name)/64))

	if entry, exists := machine.activeModules[name]; exists {
		if entry.loading {
			start := max(slices.Index(machine.requireStack, name), 0)
			var chain strings.Builder
			for _, moduleName := range machine.requireStack[start:] {
				chain.WriteString(moduleName)
				chain.WriteString(" -> ")
			}
			chain.WriteString(name)
			return nil, fmt.Errorf("circular require detected: %s", chain.String())
		}
		return continuation.PushingNext1(thread.Runtime, entry.value), nil
	}

	if machine.maxModules > 0 && len(machine.activeModules) >= machine.maxModules {
		return nil, fmt.Errorf("module limit exceeded (max %d)", machine.maxModules)
	}
	if machine.maxRequireDepth > 0 && len(machine.requireStack) >= machine.maxRequireDepth {
		return nil, fmt.Errorf("require depth limit exceeded (max %d)", machine.maxRequireDepth)
	}

	unit, err := machine.resolveModule(name)
	if err != nil {
		return nil, fmt.Errorf("module '%s' not found: %s", name, err.Error())
	}
	if unit == nil {
		return nil, fmt.Errorf("module '%s' not found", name)
	}

	codeBlock, err := machine.loadOrGetCode(unit)
	if err != nil {
		return nil, fmt.Errorf("module '%s' failed to load: %s", name, err.Error())
	}

	thread.RequireCPU(uint64(codeBlock.CodeLen()) + uint64(codeBlock.ConstCount()) + 1)
	thread.RequireBytes(len(name))
	thread.RequireSize(unsafe.Sizeof(moduleCacheEntry{}))

	moduleClosure := rt.NewClosure(thread.Runtime, codeBlock)
	if codeBlock.UpvalueCount > 0 {
		if machine.activeEnv == nil {
			machine.activeEnv = machine.buildCallEnv(machine.activeEnvCapacity, machine.activeSkipBase)
		}
		moduleClosure.AddUpvalue(rt.NewCell(rt.TableValue(machine.activeEnv)))
	}

	if machine.activeModules == nil {
		machine.activeModules = make(map[string]moduleCacheEntry)
	}
	machine.activeModules[name] = moduleCacheEntry{loading: true}
	machine.requireStack = append(machine.requireStack, name)
	defer func() {
		machine.requireStack = machine.requireStack[:len(machine.requireStack)-1]
	}()

	term := rt.NewTerminationWith(continuation, 1, false)
	if err := rt.Call(thread, rt.FunctionValue(moduleClosure), []rt.Value{rt.StringValue(name)}, term); err != nil {
		delete(machine.activeModules, name)
		return nil, err
	}

	resultValue := term.Get(0)
	if resultValue.IsNil() {
		resultValue = rt.BoolValue(true)
	}
	machine.activeModules[name] = moduleCacheEntry{
		loading: false,
		value:   resultValue,
	}
	return continuation.PushingNext1(thread.Runtime, resultValue), nil
}

func (machine *Machine) cacheCompiledCode(unit *compiler.Unit, codeBlock *rt.Code) {
	if len(machine.compiledCodeOrder) < maxCompiledCodeCacheEntries {
		machine.compiledCodeOrder = append(machine.compiledCodeOrder, unit)
	} else {
		evicted := machine.compiledCodeOrder[machine.compiledCodeNext]
		delete(machine.compiledCode, evicted)
		machine.compiledCodeOrder[machine.compiledCodeNext] = unit
		machine.compiledCodeNext = (machine.compiledCodeNext + 1) % maxCompiledCodeCacheEntries
	}
	machine.compiledCode[unit] = codeBlock
}

func translatePanic(recovered any) error {
	if panicErr, ok := recovered.(*PanicError); ok {
		return panicErr
	}
	if termErr, ok := recovered.(rt.ContextTerminationError); ok {
		switch termErr.Kind() {
		case rt.TerminationCPULimit, rt.TerminationMemoryLimit:
			return &LimitError{
				Kind:      termErr.Kind(),
				Detail:    termErr.Error(),
				Source:    termErr.Source(),
				Function:  termErr.Function(),
				Line:      termErr.Line(),
				Traceback: termErr.Traceback(),
			}
		case rt.TerminationCanceled:
			return &CanceledError{Cause: termErr.Cause()}
		default:
			return &RuntimeError{Message: termErr.Error()}
		}
	}
	return &RuntimeError{Message: fmt.Sprintf("internal VM panic: %v", recovered)}
}

func translateRuntimeError(err error) error {
	if termErr, ok := errors.AsType[rt.ContextTerminationError](err); ok {
		return translatePanic(termErr)
	}
	if rtErr, ok := errors.AsType[*rt.Error](err); ok {
		errVal := rtErr.Value()
		message, _ := errVal.ToString()
		return &RuntimeError{
			Message:   message,
			Traceback: rtErr.Traceback(),
			Value:     errVal,
		}
	}
	return &RuntimeError{Message: err.Error()}
}

// MaxValueDepth returns the nesting limit for Go<->Lua value marshaling.
func MaxValueDepth() int {
	return maxValueDepth
}
