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
)

// CompileError reports a syntax or compilation failure in Lua source code.
type CompileError struct {
	ChunkName string
	Line      int
	Column    int
	Message   string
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
	Message   string
	Traceback string
}

// HostArgumentError reports a Lua argument that could not cross the strict host callback boundary.
type HostArgumentError struct {
	Function string
	Index    int
	Err      error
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

func (wrapped *wrappedRuntimeError) Unwrap() error {
	return wrapped.runtime
}

func (wrapped *wrappedRuntimeError) Is(target error) bool {
	return errors.Is(wrapped.cause, target)
}
