package analysis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forbiddenEffects returns the forbidden-effect diagnostics among
// diagnostics, in their published order.
func forbiddenEffects(diagnostics []Diagnostic) []Diagnostic {
	var forbidden []Diagnostic
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == CodeForbiddenEffect {
			forbidden = append(forbidden, diagnostic)
		}
	}
	return forbidden
}

// renderRelated renders each related location as "text: message", where
// text is the source the location covers.
func renderRelated(t testing.TB, source string, diagnostic Diagnostic) []string {
	t.Helper()
	rendered := make([]string, len(diagnostic.Related))
	for index, related := range diagnostic.Related {
		require.LessOrEqual(t, related.Span.End, len(source))
		rendered[index] = source[related.Span.Start:related.Span.End] + ": " + related.Message
	}
	return rendered
}

func noticeData(member string) ForbiddenEffectData {
	return ForbiddenEffectData{Entry: "on_notice", Effect: "mutates-player", Member: member}
}

func TestDirectForbiddenEffectIsReportedOnTheOperation(t *testing.T) {
	source := `local npc = {}
function npc.on_notice(ctx)
	ctx.player.bag:take(items.pelt, 1)
end
return npc
`
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1)
	diagnostic := diagnostics[0]
	assert.Equal(t, CodeForbiddenEffect, diagnostic.Code)
	assert.Equal(t, SeverityError, diagnostic.Severity)
	assert.Equal(t, "take", underlined(t, source, diagnostic))
	assert.Equal(t, noticeData("Bag:take"), diagnostic.Data)
	assert.Equal(t, `"Bag:take" has the effect "mutates-player", which entry "on_notice" forbids`, diagnostic.Message)
	assert.Equal(t, []string{`on_notice: entry "on_notice" forbids the effect "mutates-player"`},
		renderRelated(t, source, diagnostic))
	assert.Equal(t, []string{
		`forbidden-effect 2:16-2:20 {"entry":"on_notice","effect":"mutates-player","member":"Bag:take"}`,
	}, renderDiagnostics(diagnostics))
	for _, related := range diagnostic.Related {
		expected, err := mustParseSyntax(t, source).SourceMap().SpanToRange(related.Span)
		require.NoError(t, err)
		assert.Equal(t, expected, related.Range)
	}
}

func TestReceiverAndCallableAliasesKeepTheirEffects(t *testing.T) {
	source := `local npc = {}
function npc.on_notice(ctx)
	local bag = ctx.player.bag
	local same = bag
	same:take(items.pelt, 1)
	local remove = bag.take
	local again = remove
	again(bag, items.pelt, 2)
	bag.take(bag, items.pelt, 3)
	bag["take"](bag, items.pelt, 4)
end
return npc
`
	forbidden := forbiddenEffects(diagnose(t, exampleContext(t), source))
	var covered []string
	for _, diagnostic := range forbidden {
		assert.Equal(t, noticeData("Bag:take"), diagnostic.Data)
		covered = append(covered, underlined(t, source, diagnostic))
	}
	assert.Equal(t, []string{"take", "again", "take", `"take"`}, covered,
		"each tagged call is one operation, underlined at the name that makes the call")
}

func TestClosuresCalledByTheEntryAnswerToItsPolicy(t *testing.T) {
	source := `local npc = {}
function npc.on_notice(ctx)
	local bag = ctx.player.bag
	local function inner()
		bag:take(items.pelt, 1)
	end
	local never = function()
		bag:take(items.pelt, 2)
	end
	inner();
	(function() bag:take(items.pelt, 3) end)()
end
return npc
`
	forbidden := forbiddenEffects(diagnose(t, exampleContext(t), source))
	require.Len(t, forbidden, 2, "a closure nothing provably calls proves no violation")
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`inner: "npc.on_notice" calls "inner"`,
	}, renderRelated(t, source, forbidden[0]))
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`(function() bag:take(items.pelt, 3) end): "npc.on_notice" calls an anonymous function`,
	}, renderRelated(t, source, forbidden[1]))
}

func TestParameterForwardedAndMultiHopEffectsReachTheEntry(t *testing.T) {
	source := `local npc = {}
local function give(bag, amount)
	bag:take(items.pelt, amount)
end
local function relay(context)
	give(context.player.bag, 1)
end
local function apply(operation, bag)
	operation(bag, items.pelt, 1)
end
function npc.on_notice(ctx)
	relay(ctx)
	apply(ctx.player.bag.take, ctx.player.bag)
end
return npc
`
	forbidden := forbiddenEffects(diagnose(t, exampleContext(t), source))
	require.Len(t, forbidden, 2)

	multiHop := forbidden[0]
	assert.Equal(t, "take", underlined(t, source, multiHop))
	assert.Equal(t, noticeData("Bag:take"), multiHop.Data)
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`relay: "npc.on_notice" calls "relay"`,
		`give: "relay" calls "give"`,
	}, renderRelated(t, source, multiHop))

	forwarded := forbidden[1]
	assert.Equal(t, "operation", underlined(t, source, forwarded))
	assert.Equal(t, noticeData("Bag:take"), forwarded.Data)
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`apply: "npc.on_notice" calls "apply"`,
	}, renderRelated(t, source, forwarded))
}

func TestSharedHelperStaysAllowedForAPermittedCaller(t *testing.T) {
	context := exampleContext(t)
	shared := `local npc = {}
local function give(bag)
	bag:take(items.pelt, 1)
end
function npc.on_option_chosen(ctx, option)
	give(ctx.player.bag)
	return pages.thanks
end
function npc.on_notice(ctx)
	give(ctx.player.bag)
end
return npc
`
	diagnostics := diagnose(t, context, shared)
	require.Len(t, diagnostics, 1, "the helper is reported once, for the entry that forbids it")
	assert.Equal(t, noticeData("Bag:take"), diagnostics[0].Data)
	assert.Equal(t, "take", underlined(t, shared, diagnostics[0]))
	related := renderRelated(t, shared, diagnostics[0])
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`give: "npc.on_notice" calls "give"`,
	}, related)
	noticeCall := strings.LastIndex(shared, "give(")
	assert.Equal(t, noticeCall, diagnostics[0].Related[1].Span.Start, "the permitted caller is not among the related locations")

	permitted := strings.Replace(shared, "function npc.on_notice(ctx)\n\tgive(ctx.player.bag)\nend", "function npc.on_notice(ctx)\nend", 1)
	require.NotEqual(t, shared, permitted)
	assert.Empty(t, diagnose(t, context, permitted), "a helper only a permitted entry calls is allowed")
}

func TestShadowedAndUnreachableHelpersDoNotContaminateEntries(t *testing.T) {
	context := exampleContext(t)
	assert.Empty(t, diagnose(t, context, `local npc = {}
local function helper(bag)
	bag:take(items.pelt, 1)
end
local function helper(bag)
	return bag
end
local function unreachable(context)
	context.player.bag:take(items.pelt, 1)
end
local function defined(context)
	local function nested()
		context.player.bag:take(items.pelt, 1)
	end
end
function npc.on_option_chosen(ctx, option)
	unreachable(ctx)
	return pages.thanks
end
function npc.on_notice(ctx)
	helper(ctx.player.bag)
	defined(ctx)
	local function helper(bag)
		bag:take(items.pelt, 1)
	end
end
return npc
`))

	earlier := `local npc = {}
local function helper(bag)
	bag:take(items.pelt, 1)
end
function npc.on_notice(ctx)
	helper(ctx.player.bag)
end
local function helper(bag)
	return bag
end
return npc
`
	forbidden := forbiddenEffects(diagnose(t, context, earlier))
	require.Len(t, forbidden, 1, "a call resolves to the helper in scope where it is written")
	assert.Equal(t, 2, forbidden[0].Range.Start.Line)
}

func TestUnknownCalleesAndReceiversProveNoViolation(t *testing.T) {
	assert.Empty(t, forbiddenEffects(diagnose(t, exampleContext(t), `local npc = {}
local function either(bag) return bag end
local function mutate(bag) bag:take(items.pelt, 1) end
local chosen = either
function npc.on_option_chosen(ctx, option)
	chosen = mutate
	return pages.thanks
end
function npc.on_notice(ctx)
	chosen(ctx.player.bag)
	local name = "take"
	ctx.player.bag[name](ctx.player.bag, items.pelt, 1)
	local operations = { mutate }
	operations[1](ctx.player.bag)
	pcall(mutate, ctx.player.bag)
end
return npc
`)))
}

func TestRecursiveHelpersAreBoundedAndReportedOncePerOperation(t *testing.T) {
	source := `local npc = {}
local function countdown(bag, remaining)
	if remaining then
		countdown(bag, remaining)
	end
	bag:take(items.pelt, 1)
end
local function detour(bag)
	countdown(bag, 1)
end
function npc.on_notice(ctx)
	detour(ctx.player.bag)
	countdown(ctx.player.bag, 3)
	countdown(ctx.player.bag, 2)
	npc.on_notice(ctx)
end
return npc
`
	diagnosis, err := Diagnose([]byte(source), exampleContext(t), DiagnoseOptions{})
	require.NoError(t, err)
	assert.True(t, diagnosis.View.Complete())
	forbidden := forbiddenEffects(diagnosis.Diagnostics)
	require.Len(t, forbidden, 1, "every path to the operation is one finding")
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`countdown: "npc.on_notice" calls "countdown"`,
	}, renderRelated(t, source, forbidden[0]))
	firstCall := strings.Index(source, "countdown(ctx.player.bag, 3)")
	assert.Equal(t, firstCall, forbidden[0].Related[1].Span.Start, "the first shortest path is the one reported")
}

func TestCyclicHelpersReachTheirOperations(t *testing.T) {
	source := `local npc = {}
local helpers = {}
function helpers.ping(bag, turns)
	helpers.pong(bag, turns)
end
function helpers.pong(bag, turns)
	helpers.ping(bag, turns)
	bag:take(items.pelt, 1)
end
function npc.on_notice(ctx)
	helpers.ping(ctx.player.bag, 2)
end
return npc
`
	forbidden := forbiddenEffects(diagnose(t, exampleContext(t), source))
	require.Len(t, forbidden, 1)
	assert.Equal(t, []string{
		`on_notice: entry "on_notice" forbids the effect "mutates-player"`,
		`ping: "npc.on_notice" calls "helpers.ping"`,
		`pong: "helpers.ping" calls "helpers.pong"`,
	}, renderRelated(t, source, forbidden[0]))
}

// policyContext declares two effects, tags a second method and restricts
// both entries differently.
func policyContext(t testing.TB) *ValidatedContext {
	t.Helper()
	return variantContext(t, func(profile *Profile) {
		bag := profile.Types["Bag"]
		bag.Methods["put"] = Method{Effects: []string{"mutates-player", "mutates-world"}}
		profile.Types["Bag"] = bag
		notice := profile.Chunk.Entries["on_notice"]
		notice.ForbidEffects = []string{"mutates-world", "mutates-player"}
		profile.Chunk.Entries["on_notice"] = notice
		chosen := profile.Chunk.Entries["on_option_chosen"]
		chosen.ForbidEffects = []string{"mutates-world"}
		profile.Chunk.Entries["on_option_chosen"] = chosen
	}, nil)
}

func TestEachEntryOperationAndTagIsOneFinding(t *testing.T) {
	source := `local npc = {}
local function stash(bag)
	bag:put()
	bag:take(items.pelt, 1)
end
function npc.on_option_chosen(ctx, option)
	stash(ctx.player.bag)
	return pages.thanks
end
function npc.on_notice(ctx)
	stash(ctx.player.bag)
end
return npc
`
	assert.Equal(t, []string{
		`forbidden-effect 2:5-2:8 {"entry":"on_notice","effect":"mutates-player","member":"Bag:put"}`,
		`forbidden-effect 2:5-2:8 {"entry":"on_notice","effect":"mutates-world","member":"Bag:put"}`,
		`forbidden-effect 2:5-2:8 {"entry":"on_option_chosen","effect":"mutates-world","member":"Bag:put"}`,
		`forbidden-effect 3:5-3:9 {"entry":"on_notice","effect":"mutates-player","member":"Bag:take"}`,
	}, renderDiagnostics(diagnose(t, policyContext(t), source)))
}

func TestFunctionBoundToSeveralEntriesAnswersToEachPolicy(t *testing.T) {
	source := `local npc = {}
local function both(ctx)
	ctx.player.bag:put()
	return pages.thanks
end
npc.on_option_chosen = both
npc.on_notice = both
return npc
`
	forbidden := forbiddenEffects(diagnose(t, policyContext(t), source))
	var entries []string
	for _, diagnostic := range forbidden {
		data := diagnostic.Data.(ForbiddenEffectData)
		entries = append(entries, data.Entry+" "+data.Effect)
	}
	assert.Equal(t, []string{"on_notice mutates-player", "on_notice mutates-world", "on_option_chosen mutates-world"}, entries)
}

func TestUnavailableAndUnboundEntriesImposeNoPolicy(t *testing.T) {
	gated := variantContext(t, func(profile *Profile) {
		notice := profile.Chunk.Entries["on_notice"]
		notice.When = When{"kind": InPredicate(StringScalar("item"))}
		profile.Chunk.Entries["on_notice"] = notice
	}, nil)
	source := `local npc = {}
function npc.on_notice(ctx)
	ctx.player.bag:take(items.pelt, 1)
end
return npc
`
	assert.Equal(t, []string{
		`unavailable 1:13-1:22 {"name":"on_notice","failed":[{"condition":"kind","in":["item"],"actual":"npc"}]}`,
	}, renderDiagnostics(diagnose(t, gated, source)), "the host never calls an unavailable entry")

	ambiguous := `local npc = {}
function npc.on_notice(ctx)
	ctx.player.bag:take(items.pelt, 1)
end
function npc.on_notice(ctx)
end
return npc
`
	assert.Empty(t, forbiddenEffects(diagnose(t, exampleContext(t), ambiguous)), "an entry with two definitions binds no function")
}

func TestEffectBudgetPreservesProvenViolationsAndSignalsExhaustion(t *testing.T) {
	context := exampleContext(t)
	source := `local npc = {}
local function third(bag) bag:take(items.pelt, 3) end
local function second(bag) third(bag) end
local function first(bag) second(bag) end
function npc.on_notice(ctx)
	ctx.player.bag:take(items.pelt, 1)
	first(ctx.player.bag)
end
return npc
`
	complete, err := Diagnose([]byte(source), context, DiagnoseOptions{})
	require.NoError(t, err)
	assert.True(t, complete.View.Complete())
	assert.Len(t, forbiddenEffects(complete.Diagnostics), 2)
	assert.Equal(t, DefaultMaxEffectSteps, complete.View.Options().MaxEffectSteps)

	limited, err := Diagnose([]byte(source), context, DiagnoseOptions{Semantic: SemanticOptions{MaxEffectSteps: 3}})
	require.NoError(t, err)
	assert.Equal(t, []string{
		`analysis-limit 0:0-0:0 {"limit":"effect-steps","maximum":3}`,
		`forbidden-effect 5:16-5:20 {"entry":"on_notice","effect":"mutates-player","member":"Bag:take"}`,
	}, renderDiagnostics(limited.Diagnostics), "what was proved before the budget ran out is kept")
	assert.Equal(t, SeverityWarning, limited.Diagnostics[0].Severity)
	assert.False(t, limited.View.Complete())
	assert.Equal(t, []LimitExceeded{{Limit: LimitEffectSteps, Maximum: 3}}, limited.View.Limits())

	for budget := 1; budget <= 16; budget++ {
		options := DiagnoseOptions{Semantic: SemanticOptions{MaxEffectSteps: budget}}
		partial, err := Diagnose([]byte(source), context, options)
		require.NoError(t, err)
		found := forbiddenEffects(partial.Diagnostics)
		if partial.View.Complete() {
			assert.Equal(t, complete.Diagnostics, partial.Diagnostics, "budget %d", budget)
			continue
		}
		assert.Less(t, len(found), 2, "budget %d: an exhausted budget is never silent", budget)
		for _, diagnostic := range found {
			assert.Contains(t, complete.Diagnostics, diagnostic, "budget %d: a partial result holds only proven findings", budget)
		}
		again, err := Diagnose([]byte(source), context, options)
		require.NoError(t, err)
		assert.Equal(t, partial.Diagnostics, again.Diagnostics, "budget %d", budget)
	}

	_, err = Analyze(mustParseSyntax(t, source), context, SemanticOptions{MaxEffectSteps: -1})
	require.ErrorIs(t, err, ErrInvalidSemanticOptions)
	_, err = Diagnose([]byte(source), context, DiagnoseOptions{Semantic: SemanticOptions{MaxEffectSteps: -1}})
	require.ErrorIs(t, err, ErrInvalidSemanticOptions)
}

func TestEffectBudgetCountsFunctionsCallsAndOperations(t *testing.T) {
	// Two functions reached, one call followed and one tagged call examined.
	source := `local npc = {}
local function give(bag) bag:take(items.pelt, 1) end
function npc.on_notice(ctx)
	give(ctx.player.bag)
end
return npc
`
	snapshot, context := mustParseSyntax(t, source), exampleContext(t)
	short, err := Analyze(snapshot, context, SemanticOptions{MaxEffectSteps: 3})
	require.NoError(t, err)
	assert.Equal(t, []LimitExceeded{{Limit: LimitEffectSteps, Maximum: 3}}, short.Limits())
	assert.Empty(t, forbiddenEffects(short.Diagnostics()))

	exact, err := Analyze(snapshot, context, SemanticOptions{MaxEffectSteps: 4})
	require.NoError(t, err)
	assert.True(t, exact.Complete())
	assert.Len(t, forbiddenEffects(exact.Diagnostics()), 1)
}

func TestExhaustedInferenceReportsNoEffects(t *testing.T) {
	source := `local npc = {}
function npc.on_notice(ctx)
	ctx.player.bag:take(items.pelt, 1)
end
return npc
`
	diagnosis, err := Diagnose([]byte(source), exampleContext(t), DiagnoseOptions{Semantic: SemanticOptions{MaxSteps: 5}})
	require.NoError(t, err)
	assert.Equal(t, []string{`analysis-limit 0:0-0:0 {"limit":"inference-steps","maximum":5}`}, renderDiagnostics(diagnosis.Diagnostics))
	assert.Empty(t, diagnosis.View.EffectRestrictionsAt(strings.Index(source, "ctx.player")))
}

func TestEffectRestrictionsNameTheEntriesGoverningAFunction(t *testing.T) {
	source := `local npc = {}
local function give(bag)
	bag:▮take(items.pelt, 1)
end
local function relay(context)
	give(context.player.bag)
end
local function idle() end
function npc.on_option_chosen(ctx, option)
	relay(ctx)
	return pages.thanks
end
function npc.on_notice(ctx)
	relay(ctx)
end
return npc
`
	view, cursor := analyzeSource(t, policyContext(t), source)
	source = strings.Replace(source, cursorMarker, "", 1)

	restrictions := view.EffectRestrictionsAt(cursor)
	require.Len(t, restrictions, 2)
	notice, chosen := restrictions[0], restrictions[1]
	assert.Equal(t, "on_notice", notice.Entry)
	assert.Equal(t, "npc.on_notice", notice.Function.Name())
	assert.Equal(t, []string{"mutates-world", "mutates-player"}, notice.Effects, "tags keep the order the entry declares")
	require.Len(t, notice.Calls, 2)
	assert.Equal(t, "relay(ctx)", notice.Calls[0].Text())
	assert.Equal(t, strings.LastIndex(source, "relay(ctx)"), notice.Calls[0].Span().Start)
	assert.Equal(t, "give(context.player.bag)", notice.Calls[1].Text())
	assert.Equal(t, "on_option_chosen", chosen.Entry)
	assert.Equal(t, []string{"mutates-world"}, chosen.Effects)
	assert.Equal(t, strings.Index(source, "relay(ctx)"), chosen.Calls[0].Span().Start)

	give := view.FunctionAt(cursor)
	assert.Equal(t, restrictions, view.EffectRestrictions(give))

	entry := view.EffectRestrictionsAt(strings.LastIndex(source, "relay(ctx)"))
	require.Len(t, entry, 1)
	assert.Equal(t, "on_notice", entry[0].Entry)
	assert.Empty(t, entry[0].Calls, "the entry function itself is reached by no call")

	assert.Empty(t, view.EffectRestrictionsAt(strings.Index(source, "end\nfunction npc.on_option")), "a function no entry reaches is unrestricted")
	assert.Empty(t, view.EffectRestrictionsAt(0), "the chunk is unrestricted")
	assert.Nil(t, view.EffectRestrictionsAt(-1))
	assert.Nil(t, view.EffectRestrictionsAt(len(source)+1))
	assert.Nil(t, view.EffectRestrictions(nil))

	notice.Effects[0], notice.Calls[0] = "changed", nil
	assert.Equal(t, "mutates-world", view.EffectRestrictionsAt(cursor)[0].Effects[0], "results are copies")
	assert.NotNil(t, view.EffectRestrictionsAt(cursor)[0].Calls[0])
}

func TestForbiddenEffectsDecideWhichMembersAnEntryMayCall(t *testing.T) {
	source := `local npc = {}
local function give(bag)
	bag:take(items.pelt, 1)
end
function npc.on_option_chosen(ctx, option)
	give(ctx.player.bag)
	return pages.thanks
end
function npc.on_notice(ctx)
	give(ctx.player.bag)
	local hunt = ctx.player:quest(quests.hunt)
end
return npc
`
	view, _ := analyzeSource(t, policyContext(t), source)
	member := func(owner, name string) *Member {
		for _, candidate := range view.Members(Value{kind: ValueTyped, declared: Type{Name: owner}}) {
			if candidate.Name() == name {
				return candidate
			}
		}
		require.Fail(t, "no member", "%s.%s", owner, name)
		return nil
	}
	take, put, quest := member("Bag", "take"), member("Bag", "put"), member("Player", "quest")
	inNotice := strings.Index(source, "local hunt")
	inChosen := strings.Index(source, "return pages")
	inHelper := strings.Index(source, "bag:take")

	assert.Equal(t, []ForbiddenEffect{{Entry: "on_notice", Effect: "mutates-player"}}, view.ForbiddenEffectsAt(inNotice, take))
	assert.Equal(t, []ForbiddenEffect{
		{Entry: "on_notice", Effect: "mutates-player"},
		{Entry: "on_notice", Effect: "mutates-world"},
	}, view.ForbiddenEffectsAt(inNotice, put), "decisions follow the member's declared tag order")
	assert.Empty(t, view.ForbiddenEffectsAt(inNotice, quest), "an untagged member is allowed everywhere")

	assert.Empty(t, view.ForbiddenEffectsAt(inChosen, take))
	assert.Equal(t, []ForbiddenEffect{{Entry: "on_option_chosen", Effect: "mutates-world"}}, view.ForbiddenEffectsAt(inChosen, put))

	assert.Equal(t, []ForbiddenEffect{{Entry: "on_notice", Effect: "mutates-player"}}, view.ForbiddenEffectsAt(inHelper, take),
		"a shared helper answers to every entry that reaches it")
	assert.Equal(t, []ForbiddenEffect{
		{Entry: "on_notice", Effect: "mutates-player"},
		{Entry: "on_notice", Effect: "mutates-world"},
		{Entry: "on_option_chosen", Effect: "mutates-world"},
	}, view.ForbiddenEffectsAt(inHelper, put))

	assert.Empty(t, view.ForbiddenEffectsAt(0, take), "the chunk is no restricted scope")
	assert.Nil(t, view.ForbiddenEffectsAt(inNotice, nil))
	assert.Nil(t, view.ForbiddenEffectsAt(-1, take))
	assert.Equal(t, view.ForbiddenEffectsAt(inHelper, put), view.ForbiddenEffects(view.FunctionAt(inHelper), put))
	assert.Nil(t, view.ForbiddenEffects(nil, put))
}

func TestRestrictionsSurviveTheIncompleteCallBeingTyped(t *testing.T) {
	view, cursor := analyzeSource(t, exampleContext(t), `local npc = {}
function npc.on_notice(ctx)
	local bag = ctx.player.bag
	bag:▮
end
return npc
`)
	restrictions := view.EffectRestrictionsAt(cursor)
	require.Len(t, restrictions, 1)
	assert.Equal(t, "on_notice", restrictions[0].Entry)
	var hidden []string
	for _, member := range view.Members(view.BindingValue(view.BindingOf(findName(t, view, "bag")))) {
		if len(view.ForbiddenEffectsAt(cursor, member)) > 0 {
			hidden = append(hidden, member.Name())
		}
	}
	assert.Equal(t, []string{"take"}, hidden)
}

func TestEffectResultsAreRepeatableAndIsolated(t *testing.T) {
	var lines []string
	lines = append(lines, "local npc = {}")
	for index := range 40 {
		lines = append(lines, fmt.Sprintf("local function helper%d(bag) bag:take(items.pelt, %d) end", index, index))
	}
	lines = append(lines, "function npc.on_notice(ctx)")
	for index := 39; index >= 0; index-- {
		lines = append(lines, fmt.Sprintf("\thelper%d(ctx.player.bag)", index))
	}
	lines = append(lines, "end", "return npc", "")
	source := strings.Join(lines, "\n")
	context := exampleContext(t)

	first := diagnose(t, context, source)
	require.Len(t, forbiddenEffects(first), 40)
	for range 5 {
		assert.Equal(t, first, diagnose(t, context, source))
	}

	unrestricted := variantContext(t, func(profile *Profile) {
		notice := profile.Chunk.Entries["on_notice"]
		notice.ForbidEffects = nil
		profile.Chunk.Entries["on_notice"] = notice
	}, nil)
	assert.Empty(t, diagnose(t, unrestricted, source), "another context's policy leaves no trace")
	assert.Equal(t, first, diagnose(t, context, source))
}
