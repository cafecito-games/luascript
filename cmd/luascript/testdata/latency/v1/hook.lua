-- Latency corpus v1 for the LuaScript language server.
-- A module hook for the example profile (pkg/analysis/examples), sized to the
-- 16 KiB source limit. The server benchmarks edit the digits of `revision`
-- in the last entry and query the `bag:take` call below it.
local npc = {}

local greetings = {
	morning = "Good morning, hunter.",
	evening = "The wolves are restless tonight.",
	farewell = "Walk safely.",
}

local function clamp(value, low, high)
	if value < low then
		return low
	end
	if value > high then
		return high
	end
	return value
end

local function describe(name, count)
	return string.format("%s x%d", string.upper(name), count)
end

-- Stage 1: hand over what the hunter carries and move the quest along.
local function stage1_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 4)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage2_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 5 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage3_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 6 then
		line = greetings.evening
	end
	local total, summary = stage2_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage4_prices = {
	pelt = 7,
	fang = 7 * 2,
	claw = 7 + 3,
}

local function stage4_worth(ctx, name)
	local price = stage4_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 5: hand over what the hunter carries and move the quest along.
local function stage5_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 8)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage6_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 9 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage7_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 3 then
		line = greetings.evening
	end
	local total, summary = stage6_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage8_prices = {
	pelt = 4,
	fang = 4 * 2,
	claw = 4 + 3,
}

local function stage8_worth(ctx, name)
	local price = stage8_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 9: hand over what the hunter carries and move the quest along.
local function stage9_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 5)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage10_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 6 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage11_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 7 then
		line = greetings.evening
	end
	local total, summary = stage10_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage12_prices = {
	pelt = 8,
	fang = 8 * 2,
	claw = 8 + 3,
}

local function stage12_worth(ctx, name)
	local price = stage12_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 13: hand over what the hunter carries and move the quest along.
local function stage13_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 9)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage14_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 3 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage15_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 4 then
		line = greetings.evening
	end
	local total, summary = stage14_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage16_prices = {
	pelt = 5,
	fang = 5 * 2,
	claw = 5 + 3,
}

local function stage16_worth(ctx, name)
	local price = stage16_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 17: hand over what the hunter carries and move the quest along.
local function stage17_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 6)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage18_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 7 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage19_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 8 then
		line = greetings.evening
	end
	local total, summary = stage18_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage20_prices = {
	pelt = 9,
	fang = 9 * 2,
	claw = 9 + 3,
}

local function stage20_worth(ctx, name)
	local price = stage20_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 21: hand over what the hunter carries and move the quest along.
local function stage21_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 3)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage22_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 4 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage23_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 5 then
		line = greetings.evening
	end
	local total, summary = stage22_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage24_prices = {
	pelt = 6,
	fang = 6 * 2,
	claw = 6 + 3,
}

local function stage24_worth(ctx, name)
	local price = stage24_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 25: hand over what the hunter carries and move the quest along.
local function stage25_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 7)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage26_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 8 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage27_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 9 then
		line = greetings.evening
	end
	local total, summary = stage26_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage28_prices = {
	pelt = 3,
	fang = 3 * 2,
	claw = 3 + 3,
}

local function stage28_worth(ctx, name)
	local price = stage28_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 29: hand over what the hunter carries and move the quest along.
local function stage29_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 4)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage30_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 5 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage31_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 6 then
		line = greetings.evening
	end
	local total, summary = stage30_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage32_prices = {
	pelt = 7,
	fang = 7 * 2,
	claw = 7 + 3,
}

local function stage32_worth(ctx, name)
	local price = stage32_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 33: hand over what the hunter carries and move the quest along.
local function stage33_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 8)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage34_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 9 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage35_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 3 then
		line = greetings.evening
	end
	local total, summary = stage34_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage36_prices = {
	pelt = 4,
	fang = 4 * 2,
	claw = 4 + 3,
}

local function stage36_worth(ctx, name)
	local price = stage36_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 37: hand over what the hunter carries and move the quest along.
local function stage37_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 5)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage38_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 6 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage39_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 7 then
		line = greetings.evening
	end
	local total, summary = stage38_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage40_prices = {
	pelt = 8,
	fang = 8 * 2,
	claw = 8 + 3,
}

local function stage40_worth(ctx, name)
	local price = stage40_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 41: hand over what the hunter carries and move the quest along.
local function stage41_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 9)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage42_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 3 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage43_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 4 then
		line = greetings.evening
	end
	local total, summary = stage42_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

local stage44_prices = {
	pelt = 5,
	fang = 5 * 2,
	claw = 5 + 3,
}

local function stage44_worth(ctx, name)
	local price = stage44_prices[name]
	if price == nil then
		return 0
	end
	local count = clamp(ctx.params.pelts, 0, 10)
	local worth = price * count
	while worth > 1000 do
		worth = worth // 2
	end
	return worth
end

-- Stage 45: hand over what the hunter carries and move the quest along.
local function stage45_deliver(ctx, option)
	local bag = ctx.player.bag
	local hunt = ctx.player:quest(quests.hunt)
	local wanted = clamp(ctx.params.pelts, 1, 6)
	if option == options.hand_over then
		bag:take(items.pelt, wanted)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end

local function stage46_tally(ctx)
	local total = 0
	local labels = {}
	for index = 1, 7 do
		local share = math.floor(ctx.params.pelts / index)
		total = total + share
		labels[#labels + 1] = describe("pelt", share)
	end
	return total, table.concat(labels, ", ")
end

local function stage47_greeting(ctx, hour)
	local line = greetings.morning
	if hour >= 8 then
		line = greetings.evening
	end
	local total, summary = stage46_tally(ctx)
	if total == 0 then
		return line .. " " .. greetings.farewell
	end
	return string.format("%s You carry %s.", line, summary)
end

function npc.on_notice(ctx)
	local total, summary = stage2_tally(ctx)
	if total > 0 then
		local line = stage3_greeting(ctx, 7)
		local length = string.len(line) + string.len(summary)
		if length > 120 then
			return
		end
	end
end

function npc.on_option_chosen(ctx, option)
	local revision = 0000000
	local bag = ctx.player.bag
	local quota = clamp(ctx.params.pelts + revision, 1, 10)
	if option == options.hand_over then
		bag:take(items.pelt, quota)
		return stage1_deliver(ctx, option)
	end
	return pages.end_conversation
end

return npc
-- end of corpus ..................................................................................................................................................................................................
