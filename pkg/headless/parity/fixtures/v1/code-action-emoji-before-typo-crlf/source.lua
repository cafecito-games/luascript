local npc = {}
function npc.on_option_chosen(ctx, option)
  local wolf = "🐺𝄞" ctx.player.bag:tkae▮(items.pelt, 1) -- 🐺
  return pages.thanks
end
return npc
