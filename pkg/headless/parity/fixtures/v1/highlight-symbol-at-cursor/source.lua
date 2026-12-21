local npc = {}
local mine = { pelt = 1 }
function npc.on_option_chosen(ctx, option)
  local stock = items
  ctx.player.bag:take(items.pelt, mine.pelt)
  ctx.player.bag:take(stock.pe▮lt, 1) -- items.pelt
  local name = "items.pelt"
  local quest = ctx.player:quest(quests.pelt)
  if option == options.pelt then return pages.pelt end
  return items["pelt"], items.pelte, unknown.pelt, items[name]
end
return npc
