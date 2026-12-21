local function act(world, params)
	if world.tick >= params.threshold then
		return "success"
	end
	return "running"
end
return act
