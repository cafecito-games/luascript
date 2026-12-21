local npc = {}
function npc.on_option_chosen(ctx, option)
  local note = "🐺 é" ctx.player.bag:ta▮ke(items.pelt, 1)
  return pages.thanks
end
return npc
