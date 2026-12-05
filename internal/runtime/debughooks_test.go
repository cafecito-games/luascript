package runtime

import (
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLineHookInstrumentedRunLoop(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	src := []byte("local a = 1\nlocal b = 2\nlocal c = a + b\nreturn c\n")
	clos, err := r.CompileAndLoadLuaChunk("hook_lines", src, TableValue(r.GlobalEnv()))
	require.NoError(t, err)

	var seenLines []int64
	hookFn := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
		line, lineErr := c.IntArg(1)
		if lineErr != nil {
			return nil, lineErr
		}
		seenLines = append(seenLines, line)
		return c.Next(), nil
	}, "line_hook", 2, false, NoYieldAcross)

	mt.SetupHooks(DebugHooks{
		DebugHookFlags: HookFlagLine,
		Hook:           FunctionValue(hookFn),
	})
	defer mt.SetupHooks(DebugHooks{})

	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(clos), nil, term))
	assert.Equal(t, IntValue(3), term.Get(0))
	assert.Equal(t, []int64{1, 2, 3, 4}, seenLines)
}

func TestLineHookErrorPropagation(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	src := []byte("local a = 1\nlocal b = 2\nreturn a + b\n")
	clos, err := r.CompileAndLoadLuaChunk("hook_err", src, TableValue(r.GlobalEnv()))
	require.NoError(t, err)

	boom := errors.New("hook boom")
	hookFn := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
		line, lineErr := c.IntArg(1)
		if lineErr != nil {
			return nil, lineErr
		}
		if line == 2 {
			return nil, boom
		}
		return c.Next(), nil
	}, "line_hook_err", 2, false, NoYieldAcross)

	mt.SetupHooks(DebugHooks{
		DebugHookFlags: HookFlagLine,
		Hook:           FunctionValue(hookFn),
	})
	defer mt.SetupHooks(DebugHooks{})

	term := NewTerminationWith(nil, 1, false)
	err = Call(mt, FunctionValue(clos), nil, term)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hook boom")
}

func TestLineHookLuaCallbackDoesNotRecurse(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	hookChunk, err := r.CompileAndLoadLuaChunk("lua_hook", []byte(`
		return function(event, line)
			local x = line + 1
			return x
		end
	`), TableValue(r.GlobalEnv()))
	require.NoError(t, err)
	hookTerm := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(hookChunk), nil, hookTerm))

	mt.SetupHooks(DebugHooks{
		DebugHookFlags: HookFlagLine,
		Hook:           hookTerm.Get(0),
	})
	defer mt.SetupHooks(DebugHooks{})

	src := []byte("local s = 0\nfor i = 1, 5 do\n  s = s + i\nend\nreturn s\n")
	clos, err := r.CompileAndLoadLuaChunk("target", src, TableValue(r.GlobalEnv()))
	require.NoError(t, err)
	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(clos), nil, term))
	assert.Equal(t, IntValue(15), term.Get(0))
}
