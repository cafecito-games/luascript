package luascript

import "fmt"

const (
	// DefaultMaxSourceBytes is the default upper bound for Lua source size (16 KiB).
	DefaultMaxSourceBytes = 16 * 1024
	// DefaultMaxExecutionUnits is the default upper bound for metered VM execution units.
	DefaultMaxExecutionUnits uint64 = 10_000
	// DefaultMaxMemoryBytes is the default upper bound for metered guest allocation (128 KiB).
	DefaultMaxMemoryBytes uint64 = 128 * 1024
)

// Limits defines resource bounds enforced during compilation and execution.
type Limits struct {
	// MaxSourceBytes caps the input Lua source size in bytes.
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

// Validate checks that all configured resource limits are strictly positive.
func (limits Limits) Validate() error {
	if limits.MaxSourceBytes <= 0 {
		return fmt.Errorf("%w: MaxSourceBytes must be positive", ErrInvalidLimits)
	}
	if limits.MaxExecutionUnits == 0 {
		return fmt.Errorf("%w: MaxExecutionUnits must be positive", ErrInvalidLimits)
	}
	if limits.MaxMemoryBytes == 0 {
		return fmt.Errorf("%w: MaxMemoryBytes must be positive", ErrInvalidLimits)
	}
	return nil
}

// Usage reports the metered execution units and memory consumed by a VM run.
type Usage struct {
	ExecutionUnits uint64
	MemoryBytes    uint64
}
