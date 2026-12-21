local function act(world, params)
	if world.tick >= params.▮ then
		return "success"
	end
	return "running"
end
return act
