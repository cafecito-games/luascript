local npc = {}
function npc.on_option_chosen(ctx, option)
  local worker = coroutine.create(function() end)
  local roll = math.random(6)
  return pages.thanks
end
return npc
