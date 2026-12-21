return function(world, params)
  local visible = world.visible()
  if #visible == 0 then return "failure" end
  local nearest = visible[1]
  if not nearest then return "failure" end

  local count = world.state.get("steps") or 0
  world.state.set("steps", count + 1)
  if world.distance(nearest.ref) <= params.threshold then
    return "success"
  end
  return "running"
end
