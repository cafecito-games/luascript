local npc = {}
function npc.on_option_chosen(ctx, option)
  local note = "🐺 é" ctx.player.bag:take(items.pelte, 1)
  return pages.thanks
end
return npc
