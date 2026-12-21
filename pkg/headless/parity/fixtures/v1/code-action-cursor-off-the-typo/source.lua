local npc = {}
function npc.on_option_chosen(ctx, option)
  ctx.player.bag:ta▮ke(items.pelte, 1)
  return pages.thanks
end
return npc
