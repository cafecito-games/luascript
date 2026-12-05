package astcomp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLuaString(t *testing.T, source string) string {
	t.Helper()
	chunk, err := luascript.Compile("assign_order.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, result.Values, 1)
	str, ok := result.Values[0].AsString()
	require.True(t, ok)
	return str
}

func TestAssignmentOrderIsStable(t *testing.T) {
	t.Run("indexed assignment evaluates key before value", func(t *testing.T) {
		got := evalLuaString(t, `
local log = {}
local function tr(v) log[#log+1] = v; return v end
local t = {}
t[tr("key")] = tr("value")
return table.concat(log, ",")
`)
		assert.Equal(t, "key,value", got)
	})

	t.Run("multiple assignment evaluates lvalues before RHS and stores right-to-left", func(t *testing.T) {
		got := evalLuaString(t, `
local log = {}
local function tr(v) log[#log+1] = v; return v end
local u = setmetatable({}, {
	__newindex = function(s, k, v)
		log[#log+1] = "set:" .. k .. "=" .. tostring(v)
		rawset(s, k, v)
	end,
})
local function getTable(tag)
	log[#log+1] = "tbl:" .. tag
	return u
end
getTable("1")[tr("a")], getTable("2")[tr("b")] = tr(1), tr(2)
return table.concat(log, ",")
`)
		assert.Equal(t, "tbl:1,a,tbl:2,b,1,2,set:b=2,set:a=1", got)
	})

	t.Run("duplicated target keeps first RHS value due to right-to-left store", func(t *testing.T) {
		got := evalLuaString(t, `
local log = {}
local function f() log[#log+1] = "f"; return "A" end
local function g() log[#log+1] = "g"; return "B" end
local v
v, v = f(), g()
return v .. ":" .. table.concat(log, ",")
`)
		assert.Equal(t, "A:f,g", got)
	})

	t.Run("index uses pre-assignment value when index variable is also assigned", func(t *testing.T) {
		got := evalLuaString(t, `
local a = {10, 20}
local i = 1
a[i], i = 99, 2
return tostring(a[1]) .. "," .. tostring(a[2]) .. "," .. tostring(i)
`)
		assert.Equal(t, "99,20,2", got)
	})
}
