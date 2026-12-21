local hooks = {}
hooks["on_option_chosen"] = function(context, choice) end
local key = "on_notice"
local other = { ["listed"] = function() end, [key] = function() end }
other[key] = function() end
return hooks
