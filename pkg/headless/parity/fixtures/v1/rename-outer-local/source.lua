local count = 1 -- count in a comment
local text = "count"
local function add(count)
  count = count + 1
  return count
end
do
  local count <const> = add(count)
  print(count, text.count)
end
co▮unt = count + add(count)
return count
