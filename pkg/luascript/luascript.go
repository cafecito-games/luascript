package luascript

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unsafe"

	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/vm"
)

// Chunk is an immutable, precompiled Lua chunk that can be shared across VMs
// and executed concurrently in separate single-threaded VM instances.
type Chunk struct {
	unit *compiler.Unit
}

// Name returns the logical name of the compiled chunk.
func (chunk *Chunk) Name() string {
	if chunk == nil || chunk.unit == nil {
		return ""
	}
	return chunk.unit.Name
}

// SourceSize returns the byte length of the original Lua source.
func (chunk *Chunk) SourceSize() int {
	if chunk == nil || chunk.unit == nil {
		return 0
	}
	return chunk.unit.SourceSize
}

// CompileOptions configures Lua source compilation.
type CompileOptions struct {
	// MaxSourceBytes caps the allowed source length. Zero uses DefaultMaxSourceBytes.
	MaxSourceBytes int
	// ReservedGlobal treats Lua 5.5 "global" as a reserved keyword rather than context-sensitive.
	ReservedGlobal bool
}

// Compile parses and compiles Lua 5.5 source code into an immutable Chunk.
func Compile(name string, source []byte, options CompileOptions) (*Chunk, error) {
	if name == "" {
		return nil, ErrEmptyChunkName
	}

	maxSourceBytes := options.MaxSourceBytes
	if maxSourceBytes == 0 {
		maxSourceBytes = DefaultMaxSourceBytes
	}
	if maxSourceBytes < 0 {
		return nil, fmt.Errorf("%w: MaxSourceBytes must not be negative", ErrInvalidLimits)
	}
	if len(source) > maxSourceBytes {
		return nil, fmt.Errorf("%w: got %d bytes, limit %d", ErrSourceTooLarge, len(source), maxSourceBytes)
	}

	unit, err := compiler.Compile(name, source, compiler.Options{
		ReservedGlobal: options.ReservedGlobal,
	})
	if err != nil {
		var compileErr *compiler.Error
		if errors.As(err, &compileErr) {
			return nil, &CompileError{
				ChunkName: compileErr.ChunkName,
				Line:      compileErr.Line,
				Column:    compileErr.Column,
				Message:   compileErr.Message,
			}
		}
		return nil, err
	}

	return &Chunk{unit: unit}, nil
}

// ModuleLoader resolves a module name passed to Lua's require(name) into a
// precompiled Chunk. Returning an error raises a catchable Lua error.
type ModuleLoader func(name string) (*Chunk, error)

// VMOptions configures a sandboxed VM instance.
type VMOptions struct {
	// Limits specifies the resource limits enforced on execution. Zero uses DefaultLimits.
	Limits Limits
	// ModuleLoader enables Lua's require(name) global backed by host-resolved chunks.
	// When nil, require is not present in the sandbox environment.
	ModuleLoader ModuleLoader
	// MaxModules caps distinct modules loaded per call. Zero uses DefaultMaxModules.
	MaxModules int
	// MaxRequireDepth caps nested require() recursion depth. Zero uses DefaultMaxRequireDepth.
	MaxRequireDepth int
	// UncheckedBytecode opts in to the unchecked bytecode run loop for verified,
	// in-process compiled chunks. Default is false (bounds-checked hardened mode).
	// Chunks loaded from binary data always execute in bounds-checked mode.
	UncheckedBytecode bool
}

// CallOptions configures optional per-call environment globals, cancellation context,
// PRNG seed, and usage attribution profiling.
type CallOptions struct {
	// Globals injects additional host values into the fresh per-call _ENV.
	Globals map[string]Value
	// Context optionally bounds the call by time or external cancellation.
	// A nil Context behaves like context.Background().
	Context context.Context
	// RandomSeed seeds the per-call xoshiro256** PRNG used by math.random.
	// Zero uses the fixed default seed (0), so calls without an explicit seed
	// still replay identically.
	RandomSeed uint64
	// Profile enables opt-in per-line usage attribution without affecting
	// metered execution units or memory bytes.
	Profile bool
	// ResultBuffer optionally provides caller-owned backing storage for
	// EvalResult.Values. When its capacity is at least the number of returned
	// values, decoded values are written into ResultBuffer[:len] without
	// allocating a new slice. Callers reusing ResultBuffer across calls must
	// not retain EvalResult.Values past the next call that reuses the buffer.
	ResultBuffer []Value
}

// ResumeOptions configures a single resumption slice of a Suspended call.
type ResumeOptions struct {
	// Context optionally bounds this resumption slice by time or cancellation.
	Context context.Context
	// ExecutionUnits sets the execution-unit budget for this slice.
	// Zero uses the VM's current Limits.MaxExecutionUnits.
	ExecutionUnits uint64
}

// Suspended represents a Lua execution paused at an execution-unit budget boundary.
// While active, a Suspended handle pins its parent VM; the VM must not be returned
// to a pool or used for another call until Resume finishes/errors, Discard() is
// called, or VM.Reset() is called.
type Suspended struct {
	vm         *VM
	generation uint64
	randomSeed uint64
	lastUsage  Usage
}

// ProfileEntry attributes metered execution units and allocated memory to a
// Lua function and source line.
type ProfileEntry struct {
	// Source is the short Lua chunk source name.
	Source string
	// Function is the Lua function name (or "<lua function>" for anonymous functions).
	Function string
	// Line is the 1-based Lua source line number.
	Line int
	// ExecutionUnits is the total execution units attributed to this line.
	ExecutionUnits uint64
	// MemoryBytes is the monotonic total guest bytes allocated while executing this line.
	MemoryBytes uint64
}

// EvalResult holds the converted return values, effective PRNG seed, metered resource usage,
// and optional usage profile of a VM call.
type EvalResult struct {
	// Values holds the decoded return values from the executed Lua chunk or function.
	Values []Value
	// Usage reports the metered execution units and memory consumed by the run.
	Usage Usage
	// RandomSeed reports the initial PRNG seed used for this call so the run can
	// be replayed with CallOptions{RandomSeed: result.RandomSeed}.
	RandomSeed uint64
	// Profile contains deterministically sorted per-line usage attribution entries
	// when CallOptions.Profile is true, or nil when profiling is disabled.
	Profile []ProfileEntry
	// CallbackErrors records errors returned by host callbacks during the run,
	// including errors caught by Lua code via pcall or xpcall.
	CallbackErrors []error
}

// First returns the first returned value, or Nil() if the call returned no values.
func (result EvalResult) First() Value {
	if len(result.Values) == 0 {
		return Nil()
	}
	return result.Values[0]
}

// VM is a reusable, single-threaded, deterministic, quota-enforced Lua VM.
// A VM is not safe for concurrent use from multiple goroutines.
type VM struct {
	limits  Limits
	machine *vm.Machine
	strict  bool
	bridge  *valueBridge
}

// NewVM constructs a VM with validated resource limits and frozen pure standard libraries.
func NewVM(options VMOptions) (*VM, error) {
	return newVM(options, false)
}

// NewStrictVM creates a VM that rejects Lua values the detached Value API cannot
// represent. Lua tables cross as string-keyed tables or dense 1-indexed lists.
// Cycles, shared table references, and functions cannot cross this boundary.
// A bad host callback argument fails the run even when Lua catches the error.
func NewStrictVM(options VMOptions) (*VM, error) {
	return newVM(options, true)
}

func newVM(options VMOptions, strict bool) (*VM, error) {
	limits := options.Limits
	if limits == (Limits{}) {
		limits = DefaultLimits()
	}
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if options.MaxModules < 0 {
		return nil, fmt.Errorf("%w: MaxModules must not be negative", ErrInvalidLimits)
	}
	if options.MaxRequireDepth < 0 {
		return nil, fmt.Errorf("%w: MaxRequireDepth must not be negative", ErrInvalidLimits)
	}
	maxModules := options.MaxModules
	if maxModules == 0 {
		maxModules = DefaultMaxModules
	}
	maxRequireDepth := options.MaxRequireDepth
	if maxRequireDepth == 0 {
		maxRequireDepth = DefaultMaxRequireDepth
	}

	var machineOptions []vm.Option
	if options.UncheckedBytecode {
		machineOptions = append(machineOptions, vm.WithUncheckedBytecode(true))
	}
	if options.ModuleLoader != nil {
		loader := options.ModuleLoader
		machineOptions = append(machineOptions, vm.WithModuleLoader(
			func(name string) (*compiler.Unit, error) {
				chunk, err := loader(name)
				if err != nil {
					return nil, err
				}
				if chunk == nil || chunk.unit == nil {
					return nil, nil
				}
				return chunk.unit, nil
			},
			maxModules,
			maxRequireDepth,
		))
	}

	machine := vm.NewWithOptions(vm.Limits{
		MaxSourceBytes:    limits.MaxSourceBytes,
		MaxExecutionUnits: limits.MaxExecutionUnits,
		MaxMemoryBytes:    limits.MaxMemoryBytes,
	}, machineOptions...)

	bridge := &valueBridge{
		machine:          machine,
		strict:           strict,
		handleGeneration: 1,
	}
	bridge.skipBaseFn = bridge.hasPendingGlobal
	bridge.buildGlobalsFn = bridge.applyPendingGlobals
	bridge.buildArgumentsFn = bridge.buildPendingArguments
	bridge.decodeResultsFn = bridge.decodeResults
	bridge.decodeResult1Fn = bridge.decodeResult1
	return &VM{
		limits:  limits,
		machine: machine,
		strict:  strict,
		bridge:  bridge,
	}, nil
}

// Limits returns the VM's active resource limits.
func (instance *VM) Limits() Limits {
	return instance.limits
}

// Pin converts value once and returns a PinnedValue reused across subsequent
// calls on this VM. Pinned values must be immutable (primitives, FrozenTable,
// FrozenList, Func, or KindHandle) and any pinned Func callbacks must not
// capture per-call state. Mutable Table and List values are rejected with
// ErrNotPinnable. Pinning a KindHandle caches its HandleType metatable on the
// VM while keeping handle receivers per-call.
//
// Pinned structures survive VM.Reset and remain allocated for the lifetime of
// the VM, increasing peak VM memory by the size of the pinned structures. On
// each call that references a pinned value, its first reference charges the
// same deterministic execution-unit and memory cost as converting it once.
func (instance *VM) Pin(value Value) (PinnedValue, error) {
	if instance.machine.IsRunning() {
		return Nil(), &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return Nil(), ErrVMSuspended
	}
	if existing, ok := value.ref.(*pinnedValue); ok && existing != nil {
		if existing.owner == instance.bridge {
			return value, nil
		}
		value = existing.original
	}

	switch value.kind {
	case KindNil, KindBool, KindInt, KindFloat, KindString:
		return value, nil
	case KindTable, KindList:
		if !value.frozen {
			return Nil(), fmt.Errorf("%w: mutable %s cannot be pinned", ErrNotPinnable, value.kind)
		}
	case KindFunc:
		if value.marshalsAsNil() {
			return value, nil
		}
	case KindHandle:
		data, _ := value.ref.(*handleData)
		if data == nil {
			return value, nil
		}
		if data.isStale(value.scalar) || (data.pool != nil && data.pool != instance.bridge) || (data.pinned != nil && data.pinned.owner != instance.bridge) {
			return Nil(), ErrStaleHandle
		}
		if data.handleType == nil {
			return value, nil
		}
		if _, exists := instance.bridge.handleMetatables[data.handleType]; !exists {
			if instance.machine.PersistentObjectIDRemaining() == 0 {
				return Nil(), fmt.Errorf("%w: persistent object ID space exhausted", ErrNotPinnable)
			}
			runtimeInstance := instance.machine.Runtime()
			runtimeInstance.ResetRoot(rt.RuntimeResources{Cpu: math.MaxUint64, Memory: math.MaxUint64}, 0)
			instance.bridge.pinning = true
			instance.bridge.handleMetatable(data.handleType)
			instance.bridge.pinning = false
			runtimeInstance.ResetRoot(rt.RuntimeResources{}, 0)
		}
		return value, nil
	case KindUnsupported:
		return Nil(), fmt.Errorf("%w: %s", ErrUnsupportedValue, value.typeName())
	default:
		return Nil(), fmt.Errorf("%w: unsupported value kind %v", ErrNotPinnable, value.kind)
	}

	if instance.machine.PersistentObjectIDRemaining() == 0 {
		return Nil(), fmt.Errorf("%w: persistent object ID space exhausted", ErrNotPinnable)
	}

	bridge := instance.bridge
	runtimeInstance := instance.machine.Runtime()
	runtimeInstance.ResetRoot(rt.RuntimeResources{Cpu: math.MaxUint64, Memory: math.MaxUint64}, 0)
	if len(bridge.convertedValues) > 0 {
		clear(bridge.convertedValues)
	}
	bridge.callSequence++
	bridge.pinning = true
	var (
		runtimeVal    rt.Value
		subtreeHeight int
		convErr       error
	)
	instance.machine.WithPersistentObjectIDs(func() {
		runtimeVal, subtreeHeight, convErr = bridge.toRuntimeValueWithHeight(value, 0, false)
	})
	bridge.pinning = false
	used := runtimeInstance.TotalUsedResources()
	if len(bridge.convertedValues) > 0 {
		clear(bridge.convertedValues)
	}
	runtimeInstance.ResetRoot(rt.RuntimeResources{}, 0)
	if convErr != nil {
		return Nil(), convErr
	}

	pinned := &pinnedValue{
		owner:         bridge,
		original:      value,
		runtimeValue:  runtimeVal,
		subtreeHeight: subtreeHeight,
		cpuCost:       used.Cpu,
		memCost:       used.Memory,
	}
	return Value{
		kind:   value.kind,
		frozen: value.frozen,
		text:   value.text,
		ref:    pinned,
	}, nil
}

// Reset clears per-run state and applies new resource limits for the next call.
// Passing zero Limits{} clears per-run state while preserving the VM's current limits.
func (instance *VM) Reset(limits Limits) error {
	if instance.machine.IsRunning() {
		return &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if limits == (Limits{}) {
		active := instance.machine.Limits()
		limits = Limits{
			MaxSourceBytes:    active.MaxSourceBytes,
			MaxExecutionUnits: active.MaxExecutionUnits,
			MaxMemoryBytes:    active.MaxMemoryBytes,
		}
	}
	if err := limits.Validate(); err != nil {
		return err
	}
	instance.limits = limits
	instance.bridge.clear()
	instance.bridge.clearPinnedHandleValues()
	instance.machine.Reset(vm.Limits{
		MaxSourceBytes:    limits.MaxSourceBytes,
		MaxExecutionUnits: limits.MaxExecutionUnits,
		MaxMemoryBytes:    limits.MaxMemoryBytes,
	})
	return nil
}

// Eval executes a precompiled chunk inside a fresh call environment and returns
// its results and metered resource usage.
func (instance *VM) Eval(chunk *Chunk, options CallOptions) (EvalResult, error) {
	if chunk == nil || chunk.unit == nil {
		return EvalResult{}, ErrNilChunk
	}
	if instance.machine.IsRunning() {
		return EvalResult{}, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return EvalResult{}, ErrVMSuspended
	}

	instance.bridge.prepare(options.Globals, nil, options.ResultBuffer)
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	usage, profileEntries, err := instance.machine.Eval(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		options.Profile,
		envCapacity,
		skipBase,
		buildGlobals,
		instance.bridge.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, profileEntries, options.RandomSeed, err)
}

func emptyArgumentsBuilder([]rt.Value) ([]rt.Value, error) {
	return nil, nil
}

// Call executes a precompiled chunk that returns a Lua function (such as
// `return function(ctx, args) ... end`) and invokes that function with arguments
// inside a single fresh call environment and metered quota budget.
func (instance *VM) Call(chunk *Chunk, options CallOptions, arguments ...Value) (EvalResult, error) {
	if chunk == nil || chunk.unit == nil {
		return EvalResult{}, ErrNilChunk
	}
	if instance.machine.IsRunning() {
		return EvalResult{}, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return EvalResult{}, ErrVMSuspended
	}

	instance.bridge.prepare(options.Globals, arguments, options.ResultBuffer)
	buildArguments := emptyArgumentsBuilder
	if len(arguments) > 0 {
		buildArguments = instance.bridge.buildArgumentsFn
	}
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	usage, profileEntries, err := instance.machine.Call(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		options.Profile,
		envCapacity,
		skipBase,
		buildGlobals,
		buildArguments,
		instance.bridge.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, profileEntries, options.RandomSeed, err)
}

// Call1 executes a precompiled chunk that returns a Lua function and invokes
// that function with arguments inside a single fresh call environment and
// metered quota budget, returning only the first decoded return value (or Nil()
// when the function returns no values).
//
// Call1 avoids constructing an EvalResult or allocating a return-value slice
// and decodes scalar returns (nil, bool, int, float, string) on a fast path.
// CallOptions.Profile and CallOptions.ResultBuffer are ignored.
func (instance *VM) Call1(chunk *Chunk, options CallOptions, arguments ...Value) (Value, error) {
	if chunk == nil || chunk.unit == nil {
		return Nil(), ErrNilChunk
	}
	if instance.machine.IsRunning() {
		return Nil(), &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return Nil(), ErrVMSuspended
	}

	instance.bridge.prepare(options.Globals, arguments, nil)
	buildArguments := emptyArgumentsBuilder
	if len(arguments) > 0 {
		buildArguments = instance.bridge.buildArgumentsFn
	}
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	err := instance.machine.Call1(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		envCapacity,
		skipBase,
		buildGlobals,
		buildArguments,
		instance.bridge.decodeResult1Fn,
	)
	return instance.bridge.finalizeResult1(err)
}

// StartEval starts executing chunk in resumable mode.
//   - If execution finishes within the budget: suspended == nil, err == nil,
//     result.Values holds return values, result.Usage holds total usage.
//   - If the execution-unit budget is exhausted at a safe point: suspended != nil,
//     err == nil, result.Usage holds cumulative usage consumed so far.
//   - If an error occurs: suspended == nil, err != nil, result.Usage holds usage.
func (instance *VM) StartEval(chunk *Chunk, options CallOptions) (EvalResult, *Suspended, error) {
	if chunk == nil || chunk.unit == nil {
		return EvalResult{}, nil, ErrNilChunk
	}
	if instance.machine.IsRunning() {
		return EvalResult{}, nil, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return EvalResult{}, nil, ErrVMSuspended
	}

	instance.bridge.prepare(options.Globals, nil, options.ResultBuffer)
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	usage, generation, suspended, err := instance.machine.StartEval(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		envCapacity,
		skipBase,
		buildGlobals,
		instance.bridge.decodeResultsFn,
	)
	if suspended {
		publicUsage := Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		}
		handle := &Suspended{
			vm:         instance,
			generation: generation,
			randomSeed: options.RandomSeed,
			lastUsage:  publicUsage,
		}
		return EvalResult{
			Usage:      publicUsage,
			RandomSeed: options.RandomSeed,
		}, handle, nil
	}
	result, finalErr := instance.bridge.finalizeResult(usage, nil, options.RandomSeed, err)
	return result, nil, finalErr
}

// StartCall starts executing a chunk-returned function in resumable mode.
func (instance *VM) StartCall(chunk *Chunk, options CallOptions, arguments ...Value) (EvalResult, *Suspended, error) {
	if chunk == nil || chunk.unit == nil {
		return EvalResult{}, nil, ErrNilChunk
	}
	if instance.machine.IsRunning() {
		return EvalResult{}, nil, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return EvalResult{}, nil, ErrVMSuspended
	}

	instance.bridge.prepare(options.Globals, arguments, options.ResultBuffer)
	buildArguments := emptyArgumentsBuilder
	if len(arguments) > 0 {
		buildArguments = instance.bridge.buildArgumentsFn
	}
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	usage, generation, suspended, err := instance.machine.StartCall(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		envCapacity,
		skipBase,
		buildGlobals,
		buildArguments,
		instance.bridge.decodeResultsFn,
	)
	if suspended {
		publicUsage := Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		}
		handle := &Suspended{
			vm:         instance,
			generation: generation,
			randomSeed: options.RandomSeed,
			lastUsage:  publicUsage,
		}
		return EvalResult{
			Usage:      publicUsage,
			RandomSeed: options.RandomSeed,
		}, handle, nil
	}
	result, finalErr := instance.bridge.finalizeResult(usage, nil, options.RandomSeed, err)
	return result, nil, finalErr
}

// Resume continues a suspended computation with a fresh execution-unit budget.
//   - done == true, err == nil: completed; result.Values has decoded returns,
//     result.Usage has cumulative usage across all slices.
//   - done == false, err == nil: suspended again; result.Usage has cumulative usage
//     so far. Call Resume again or Discard.
//   - done == true, err != nil: terminated with error; VM is unpinned.
func (suspended *Suspended) Resume(options ResumeOptions) (result EvalResult, done bool, err error) {
	if suspended == nil || suspended.vm == nil {
		return EvalResult{}, true, ErrSuspendedClosed
	}
	if suspended.vm.machine.IsRunning() {
		return EvalResult{}, false, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if !suspended.vm.machine.IsSuspendedGeneration(suspended.generation) {
		return EvalResult{}, true, ErrSuspendedClosed
	}

	sliceBudget := options.ExecutionUnits
	if sliceBudget == 0 {
		sliceBudget = suspended.vm.limits.MaxExecutionUnits
	}
	usage, finished, resumeErr := suspended.vm.machine.Resume(
		options.Context,
		suspended.generation,
		sliceBudget,
	)
	if !finished {
		publicUsage := Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		}
		suspended.lastUsage = publicUsage
		return EvalResult{
			Usage:      publicUsage,
			RandomSeed: suspended.randomSeed,
		}, false, nil
	}
	finalResult, finalErr := suspended.vm.bridge.finalizeResult(usage, nil, suspended.randomSeed, resumeErr)
	suspended.lastUsage = finalResult.Usage
	return finalResult, true, finalErr
}

// Discard abandons the suspended computation, releases all suspended frames and
// close-stack entries (without running __close metamethods), and unpins the VM.
// Safe to call multiple times or after completion.
func (suspended *Suspended) Discard() {
	if suspended == nil || suspended.vm == nil {
		return
	}
	if suspended.vm.machine.IsRunning() || !suspended.vm.machine.IsSuspendedGeneration(suspended.generation) {
		return
	}
	liveUsage := suspended.vm.machine.SuspendedUsage(suspended.generation)
	suspended.lastUsage = Usage{
		ExecutionUnits: liveUsage.ExecutionUnits,
		MemoryBytes:    liveUsage.MemoryBytes,
	}
	suspended.vm.machine.DiscardSuspended(suspended.generation)
	suspended.vm.bridge.clear()
}

// Active reports whether this Suspended handle can still be resumed.
func (suspended *Suspended) Active() bool {
	if suspended == nil || suspended.vm == nil {
		return false
	}
	return suspended.vm.machine.IsSuspendedGeneration(suspended.generation)
}

// Usage returns the cumulative metered usage consumed by this computation so far.
func (suspended *Suspended) Usage() Usage {
	if suspended == nil {
		return Usage{}
	}
	if suspended.vm != nil && suspended.vm.machine.IsSuspendedGeneration(suspended.generation) {
		liveUsage := suspended.vm.machine.SuspendedUsage(suspended.generation)
		return Usage{
			ExecutionUnits: liveUsage.ExecutionUnits,
			MemoryBytes:    liveUsage.MemoryBytes,
		}
	}
	return suspended.lastUsage
}

func envTableLayout(machine *vm.Machine, globals map[string]Value) int {
	capacity := machine.BaseGlobalCount() + 1
	if len(globals) == 0 {
		return capacity
	}
	maxExecutionUnits := machine.Limits().MaxExecutionUnits
	if maxExecutionUnits > 0 && uint64(len(globals)) >= maxExecutionUnits {
		return capacity
	}
	for key, value := range globals {
		isNil := value.marshalsAsNil()
		if key == "_G" || machine.HasBaseGlobal(key) {
			if isNil {
				capacity--
			}
			continue
		}
		if !isNil {
			capacity++
		}
	}
	return capacity
}

func (bridge *valueBridge) prepare(globals map[string]Value, arguments []Value, resultBuffer []Value) {
	bridge.callSequence++
	if bridge.dirty {
		bridge.argumentError = nil
		bridge.secondArgumentError = nil
		bridge.callbackErrors = nil
		bridge.results = nil
		bridge.result1 = Value{}
		if len(bridge.handleByValue) > 0 {
			clear(bridge.handleByValue)
		}
		if len(bridge.handleByData) > 0 {
			clear(bridge.handleByData)
		}
		if len(bridge.convertedValues) > 0 {
			clear(bridge.convertedValues)
		}
		for index := range bridge.userDataPoolUsed {
			bridge.userDataPool[index].Clear()
		}
		bridge.userDataPoolUsed = 0
		bridge.resetHostCallPool()
	}
	bridge.dirty = true
	bridge.resultBuffer = resultBuffer[:0]
	bridge.pendingGlobals = globals
	bridge.pendingArguments = arguments
}

func (bridge *valueBridge) hasPendingGlobal(name string) bool {
	_, ok := bridge.pendingGlobals[name]
	return ok
}

func (bridge *valueBridge) buildPendingArguments(buffer []rt.Value) ([]rt.Value, error) {
	arguments := bridge.pendingArguments
	converted := buffer
	if cap(converted) < len(arguments) {
		converted = make([]rt.Value, 0, len(arguments))
	}
	runtimeInstance := bridge.machine.Runtime()
	for _, argument := range arguments {
		if argument.ref == nil {
			switch argument.kind {
			case KindNil:
				converted = append(converted, rt.NilValue)
				continue
			case KindBool:
				converted = append(converted, rt.BoolValue(argument.scalar != 0))
				continue
			case KindInt:
				converted = append(converted, rt.IntValue(int64(argument.scalar)))
				continue
			case KindFloat:
				converted = append(converted, rt.FloatValue(math.Float64frombits(argument.scalar)))
				continue
			case KindString:
				runtimeInstance.RequireBytes(len(argument.text))
				converted = append(converted, rt.StringValue(argument.text))
				continue
			}
		} else if pinned, ok := argument.ref.(*pinnedValue); ok && pinned != nil && pinned.owner == bridge {
			if pinned.subtreeHeight > vm.MaxValueDepth() {
				return nil, ErrNestingTooDeep
			}
			if pinned.lastChargedCall != bridge.callSequence {
				pinned.lastChargedCall = bridge.callSequence
				if pinned.cpuCost > 0 {
					runtimeInstance.RequireCPU(pinned.cpuCost)
				}
				if pinned.memCost > 0 {
					runtimeInstance.RequireMem(pinned.memCost)
				}
			}
			converted = append(converted, pinned.runtimeValue)
			continue
		}
		runtimeValue, err := bridge.toRuntimeValue(argument, 0, false)
		if err != nil {
			return nil, err
		}
		converted = append(converted, runtimeValue)
	}
	return converted, nil
}

func (bridge *valueBridge) applyPendingGlobals(env *rt.Table) error {
	globals := bridge.pendingGlobals
	if len(globals) == 0 {
		return nil
	}
	runtimeInstance := bridge.machine.Runtime()
	if unusedCPU := runtimeInstance.UnusedCPU(); unusedCPU > 0 && uint64(len(globals)) >= unusedCPU {
		runtimeInstance.RequireCPU(unusedCPU)
	}
	var keyBuffer [16]string
	keys := keyBuffer[:0]
	if len(globals) > len(keyBuffer) {
		keys = make([]string, 0, len(globals))
	}
	for key := range globals {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		val, err := bridge.toRuntimeValue(globals[key], 0, false)
		if err != nil {
			return err
		}
		if !val.IsNil() {
			runtimeInstance.RequireBytes(len(key))
		}
		runtimeInstance.SetTable(env, rt.StringValue(key), val)
	}
	return nil
}

func (bridge *valueBridge) decodeResults(rawResults []rt.Value) error {
	if bridge.argumentError != nil || len(rawResults) == 0 {
		return nil
	}
	runtimeInstance := bridge.machine.Runtime()
	runtimeInstance.RequireCPU(uint64(len(rawResults)))
	runtimeInstance.RequireArrSize(unsafe.Sizeof(Value{}), len(rawResults))
	useResultBuffer := cap(bridge.resultBuffer) >= len(rawResults)
	var values []Value
	if useResultBuffer {
		values = bridge.resultBuffer[:len(rawResults)]
	} else {
		values = make([]Value, len(rawResults))
	}
	for index, rawVal := range rawResults {
		if scalar, ok := decodeScalar(rawVal); ok {
			values[index] = scalar
			continue
		}
		return bridge.decodeResultsComplex(runtimeInstance, rawResults, values, index, useResultBuffer)
	}
	bridge.results = values
	return nil
}

//go:noinline
func (bridge *valueBridge) decodeResultsComplex(
	runtimeInstance *rt.Runtime,
	rawResults []rt.Value,
	values []Value,
	startIndex int,
	useResultBuffer bool,
) error {
	decoder := newValueDecoder(runtimeInstance, bridge.strict)
	decoder.detachHandles = true
	for index := startIndex; index < len(rawResults); index++ {
		rawVal := rawResults[index]
		if scalar, ok := decodeScalar(rawVal); ok {
			values[index] = scalar
			continue
		}
		converted, convErr := decoder.convert(rawVal, 0)
		if convErr != nil {
			if useResultBuffer {
				clear(values[:index])
			}
			if bridge.strict {
				return fmt.Errorf("return value %d: %w", index+1, convErr)
			}
			return convErr
		}
		values[index] = converted
	}
	bridge.results = values
	return nil
}

func (bridge *valueBridge) decodeResult1(rawVal rt.Value, hasResult bool) error {
	if bridge.argumentError != nil || !hasResult {
		bridge.result1 = Nil()
		return nil
	}
	runtimeInstance := bridge.machine.Runtime()
	runtimeInstance.RequireCPU(1)
	if scalar, ok := decodeScalar(rawVal); ok {
		bridge.result1 = scalar
		return nil
	}
	return bridge.decodeResult1Complex(runtimeInstance, rawVal)
}

//go:noinline
func (bridge *valueBridge) decodeResult1Complex(runtimeInstance *rt.Runtime, rawVal rt.Value) error {
	decoder := newValueDecoder(runtimeInstance, bridge.strict)
	decoder.detachHandles = true
	converted, convErr := decoder.convert(rawVal, 0)
	if convErr != nil {
		if bridge.strict {
			return fmt.Errorf("return value 1: %w", convErr)
		}
		return convErr
	}
	bridge.result1 = converted
	return nil
}

func (bridge *valueBridge) clear() {
	bridge.dirty = false
	bridge.argumentError = nil
	bridge.secondArgumentError = nil
	bridge.callbackErrors = nil
	bridge.results = nil
	bridge.result1 = Value{}
	bridge.resultBuffer = nil
	bridge.pendingGlobals = nil
	bridge.pendingArguments = nil
	if len(bridge.handleByValue) > 0 {
		clear(bridge.handleByValue)
	}
	if len(bridge.handleByData) > 0 {
		clear(bridge.handleByData)
	}
	if len(bridge.convertedValues) > 0 {
		clear(bridge.convertedValues)
	}
	if bridge.userDataPoolUsed > 0 {
		for index := range bridge.userDataPoolUsed {
			bridge.userDataPool[index].Clear()
		}
		bridge.userDataPoolUsed = 0
	}
	if bridge.handlePoolUsed > 0 {
		for index := range bridge.handlePoolUsed {
			data := bridge.handlePool[index]
			data.handleType = nil
			data.value = nil
			data.generation = 0
		}
		bridge.handlePoolUsed = 0
		bridge.handleGeneration++
		if bridge.handleGeneration == 0 {
			bridge.handleGeneration = 1
		}
	}
	bridge.resetHostCallPool()
}

func (bridge *valueBridge) finalizeResult1(err error) (Value, error) {
	argumentError := bridge.argumentError
	secondArgumentError := bridge.secondArgumentError
	result := bridge.result1

	if argumentError == nil && err == nil {
		bridge.clear()
		return result, nil
	}
	if argumentError != nil {
		var joined []error
		if err != nil && !bridge.machine.MatchesObservedArgError(err) {
			joined = append(joined, translateObservedError(bridge.machine, err))
		}
		joined = append(joined, argumentError)
		if secondArgumentError != nil {
			joined = append(joined, secondArgumentError)
		}
		bridge.clear()
		if len(joined) == 1 {
			return Nil(), argumentError
		}
		return Nil(), errors.Join(joined...)
	}
	translated := translateObservedError(bridge.machine, err)
	bridge.clear()
	return Nil(), translated
}

func (bridge *valueBridge) finalizeResult(usage vm.Usage, profileEntries []vm.ProfileEntry, randomSeed uint64, err error) (EvalResult, error) {
	argumentError := bridge.argumentError
	secondArgumentError := bridge.secondArgumentError
	callbackErrors := bridge.callbackErrors
	results := bridge.results

	var profile []ProfileEntry
	if len(profileEntries) > 0 {
		profile = make([]ProfileEntry, len(profileEntries))
		for i, entry := range profileEntries {
			profile[i] = ProfileEntry{
				Source:         entry.Source,
				Function:       entry.Function,
				Line:           entry.Line,
				ExecutionUnits: entry.ExecutionUnits,
				MemoryBytes:    entry.MemoryBytes,
			}
		}
	}

	result := EvalResult{
		Usage: Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		},
		RandomSeed:     randomSeed,
		Profile:        profile,
		CallbackErrors: callbackErrors,
	}
	if argumentError != nil {
		var joined []error
		if err != nil && !bridge.machine.MatchesObservedArgError(err) {
			joined = append(joined, translateObservedError(bridge.machine, err))
		}
		joined = append(joined, argumentError)
		if secondArgumentError != nil {
			joined = append(joined, secondArgumentError)
		}
		bridge.clear()
		if len(joined) == 1 {
			return result, argumentError
		}
		return result, errors.Join(joined...)
	}
	if err != nil {
		translated := translateObservedError(bridge.machine, err)
		bridge.clear()
		return result, translated
	}
	bridge.clear()
	result.Values = results
	return result, nil
}

func translateObservedError(machine *vm.Machine, err error) error {
	translated := translateVMError(err)
	if innerTrace, sentinelErr := machine.MatchesObservedReturnError(err); sentinelErr != nil {
		var runtimeErr *RuntimeError
		if errors.As(translated, &runtimeErr) {
			if innerTrace != "" {
				runtimeErr.Traceback = innerTrace + "\n" + runtimeErr.Traceback
			}
			return &wrappedRuntimeError{
				runtime: runtimeErr,
				cause:   sentinelErr,
			}
		}
		return sentinelErr
	}
	return translated
}

func translateVMError(err error) error {
	var vmLimitErr *vm.LimitError
	if errors.As(err, &vmLimitErr) {
		var sentinel error
		switch {
		case errors.Is(err, vm.ErrExecutionLimitExceeded):
			sentinel = ErrExecutionLimitExceeded
		case errors.Is(err, vm.ErrMemoryLimitExceeded):
			sentinel = ErrMemoryLimitExceeded
		default:
			sentinel = err
		}
		return &LimitError{
			Err:       sentinel,
			Detail:    vmLimitErr.Detail,
			ChunkName: vmLimitErr.Source,
			Function:  vmLimitErr.Function,
			Line:      vmLimitErr.Line,
			Traceback: vmLimitErr.Traceback,
		}
	}
	switch {
	case errors.Is(err, vm.ErrExecutionLimitExceeded):
		detail := strings.TrimPrefix(err.Error(), vm.ErrExecutionLimitExceeded.Error()+": ")
		if detail == vm.ErrExecutionLimitExceeded.Error() || detail == "" {
			return ErrExecutionLimitExceeded
		}
		return fmt.Errorf("%w: %s", ErrExecutionLimitExceeded, detail)
	case errors.Is(err, vm.ErrMemoryLimitExceeded):
		detail := strings.TrimPrefix(err.Error(), vm.ErrMemoryLimitExceeded.Error()+": ")
		if detail == vm.ErrMemoryLimitExceeded.Error() || detail == "" {
			return ErrMemoryLimitExceeded
		}
		return fmt.Errorf("%w: %s", ErrMemoryLimitExceeded, detail)
	case errors.Is(err, vm.ErrNotCallable):
		return ErrNotCallable
	case errors.Is(err, vm.ErrNestingTooDeep):
		return ErrNestingTooDeep
	case errors.Is(err, vm.ErrReentrantCall):
		return &RuntimeError{Message: err.Error()}
	case errors.Is(err, vm.ErrVMSuspended):
		return ErrVMSuspended
	case errors.Is(err, vm.ErrSuspendedClosed):
		return ErrSuspendedClosed
	}
	var vmCanceled *vm.CanceledError
	if errors.As(err, &vmCanceled) {
		return &canceledError{cause: vmCanceled.Cause}
	}
	if errors.Is(err, vm.ErrCanceled) {
		return ErrCanceled
	}
	var panicErr *vm.PanicError
	if errors.As(err, &panicErr) {
		return &PanicError{
			Value: panicErr.Value,
			Stack: panicErr.Stack,
		}
	}
	var runtimeErr *vm.RuntimeError
	if errors.As(err, &runtimeErr) {
		decodedValue := Nil()
		if !runtimeErr.Value.IsNil() {
			decoder := newValueDecoder(nil, false)
			decoder.detachHandles = true
			if converted, convErr := decoder.convert(runtimeErr.Value, 0); convErr == nil {
				decodedValue = converted
			}
		}
		return &RuntimeError{
			Message:   runtimeErr.Message,
			Traceback: runtimeErr.Traceback,
			Value:     decodedValue,
		}
	}
	return err
}
