package coroutinelib_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/coroutinelib"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalWithStdlib(t *testing.T, source string) (luascript.EvalResult, error) {
	t.Helper()
	chunk, err := luascript.Compile("coroutinelib_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	return instance.Eval(chunk, luascript.CallOptions{})
}

func TestLoadReturnsFrozenTableWithAllMembers(t *testing.T) {
	r := rt.New(nil)
	tbl := coroutinelib.Load(r)
	require.NotNil(t, tbl)

	expected := []string{"close", "create", "isyieldable", "resume", "running", "status", "wrap", "yield"}
	for _, name := range expected {
		v := tbl.Get(rt.StringValue(name))
		_, ok := v.TryCallable()
		assert.True(t, ok, "expected coroutine.%s to be callable", name)
	}

	err := r.SetTableCheck(tbl, rt.StringValue("extra"), rt.IntValue(1))
	require.Error(t, err, "coroutine table must be frozen")
}

func TestArgumentValidation(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{name: "create_no_arg", source: `coroutine.create()`},
		{name: "create_non_func", source: `coroutine.create(123)`},
		{name: "create_callable_table", source: `coroutine.create(setmetatable({}, {__call = function() end}))`},
		{name: "wrap_no_arg", source: `coroutine.wrap()`},
		{name: "wrap_non_func", source: `coroutine.wrap("not a function")`},
		{name: "wrap_callable_table", source: `coroutine.wrap(setmetatable({}, {__call = function() end}))`},
		{name: "resume_no_arg", source: `coroutine.resume()`},
		{name: "resume_non_thread", source: `coroutine.resume(42)`},
		{name: "status_no_arg", source: `coroutine.status()`},
		{name: "status_non_thread", source: `coroutine.status({})`},
		{name: "isyieldable_non_thread", source: `coroutine.isyieldable(123)`},
		{name: "close_no_arg", source: `coroutine.close()`},
		{name: "close_non_thread", source: `coroutine.close("bad")`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := evalWithStdlib(t, tc.source)
			require.Error(t, err)
		})
	}
}

func TestCreateAndWrapAcceptGoFunction(t *testing.T) {
	results, err := evalWithStdlib(t, `
		local co = coroutine.create(math.abs)
		local ok, val = coroutine.resume(co, -42)
		assert(ok == true and val == 42)
		assert(coroutine.status(co) == "dead")

		local w = coroutine.wrap(math.max)
		assert(w(3, 9, 1) == 9)
		return val
	`)
	require.NoError(t, err)
	require.Len(t, results.Values, 1)
	n, ok := results.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), n)
}
