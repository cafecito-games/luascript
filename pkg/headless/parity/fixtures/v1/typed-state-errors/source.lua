return function(world, params)
  local visible = world.visible()
  if #visible == 0 then return "failure" end
  local nearest = visible[1]
  if not nearest then return "failure" end

  local count = world.state.get("sptes") or 0
  world.state.set("steps", "two")
  if world.distance(nearest.reff) <= params.threshol then
    return "sucess"
  end
  return "running"
end
