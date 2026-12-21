local hooks = {}
local function helper() end
local alias = helper
hooks["on_option_ch▮osen"] = function(ctx, option)
  helper()
  alias()
  return pages.thanks
end
return hooks
