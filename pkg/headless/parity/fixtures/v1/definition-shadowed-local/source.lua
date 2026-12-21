local count = 1 -- count in a comment
local text = "count"
local function add(count)
  count = count + 1
  return count
end
do
  local count <const> = add(count)
  print(co▮unt, text.count)
end
count = count + add(count)
return count
