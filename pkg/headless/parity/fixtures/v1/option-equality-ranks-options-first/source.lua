local npc = {}
function npc.on_option_chosen(ctx, option)
  if option == ▮ then
    return pages.thanks
  end
  return pages.end_conversation
end
return npc
