local npc = {}
local function trace(level, ...values) end

function npc.on_option_chosen(ctx, option)
  local emoji = "𝄞"; local bag▮ = ctx.player.bag
  local quest, prize = ctx.player:quest(quests.hunt)
  do
    local bag = unknown
    local inner = prize
    inner:take(items.pelt, 1)
    trace(1, 2, 3)
  end
  bag:take(items.pelt, ▮2)
  return pages.thanks
end

return npc
