local npc={}
local rewards = {first=1,second = 2,
[3]="three";
   nested = { 1,2 ,3 },}



-- Hands the pelt over.
function npc.on_option_chosen( ctx,option )
  local bag=ctx.player.bag   
if option==options.hand_over and
 not ( rewards.first<0 ) then
      bag:take( items.pelt , -rewards.first+2 ^ 3 )
    -- thank them
  elseif #rewards>=1 then local a,b = 1,2 ; a,b = b,a
  else
        for index = 1,3 do bag:take(items.pelt,index) end
  end
	return pages.thanks
end
return npc