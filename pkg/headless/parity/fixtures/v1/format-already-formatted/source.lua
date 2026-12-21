local npc = {}

function npc.on_option_chosen(ctx, option)
	if option == options.hand_over then
		ctx.player.bag:take(items.pelt, 1)
	end
	return pages.thanks
end

return npc
