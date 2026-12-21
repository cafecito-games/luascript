local npc = {}
local wolf   =   "🐺  two  spaces"   --   a  trailing   comment   
local text=[[
   kept   as written   
	]]
--[==[ a long   comment
      that keeps its lines ]==]
function npc.on_notice(ctx)
			local label = wolf..text .."!"
      return label , 1 - -1 , 1--[[x]]-2
end
return npc
