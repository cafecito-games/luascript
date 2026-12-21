-- Every token type of the legend appears below.
local npc = {}
local limit <const> = 3
local function helper(bag, ...)
  return bag:take(items.pelt, limit)
end
function npc.on_option_chosen(ctx, option)
  local note = "hello" .. ctx.params.pelts
  if option == options.hand_over and not ctx.player.bag.missing then helper(ctx.player.bag) end
  local size = math.floor(math.pi) + #note + note:len()
  unknown_thing(items.pelte, coroutine.create, quests["hunt"])
  counter = { field = 1 }
  for index in pairs(npc) do counter.field = index end
  return pages.thanks
end
function npc:tick(delta) self.count = delta end
npc.on_notice = function(ctx) end
return npc
