return function(world, params)
	if world.tick >= params.th▮reshold then return "success" end
	return "running"
end
