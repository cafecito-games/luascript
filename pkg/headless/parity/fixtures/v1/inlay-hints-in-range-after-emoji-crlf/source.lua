local npc = {}
function npc.on_option_chosen(ctx, option)
  local bag = ctx.player.bag
  bag:take(items.pelt, 1)
▮  local wolf = "🐺" bag:take(items.pelt, 2)
▮  bag:take(items.pelt, 3)
  return pages.thanks
end
return npc
