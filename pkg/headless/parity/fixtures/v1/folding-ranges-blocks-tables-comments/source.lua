-- The hunter
-- hands out the quest.
local npc = {}

local rewards = {
  first = 1,
  second = 2,
}

--[[ A long comment
over two lines ]]
function npc.on_option_chosen(ctx, option)
  if option == options.hand_over then
    ctx.player.bag:take(
      items.pelt,
      rewards.first
    )
  else
    local text = [[
      not yet
    ]]
  end
  return pages.thanks
end

function npc.on_notice(ctx) end

return npc
