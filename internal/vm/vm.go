package vm

import (
	"errors"
	"fmt"
	"io"

	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib"
)

const perCallObjectIDBase uint64 = 1 << 20

var (
	// ErrExecutionLimitExceeded indicates a run exhausted its execution unit budget.
	ErrExecutionLimitExceeded = errors.New("execution unit limit exceeded")
	// ErrMemoryLimitExceeded indicates a run exhausted its metered memory budget.
	ErrMemoryLimitExceeded = errors.New("memory limit exceeded")
	// ErrNotCallable indicates a chunk did not return a callable Lua function.
	ErrNotCallable = errors.New("chunk did not return a function")
	// ErrNestingTooDeep indicates a Go-to-Lua or Lua-to-Go value exceeded nesting depth limits.
	ErrNestingTooDeep = errors.New("value nesting depth exceeded")
)

const maxValueDepth = 32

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
	runtime      *rt.Runtime
	stdlib       *stdlib.Bundle
	baseEnvMeta  *rt.Table
	limits       Limits
	compiledCode map[*compiler.Unit]*rt.Code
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
	machine.Reset(limits)
	return machine
}

// Limits returns the machine's active resource limits.
func (machine *Machine) Limits() Limits {
	return machine.limits
}

// Reset clears transient VM state, resets deterministic IDs, and applies new resource limits.
func (machine *Machine) Reset(limits Limits) {
	machine.limits = limits
	machine.runtime.ResetThread()
	machine.runtime.ResetObjectIDs(perCallObjectIDBase)
	machine.runtime.ResetRoot(
		rt.RuntimeResources{
			Cpu:    limits.MaxExecutionUnits,
			Memory: limits.MaxMemoryBytes,
		},
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,
	)
}

// Runtime exposes the underlying internal runtime for value marshaling.
func (machine *Machine) Runtime() *rt.Runtime {
	return machine.runtime
}

// NewHostFunction wraps a HostFunc as a compliant, no-yield-across Lua GoFunction.
func (machine *Machine) NewHostFunction(name string, callback HostFunc) *rt.GoFunction {
	goFunction := machine.runtime.NewGoFunction(
		func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
			call := &HostCall{
				runtime:   thread.Runtime,
				arguments: continuation.Etc(),
			}
			results, err := callback(call)
			if err != nil {
				return nil, err
			}
			return continuation.PushingNext(thread.Runtime, results...), nil
		},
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

// Eval executes a compiled chunk in a fresh call environment with optional globals.
func (machine *Machine) Eval(unit *compiler.Unit, buildGlobals func(env *rt.Table) error) (results []rt.Value, usage Usage, err error) {
	return machine.executeGuarded(unit, buildGlobals, nil)
}

// Call executes a compiled chunk to obtain its returned Lua function and invokes
// that function with the arguments produced by buildArguments, all within a single
// fresh environment and metered quota budget.
func (machine *Machine) Call(
	unit *compiler.Unit,
	buildGlobals func(env *rt.Table) error,
	buildArguments func() ([]rt.Value, error),
) (results []rt.Value, usage Usage, err error) {
	return machine.executeGuarded(unit, buildGlobals, buildArguments)
}

func (machine *Machine) executeGuarded(
	unit *compiler.Unit,
	buildGlobals func(env *rt.Table) error,
	buildArguments func() ([]rt.Value, error),
) (results []rt.Value, usage Usage, err error) {
	codeBlock, err := machine.loadOrGetCode(unit)
	if err != nil {
		return nil, Usage{}, err
	}

	// Reset per-call state right before entering the metered call.
	machine.Reset(machine.limits)

	defer func() {
		used := machine.runtime.UsedResources()
		usage = Usage{
			ExecutionUnits: used.Cpu,
			MemoryBytes:    used.Memory,
		}
		if recovered := recover(); recovered != nil {
			results = nil
			err = translatePanic(recovered)
		}
	}()

	env := machine.newCallEnv()
	if buildGlobals != nil {
		if err := buildGlobals(env); err != nil {
			return nil, Usage{}, err
		}
	}

	envVal := rt.TableValue(env)
	chunkClosure := rt.NewClosure(machine.runtime, codeBlock)
	if codeBlock.UpvalueCount > 0 {
		chunkClosure.AddUpvalue(rt.NewCell(envVal))
	}

	if buildArguments == nil {
		termination := rt.NewTerminationWith(nil, 0, true)
		if callErr := rt.Call(machine.runtime.MainThread(), rt.FunctionValue(chunkClosure), nil, termination); callErr != nil {
			return nil, Usage{}, translateRuntimeError(callErr)
		}
		return termination.Etc(), Usage{}, nil
	}

	fnValue, callErr := rt.Call1(machine.runtime.MainThread(), rt.FunctionValue(chunkClosure))
	if callErr != nil {
		return nil, Usage{}, translateRuntimeError(callErr)
	}
	if _, ok := fnValue.TryCallable(); !ok {
		return nil, Usage{}, ErrNotCallable
	}

	arguments, argErr := buildArguments()
	if argErr != nil {
		return nil, Usage{}, argErr
	}

	termination := rt.NewTerminationWith(nil, 0, true)
	if callErr := rt.Call(machine.runtime.MainThread(), fnValue, arguments, termination); callErr != nil {
		return nil, Usage{}, translateRuntimeError(callErr)
	}
	return termination.Etc(), Usage{}, nil
}

func (machine *Machine) newCallEnv() *rt.Table {
	env := machine.runtime.NewTable()
	env.SetMetatable(machine.baseEnvMeta)
	machine.runtime.SetTable(env, rt.StringValue("_G"), rt.TableValue(env))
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
	machine.compiledCode[unit] = closure.Code
	return closure.Code, nil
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
