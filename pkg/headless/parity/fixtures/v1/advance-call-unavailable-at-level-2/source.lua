local npc = {}
function npc.on_option_chosen(ctx, option)
  local hunt = ctx.player:quest(quests.hunt)
  hunt:advance()
  return pages.thanks
end
return npc
