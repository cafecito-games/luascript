local function act(world, params)
	if world.tik >= params.threshol then
		return false
	end
end
return act
