package benchmarks

type benchmarkScript struct {
	name             string
	source           string
	expectedResult   int64
	skipShopifyGoLua bool
}

var benchmarkScripts = []benchmarkScript{
	{
		name: "fib_iter",
		source: `local total = 0
for iter = 1, 200 do
	local a, b = 0, 1
	for i = 1, 60 do
		local nextValue = a + b
		a = b
		b = nextValue
	end
	total = total + a
end
return total`,
		expectedResult: 309601751184000,
	},
	{
		name: "fib_rec",
		source: `local function fib(n)
	if n < 2 then
		return n
	end
	return fib(n - 1) + fib(n - 2)
end
return fib(22)`,
		expectedResult: 17711,
	},
	{
		name: "table_heavy",
		source: `local items = {}
for i = 1, 20000 do
	items[i] = { id = i, hp = i * 3 + 1 }
end
local sum = 0
for i = 1, 20000 do
	local item = items[i]
	sum = sum + item.id + item.hp
end
return sum`,
		expectedResult: 800060000,
	},
	{
		name: "string_heavy",
		source: `local parts = {}
for i = 1, 5000 do
	parts[i] = string.format("item_%d=%d", i, i * 2)
end
local joined = table.concat(parts, ";")
local count = 0
for _ in string.gmatch(joined, "item_%d+=%d+") do
	count = count + 1
end
return count`,
		expectedResult:   5000,
		skipShopifyGoLua: true,
	},
}
