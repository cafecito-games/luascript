local npc = {}
function npc.on_option_chosen(ctx, option)
  ctx.player.bag:take(items.pelte, 1)
  return pages.thanks
end
return npc
