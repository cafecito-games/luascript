local npc = { on_notice = function(ctx) end }
local function helper(bag, ...)
  local function inner() end
  return function() local function deep() end end
end
local run <const> = function(first) end
function npc.on_option_chosen(ctx, option)
  helper(ctx.player.bag)
  return pages.thanks
end
function npc:tick(delta) end
return npc
