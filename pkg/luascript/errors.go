package luascript

import (
	"errors"
	"fmt"
)

var (
	// ErrEmptyChunkName is returned when compiling a chunk without a name.
	ErrEmptyChunkName = errors.New("luascript: chunk name must not be empty")
	// ErrSourceTooLarge is returned when source bytes exceed MaxSourceBytes.
	ErrSourceTooLarge = errors.New("luascript: source exceeds maximum allowed size")
	// ErrInvalidLimits is returned when resource limits are zero or negative.
	ErrInvalidLimits = errors.New("luascript: invalid resource limits")
	// ErrNilChunk is returned when executing a nil Chunk.
	ErrNilChunk = errors.New("luascript: chunk must not be nil")
	// ErrExecutionLimitExceeded is returned when a script exhausts its execution unit budget.
	ErrExecutionLimitExceeded = errors.New("luascript: execution unit limit exceeded")
	// ErrMemoryLimitExceeded is returned when a script exhausts its metered memory budget.
	ErrMemoryLimitExceeded = errors.New("luascript: memory limit exceeded")
	// ErrNotCallable is returned when Call runs a chunk that does not return a Lua function.
	ErrNotCallable = errors.New("luascript: chunk did not return a function")
	// ErrNestingTooDeep is returned when a Go or Lua value exceeds the maximum nesting depth.
	ErrNestingTooDeep = errors.New("luascript: value nesting depth exceeded")
	// ErrUnsupportedValue is returned when strict marshaling cannot represent a Lua value without loss.
	ErrUnsupportedValue = errors.New("luascript: unsupported Lua value")
	// ErrCanceled is returned when execution is stopped because the call's
	// context.Context was canceled or exceeded its deadline.
	// The returned error wraps both ErrCanceled and context.Cause(ctx).
	ErrCanceled = errors.New("luascript: execution canceled")
	// ErrInvalidChunk is returned when serialized chunk bytes are malformed, corrupt, exceed caps, or fail bytecode verification.
	ErrInvalidChunk = errors.New("luascript: invalid serialized chunk")
	// ErrUnsupportedChunkVersion is returned when serialized chunk bytes were produced by an incompatible format or compiler version.
	ErrUnsupportedChunkVersion = errors.New("luascript: unsupported serialized chunk version")
	// ErrVMSuspended is returned when Eval, Call, StartEval, or StartCall is invoked
	// on a VM that currently owns an active Suspended computation.
	ErrVMSuspended = errors.New("luascript: VM has an active suspended call")
	// ErrSuspendedClosed is returned when Resume is called on a Suspended handle that
	// has already completed, failed, been discarded, or been invalidated by VM.Reset.
	ErrSuspendedClosed = errors.New("luascript: suspended call is no longer active")
	// ErrStaleHandle is returned when a VM-pooled handle created by VM.NewHandle or
	// HostCall.NewHandle is used after its call has ended, after VM.Reset, or with
	// a different VM, or when a PinnedHandle is used after Release or with a different VM.
	ErrStaleHandle = errors.New("luascript: handle is no longer valid")
	// ErrNotPinnable is returned when VM.Pin is called with a mutable or non-pinnable value.
	ErrNotPinnable = errors.New("luascript: value cannot be pinned")
)

// CompileError reports a syntax or compilation failure in Lua source code.
type CompileError struct {
	// ChunkName is the logical name passed to Compile.
	ChunkName string
	// Line is the 1-based source line where the error occurred, or 0 if unavailable.
	Line int
	// Column is the 1-based source column where the error occurred, or 0 if unavailable.
	Column int
	// Message describes the syntax or compilation failure.
	Message string
}

func (compileErr *CompileError) Error() string {
	if compileErr.Line > 0 {
		if compileErr.Column > 0 {
			return fmt.Sprintf("%s:%d:%d: %s", compileErr.ChunkName, compileErr.Line, compileErr.Column, compileErr.Message)
		}
		return fmt.Sprintf("%s:%d: %s", compileErr.ChunkName, compileErr.Line, compileErr.Message)
	}
	return fmt.Sprintf("%s: %s", compileErr.ChunkName, compileErr.Message)
}

// RuntimeError reports an execution failure raised by Lua code or a host callback.
type RuntimeError struct {
	// Message is the string representation of the raised Lua error value.
	Message string
	// Traceback is the formatted Lua call stack where the error occurred.
	Traceback string
	// Value is the decoded Lua error value (for example, a table passed to error()).
	// It is decoded without additional quota metering after the call terminates;
	// if decoding fails (such as for a cyclic table), Value is Nil().
	Value Value
}

// PanicError reports a Go panic recovered from a host callback during VM execution.
type PanicError struct {
	// Value is the value passed to panic (or the Go runtime error from a runtime panic).
	Value any
	// Stack is the Go goroutine stack trace captured where the panic was recovered.
	Stack []byte
}

func (panicErr *PanicError) Error() string {
	return fmt.Sprintf("luascript: host callback panic: %v", panicErr.Value)
}

// LimitError reports a quota breach along with the Lua source location where
// execution stopped. It unwraps to ErrExecutionLimitExceeded or ErrMemoryLimitExceeded.
type LimitError struct {
	// Err is the underlying sentinel error (ErrExecutionLimitExceeded or ErrMemoryLimitExceeded).
	Err error
	// Detail describes the quota threshold that was exceeded.
	Detail string
	// ChunkName is the short Lua source name where execution stopped, if known.
	ChunkName string
	// Function is the Lua function name where execution stopped, if known.
	Function string
	// Line is the 1-based Lua source line where execution stopped, or 0 if unknown.
	Line int
	// Traceback is the bounded Lua call stack captured when execution stopped.
	Traceback string
}

func (limitErr *LimitError) Unwrap() error {
	return limitErr.Err
}

func (limitErr *LimitError) Error() string {
	if limitErr.ChunkName != "" && limitErr.Line > 0 {
		if limitErr.Detail != "" {
			return fmt.Sprintf("%s at %s:%d: %s", limitErr.Err.Error(), limitErr.ChunkName, limitErr.Line, limitErr.Detail)
		}
		return fmt.Sprintf("%s at %s:%d", limitErr.Err.Error(), limitErr.ChunkName, limitErr.Line)
	}
	if limitErr.Detail != "" {
		return fmt.Sprintf("%s: %s", limitErr.Err.Error(), limitErr.Detail)
	}
	return limitErr.Err.Error()
}

// HostArgumentError reports a Lua argument that could not cross the strict host callback boundary.
type HostArgumentError struct {
	// Function is the registered host callback name.
	Function string
	// Index is the 1-based Lua argument position that failed to decode.
	Index int
	// Err is the underlying decoding error.
	Err error
	// Caught reports whether Lua caught the argument error with pcall or xpcall.
	Caught bool
}

func (argErr *HostArgumentError) Error() string {
	return fmt.Sprintf("%s argument %d: %v", argErr.Function, argErr.Index, argErr.Err)
}

func (argErr *HostArgumentError) Unwrap() error {
	return argErr.Err
}

func (runtimeErr *RuntimeError) Error() string {
	if runtimeErr.Traceback != "" {
		return fmt.Sprintf("%s\n%s", runtimeErr.Message, runtimeErr.Traceback)
	}
	return runtimeErr.Message
}

type wrappedRuntimeError struct {
	runtime *RuntimeError
	cause   error
}

func (wrapped *wrappedRuntimeError) Error() string {
	return wrapped.runtime.Error()
}

func (wrapped *wrappedRuntimeError) Unwrap() []error {
	return []error{wrapped.runtime, wrapped.cause}
}

type canceledError struct {
	cause error
}

func (canceled *canceledError) Error() string {
	if canceled.cause == nil {
		return ErrCanceled.Error()
	}
	return fmt.Sprintf("%s: %v", ErrCanceled.Error(), canceled.cause)
}

func (canceled *canceledError) Unwrap() []error {
	if canceled.cause == nil {
		return []error{ErrCanceled}
	}
	return []error{ErrCanceled, canceled.cause}
}
