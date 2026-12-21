local scout = {}
function scout.scan(ctx, index)
  local visible = ctx.visible()
  if #visible == 0 then return 0 end
  local nearest = visible[index]
  ctx.distance(nearest.ref)
  return ctx.distance(nearest.reff)
end
return scout
