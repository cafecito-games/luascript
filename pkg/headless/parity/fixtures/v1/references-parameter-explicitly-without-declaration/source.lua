local count = 1 -- count in a comment
local text = "count"
local function add(count)
  count = count + 1
  return co▮unt
end
do
  local count <const> = add(count)
  print(count, text.count)
end
count = count + add(count)
return count
