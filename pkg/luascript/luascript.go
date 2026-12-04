package luascript

import (
	"errors"
	"fmt"
	"maps"
	"slices"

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
	limits  Limits
	machine *vm.Machine
	strict  bool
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

	return &VM{
		limits:  limits,
		machine: machine,
		strict:  strict,
	}, nil
}

// Limits returns the VM's active resource limits.
func (instance *VM) Limits() Limits {
	return instance.limits
}

// Reset clears per-run state and applies new resource limits for the next call.
func (instance *VM) Reset(limits Limits) error {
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

	bridge := valueBridge{machine: instance.machine, strict: instance.strict}
	rawResults, usage, err := instance.machine.Eval(
		chunk.unit,
		bridge.globalsBuilder(options.Globals),
	)
	return bridge.finalizeResult(rawResults, usage, err)
}

// Call executes a precompiled chunk that returns a Lua function (such as
// `return function(ctx, args) ... end`) and invokes that function with arguments
// inside a single fresh call environment and metered quota budget.
func (instance *VM) Call(chunk *Chunk, options CallOptions, arguments ...Value) (EvalResult, error) {
	if chunk == nil || chunk.unit == nil {
		return EvalResult{}, ErrNilChunk
	}

	bridge := valueBridge{machine: instance.machine, strict: instance.strict}
	rawResults, usage, err := instance.machine.Call(
		chunk.unit,
		bridge.globalsBuilder(options.Globals),
		func() ([]rt.Value, error) {
			converted := make([]rt.Value, len(arguments))
			for idx, arg := range arguments {
				rtVal, err := bridge.toRuntimeValue(arg, 0)
				if err != nil {
					return nil, err
				}
				converted[idx] = rtVal
			}
			return converted, nil
		},
	)
	return bridge.finalizeResult(rawResults, usage, err)
}

func (bridge *valueBridge) globalsBuilder(globals map[string]Value) func(env *rt.Table) error {
	if len(globals) == 0 {
		return nil
	}
	return func(env *rt.Table) error {
		keys := slices.Sorted(maps.Keys(globals))
		runtimeInstance := bridge.machine.Runtime()
		for _, key := range keys {
			val, err := bridge.toRuntimeValue(globals[key], 0)
			if err != nil {
				return err
			}
			runtimeInstance.SetTable(env, rt.StringValue(key), val)
		}
		return nil
	}
}

func (bridge *valueBridge) finalizeResult(rawResults []rt.Value, usage vm.Usage, err error) (EvalResult, error) {
	result := EvalResult{
		Usage: Usage{
			ExecutionUnits: usage.ExecutionUnits,
			MemoryBytes:    usage.MemoryBytes,
		},
	}
	if bridge.argumentError != nil {
		if errors.Is(err, vm.ErrExecutionLimitExceeded) || errors.Is(err, vm.ErrMemoryLimitExceeded) {
			return result, errors.Join(translateVMError(err), bridge.argumentError)
		}
		return result, bridge.argumentError
	}
	if err != nil {
		return result, translateVMError(err)
	}
	if len(rawResults) > 0 {
		values := make([]Value, len(rawResults))
		decoder := newValueDecoder(bridge.strict)
		for idx, rawVal := range rawResults {
			converted, convErr := decoder.convert(rawVal, 0)
			if convErr != nil {
				if bridge.strict {
					return result, fmt.Errorf("return value %d: %w", idx+1, convErr)
				}
				return result, convErr
			}
			values[idx] = converted
		}
		result.Values = values
	}
	return result, nil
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
