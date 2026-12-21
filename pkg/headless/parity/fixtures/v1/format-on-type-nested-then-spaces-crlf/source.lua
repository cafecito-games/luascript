local npc = {}
function npc.on_option_chosen(ctx, option)
    local wolf = "🐺" if option == options.hand_over then
▮
    return pages.thanks
end
return npc
