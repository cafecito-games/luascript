package compiler_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/compiler"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLua(t *testing.T, source string, globals map[string]luascript.Value) []luascript.Value {
	t.Helper()
	chunk, err := luascript.Compile("test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err, "source:\n%s", source)
	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	result, err := vm.Eval(chunk, luascript.CallOptions{Globals: globals})
	require.NoError(t, err, "source:\n%s", source)
	return result.Values
}

func assertInt(t *testing.T, value luascript.Value, want int64) {
	t.Helper()
	got, ok := value.AsInt()
	require.True(t, ok, "expected int value, got kind=%v", value.Kind())
	assert.Equal(t, want, got)
}

func assertBool(t *testing.T, value luascript.Value, want bool) {
	t.Helper()
	got, ok := value.AsBool()
	require.True(t, ok, "expected bool value, got kind=%v", value.Kind())
	assert.Equal(t, want, got)
}

func assertString(t *testing.T, value luascript.Value, want string) {
	t.Helper()
	got, ok := value.AsString()
	require.True(t, ok, "expected string value, got kind=%v", value.Kind())
	assert.Equal(t, want, got)
}

func TestStabilizedCellOperands(t *testing.T) {
	t.Run("binary op x + f() with captured cell", func(t *testing.T) {
		values := evalLua(t, `
			local x = 1
			local function f()
				x = 10
				return 2
			end
			return x + f(), x
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 3)
		assertInt(t, values[1], 10)
	})

	t.Run("binary op x + late-captured closure", func(t *testing.T) {
		values := evalLua(t, `
			local x = 1
			local sum = x + (function() x = 10; return 2 end)()
			return sum, x
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 3)
		assertInt(t, values[1], 10)
	})

	t.Run("compare jump if x < f() with captured cell", func(t *testing.T) {
		values := evalLua(t, `
			local x = 1
			local function f()
				x = 100
				return 5
			end
			if x < f() then
				return true, x
			end
			return false, x
		`, nil)
		require.Len(t, values, 2)
		assertBool(t, values[0], true)
		assertInt(t, values[1], 100)
	})

	t.Run("compare jump if x < late-captured closure", func(t *testing.T) {
		values := evalLua(t, `
			local x = 1
			if x < (function() x = 100; return 5 end)() then
				return true, x
			end
			return false, x
		`, nil)
		require.Len(t, values, 2)
		assertBool(t, values[0], true)
		assertInt(t, values[1], 100)
	})

	t.Run("index exp t[f()] with captured cell", func(t *testing.T) {
		values := evalLua(t, `
			local t1 = { "first" }
			local t2 = { "second" }
			local t = t1
			local function f()
				t = t2
				return 1
			end
			return t[f()], t[1]
		`, nil)
		require.Len(t, values, 2)
		assertString(t, values[0], "first")
		assertString(t, values[1], "second")
	})

	t.Run("index exp t[late-captured closure]", func(t *testing.T) {
		values := evalLua(t, `
			local t1 = { "first" }
			local t2 = { "second" }
			local t = t1
			local value = t[(function() t = t2; return 1 end)()]
			return value, t[1]
		`, nil)
		require.Len(t, values, 2)
		assertString(t, values[0], "first")
		assertString(t, values[1], "second")
	})

	t.Run("late-captured local in call arguments", func(t *testing.T) {
		values := evalLua(t, `
			local function id(a, b, c)
				return a, b, c
			end
			local x = 1
			return id(x, (function() x = 2; return 2 end)(), 3)
		`, nil)
		require.Len(t, values, 3)
		assertInt(t, values[0], 1)
		assertInt(t, values[1], 2)
		assertInt(t, values[2], 3)
	})

	t.Run("late-captured local callee and method receiver", func(t *testing.T) {
		values := evalLua(t, `
			local function first(a) return "first:" .. a end
			local function second(a) return "second:" .. a end
			local fn = first
			local r1 = fn((function() fn = second; return "x" end)())

			local obj1 = { name = "one", get = function(self, v) return self.name .. ":" .. v end }
			local obj2 = { name = "two", get = function(self, v) return self.name .. ":" .. v end }
			local obj = obj1
			local r2 = obj:get((function() obj = obj2; return "y" end)())
			return r1, r2
		`, nil)
		require.Len(t, values, 2)
		assertString(t, values[0], "first:x")
		assertString(t, values[1], "one:y")
	})

	t.Run("late-captured local in return list", func(t *testing.T) {
		values := evalLua(t, `
			local function test()
				local x = 1
				return x, (function() x = 2; return 2 end)(), 3
			end
			return test()
		`, nil)
		require.Len(t, values, 3)
		assertInt(t, values[0], 1)
		assertInt(t, values[1], 2)
		assertInt(t, values[2], 3)
	})

	t.Run("table constructor evaluates computed key before value and stabilizes key", func(t *testing.T) {
		values := evalLua(t, `
			local x = 1
			local function key()
				x = 2
				return 1
			end
			local t1 = { [key()] = x }

			local k = 1
			local t2 = { [k] = (function() k = 2; return "ok" end)() }
			return t1[1], x, t2[1], t2[2], k
		`, nil)
		require.Len(t, values, 5)
		assertInt(t, values[0], 2)
		assertInt(t, values[1], 2)
		assertString(t, values[2], "ok")
		assert.True(t, values[3].IsNil())
		assertInt(t, values[4], 2)
	})
}

func TestLua55GlobalScoping(t *testing.T) {
	t.Run("global declaration shadows outer local across nested function", func(t *testing.T) {
		values := evalLua(t, `
			local x = "local"
			local function f()
				global x
				return x
			end
			return x, f()
		`, map[string]luascript.Value{
			"x": luascript.String("global-value"),
		})
		require.Len(t, values, 2)
		assertString(t, values[0], "local")
		assertString(t, values[1], "global-value")
	})

	t.Run("global const shadows outer local and forbids mutation", func(t *testing.T) {
		_, err := compiler.Compile("const_shadow.lua", []byte(`
			local y = 1
			local function f()
				global<const> y
				y = 2
			end
			f()
		`), compiler.Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "const global")
	})

	t.Run("outer explicit global takes precedence over inner nested function const wildcard", func(t *testing.T) {
		values := evalLua(t, `
			global X
			local function f()
				global<const> *
				X = 42
				return X
			end
			return f()
		`, nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 42)
	})

	t.Run("inner nested function const wildcard still restricts other globals", func(t *testing.T) {
		_, err := compiler.Compile("wildcard_restrict.lua", []byte(`
			global X
			local function f()
				global<const> *
				X = 1
				Y = 2
			end
		`), compiler.Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "const global")
	})

	t.Run("outer explicit global takes precedence over inner block const wildcard", func(t *testing.T) {
		values := evalLua(t, `
			global X
			do
				global<const> *
				X = 99
			end
			return X
		`, nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 99)
	})
}

func TestLua55SyntaxAndSemantics(t *testing.T) {
	t.Run("method syntax preserves named vararg parameter", func(t *testing.T) {
		values := evalLua(t, `
			local t = { prefix = "hi" }
			function t:foo(...args)
				return self.prefix, args.n, args[1], args[2]
			end
			return t:foo("a", "b")
		`, nil)
		require.Len(t, values, 4)
		assertString(t, values[0], "hi")
		assertInt(t, values[1], 2)
		assertString(t, values[2], "a")
		assertString(t, values[3], "b")
	})

	t.Run("ellipsis inside non-vararg nested function is compile error", func(t *testing.T) {
		cases := []string{
			`local function f() return ... end`,
			`local function f() local x = ...; return x end`,
			`local function f(...) local function g() return ... end return g end`,
			`local function f() return (...) end`,
		}
		for _, src := range cases {
			_, err := compiler.Compile("vararg_err.lua", []byte(src), compiler.Options{})
			require.Error(t, err, src)
			assert.Contains(t, err.Error(), "outside a vararg function", src)
		}
	})

	t.Run("parenthesized ellipsis adjusts to one value", func(t *testing.T) {
		values := evalLua(t, `
			local function f(...)
				return (...)
			end
			local function g(...)
				local a, b = (...)
				return a, b
			end
			local x1, x2 = f(10, 20, 30)
			local a, b = g(10, 20, 30)
			return x1, x2, a, b
		`, nil)
		require.Len(t, values, 4)
		assertInt(t, values[0], 10)
		assert.True(t, values[1].IsNil())
		assertInt(t, values[2], 10)
		assert.True(t, values[3].IsNil())
	})

	t.Run("parenthesized l-values and table keys are syntax errors", func(t *testing.T) {
		invalid := []string{
			`local x; (x) = 1`,
			`local t = {}; (t.k) = 1`,
			`local t = {}; (t[1]) = 1`,
			`local a, x; a, (x) = 1, 2`,
			`local t = { (x) = 1 }`,
		}
		for _, src := range invalid {
			_, err := compiler.Compile("paren_err.lua", []byte(src), compiler.Options{})
			require.Error(t, err, src)
		}
	})

	t.Run("goto to trailing label at end of chunk and function body after local", func(t *testing.T) {
		values := evalLua(t, `
			local reached = 0
			local function f()
				reached = reached + 1
				goto done
				local x = 1
				reached = reached + x
				::done::
			end
			f()
			goto finish
			local y = 2
			reached = reached + y
			::finish::
		`, nil)
		assert.Empty(t, values)

		values = evalLua(t, `
			local result = "init"
			local function f()
				result = "before"
				goto done
				local x = 1
				result = "bad:" .. x
				::done::
			end
			f()
			return result
		`, nil)
		require.Len(t, values, 1)
		assertString(t, values[0], "before")
	})

	t.Run("goto over local to label before explicit return is still rejected", func(t *testing.T) {
		_, err := compiler.Compile("goto_return.lua", []byte(`
			goto done
			local x = 1
			::done::
			return
		`), compiler.Options{})
		require.Error(t, err)
	})

	t.Run("generic for with duplicate loop variable names", func(t *testing.T) {
		values := evalLua(t, `
			local t = { a = 10, b = 20, c = 30 }
			local sum = 0
			for x, x in pairs(t) do
				sum = sum + x
				x = 999
			end
			return sum
		`, nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 60)
	})

	t.Run("decimal integer overflow promotes to float while hex wraps", func(t *testing.T) {
		values := evalLua(t, `
			return
				math.type(9223372036854775807),
				math.type(9223372036854775808),
				math.type(18446744073709551615),
				math.type(0x8000000000000000),
				math.type(0xffffffffffffffff),
				0xffffffffffffffff
		`, nil)
		require.Len(t, values, 6)
		assertString(t, values[0], "integer")
		assertString(t, values[1], "float")
		assertString(t, values[2], "float")
		assertString(t, values[3], "integer")
		assertString(t, values[4], "integer")
		assertInt(t, values[5], -1)
	})

	t.Run("short comment starting with --[ or --[= does not swallow next line", func(t *testing.T) {
		values := evalLua(t, "--[\nreturn 42", nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 42)

		values = evalLua(t, "--[=\nreturn 43", nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 43)
	})
}

func TestBytecodeLimitsReturnCleanCompileErrors(t *testing.T) {
	t.Run("too many upvalues", func(t *testing.T) {
		// Split 260 captured locals across two enclosing functions so neither
		// enclosing function exceeds the 255-register limit.
		var builder strings.Builder
		for i := range 130 {
			fmt.Fprintf(&builder, "local a%d = %d\n", i, i)
		}
		builder.WriteString("local function mid()\n")
		for i := range 130 {
			fmt.Fprintf(&builder, "  local b%d = %d\n", i, i)
		}
		builder.WriteString("  return function() return ")
		for i := range 130 {
			if i > 0 {
				builder.WriteString(" + ")
			}
			fmt.Fprintf(&builder, "a%d", i)
		}
		for i := range 130 {
			fmt.Fprintf(&builder, " + b%d", i)
		}
		builder.WriteString(" end\nend\nreturn mid()\n")

		_, err := compiler.Compile("upvals.lua", []byte(builder.String()), compiler.Options{})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "internal compiler error")
		var compileErr *compiler.Error
		require.ErrorAs(t, err, &compileErr)
	})

	t.Run("table constructor with >= 256 positional elements before tail call", func(t *testing.T) {
		source := "local function f() return 1 end\nreturn { " + strings.Repeat("1, ", 256) + "f() }"
		_, err := compiler.Compile("bigtable.lua", []byte(source), compiler.Options{})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "internal compiler error")
	})

	t.Run("ellipsis unpacked into >= 256 targets", func(t *testing.T) {
		lhs := strings.Repeat("a,", 260) + "a"
		source := "local a; " + lhs + " = ..."
		_, err := compiler.Compile("manyetc.lua", []byte(source), compiler.Options{})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "internal compiler error")
	})
}

func TestManySequentialLocalsInBlock(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("local sum = 0\n")
	for i := range 1000 {
		fmt.Fprintf(&builder, "local x = %d\nsum = sum + x\n", i)
	}
	builder.WriteString("return sum\n")

	chunk, err := luascript.Compile("many_locals.lua", []byte(builder.String()), luascript.CompileOptions{
		MaxSourceBytes: 1 << 20,
	})
	require.NoError(t, err)
	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, result.Values, 1)
	assertInt(t, result.Values[0], 999*1000/2)
}
