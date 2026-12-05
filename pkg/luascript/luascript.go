package luascript

import (
	"errors"
	"fmt"
	"slices"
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

// VMOptions configures a sandboxed VM instance.
type VMOptions struct {
	// Limits specifies the resource limits enforced on execution. Zero uses DefaultLimits.
	Limits Limits
}

// CallOptions configures optional per-call environment globals.
type CallOptions struct {
	// Globals injects additional host values into the fresh per-call _ENV.
	Globals map[string]Value
}

// EvalResult holds the converted return values and metered resource usage of a VM call.
type EvalResult struct {
	Values []Value
	Usage  Usage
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
	limits           Limits
	machine          *vm.Machine
	strict           bool
	bridge           valueBridge
	skipBaseFn       func(name string) bool
	buildGlobalsFn   func(env *rt.Table) error
	buildArgumentsFn func(buffer []rt.Value) ([]rt.Value, error)
	decodeResultsFn  func(rawResults []rt.Value) error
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

	machine := vm.New(vm.Limits{
		MaxExecutionUnits: limits.MaxExecutionUnits,
		MaxMemoryBytes:    limits.MaxMemoryBytes,
	})

	instance := &VM{
		limits:  limits,
		machine: machine,
		strict:  strict,
		bridge: valueBridge{
			machine: machine,
			strict:  strict,
		},
	}
	instance.skipBaseFn = instance.bridge.hasPendingGlobal
	instance.buildGlobalsFn = instance.bridge.applyPendingGlobals
	instance.buildArgumentsFn = instance.bridge.buildPendingArguments
	instance.decodeResultsFn = instance.bridge.decodeResults
	return instance, nil
}

// Limits returns the VM's active resource limits.
func (instance *VM) Limits() Limits {
	return instance.limits
}

// Reset clears per-run state and applies new resource limits for the next call.
func (instance *VM) Reset(limits Limits) error {
	if instance.machine.IsRunning() {
		return &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if err := limits.Validate(); err != nil {
		return err
	}
	instance.limits = limits
	instance.machine.Reset(vm.Limits{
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
	envCapacity := envTableLayout(instance.machine, options.Globals, instance.limits.MaxExecutionUnits)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.skipBaseFn
		buildGlobals = instance.buildGlobalsFn
	}
	usage, err := instance.machine.Eval(
		chunk.unit,
		envCapacity,
		skipBase,
		buildGlobals,
		instance.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, err)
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
		buildArguments = instance.buildArgumentsFn
	}
	envCapacity := envTableLayout(instance.machine, options.Globals, instance.limits.MaxExecutionUnits)
	var skipBase func(name string) bool
	var buildGlobals func(env *rt.Table) error
	if len(options.Globals) > 0 {
		skipBase = instance.skipBaseFn
		buildGlobals = instance.buildGlobalsFn
	}
	usage, err := instance.machine.Call(
		chunk.unit,
		envCapacity,
		skipBase,
		buildGlobals,
		buildArguments,
		instance.decodeResultsFn,
	)
	return instance.bridge.finalizeResult(usage, err)
}

func envTableLayout(machine *vm.Machine, globals map[string]Value, maxExecutionUnits uint64) int {
	capacity := machine.BaseGlobalCount() + 1
	if len(globals) == 0 {
		return capacity
	}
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
	bridge.results = nil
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
	for _, argument := range arguments {
		runtimeValue, err := bridge.toRuntimeValue(argument, 0)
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
		val, err := bridge.toRuntimeValue(globals[key], 0)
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

func (bridge *valueBridge) finalizeResult(usage vm.Usage, err error) (EvalResult, error) {
	argumentError := bridge.argumentError
	secondArgumentError := bridge.secondArgumentError
	results := bridge.results
	bridge.argumentError = nil
	bridge.secondArgumentError = nil
	bridge.results = nil
	bridge.pendingGlobals = nil
	bridge.pendingArguments = nil

	result := EvalResult{
		Usage: Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		},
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
	if sentinelErr, ok := machine.MatchesObservedReturnError(err); ok {
		var runtimeErr *RuntimeError
		if errors.As(translated, &runtimeErr) {
			runtimeErr.cause = sentinelErr
			return runtimeErr
		}
		return sentinelErr
	}
	return translated
}

func translateVMError(err error) error {
	switch {
	case errors.Is(err, vm.ErrExecutionLimitExceeded):
		return fmt.Errorf("%w: %s", ErrExecutionLimitExceeded, err.Error())
	case errors.Is(err, vm.ErrMemoryLimitExceeded):
		return fmt.Errorf("%w: %s", ErrMemoryLimitExceeded, err.Error())
	case errors.Is(err, vm.ErrNotCallable):
		return ErrNotCallable
	case errors.Is(err, vm.ErrNestingTooDeep):
		return ErrNestingTooDeep
	case errors.Is(err, vm.ErrReentrantCall):
		return &RuntimeError{Message: err.Error()}
	}
	var runtimeErr *vm.RuntimeError
	if errors.As(err, &runtimeErr) {
		return &RuntimeError{
			Message:   runtimeErr.Message,
			Traceback: runtimeErr.Traceback,
		}
	}
	return err
}
