local total = 0
local function add(amount)
  return function() total = to▮tal + amount end
end
return add
