local npc = {}

local function take_from(bag)
  bag:take(items.pelt, 1)
end

function npc.on_option_chosen(ctx, option)
  take_from(ctx.player.bag)
  return pages.thanks
end

function npc.on_notice(ctx)
  take_from(ctx.player.bag)
end

return npc
