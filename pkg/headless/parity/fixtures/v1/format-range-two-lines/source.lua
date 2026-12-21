local npc={}
function npc.on_option_chosen( ctx,option )
local bag=ctx.player.bag
▮bag:take( items.pelt,1 )
if option==options.hand_over then return pages.thanks end
▮return pages.thanks,bag
end
return npc
