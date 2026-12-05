package luascript

import "fmt"

const (
	// DefaultMaxSourceBytes is the default upper bound for Lua source size (16 KiB).
	DefaultMaxSourceBytes = 16 * 1024
	// DefaultMaxExecutionUnits is the default upper bound for metered VM execution units.
	DefaultMaxExecutionUnits uint64 = 10_000
	// DefaultMaxMemoryBytes is the default upper bound for metered guest allocation (128 KiB).
	DefaultMaxMemoryBytes uint64 = 128 * 1024
	// DefaultMaxModules is the default cap on distinct modules loaded per call via require.
	DefaultMaxModules = 64
	// DefaultMaxRequireDepth is the default cap on nested require() recursion depth.
	DefaultMaxRequireDepth = 16
	// DefaultMaxChunkBytes is the default maximum byte size for a serialized binary chunk (256 KiB).
	DefaultMaxChunkBytes = 256 * 1024
	// DefaultMaxChunkOpcodes is the default maximum opcode count allowed when loading a binary chunk.
	DefaultMaxChunkOpcodes = 32_768
	// DefaultMaxChunkConstants is the default maximum constant pool size allowed when loading a binary chunk.
	DefaultMaxChunkConstants = 4_096
	// DefaultMaxChunkStringBytes is the default maximum cumulative string bytes allowed when loading a binary chunk (128 KiB).
	DefaultMaxChunkStringBytes = 128 * 1024
)

// Limits defines resource bounds enforced during compilation and execution.
type Limits struct {
	// MaxSourceBytes caps the input Lua source size in bytes when passed to
	// Compile via CompileOptions(). It is a compile-time cap only and is not
	// enforced by VM.Eval or VM.Call on already-compiled chunks; zero is allowed
	// when configuring a VM.
	MaxSourceBytes int
	// MaxExecutionUnits caps metered VM work per execution.
	MaxExecutionUnits uint64
	// MaxMemoryBytes caps metered guest allocations per execution.
	MaxMemoryBytes uint64
}

// DefaultLimits returns conservative resource bounds suitable for embedded scripts.
func DefaultLimits() Limits {
	return Limits{
		MaxSourceBytes:    DefaultMaxSourceBytes,
		MaxExecutionUnits: DefaultMaxExecutionUnits,
		MaxMemoryBytes:    DefaultMaxMemoryBytes,
	}
}

// Validate checks that execution and memory limits are strictly positive
// and that MaxSourceBytes is not negative.
func (limits Limits) Validate() error {
	if limits.MaxSourceBytes < 0 {
		return fmt.Errorf("%w: MaxSourceBytes must not be negative", ErrInvalidLimits)
	}
	if limits.MaxExecutionUnits == 0 {
		return fmt.Errorf("%w: MaxExecutionUnits must be positive", ErrInvalidLimits)
	}
	if limits.MaxMemoryBytes == 0 {
		return fmt.Errorf("%w: MaxMemoryBytes must be positive", ErrInvalidLimits)
	}
	return nil
}

// CompileOptions returns CompileOptions configured with limits.MaxSourceBytes.
func (limits Limits) CompileOptions() CompileOptions {
	return CompileOptions{
		MaxSourceBytes: limits.MaxSourceBytes,
	}
}

// Usage reports the metered execution units and memory consumed by a VM run.
type Usage struct {
	// ExecutionUnits is the metered VM work consumed during the run.
	ExecutionUnits uint64
	// MemoryBytes is the metered guest memory consumed during the run,
	// clamped to MaxMemoryBytes if the memory limit was exceeded.
	MemoryBytes uint64
}
