local npc = {}
function npc.on_option_chosen(ctx, option)
  if option == options.hand_over then
    ctx.player.bag:take(items.pe▮lt, 1)
  end
  ret▮urn pages.thanks
end
return npc
▮