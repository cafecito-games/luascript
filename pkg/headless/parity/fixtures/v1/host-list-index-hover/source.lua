local scout = {}
function scout.scan(ctx, index)
  local visible = ctx.visible()
  if #visible == 0 then return 0 end
  local nearest = visible[index]
  return ctx.distance(nearest.re▮f)
end
return scout
