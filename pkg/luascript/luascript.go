package luascript

import (
	"context"
	"errors"
	"fmt"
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
<<<<<<< HEAD
	// ModuleLoader enables Lua's require(name) global backed by host-resolved chunks.
	// When nil, require is not present in the sandbox environment.
	ModuleLoader ModuleLoader
	// MaxModules caps distinct modules loaded per call. Zero uses DefaultMaxModules.
	MaxModules int
	// MaxRequireDepth caps nested require() recursion depth. Zero uses DefaultMaxRequireDepth.
	MaxRequireDepth int
=======
	// UncheckedBytecode opts in to the unchecked bytecode run loop for verified,
	// in-process compiled chunks. Default is false (bounds-checked hardened mode).
	// Chunks loaded from binary data always execute in bounds-checked mode.
	UncheckedBytecode bool
>>>>>>> 5f6698c (Add opt-in unchecked bytecode loop and harden verifier (#88))
}

// CallOptions configures optional per-call environment globals, cancellation context, and PRNG seed.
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
}

// EvalResult holds the converted return values, effective PRNG seed, and metered resource usage of a VM call.
type EvalResult struct {
	// Values holds the decoded return values from the executed Lua chunk or function.
	Values []Value
	// Usage reports the metered execution units and memory consumed by the run.
	Usage Usage
	// RandomSeed reports the initial PRNG seed used for this call so the run can
	// be replayed with CallOptions{RandomSeed: result.RandomSeed}.
	RandomSeed uint64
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

<<<<<<< HEAD
	var machineOptions []vm.Option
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

=======
>>>>>>> 5f6698c (Add opt-in unchecked bytecode loop and harden verifier (#88))
	machine := vm.NewWithOptions(vm.Limits{
		MaxSourceBytes:    limits.MaxSourceBytes,
		MaxExecutionUnits: limits.MaxExecutionUnits,
		MaxMemoryBytes:    limits.MaxMemoryBytes,
<<<<<<< HEAD
	}, machineOptions...)
=======
	}, vm.WithUncheckedBytecode(options.UncheckedBytecode))
>>>>>>> 5f6698c (Add opt-in unchecked bytecode loop and harden verifier (#88))

	bridge := &valueBridge{
		machine: machine,
		strict:  strict,
	}
	bridge.skipBaseFn = bridge.hasPendingGlobal
	bridge.buildGlobalsFn = bridge.applyPendingGlobals
	bridge.buildArgumentsFn = bridge.buildPendingArguments
	bridge.decodeResultsFn = bridge.decodeResults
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

	instance.bridge.prepare(options.Globals, nil)
	envCapacity := envTableLayout(instance.machine, options.Globals)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.bridge.skipBaseFn
		buildGlobals = instance.bridge.buildGlobalsFn
	}
	usage, err := instance.machine.Eval(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		envCapacity,
		skipBase,
		buildGlobals,
		instance.bridge.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, options.RandomSeed, err)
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

	instance.bridge.prepare(options.Globals, arguments)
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
	usage, err := instance.machine.Call(
		options.Context,
		chunk.unit,
		options.RandomSeed,
		envCapacity,
		skipBase,
		buildGlobals,
		buildArguments,
		instance.bridge.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, options.RandomSeed, err)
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

func (bridge *valueBridge) prepare(globals map[string]Value, arguments []Value) {
	bridge.argumentError = nil
	bridge.secondArgumentError = nil
	bridge.callbackErrors = nil
	bridge.results = nil
	bridge.pendingGlobals = globals
	bridge.pendingArguments = arguments
	bridge.handleMetatables = nil
	bridge.handleByValue = nil
	bridge.handleByData = nil
	bridge.readOnlyNewIndex = nil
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
	for _, argument := range arguments {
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
	values := make([]Value, len(rawResults))
	decoder := newValueDecoder(runtimeInstance, bridge.strict)
	for index, rawVal := range rawResults {
		converted, convErr := decoder.convert(rawVal, 0)
		if convErr != nil {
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

func (bridge *valueBridge) finalizeResult(usage vm.Usage, randomSeed uint64, err error) (EvalResult, error) {
	argumentError := bridge.argumentError
	secondArgumentError := bridge.secondArgumentError
	callbackErrors := bridge.callbackErrors
	results := bridge.results
	bridge.argumentError = nil
	bridge.secondArgumentError = nil
	bridge.callbackErrors = nil
	bridge.results = nil
	bridge.pendingGlobals = nil
	bridge.pendingArguments = nil
	bridge.handleMetatables = nil
	bridge.handleByValue = nil
	bridge.handleByData = nil
	bridge.readOnlyNewIndex = nil

	result := EvalResult{
		Usage: Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		},
		RandomSeed:     randomSeed,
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
		if len(joined) == 1 {
			return result, argumentError
		}
		return result, errors.Join(joined...)
	}
	if err != nil {
		return result, translateObservedError(bridge.machine, err)
	}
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
