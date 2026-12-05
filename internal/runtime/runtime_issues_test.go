package runtime_test

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib"
)

func newTestRuntimeWithStdlib() (*rt.Runtime, *rt.Table) {
	r := rt.New(io.Discard)
	bundle := stdlib.NewBundle(r)
	env := r.NewTable()
	meta := r.NewTable()
	r.SetEnv(meta, "__index", rt.TableValue(bundle.BaseEnv))
	env.SetMetatable(meta)
	return r, env
}

func runLua1(t *testing.T, r *rt.Runtime, env *rt.Table, name, src string) (rt.Value, error) {
	t.Helper()
	chunk, err := r.CompileAndLoadLuaChunk(name, []byte(src), rt.TableValue(env))
	require.NoError(t, err)
	term := rt.NewTerminationWith(nil, 1, false)
	if err := rt.Call(r.MainThread(), rt.FunctionValue(chunk), nil, term); err != nil {
		return rt.NilValue, err
	}
	return term.Get(0), nil
}

func TestErrorLocationThroughMetamethodBoundary(t *testing.T) {
	r, env := newTestRuntimeWithStdlib()

	t.Run("pcall wrapped string metamethod errors", func(t *testing.T) {
		src := strings.Join([]string{
			`local function wrap(f) local ok, e = pcall(f) return tostring(e) end`,
			`local out = {}`,
			`out[#out+1] = wrap(function() return 1 + "zz" end)`,
			`out[#out+1] = wrap(function() return "zz" + 1 end)`,
			`out[#out+1] = wrap(function() return -"zz" end)`,
			`return table.concat(out, "\n")`,
		}, "\n")
		val, err := runLua1(t, r, env, "frame.lua", src)
		require.NoError(t, err)
		lines := strings.Split(val.AsString(), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, `frame.lua:3: attempt to add a 'number' with a 'string'`, lines[0])
		assert.Equal(t, `frame.lua:4: attempt to add a 'string' with a 'number'`, lines[1])
		assert.Equal(t, `frame.lua:5: attempt to unm a 'string' with a 'string'`, lines[2])
	})

	t.Run("uncaught nested function metamethod error location", func(t *testing.T) {
		src := strings.Join([]string{
			`local function inner()`,
			`	return 1 + "zz"`,
			`end`,
			`local function outer()`,
			`	return inner()`,
			`end`,
			`return outer()`,
		}, "\n")
		_, err := runLua1(t, r, env, "nested.lua", src)
		require.Error(t, err)
		rtErr, ok := rt.AsError(err)
		require.True(t, ok)
		assert.Equal(t, `nested.lua:2: attempt to add a 'number' with a 'string'`, rtErr.Value().AsString())
	})
}

func TestForLoopNumericTypeCoercion(t *testing.T) {
	tests := []struct {
		name      string
		loopExpr  string
		wantType  string
		wantCount int64
		wantFirst string
	}{
		{
			name:      "int start and limit",
			loopExpr:  `1, 3`,
			wantType:  "integer",
			wantCount: 3,
			wantFirst: "1",
		},
		{
			name:      "int start and string limit",
			loopExpr:  `1, "3"`,
			wantType:  "integer",
			wantCount: 3,
			wantFirst: "1",
		},
		{
			name:      "string start and string limit",
			loopExpr:  `"1", "3"`,
			wantType:  "float",
			wantCount: 3,
			wantFirst: "1.0",
		},
		{
			name:      "string start and int limit",
			loopExpr:  `"1", 3`,
			wantType:  "float",
			wantCount: 3,
			wantFirst: "1.0",
		},
		{
			name:      "int start limit and string step",
			loopExpr:  `1, 3, "1"`,
			wantType:  "float",
			wantCount: 3,
			wantFirst: "1.0",
		},
		{
			name:      "float start and int step",
			loopExpr:  `1.0, 3, 1`,
			wantType:  "float",
			wantCount: 3,
			wantFirst: "1.0",
		},
		{
			name:      "maxinteger overflow boundary",
			loopExpr:  `math.maxinteger - 1, math.maxinteger, 1`,
			wantType:  "integer",
			wantCount: 2,
			wantFirst: "9223372036854775806",
		},
		{
			name:      "mininteger underflow boundary",
			loopExpr:  `math.mininteger + 1, math.mininteger, -1`,
			wantType:  "integer",
			wantCount: 2,
			wantFirst: "-9223372036854775807",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, env := newTestRuntimeWithStdlib()
			src := fmt.Sprintf(`
				local count = 0
				local firstType, firstStr
				for i = %s do
					count = count + 1
					if count == 1 then
						firstType = math.type(i)
						firstStr = tostring(i)
					end
				end
				return firstType .. ":" .. firstStr .. ":" .. tostring(count)
			`, tt.loopExpr)
			val, err := runLua1(t, r, env, "for.lua", src)
			require.NoError(t, err)
			want := fmt.Sprintf("%s:%s:%d", tt.wantType, tt.wantFirst, tt.wantCount)
			assert.Equal(t, want, val.AsString())
		})
	}
}

func TestIndexAndNewIndexChainLimit(t *testing.T) {
	t.Run("deep __index table chains", func(t *testing.T) {
		for _, depth := range []int{100, 1000, 2000} {
			t.Run(fmt.Sprintf("depth_%d", depth), func(t *testing.T) {
				r, env := newTestRuntimeWithStdlib()
				src := fmt.Sprintf(`
					local root = { found = 42, [1] = 99 }
					local cur = root
					for i = 1, %d do
						cur = setmetatable({}, { __index = cur })
					end
					return cur.found + cur[1]
				`, depth)
				val, err := runLua1(t, r, env, "index.lua", src)
				require.NoError(t, err)
				assert.Equal(t, int64(141), val.AsInt())
			})
		}
	})

	t.Run("excessive __index chain errors", func(t *testing.T) {
		r, env := newTestRuntimeWithStdlib()
		src := `
			local cur = { found = 42 }
			for i = 1, 2001 do
				cur = setmetatable({}, { __index = cur })
			end
			return cur.found
		`
		_, err := runLua1(t, r, env, "index_overflow.lua", src)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'__index' chain too long")
	})

	t.Run("deep __newindex table chains", func(t *testing.T) {
		for _, depth := range []int{100, 1000, 2000} {
			t.Run(fmt.Sprintf("depth_%d", depth), func(t *testing.T) {
				r, env := newTestRuntimeWithStdlib()
				src := fmt.Sprintf(`
					local root = {}
					local cur = root
					for i = 1, %d do
						cur = setmetatable({}, { __newindex = cur })
					end
					cur.written = 7
					return root.written
				`, depth)
				val, err := runLua1(t, r, env, "newindex.lua", src)
				require.NoError(t, err)
				assert.Equal(t, int64(7), val.AsInt())
			})
		}
	})

	t.Run("excessive __newindex chain errors", func(t *testing.T) {
		r, env := newTestRuntimeWithStdlib()
		src := `
			local cur = {}
			for i = 1, 2001 do
				cur = setmetatable({}, { __newindex = cur })
			end
			cur.written = 7
		`
		_, err := runLua1(t, r, env, "newindex_overflow.lua", src)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'__newindex' chain too long")
	})

	t.Run("cyclic __index chain errors", func(t *testing.T) {
		r, env := newTestRuntimeWithStdlib()
		src := `
			local a = {}
			setmetatable(a, { __index = a })
			return a.missing
		`
		_, err := runLua1(t, r, env, "cycle_index.lua", src)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'__index' chain too long")
	})

	t.Run("cyclic __newindex chain errors", func(t *testing.T) {
		r, env := newTestRuntimeWithStdlib()
		src := `
			local a = {}
			setmetatable(a, { __newindex = a })
			a.x = 1
		`
		_, err := runLua1(t, r, env, "cycle_newindex.lua", src)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'__newindex' chain too long")
	})
}

func TestMetamethodDispatchAllocations(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "__add",
			src: `
				local mt = { __add = function(a, b) return a.v + b.v end }
				local a = setmetatable({ v = 1 }, mt)
				local b = setmetatable({ v = 2 }, mt)
				return function(n)
					local s = 0
					for i = 1, n do
						s = s + (a + b)
					end
					return s
				end
			`,
		},
		{
			name: "__index function",
			src: `
				local mt = { __index = function(self, k) return 3 end }
				local a = setmetatable({}, mt)
				return function(n)
					local s = 0
					for i = 1, n do
						s = s + a.x
					end
					return s
				end
			`,
		},
		{
			name: "__len",
			src: `
				local mt = { __len = function(self) return 4 end }
				local a = setmetatable({}, mt)
				return function(n)
					local s = 0
					for i = 1, n do
						s = s + #a
					end
					return s
				end
			`,
		},
		{
			name: "__newindex function",
			src: `
				local total = 0
				local mt = { __newindex = function(self, k, v) total = total + v end }
				local a = setmetatable({}, mt)
				return function(n)
					total = 0
					for i = 1, n do
						a.x = 1
					end
					return total
				end
			`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, env := newTestRuntimeWithStdlib()
			fn, err := runLua1(t, r, env, "alloc.lua", tc.src)
			require.NoError(t, err)
			mt := r.MainThread()

			// Warm up the pools once before measuring.
			warmTerm := rt.NewTerminationWith(nil, 1, false)
			require.NoError(t, rt.Call(mt, fn, []rt.Value{rt.IntValue(10)}, warmTerm))

			var args [1]rt.Value
			args[0] = rt.IntValue(1000)
			term := rt.NewTerminationWith(nil, 1, false)
			allocs := testing.AllocsPerRun(5, func() {
				term.Reset()
				if callErr := rt.Call(mt, fn, args[:], term); callErr != nil {
					t.Fatalf("unexpected call error: %v", callErr)
				}
			})
			assert.LessOrEqual(t, allocs, float64(5), "expected O(1) allocations for 1000 %s dispatches, got %.1f", tc.name, allocs)
		})
	}
}

func TestMetamethodTerminationPoolMemoryAccounting(t *testing.T) {
	r, env := newTestRuntimeWithStdlib()
	fn, err := runLua1(t, r, env, "quota.lua", `
		local mt = { __add = function(a, b) return a.v + b.v end }
		local a = setmetatable({ v = 1 }, mt)
		local b = setmetatable({ v = 2 }, mt)
		return function(n)
			local s = 0
			for i = 1, n do
				s = s + (a + b)
			end
			return s
		end
	`)
	require.NoError(t, err)

	mt := r.MainThread()
	ctx, err := mt.CallContext(rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{Cpu: 200000, Memory: 4096},
	}, func() error {
		term := rt.NewTerminationWith(nil, 1, false)
		return rt.Call(mt, fn, []rt.Value{rt.IntValue(500)}, term)
	})
	require.NoError(t, err)
	usedMem := ctx.UsedResources().Memory
	assert.GreaterOrEqual(t, usedMem, uint64(unsafe.Sizeof(rt.Termination{})), "pool miss should charge Termination size")
	assert.Less(t, usedMem, uint64(500)*uint64(unsafe.Sizeof(rt.Termination{})), "pooled dispatches should not charge per iteration")
}

func TestErrorMessageWording(t *testing.T) {
	tests := []struct {
		expr string
		want string
	}{
		{`return {} < {}`, `attempt to compare two table values`},
		{`return nil < nil`, `attempt to compare two nil values`},
		{`return 1 < "2"`, `attempt to compare number with string`},
		{`return 1 + "zz"`, `attempt to add a 'number' with a 'string'`},
		{`return 1 % "zz"`, `attempt to mod a 'number' with a 'string'`},
		{`return -"zz"`, `attempt to unm a 'string' with a 'string'`},
		{`return "3" & 5`, `attempt to perform bitwise operation on a string value`},
		{`return 1 + nil`, `attempt to perform arithmetic on a nil value`},
		{`return {} + 1`, `attempt to perform arithmetic on a table value`},
	}

	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			r, env := newTestRuntimeWithStdlib()
			_, err := runLua1(t, r, env, "msg.lua", tt.expr)
			require.Error(t, err)
			rtErr, ok := rt.AsError(err)
			require.True(t, ok)
			assert.Equal(t, "msg.lua:1: "+tt.want, rtErr.Value().AsString())
		})
	}
}
