package vm

import (
	"errors"
	"fmt"
	"io"
	"math/bits"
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

	runtimeValueSizeBytes = uint64(unsafe.Sizeof(rt.Value{}))
	tableArrayHeaderBytes = uint64(unsafe.Sizeof(struct {
		values []rt.Value
		length uintptr
	}{}))
	tableHashHeaderBytes = uint64(unsafe.Sizeof(struct {
		slots      []byte
		nextFree   uintptr
		base       uint8
		metaAbsent uint32
	}{}))
	tableHashSlotBytes = uint64(unsafe.Sizeof(struct {
		key, value rt.Value
		next       uintptr
	}{}))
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

	globalEnvKey = rt.StringValue("_G")
)

// Limits defines the per-execution resource bounds for a VM run.
type Limits struct {
	MaxExecutionUnits uint64
	MaxMemoryBytes    uint64
}

// Usage records the metered resources consumed during a VM run.
type Usage struct {
	ExecutionUnits uint64
	MemoryBytes    uint64
}

// RuntimeError carries a Lua execution error message and traceback.
type RuntimeError struct {
	Message   string
	Traceback string
}

func (runtimeErr *RuntimeError) Error() string {
	if runtimeErr.Traceback != "" {
		return fmt.Sprintf("%s\n%s", runtimeErr.Message, runtimeErr.Traceback)
	}
	return runtimeErr.Message
}

// HostCall provides bounded access to arguments and quota charging for host Go callbacks.
type HostCall struct {
	runtime   *rt.Runtime
	arguments []rt.Value
}

// NewHostCall creates a HostCall bound to runtimeInstance and arguments.
func NewHostCall(runtimeInstance *rt.Runtime, arguments []rt.Value) HostCall {
	return HostCall{
		runtime:   runtimeInstance,
		arguments: arguments,
	}
}

// Arguments returns the raw runtime arguments passed by Lua.
func (call *HostCall) Arguments() []rt.Value {
	return call.arguments
}

// ChargeExecution charges execution units to the active VM quota context.
func (call *HostCall) ChargeExecution(units uint64) {
	if units > 0 {
		call.runtime.RequireCPU(units)
	}
}

// ChargeMemory charges guest memory bytes to the active VM quota context.
func (call *HostCall) ChargeMemory(bytes uint64) {
	if bytes > 0 {
		call.runtime.RequireMem(bytes)
	}
}

// HostFunc is an internal callback signature bridged into Lua GoFunctions.
type HostFunc func(call *HostCall) ([]rt.Value, error)

// Machine is a reusable, single-threaded, deterministic, quota-enforced Lua VM.
type Machine struct {
	runtime                 *rt.Runtime
	stdlib                  *stdlib.Bundle
	baseEnvMeta             *rt.Table
	limits                  Limits
	compiledCode            map[*compiler.Unit]*rt.Code
	compiledCodeOrder       []*compiler.Unit
	compiledCodeNext        int
	chunkResultBuffer       [1]rt.Value
	argumentBuffer          [8]rt.Value
	chunkTermination        *rt.Termination
	resultValues            []rt.Value
	resultTermination       *rt.Termination
	errorObserver           *rt.GoFunction
	pendingArgError         bool
	lastUncaughtWasArgError bool
	observedArgErrorMessage string
	capturedUsage           Usage
	running                 bool
}

// New creates a new Machine with frozen standard libraries and validated limits.
func New(limits Limits) *Machine {
	runtimeInstance := rt.New(io.Discard)
	bundle := stdlib.NewBundle(runtimeInstance)

	baseEnvMeta := rt.NewTable()
	runtimeInstance.SetEnv(baseEnvMeta, "__index", rt.TableValue(bundle.BaseEnv))
	baseEnvMeta.Freeze()

	machine := &Machine{
		runtime:      runtimeInstance,
		stdlib:       bundle,
		baseEnvMeta:  baseEnvMeta,
		limits:       limits,
		compiledCode: make(map[*compiler.Unit]*rt.Code),
	}
	machine.chunkTermination = rt.NewTermination(nil, machine.chunkResultBuffer[:], nil)
	machine.resultTermination = rt.NewTermination(nil, nil, &machine.resultValues)
	machine.errorObserver = runtimeInstance.NewGoFunction(
		func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
			machine.lastUncaughtWasArgError = machine.pendingArgError
			machine.pendingArgError = false
			if machine.lastUncaughtWasArgError {
				machine.observedArgErrorMessage, _ = continuation.Arg(0).ToString()
			} else {
				machine.observedArgErrorMessage = ""
			}
			return continuation.PushingNext1(thread.Runtime, continuation.Arg(0)), nil
		},
		"error_observer",
		1,
		false,
		rt.NoYieldAcross,
	)
	machine.errorObserver.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
	)
	machine.Reset(limits)
	return machine
}

// MarkPendingArgError marks that the error being returned from the active host
// callback is an uncaught host argument decoding error.
func (machine *Machine) MarkPendingArgError() {
	machine.pendingArgError = true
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

// Limits returns the machine's active resource limits.
func (machine *Machine) Limits() Limits {
	return machine.limits
}

// IsRunning reports whether the machine is currently inside an active execution.
func (machine *Machine) IsRunning() bool {
	return machine.running
}

// Reset clears transient VM state, resets deterministic IDs, and applies new resource limits.
// It is a no-op if the machine is currently executing.
func (machine *Machine) Reset(limits Limits) {
	if machine.running {
		return
	}
	machine.limits = limits
	machine.runtime.ResetThread()
	machine.runtime.ResetObjectIDs(perCallObjectIDBase)
	machine.runtime.ResetRoot(rt.RuntimeResources{}, 0)
}

// Runtime exposes the underlying internal runtime for value marshaling.
func (machine *Machine) Runtime() *rt.Runtime {
	return machine.runtime
}

// NewGoFunction wraps a runtime continuation callback as a compliant, no-yield-across Lua GoFunction.
func (machine *Machine) NewGoFunction(
	name string,
	callback func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error),
) *rt.GoFunction {
	goFunction := machine.runtime.NewGoFunction(
		callback,
		name,
		0,
		true,
		rt.NoYieldAcross,
	)
	goFunction.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
	)
	return goFunction
}

// CaptureUsage snapshots the active runtime context's metered resource usage.
// Host function wrappers call this before re-panicking so recovered panics retain
// accurate usage even when raised during to-be-closed cleanup.
func (machine *Machine) CaptureUsage() {
	used := machine.runtime.UsedResources()
	machine.capturedUsage = Usage{
		ExecutionUnits: used.Cpu,
		MemoryBytes:    used.Memory,
	}
}

// NewHostFunction wraps a HostFunc as a compliant, no-yield-across Lua GoFunction.
func (machine *Machine) NewHostFunction(name string, callback HostFunc) *rt.GoFunction {
	return machine.NewGoFunction(name, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				machine.CaptureUsage()
				panic(recovered)
			}
		}()
		call := NewHostCall(thread.Runtime, continuation.Etc())
		results, err := callback(&call)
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
	unit *compiler.Unit,
	envCapacity int,
	skipDefaultGlobalSelf bool,
	observeErrors bool,
	buildGlobals func(env *rt.Table) error,
	consumeResults func(results []rt.Value) error,
) (usage Usage, err error) {
	return machine.executeGuarded(unit, envCapacity, skipDefaultGlobalSelf, observeErrors, buildGlobals, nil, consumeResults)
}

// Call executes a compiled chunk to obtain its returned Lua function and invokes
// that function with the arguments produced by buildArguments, all within a single
// fresh environment and metered quota budget.
func (machine *Machine) Call(
	unit *compiler.Unit,
	envCapacity int,
	skipDefaultGlobalSelf bool,
	observeErrors bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
) (usage Usage, err error) {
	return machine.executeGuarded(unit, envCapacity, skipDefaultGlobalSelf, observeErrors, buildGlobals, buildArguments, consumeResults)
}

func (machine *Machine) executeGuarded(
	unit *compiler.Unit,
	envCapacity int,
	skipDefaultGlobalSelf bool,
	observeErrors bool,
	buildGlobals func(env *rt.Table) error,
	buildArguments func(buffer []rt.Value) ([]rt.Value, error),
	consumeResults func(results []rt.Value) error,
) (usage Usage, err error) {
	if machine.running {
		return Usage{}, ErrReentrantCall
	}

	codeBlock, err := machine.loadOrGetCode(unit)
	if err != nil {
		return Usage{}, err
	}

	// Reset per-call state right before entering the metered call.
	machine.Reset(machine.limits)
	machine.capturedUsage = Usage{}
	machine.pendingArgError = false
	machine.lastUncaughtWasArgError = false
	machine.observedArgErrorMessage = ""
	machine.running = true

	defer func() {
		machine.running = false
		machine.pendingArgError = false
		clear(machine.chunkResultBuffer[:])
		clear(machine.argumentBuffer[:])
		clear(machine.resultValues)
		if cap(machine.resultValues) > maxResultSliceCacheCap {
			machine.resultValues = nil
		} else {
			machine.resultValues = machine.resultValues[:0]
		}
		if recovered := recover(); recovered != nil {
			machine.lastUncaughtWasArgError = false
			usage = machine.capturedUsage
			err = translatePanic(recovered)
		}
		machine.capturedUsage = Usage{}
	}()

	contextDefinition := rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    machine.limits.MaxExecutionUnits,
			Memory: machine.limits.MaxMemoryBytes,
		},
		RequiredFlags: rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe,
	}
	if observeErrors {
		contextDefinition.MessageHandler = machine.errorObserver
	}

	var hostError error
	callContext, callErr := machine.runtime.MainThread().CallContext(contextDefinition, func() error {
		defer machine.CaptureUsage()

		env := machine.newCallEnv(envCapacity, skipDefaultGlobalSelf)
		if buildGlobals != nil {
			if err := buildGlobals(env); err != nil {
				hostError = err
				return nil
			}
		}

		envValue := rt.TableValue(env)
		chunkClosure := rt.NewClosure(machine.runtime, codeBlock)
		if codeBlock.UpvalueCount > 0 {
			chunkClosure.AddUpvalue(rt.NewCell(envValue))
		}

		thread := machine.runtime.MainThread()
		if buildArguments == nil {
			machine.resultValues = machine.resultValues[:0]
			if err := rt.Call(thread, rt.FunctionValue(chunkClosure), nil, machine.resultTermination); err != nil {
				return err
			}
			if consumeResults != nil {
				if err := consumeResults(machine.resultValues); err != nil {
					hostError = err
					return nil
				}
			}
			return nil
		}

		machine.chunkTermination.Reset()
		if err := rt.Call(thread, rt.FunctionValue(chunkClosure), nil, machine.chunkTermination); err != nil {
			return err
		}
		functionValue := machine.chunkTermination.Get(0)
		if _, ok := functionValue.TryCallable(); !ok {
			hostError = ErrNotCallable
			return nil
		}

		arguments, argErr := buildArguments(machine.argumentBuffer[:0])
		if argErr != nil {
			hostError = argErr
			return nil
		}

		machine.resultValues = machine.resultValues[:0]
		if err := rt.Call(thread, functionValue, arguments, machine.resultTermination); err != nil {
			return err
		}
		if consumeResults != nil {
			if err := consumeResults(machine.resultValues); err != nil {
				hostError = err
				return nil
			}
		}
		return nil
	})

	if callContext != nil {
		used := callContext.UsedResources()
		usage = Usage{
			ExecutionUnits: used.Cpu,
			MemoryBytes:    used.Memory,
		}
	}
	if callErr != nil {
		return usage, translateRuntimeError(callErr)
	}
	if hostError != nil {
		return usage, hostError
	}
	return usage, nil
}

// EnsureTableCapacityBudget checks whether preallocating guest table storage for
// sequenceLen array entries and recordCount hash entries would exhaust the active
// memory quota before allocating backing slices.
func EnsureTableCapacityBudget(runtimeInstance *rt.Runtime, sequenceLen, recordCount int) {
	unused := runtimeInstance.UnusedMem()
	if unused == 0 {
		return
	}
	needed := rt.TableHeaderSize
	if sequenceLen > 0 {
		needed += tableArrayHeaderBytes
		if needed >= unused || uint64(sequenceLen) > (unused-needed)/runtimeValueSizeBytes {
			runtimeInstance.RequireMem(unused)
			return
		}
		needed += uint64(sequenceLen) * runtimeValueSizeBytes
	}
	if recordCount > 0 {
		needed += tableHashHeaderBytes
		shift := bits.Len(uint(recordCount - 1))
		if needed >= unused || shift >= 60 || (uint64(1)<<shift) > (unused-needed)/tableHashSlotBytes {
			runtimeInstance.RequireMem(unused)
			return
		}
		needed += (uint64(1) << shift) * tableHashSlotBytes
	}
	if needed >= unused {
		runtimeInstance.RequireMem(needed)
	}
}

func (machine *Machine) newCallEnv(envCapacity int, skipDefaultGlobalSelf bool) *rt.Table {
	recordCount := envCapacity
	if !skipDefaultGlobalSelf {
		recordCount = max(1, recordCount)
	}
	EnsureTableCapacityBudget(machine.runtime, 0, recordCount)
	env := machine.runtime.NewTableWithCapacity(0, recordCount)
	env.SetMetatable(machine.baseEnvMeta)
	if !skipDefaultGlobalSelf {
		machine.runtime.SetTable(env, globalEnvKey, rt.TableValue(env))
	}
	return env
}

func (machine *Machine) loadOrGetCode(unit *compiler.Unit) (codeBlock *rt.Code, err error) {
	if cached, ok := machine.compiledCode[unit]; ok {
		return cached, nil
	}

	// Load and verify the immutable bytecode unit once without consuming per-call quota
	// or polluting per-call deterministic object IDs.
	savedCounter := machine.runtime.ObjectIDCounter()
	machine.runtime.ResetRoot(rt.RuntimeResources{}, 0)
	defer func() {
		machine.runtime.ResetObjectIDs(savedCounter)
		if recovered := recover(); recovered != nil {
			codeBlock = nil
			err = fmt.Errorf("failed to load compiled unit %q: %v", unit.Name, recovered)
		}
	}()

	closure := machine.runtime.LoadLuaUnit(unit.Code, rt.NilValue)
	machine.cacheCompiledCode(unit, closure.Code)
	return closure.Code, nil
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
	if termErr, ok := recovered.(rt.ContextTerminationError); ok {
		switch termErr.Kind() {
		case rt.TerminationCPULimit:
			return fmt.Errorf("%w: %s", ErrExecutionLimitExceeded, termErr.Error())
		case rt.TerminationMemoryLimit:
			return fmt.Errorf("%w: %s", ErrMemoryLimitExceeded, termErr.Error())
		default:
			return &RuntimeError{Message: termErr.Error()}
		}
	}
	return &RuntimeError{Message: fmt.Sprintf("internal VM panic: %v", recovered)}
}

func translateRuntimeError(err error) error {
	var termErr rt.ContextTerminationError
	if errors.As(err, &termErr) {
		return translatePanic(termErr)
	}
	var rtErr *rt.Error
	if errors.As(err, &rtErr) {
		message, _ := rtErr.Value().ToString()
		return &RuntimeError{
			Message:   message,
			Traceback: rtErr.Traceback(),
		}
	}
	return &RuntimeError{Message: err.Error()}
}

// MaxValueDepth returns the nesting limit for Go<->Lua value marshaling.
func MaxValueDepth() int {
	return maxValueDepth
}
