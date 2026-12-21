local npc = {}

local function reward(bag, amount)
  return bag:take(items.pelt, amount)
end

function npc:greet(name, mood, ...extras) end

function npc.on_option_chosen(ctx, option)
  local bag = ctx.player.bag
  local amount = 2
  reward(bag, amount)
  reward(ctx.player.bag, 1)
  npc:greet("wolf", 3, 4, 5)
  npc.greet(npc, "wolf", 3)
  local length = string.len("pelt")
  return pages.thanks
end

return npc
