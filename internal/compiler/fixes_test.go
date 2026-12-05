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

func TestCapturedLocalShortCircuitBoxing(t *testing.T) {
	t.Run("cond false short-circuit and-or", func(t *testing.T) {
		values := evalLua(t, `
			local cond = false
			local x = cond and "a" or "b"
			local function f() return x end
			return f()
		`, nil)
		require.Len(t, values, 1)
		assertString(t, values[0], "b")
	})

	t.Run("cond true nested or-and", func(t *testing.T) {
		values := evalLua(t, `
			local cond = true
			local x = (cond or false) and "yes"
			local function f() return x end
			return f()
		`, nil)
		require.Len(t, values, 1)
		assertString(t, values[0], "yes")
	})

	t.Run("numeric for loop allocates fresh box per iteration", func(t *testing.T) {
		values := evalLua(t, `
			local fs = {}
			for i = 1, 2 do
				local x = (i == 1) and 10 or 20
				fs[i] = function() return x end
			end
			return fs[1](), fs[2]()
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 10)
		assertInt(t, values[1], 20)
	})

	t.Run("nested loops with captured short-circuit locals", func(t *testing.T) {
		values := evalLua(t, `
			local fs = {}
			for i = 1, 2 do
				local a = (i == 1) and "x" or "y"
				for j = 1, 2 do
					local b = (j == 1) and 1 or 2
					fs[#fs + 1] = function() return a .. b end
				end
			end
			return fs[1](), fs[2](), fs[3](), fs[4]()
		`, nil)
		require.Len(t, values, 4)
		assertString(t, values[0], "x1")
		assertString(t, values[1], "x2")
		assertString(t, values[2], "y1")
		assertString(t, values[3], "y2")
	})

	t.Run("while and repeat loops with captured short-circuit locals", func(t *testing.T) {
		values := evalLua(t, `
			local ws = {}
			local i = 0
			while i < 2 do
				i = i + 1
				local x = (i == 1) and "w1" or "w2"
				ws[i] = function() return x end
			end
			local rs = {}
			local j = 0
			repeat
				j = j + 1
				local y = (j == 1) and "r1" or "r2"
				rs[j] = function() return y end
			until j >= 2
			return ws[1](), ws[2](), rs[1](), rs[2]()
		`, nil)
		require.Len(t, values, 4)
		assertString(t, values[0], "w1")
		assertString(t, values[1], "w2")
		assertString(t, values[2], "r1")
		assertString(t, values[3], "r2")
	})

	t.Run("goto loops and goto to trailing label", func(t *testing.T) {
		values := evalLua(t, `
			local fs = {}
			local i = 0
			::again::
			i = i + 1
			local x = (i == 1) and 100 or 200
			fs[i] = function() return x end
			if i < 2 then goto again end

			local gs = {}
			for k = 1, 3 do
				if k == 2 then goto skip end
				local y = (k == 1) and "first" or "third"
				gs[#gs + 1] = function() return y end
				::skip::
			end
			return fs[1](), fs[2](), gs[1](), gs[2]()
		`, nil)
		require.Len(t, values, 4)
		assertInt(t, values[0], 100)
		assertInt(t, values[1], 200)
		assertString(t, values[2], "first")
		assertString(t, values[3], "third")
	})

	t.Run("captured params, multi-return locals, and generic for variables", func(t *testing.T) {
		values := evalLua(t, `
			local function makeParam(p)
				local x = (p == 1) and "one" or "other"
				return function() return p, x end
			end
			local f1 = makeParam(1)
			local f2 = makeParam(2)

			local function pair(i) return i, i * 10 end
			local ps = {}
			for i = 1, 2 do
				local a, b = pair(i)
				ps[i] = function() return a + b end
			end

			local ks = {}
			local list = { "alpha", "beta", "gamma" }
			for idx, val in ipairs(list) do
				ks[idx] = function() return idx, val end
				if idx == 2 then break end
			end
			local p1, x1 = f1()
			local p2, x2 = f2()
			local k1, v1 = ks[1]()
			local k2, v2 = ks[2]()
			return p1, x1, p2, x2, ps[1](), ps[2](), k1, v1, k2, v2
		`, nil)
		require.Len(t, values, 10)
		assertInt(t, values[0], 1)
		assertString(t, values[1], "one")
		assertInt(t, values[2], 2)
		assertString(t, values[3], "other")
		assertInt(t, values[4], 11)
		assertInt(t, values[5], 22)
		assertInt(t, values[6], 1)
		assertString(t, values[7], "alpha")
		assertInt(t, values[8], 2)
		assertString(t, values[9], "beta")
	})

	t.Run("outer short-circuit local shared across loop closures", func(t *testing.T) {
		values := evalLua(t, `
			local cond = false
			local x = cond and 1 or 2
			local fs = {}
			for i = 1, 2 do
				fs[i] = function(v)
					if v then x = v end
					return x
				end
			end
			local before = fs[1]()
			fs[1](99)
			local after = fs[2]()
			return before, after
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 2)
		assertInt(t, values[1], 99)
	})
}

func TestExcessRHSExpressionsEvaluated(t *testing.T) {
	t.Run("local declaration evaluates excess RHS", func(t *testing.T) {
		values := evalLua(t, `
			local called = false
			local function side()
				called = true
				return 2
			end
			local a = 1, side()
			return a, called
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 1)
		assertBool(t, values[1], true)
	})

	t.Run("assignment evaluates excess RHS after snapshots", func(t *testing.T) {
		values := evalLua(t, `
			local called = false
			local x = 10
			local function side()
				called = true
				x = 20
				return 99
			end
			local a
			a = x, side()
			return a, x, called
		`, nil)
		require.Len(t, values, 3)
		assertInt(t, values[0], 10)
		assertInt(t, values[1], 20)
		assertBool(t, values[2], true)
	})

	t.Run("global declaration evaluates excess RHS", func(t *testing.T) {
		values := evalLua(t, `
			local called = false
			local function side()
				called = true
				return 2
			end
			global g = 7, side()
			return g, called
		`, nil)
		require.Len(t, values, 2)
		assertInt(t, values[0], 7)
		assertBool(t, values[1], true)
	})

	t.Run("generic for evaluates excess expressions", func(t *testing.T) {
		values := evalLua(t, `
			local calls = 0
			local function side()
				calls = calls + 1
				return {}
			end
			for k in pairs({}), side() do end
			local function emptyIter() return nil end
			for k in emptyIter, nil, nil, nil, side() do end
			return calls
		`, nil)
		require.Len(t, values, 1)
		assertInt(t, values[0], 2)
	})

	t.Run("excess RHS compile-time checks are enforced", func(t *testing.T) {
		cases := []struct {
			name   string
			source string
			substr string
		}{
			{
				name:   "illegal ellipsis in local excess RHS",
				source: `local function f() local a = 1, ... end`,
				substr: "outside a vararg function",
			},
			{
				name:   "illegal ellipsis in assign excess RHS",
				source: `local function f() local a; a = 1, ... end`,
				substr: "outside a vararg function",
			},
			{
				name:   "undeclared global in global excess RHS",
				source: "global known\nglobal a = 1, undeclared_global",
				substr: "undeclared global",
			},
			{
				name:   "undeclared global in local excess RHS",
				source: "global known\nlocal a = 1, undeclared_global",
				substr: "undeclared global",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := compiler.Compile("excess.lua", []byte(tc.source), compiler.Options{})
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.substr)
			})
		}
	})

	t.Run("excess RHS runtime error propagates", func(t *testing.T) {
		chunk, err := luascript.Compile("err.lua", []byte(`local a = 1, error("boom")`), luascript.CompileOptions{})
		require.NoError(t, err)
		vm, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)
		_, err = vm.Eval(chunk, luascript.CallOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "boom")
	})
}

func TestForInInnerScopeCloseAndBreak(t *testing.T) {
	values := evalLua(t, `
		local log = {}
		local function makeCloser(tag)
			return setmetatable({}, {
				__close = function()
					log[#log + 1] = tag
				end,
			})
		end
		local function iter()
			local i = 0
			return function()
				i = i + 1
				if i <= 3 then return i, i * 10 end
			end, nil, nil, makeCloser("iter")
		end
		local fns = {}
		for k, v in iter() do
			local<close> c = makeCloser("body" .. k)
			fns[k] = function() return k, v end
			if k == 2 then break end
		end
		local k1, v1 = fns[1]()
		local k2, v2 = fns[2]()
		return k1, v1, k2, v2, table.concat(log, ",")
	`, nil)
	require.Len(t, values, 5)
	assertInt(t, values[0], 1)
	assertInt(t, values[1], 10)
	assertInt(t, values[2], 2)
	assertInt(t, values[3], 20)
	assertString(t, values[4], "body1,body2,iter")
}

func TestTrailingCommaInFunctionParamsRejected(t *testing.T) {
	for _, src := range []string{
		`function f(a,) end`,
		`local f = function(a, b,) end`,
	} {
		_, err := compiler.Compile("params.lua", []byte(src), compiler.Options{})
		require.Error(t, err, src)
	}

	values := evalLua(t, `
		local function f0() return 0 end
		local function f1(...) return select("#", ...) end
		local function f2(a, ...) return a, select("#", ...) end
		local function f3(a, ...t) return a, t.n, t[1] end
		local a, b = f2(10, 20, 30)
		local c, d, e = f3(1, "x", "y")
		return f0(), f1(1, 2), a, b, c, d, e
	`, nil)
	require.Len(t, values, 7)
	assertInt(t, values[0], 0)
	assertInt(t, values[1], 2)
	assertInt(t, values[2], 10)
	assertInt(t, values[3], 2)
	assertInt(t, values[4], 1)
	assertInt(t, values[5], 2)
	assertString(t, values[6], "x")
}
