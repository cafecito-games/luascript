package analysis

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const cursorMarker = "▮"

func exampleContext(t testing.TB) *ValidatedContext {
	t.Helper()
	profile, err := LoadProfile(readFileBytesFor(t, "examples/profile.json"))
	require.NoError(t, err)
	context, err := profile.LoadContext(readFileBytesFor(t, "examples/context.json"))
	require.NoError(t, err)
	return context
}

func readFileBytesFor(t testing.TB, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// analyzeSource analyzes source against context. A cursor marker in source
// is removed and its offset returned, or -1 when there is none.
func analyzeSource(t testing.TB, context *ValidatedContext, source string) (*SemanticView, int) {
	t.Helper()
	offset := strings.Index(source, cursorMarker)
	if offset >= 0 {
		source = source[:offset] + source[offset+len(cursorMarker):]
	}
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{})
	require.NoError(t, err)
	view, err := Analyze(snapshot, context, SemanticOptions{})
	require.NoError(t, err)
	return view, offset
}

// expressionAt returns the outermost expression node that ends at the end
// of the first occurrence of text.
func expressionAt(t testing.TB, view *SemanticView, text string) *Node {
	t.Helper()
	start := strings.Index(view.Syntax().Source(), text)
	require.GreaterOrEqual(t, start, 0, "source does not contain %q", text)
	span := Span{Start: start, End: start + len(text)}
	for node := range view.Syntax().Root().Walk() {
		if node.Span() == span && node.Kind().IsExpression() {
			return node
		}
	}
	t.Fatalf("no expression spans %q", text)
	return nil
}

func valueText(view *SemanticView, node *Node) string {
	return view.ValueOf(node).String()
}

func TestAnalyzeRejectsInvalidAndMismatchedInput(t *testing.T) {
	context := exampleContext(t)
	snapshot := mustParseSyntax(t, "return 1")

	_, err := Analyze(nil, context, SemanticOptions{})
	require.ErrorIs(t, err, ErrInvalidSemanticInput)
	_, err = Analyze(snapshot, nil, SemanticOptions{})
	require.ErrorIs(t, err, ErrInvalidSemanticInput)
	_, err = Analyze(snapshot, context, SemanticOptions{MaxPasses: -1})
	require.ErrorIs(t, err, ErrInvalidSemanticOptions)
	_, err = Analyze(snapshot, context, SemanticOptions{MaxSteps: -1})
	require.ErrorIs(t, err, ErrInvalidSemanticOptions)

	reserved, err := ParseSyntax([]byte("return 1"), SyntaxOptions{ReservedGlobal: true})
	require.NoError(t, err)
	_, err = Analyze(reserved, context, SemanticOptions{})
	require.ErrorIs(t, err, ErrSyntaxProfileMismatch)

	oversize, err := ParseSyntax([]byte("return 1"+strings.Repeat(" ", 16384)), SyntaxOptions{MaxSourceBytes: 1 << 20})
	require.NoError(t, err)
	_, err = Analyze(oversize, context, SemanticOptions{})
	var limit *SourceTooLargeError
	require.ErrorAs(t, err, &limit)
	assert.Equal(t, 16384, limit.Limit)
	assert.Equal(t, 16392, limit.Actual)
}

func TestNamedHookResolvesRenamedContextAliasesAndMethodResults(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}

function npc.on_option_chosen(c, chosen)
	local bag = c.player.bag
	local hunt = c.player:quest(quests.hunt)
	bag:take(items.pelt, c.params.pelts)
	hunt:advance()
	return pages.thanks
end

return npc
`)
	assert.True(t, view.Complete())
	assert.Equal(t, "Context", valueText(view, expressionAt(t, view, "c.player").Child(0)))
	assert.Equal(t, "Player", valueText(view, expressionAt(t, view, "c.player")))
	assert.Equal(t, "Bag", valueText(view, expressionAt(t, view, "c.player.bag")))
	assert.Equal(t, "Quest", valueText(view, expressionAt(t, view, "c.player:quest(quests.hunt)")))
	assert.Equal(t, `symbol("quests").hunt`, valueText(view, expressionAt(t, view, "quests.hunt")))
	assert.Equal(t, "integer", valueText(view, expressionAt(t, view, "c.params.pelts")))
	assert.Equal(t, `symbol("pages").thanks`, valueText(view, expressionAt(t, view, "pages.thanks")))

	take, ok := view.CallOf(expressionAt(t, view, "bag:take(items.pelt, c.params.pelts)"))
	require.True(t, ok)
	require.NotNil(t, take.Member)
	assert.Equal(t, MemberMethod, take.Member.Kind())
	assert.Equal(t, "Bag", take.Member.Owner())
	assert.Equal(t, "take", take.Member.Name())
	assert.Equal(t, []string{"mutates-player"}, take.Member.Effects())
	assert.Empty(t, take.Results)
	assert.False(t, take.ResultsOpen)

	advance, ok := view.MemberOf(expressionAt(t, view, "hunt:advance()"))
	require.True(t, ok)
	assert.Equal(t, MemberResolved, advance.Status)
	assert.True(t, advance.Member.Available(), "advance is available at level 3")

	chosen := view.BindingOf(findName(t, view, "chosen"))
	require.NotNil(t, chosen)
	assert.Equal(t, BindingParameter, chosen.Kind())
	assert.Equal(t, `symbol("options")`, view.BindingValue(chosen).String())

	module := view.Module()
	assert.Equal(t, ModuleResolved, module.Status)
	require.Len(t, module.Entries, 2)
	assert.Equal(t, "on_notice", module.Entries[0].Name)
	assert.Equal(t, EntryMissing, module.Entries[0].Status)
	assert.Equal(t, "on_option_chosen", module.Entries[1].Name)
	assert.Equal(t, EntryBound, module.Entries[1].Status)
	assert.True(t, module.Entries[1].Available)
	assert.Equal(t, []string{"on_option_chosen"}, module.Entries[1].Function.Entries())
}

// findName returns the first declaring or member name node with text.
func findName(t testing.TB, view *SemanticView, text string) *Node {
	t.Helper()
	for node := range view.Syntax().Root().Walk() {
		if node.Kind() == NodeName && node.Text() == text {
			return node
		}
	}
	t.Fatalf("no name %q", text)
	return nil
}

func TestAssignedHookFunctionsBindEntriesByPosition(t *testing.T) {
	context := exampleContext(t)
	sources := map[string]string{
		"field assignment": `
local hooks = {}
hooks.on_option_chosen = function(context, choice)
	local quest = context.player:quest(quests.hunt)
	return quest
end
return hooks`,
		"constructor field": `
return {
	on_option_chosen = function(context, choice)
		local quest = context.player:quest(quests.hunt)
		return quest
	end,
}`,
		"local function in constructor": `
local function chosen(context, choice)
	local quest = context.player:quest(quests.hunt)
	return quest
end
return { on_option_chosen = chosen }`,
		"string key": `
local hooks = {}
hooks["on_option_chosen"] = function(context, choice)
	local quest = context.player:quest(quests.hunt)
	return quest
end
return hooks`,
	}
	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			view, _ := analyzeSource(t, context, source)
			assert.Equal(t, "Quest", valueText(view, expressionAt(t, view, "context.player:quest(quests.hunt)")))
			assert.Equal(t, `symbol("options")`, view.BindingValue(view.BindingOf(findName(t, view, "choice"))).String())
			module := view.Module()
			require.Equal(t, ModuleResolved, module.Status)
			assert.Equal(t, EntryBound, module.Entries[1].Status)
		})
	}
}

func TestColonDeclaredEntryBindsImplicitSelfFirst(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc:on_option_chosen(option)
	return self.player
end
return npc`)
	assert.Equal(t, "Player", valueText(view, expressionAt(t, view, "self.player")))
	option := view.BindingOf(findName(t, view, "option"))
	assert.Equal(t, `symbol("options")`, view.BindingValue(option).String())
	function := view.Module().Entries[1].Function
	require.NotNil(t, function)
	require.Len(t, function.Parameters(), 2)
	assert.Equal(t, BindingImplicitSelf, function.Parameters()[0].Kind())
}

func TestDeclarationOrderNestedScopesAndShadowing(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_option_chosen(ctx, option)
	local first = bag
	local bag = ctx.player.bag
	do
		local bag = ctx.player
		local inner = bag
	end
	local outer = bag
	local ctx = ctx.params
	local renamed = ctx
	local function nested()
		local captured = bag
		return captured
	end
end
return npc`)
	first, ok := view.ReferenceOf(expressionAt(t, view, "bag"))
	require.True(t, ok)
	assert.Equal(t, ReferenceUnknown, first.Kind, "a local is not visible before its declaration")
	assert.False(t, first.Value.Known())

	assert.Equal(t, "Player", view.BindingValue(view.BindingOf(findName(t, view, "inner"))).String())
	assert.Equal(t, "Bag", view.BindingValue(view.BindingOf(findName(t, view, "outer"))).String())
	assert.Equal(t, "Params", view.BindingValue(view.BindingOf(findName(t, view, "renamed"))).String(),
		"the initializer of a shadowing local still sees the outer name")
	assert.Equal(t, "Bag", view.BindingValue(view.BindingOf(findName(t, view, "captured"))).String())

	captured, ok := view.ReferenceOf(view.BindingOf(findName(t, view, "captured")).Declaration().Parent().ChildWithRole(RoleValue))
	require.True(t, ok)
	assert.Equal(t, ReferenceUpvalue, captured.Kind)
	assert.True(t, captured.Binding.Captured())
}

func TestVisibleBindingsFollowScopeAndProximity(t *testing.T) {
	view, offset := analyzeSource(t, exampleContext(t), `
local npc = {}
local unused = 1
function npc.on_option_chosen(ctx, option)
	local bag = ctx.player.bag
	if option == options.hand_over then
		local bag = 1
		local deep = 2
	end
	local function helper()
		local late = ▮
	end
	local after = 3
end
return npc`)
	var names []string
	for _, visible := range view.VisibleAt(offset) {
		label := visible.Binding.Name()
		if visible.Upvalue {
			label += "^"
		}
		names = append(names, label)
	}
	assert.Equal(t, []string{"helper^", "bag^", "option^", "ctx^", "unused^", "npc^"}, names)
	assert.Equal(t, "helper", functionName(view.FunctionAt(offset)))
}

func functionName(function *Function) string {
	if function == nil {
		return "<nil>"
	}
	if function.IsChunk() {
		return "<chunk>"
	}
	return function.Name()
}

func TestMultipleReturnsAdjustAcrossAssignments(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "testdata", "profile", "valid", "extensions.json"))
	require.NoError(t, err)
	declared := profile.Profile()
	declared.Compile = ProfileCompile{}
	declared.Chunk = &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
		"run": {Params: []Parameter{{Name: "player", Type: NamedType("Player")}}},
	}}
	profile, err = ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)

	view, _ := analyzeSource(t, context, `
local function locate(player)
	return player:locate()
end
return {
	run = function(player)
		local x, y, page, extra = player:locate()
		local single, none = (player:locate())
		local first, second = player:locate(), 1
		local a, b, c = locate(player)
	end,
}`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "number", value("x"))
	assert.Equal(t, "number", value("y"))
	assert.Equal(t, `optional(symbol("pages"))`, value("page"))
	assert.Equal(t, "nil", value("extra"))
	assert.Equal(t, "number", value("single"))
	assert.Equal(t, "nil", value("none"), "parentheses keep one result")
	assert.Equal(t, "number", value("first"))
	assert.Equal(t, "integer", value("second"), "only the last expression expands")
	assert.Equal(t, "number", value("a"))
	assert.Equal(t, "number", value("b"))
	assert.Equal(t, `optional(symbol("pages"))`, value("c"), "a local helper forwards every result")

	locate := view.BindingValue(view.BindingOf(findName(t, view, "locate"))).Function()
	require.NotNil(t, locate)
	results, open := locate.Results()
	assert.False(t, open)
	require.Len(t, results, 3)
}

func TestExpectedTypesAtCursor(t *testing.T) {
	context := exampleContext(t)
	wrap := func(body string) string {
		return "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n" + body + "\nend\nreturn npc"
	}
	cases := []struct {
		name   string
		source string
		kind   ExpectationKind
		index  int
		want   Type
	}{
		{"first argument", wrap("local bag = ctx.player.bag\nbag:take(▮"), ExpectedArgument, 0, SymbolType("items")},
		{"first argument closed", wrap("local bag = ctx.player.bag\nbag:take(▮)"), ExpectedArgument, 0, SymbolType("items")},
		{"second argument", wrap("local bag = ctx.player.bag\nbag:take(items.pelt, ▮"), ExpectedArgument, 1, NamedType(TypeInteger)},
		{"partial argument", wrap("ctx.player.bag:take(items.pe▮, 1)"), ExpectedArgument, 0, SymbolType("items")},
		{"method alias", wrap("local take = ctx.player.bag.take\ntake(ctx.player.bag, ▮)"), ExpectedArgument, 1, SymbolType("items")},
		{"method alias self", wrap("local take = ctx.player.bag.take\ntake(▮)"), ExpectedArgument, 0, NamedType("Bag")},
		{"comparison right", wrap("if option == ▮ then end"), ExpectedComparison, 0, SymbolType("options")},
		{"comparison right spaced", wrap("if option ==   ▮"), ExpectedComparison, 0, SymbolType("options")},
		{"comparison left", wrap("if opt▮ ~= option then end"), ExpectedComparison, 0, SymbolType("options")},
		{"comparison statement", wrap("option == ▮"), ExpectedComparison, 0, SymbolType("options")},
		{"comparison partial", wrap("if option == options.ha▮ then end"), ExpectedComparison, 0, SymbolType("options")},
		{"member of argument", wrap("ctx.player.bag:take(items.▮)"), ExpectedArgument, 0, SymbolType("items")},
		{"missing argument", wrap("ctx.player.bag:take(items.pelt,▮)"), ExpectedArgument, 1, NamedType(TypeInteger)},
		{"return", wrap("return ▮"), ExpectedReturn, 0, SymbolType("pages")},
		{"return partial", wrap("return pages.th▮"), ExpectedReturn, 0, SymbolType("pages")},
		{"return parenthesized", wrap("return (pages.th▮)"), ExpectedReturn, 0, SymbolType("pages")},
		{"nested comparison in argument", wrap("ctx.player.bag:take(option == ▮)"), ExpectedComparison, 0, SymbolType("options")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			view, offset := analyzeSource(t, context, testCase.source)
			expectation, ok := view.ExpectedAt(offset)
			require.True(t, ok)
			assert.Equal(t, testCase.kind, expectation.Kind)
			assert.Equal(t, testCase.index, expectation.Index)
			assert.Equal(t, testCase.want, expectation.Type)
		})
	}

	absent := []string{
		wrap("return pages.thanks, ▮"),
		wrap("local x = ▮"),
		wrap("print(▮)"),
		wrap("ctx.player.bag:take(items.pelt, 1, ▮)"),
		wrap("ctx.player.bag:take(\"▮\")"),
		wrap("ctx.player.bag:take( -- ▮\n)"),
		wrap("if ctx.unknown == ▮ then end"),
	}
	for _, source := range absent {
		view, offset := analyzeSource(t, context, source)
		_, ok := view.ExpectedAt(offset)
		assert.False(t, ok, source)
	}
}

func TestCallAtSelectsInnermostCallAndActiveArgument(t *testing.T) {
	context := exampleContext(t)
	wrap := func(body string) string {
		return "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\nlocal bag = ctx.player.bag\n" + body + "\nend\nreturn npc"
	}
	cases := []struct {
		source   string
		member   string
		argument int
	}{
		{wrap("bag:take(▮"), "take", 0},
		{wrap("bag:take(items.pelt,▮"), "take", 1},
		{wrap("bag:take(items.pelt, 1▮)"), "take", 1},
		{wrap("bag:take(ctx.player:quest(▮), 1)"), "quest", 0},
		{wrap("bag:take(ctx.player:quest(quests.hunt)▮, 1)"), "take", 0},
		{wrap("bag:take(\"a,b\", ▮)"), "take", 1},
		{wrap("bag:take(\"a,b▮\", 1)"), "take", 0},
		{wrap("bag:take(1, --[[ a, b ]] ▮)"), "take", 1},
		{wrap("bag:take({1, 2}, (3), ▮)"), "take", 2},
	}
	for _, testCase := range cases {
		view, offset := analyzeSource(t, context, testCase.source)
		call, argument, ok := view.CallAt(offset)
		require.True(t, ok, testCase.source)
		require.NotNil(t, call.Member, testCase.source)
		assert.Equal(t, testCase.member, call.Member.Name(), testCase.source)
		assert.Equal(t, testCase.argument, argument, testCase.source)
	}
	for _, source := range []string{wrap("bag:take()▮"), wrap("bag▮:take()"), wrap("bag:take(function() ▮ end)")} {
		view, offset := analyzeSource(t, context, source)
		_, _, ok := view.CallAt(offset)
		assert.False(t, ok, source)
	}
}

func TestDocumentFieldsAreIsolatedPerContext(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "examples", "profile.json"))
	require.NoError(t, err)
	withFields, err := profile.LoadContext(readFile(t, "examples", "context.json"))
	require.NoError(t, err)
	withoutFields, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	source := `
local npc = {}
function npc.on_notice(ctx)
	local pelts = ctx.params.pelts
	local item = items.pelt
end
return npc`

	first, _ := analyzeSource(t, withFields, source)
	second, _ := analyzeSource(t, withoutFields, source)

	access, ok := first.MemberOf(expressionAt(t, first, "ctx.params.pelts"))
	require.True(t, ok)
	assert.Equal(t, MemberResolved, access.Status)
	assert.Equal(t, MemberContextField, access.Member.Kind())
	assert.Equal(t, "Context.params", access.Member.Path())
	assert.Equal(t, "Range 1…10", access.Member.Detail())
	assert.Equal(t, "integer", access.Value.String())

	access, ok = second.MemberOf(expressionAt(t, second, "ctx.params.pelts"))
	require.True(t, ok)
	assert.Equal(t, MemberNotFound, access.Status)
	assert.False(t, access.Value.Known())

	symbol, ok := first.MemberOf(expressionAt(t, first, "items.pelt"))
	require.True(t, ok)
	assert.Equal(t, MemberResolved, symbol.Status)
	assert.Equal(t, "Wolf Pelt", symbol.Member.Detail())
	symbol, ok = second.MemberOf(expressionAt(t, second, "items.pelt"))
	require.True(t, ok)
	assert.Equal(t, MemberNotFound, symbol.Status)
	assert.Equal(t, `symbol("items")`, symbol.Value.String(), "an undeclared symbol still has its set's type")

	again, _ := analyzeSource(t, withFields, source)
	assert.Equal(t, describeView(first), describeView(again), "the first document is unchanged by analyzing another")
}

func TestFieldPathsApplyOnlyAlongTheirPath(t *testing.T) {
	declared := Profile{
		SchemaVersion: ProfileSchemaVersion,
		Types: map[string]TypeDefinition{
			"Context": {Fields: map[string]Field{"params": {Type: NamedType("Params")}, "other": {Type: NamedType("Params")}}},
			"Params":  {},
		},
		Chunk: &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
			"run": {Params: []Parameter{{Name: "ctx", Type: NamedType("Context")}, {Name: "params", Type: NamedType("Params")}}},
		}},
	}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(DocumentContext{
		SchemaVersion: DocumentContextSchemaVersion,
		Fields: map[string]map[string]ContextField{
			"Context.params": {"pelts": {Type: NamedType(TypeInteger)}},
			"Params":         {"shared": {Type: NamedType(TypeString)}},
		},
	})
	require.NoError(t, err)
	view, _ := analyzeSource(t, context, `
return { run = function(ctx, params)
	local a = ctx.params.pelts
	local b = ctx.other.pelts
	local c = params.pelts
	local d = ctx.other.shared
	local e = params.shared
	local alias = ctx.params
	local f = alias.pelts
end }`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "integer", value("a"))
	assert.Equal(t, "unknown", value("b"))
	assert.Equal(t, "unknown", value("c"))
	assert.Equal(t, "string", value("d"))
	assert.Equal(t, "string", value("e"))
	assert.Equal(t, "integer", value("f"), "an alias keeps the path it was read along")
}

func TestDynamicIndicesAndAmbiguousReceiversStayUnknown(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "testdata", "profile", "valid", "extensions.json"))
	require.NoError(t, err)
	declared := profile.Profile()
	declared.Compile = ProfileCompile{}
	declared.Chunk = &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
		"run": {Params: []Parameter{{Name: "player", Type: NamedType("Player")}, {Name: "key", Type: NamedType(TypeString)}}},
	}}
	profile, err = ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)

	view, _ := analyzeSource(t, context, `
return { run = function(player, key)
	local dynamic = player[key]
	local static = player["nickname"]
	local score = player:score()
	local ambiguous = score.value
	local either = player
	if key then either = key end
	local merged = either
	local same = player
	if key then same = player end
	local kept = same
	local looped = player
	while key do looped = key end
	local after = looped
	local missing = player.absent
	local chained = player.absent.deeper
	local called = undeclared(player)
end }`)
	value := func(name string) Value {
		return view.BindingValue(view.BindingOf(findName(t, view, name)))
	}
	assert.False(t, value("dynamic").Known())
	assert.Equal(t, "optional(string)", value("static").String())
	assert.Equal(t, "union(integer, string)", value("score").String())
	assert.False(t, value("ambiguous").Known())
	assert.False(t, value("merged").Known())
	assert.Equal(t, "Player", value("kept").String())
	assert.False(t, value("after").Known())
	assert.False(t, value("missing").Known())
	assert.False(t, value("chained").Known())
	assert.False(t, value("called").Known())

	access, ok := view.MemberOf(expressionAt(t, view, "score.value"))
	require.True(t, ok)
	assert.Equal(t, MemberUnknown, access.Status, "a union receiver supports no conclusion about its members")
	access, ok = view.MemberOf(expressionAt(t, view, "player.absent"))
	require.True(t, ok)
	assert.Equal(t, MemberNotFound, access.Status)
	access, ok = view.MemberOf(expressionAt(t, view, "player.absent.deeper"))
	require.True(t, ok)
	assert.Equal(t, MemberUnknown, access.Status, "an unknown receiver does not cascade")
	_, ok = view.MemberOf(expressionAt(t, view, "player[key]"))
	assert.False(t, ok)
}

func TestLocalHelpersReceiveArgumentTypesFromEveryCaller(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local function give(bag, amount)
	bag:take(items.pelt, amount)
end
local function relay(context)
	give(context.player.bag, 1)
end
local function mixed(value)
	return value
end
function npc.on_option_chosen(ctx, option)
	relay(ctx)
	mixed(ctx)
	mixed(option)
	return pages.thanks
end
function npc.on_notice(ctx)
	relay(ctx)
end
return npc`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "Bag", value("bag"))
	assert.Equal(t, "integer", value("amount"))
	assert.Equal(t, "Context", value("context"))
	assert.Equal(t, "unknown", value("value"), "callers that disagree leave the parameter unknown")

	take, ok := view.CallOf(expressionAt(t, view, "bag:take(items.pelt, amount)"))
	require.True(t, ok)
	require.NotNil(t, take.Member)
	assert.Equal(t, []string{"mutates-player"}, take.Member.Effects())

	relay, ok := view.CallOf(expressionAt(t, view, "relay(ctx)"))
	require.True(t, ok)
	require.NotNil(t, relay.Function)
	assert.Equal(t, "relay", relay.Function.Name())
}

func TestEscapingFunctionsLoseCallerEvidence(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local function stored(bag) end
local function passed(bag) end
local function reassigned(bag) end
local keep = { stored }
function npc.on_notice(ctx)
	stored(ctx.player.bag)
	passed(ctx.player.bag)
	reassigned(ctx.player.bag)
	pcall(passed, 1)
end
reassigned = nil
return npc`)
	for _, name := range []string{"stored", "passed", "reassigned"} {
		function := view.BindingValue(view.BindingOf(findName(t, view, name))).Function()
		require.NotNil(t, function, name)
		assert.False(t, view.BindingValue(function.Parameters()[0]).Known(), name)
	}
}

func TestComputedReadsAndEarlyReadsOfTableFieldsStayUnknown(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local helpers = {}
function helpers.give(bag) end
local early = {}
local before = early.late
early.late = pages.thanks
local after = early.late
early.wrapped = early.wrapped
function npc.on_notice(ctx)
	helpers.give(ctx.player.bag)
	local key = "give"
	helpers[key](1)
	local inside = early.late
end
return npc`)
	value := func(name string) Value {
		return view.BindingValue(view.BindingOf(findName(t, view, name)))
	}
	assert.False(t, value("bag").Known(), "a computed read can call any field with anything")
	assert.False(t, value("before").Known(), "a read ahead of the only definition runs before it")
	assert.Equal(t, `symbol("pages").thanks`, value("after").String())
	assert.Equal(t, `symbol("pages").thanks`, value("inside").String())
	wrapped, ok := value("early").Table().Field("wrapped")
	require.True(t, ok)
	assert.False(t, wrapped.Value.Known(), "a field does not define itself")
}

func TestComputedWritesUnbindEntries(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_notice(ctx) local seen = ctx end
local key = "on_notice"
npc[key] = false
return npc`)
	module := view.Module()
	assert.Equal(t, ModuleResolved, module.Status)
	assert.Equal(t, EntryUnknown, module.Entries[0].Status)
	assert.Nil(t, module.Entries[0].Function)
	assert.Len(t, module.Entries[0].Definitions, 1)
	assert.Equal(t, EntryUnknown, module.Entries[1].Status, "a computed write may have defined the entry")
	assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, "seen"))).Known())
}

func TestMultipleAssignmentStoresRightToLeft(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local other = {}
function npc.on_notice(ctx)
	local x
	x, x = ctx.player.bag, ctx.player
	local result = x
	local holder = npc
	holder, holder.field = other, ctx.player
end
return npc`)
	assert.Equal(t, "Bag", view.BindingValue(view.BindingOf(findName(t, view, "result"))).String(),
		"a name assigned twice keeps the value of its first position")
	_, onModule := view.Module().Table.Field("field")
	assert.True(t, onModule, "a target's receiver is evaluated before any store")

	view, _ = analyzeSource(t, exampleContext(t), `
local npc = {}
npc.on_notice, npc.on_notice = function() end, function() end
return npc`)
	entry := view.Module().Entries[0]
	require.Len(t, entry.Definitions, 2)
	assert.Less(t, entry.Definitions[0].Span().Start, entry.Definitions[1].Span().Start, "definitions stay in source order")
	field, _ := view.Module().Table.Field("on_notice")
	assert.Equal(t, entry.Definitions, field.Definitions)
}

func TestHelperCalledBeforeFieldDefinitionReadsNothingKnown(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local settings = {}
local function page() return settings.page end
local function indirect() return page() end
local function title() return settings.title end
local before = indirect()
settings.page = pages.thanks
settings.title = pages.thanks
local after = title()
local registered = {}
local function listed() return registered.page end
pcall(listed)
registered.page = pages.thanks
function npc.on_option_chosen(ctx, option)
	return title()
end
return npc`)
	value := func(name string) Value {
		return view.BindingValue(view.BindingOf(findName(t, view, name)))
	}
	assert.False(t, value("before").Known(), "the call runs while the field is still unset")
	assert.Equal(t, `symbol("pages").thanks`, value("after").String())
	results, _ := value("listed").Function().Results()
	require.Len(t, results, 1)
	assert.False(t, results[0].Known(), "an escaped function can run at any time")
}

func TestRecursiveHelpersTerminateAndConverge(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local even, odd
local function walk(bag, depth)
	if depth then return walk(bag, depth) end
	return bag
end
local function ping(bag) return pong(bag) end
function pong(bag) return ping(bag) end
function npc.on_notice(ctx)
	local result = walk(ctx.player.bag, 1)
	local looped = ping(ctx.player.bag)
end
return npc`)
	assert.True(t, view.Complete())
	assert.Empty(t, view.Limits())
	assert.Equal(t, "Bag", view.BindingValue(view.BindingOf(findName(t, view, "result"))).String())
	assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, "looped"))).Known())
}

func TestInferenceBudgetsSurfaceLimitsAndFailClosed(t *testing.T) {
	context := exampleContext(t)
	source := `
local npc = {}
local function third(bag) return bag end
local function second(bag) return third(bag) end
local function first(bag) return second(bag) end
function npc.on_notice(ctx)
	local direct = ctx.player
	local result = first(ctx.player.bag)
end
return npc`
	snapshot := mustParseSyntax(t, source)

	limited, err := Analyze(snapshot, context, SemanticOptions{MaxPasses: 2})
	require.NoError(t, err)
	assert.False(t, limited.Complete())
	assert.Equal(t, []LimitExceeded{{Limit: LimitInferencePasses, Maximum: 2}}, limited.Limits())
	assert.False(t, limited.BindingValue(limited.BindingOf(findName(t, limited, "result"))).Known())
	assert.False(t, limited.BindingValue(limited.BindingOf(findName(t, limited, "bag"))).Known(),
		"evidence that did not converge is discarded")
	assert.NotNil(t, limited.BindingOf(findName(t, limited, "direct")), "lexical bindings do not depend on the inference budget")

	stepped, err := Analyze(snapshot, context, SemanticOptions{MaxSteps: 10})
	require.NoError(t, err)
	assert.Equal(t, []LimitExceeded{{Limit: LimitInferenceSteps, Maximum: 10}}, stepped.Limits())
	for node := range snapshot.Root().Walk() {
		if node.Kind().IsExpression() {
			assert.False(t, stepped.ValueOf(node).Known())
		}
	}
	assert.Equal(t, ModuleUnknown, stepped.Module().Status)

	full, err := Analyze(snapshot, context, SemanticOptions{})
	require.NoError(t, err)
	assert.True(t, full.Complete())
	assert.Equal(t, "Bag", full.BindingValue(full.BindingOf(findName(t, full, "result"))).String())
	assert.Equal(t, SemanticOptions{
		MaxPasses: DefaultMaxInferencePasses, MaxSteps: DefaultMaxInferenceSteps, MaxEffectSteps: DefaultMaxEffectSteps,
	}, full.Options())
}

func TestDeepSyntaxSurfacesTheDepthLimit(t *testing.T) {
	context, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	source := "return " + strings.Repeat("(", 500) + "1" + strings.Repeat(")", 500)
	view, _ := analyzeSource(t, context, source)
	assert.False(t, view.Complete())
	assert.Equal(t, []LimitExceeded{{Limit: LimitSyntaxDepth, Maximum: DefaultMaxSyntaxDepth}}, view.Limits())
}

func mustDefaultProfile(t testing.TB) *ValidatedProfile {
	t.Helper()
	profile, err := ValidateProfile(DefaultProfile())
	require.NoError(t, err)
	return profile
}

func TestLongChainsAnalyzeWithoutDeepRecursion(t *testing.T) {
	context := exampleContext(t)
	var builder strings.Builder
	builder.WriteString("local npc = {}\nfunction npc.on_notice(ctx)\nlocal total = 1")
	for range 1500 {
		builder.WriteString(" + 1")
	}
	builder.WriteString("\nlocal chain = ctx")
	for range 1500 {
		builder.WriteString(".x")
	}
	builder.WriteString("\nend\nreturn npc")
	view, _ := analyzeSource(t, context, builder.String())
	assert.True(t, view.Complete())
	assert.Equal(t, "integer", view.BindingValue(view.BindingOf(findName(t, view, "total"))).String())
	assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, "chain"))).Known())
}

func TestIncompleteSourceKeepsScopesAndTypes(t *testing.T) {
	view, offset := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_option_chosen(ctx, option)
	local hunt = ctx.player:quest(quests.hunt)
	ctx.player.▮
`)
	missing := view.Syntax().NodeAt(offset)
	require.True(t, missing.Missing())
	access, ok := view.MemberOf(missing.Parent())
	require.True(t, ok)
	assert.Equal(t, "Player", access.Receiver.String())
	assert.Equal(t, MemberUnknown, access.Status, "an absent name is not a missing member")

	var members []string
	for _, member := range view.Members(access.Receiver) {
		members = append(members, member.Kind().String()+" "+member.Name())
	}
	assert.Equal(t, []string{"field bag", "method quest"}, members)

	var names []string
	for _, visible := range view.VisibleAt(offset) {
		names = append(names, visible.Binding.Name())
	}
	assert.Equal(t, []string{"hunt", "option", "ctx", "npc"}, names)

	module := view.Module()
	assert.Equal(t, ModuleProvisional, module.Status, "the only candidate table stands in for the absent return")
	assert.Equal(t, EntryBound, module.Entries[1].Status)
}

func TestProvisionalModuleAvoidsGuessingBetweenTables(t *testing.T) {
	context := exampleContext(t)

	view, _ := analyzeSource(t, context, "local npc = {}\nlocal other = {}\nfunction npc.")
	assert.Equal(t, ModuleProvisional, view.Module().Status, "the table a function is declared on is the candidate")
	assert.Equal(t, "npc", tableName(view, view.Module().Table))

	view, _ = analyzeSource(t, context, "local npc = {}\nlocal other = {}\n")
	assert.Equal(t, ModuleAmbiguous, view.Module().Status)
	assert.Nil(t, view.Module().Table)

	view, _ = analyzeSource(t, context, "local npc = {}\nlocal other = {}\nfunction npc.on_notice(ctx) end\nfunction other.helper() end\n")
	assert.Equal(t, ModuleProvisional, view.Module().Status, "a declared entry outranks an unrelated function")
	assert.Equal(t, "npc", tableName(view, view.Module().Table))

	view, _ = analyzeSource(t, context, "local a = {}\nlocal b = {}\nfunction a.on_notice(ctx) local x = ctx end\nfunction b.on_notice(ctx) end\n")
	assert.Equal(t, ModuleAmbiguous, view.Module().Status)
	assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, "x"))).Known())

	view, _ = analyzeSource(t, context, "local x = 1\n")
	assert.Equal(t, ModuleAbsent, view.Module().Status)

	view, _ = analyzeSource(t, context, "return 5")
	assert.Equal(t, ModuleNotTable, view.Module().Status)

	view, _ = analyzeSource(t, context, "return make()")
	assert.Equal(t, ModuleUnknown, view.Module().Status)
}

func tableName(view *SemanticView, table *Table) string {
	if table == nil {
		return "<nil>"
	}
	for _, binding := range view.Bindings() {
		if view.BindingValue(binding).Table() == table {
			return binding.Name()
		}
	}
	return "<anonymous>"
}

func TestAmbiguousEntryDefinitionsStayUnbound(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_notice(ctx) local first = ctx end
function npc.on_notice(ctx) local second = ctx end
if flag then
	npc.on_option_chosen = function(ctx) local third = ctx end
end
return npc`)
	module := view.Module()
	assert.Equal(t, EntryAmbiguous, module.Entries[0].Status)
	assert.Equal(t, EntryAmbiguous, module.Entries[1].Status)
	for _, name := range []string{"first", "second", "third"} {
		assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, name))).Known(), name)
	}
}

func TestSandboxResolutionFollowsTheNarrowedCatalog(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local floor = math.floor
local random = math.random
local routine = coroutine
local aliased = _G.math.random
local text = "x"
local repeated = text:rep(2)
local upper = ("y"):upper()
local version = _VERSION
local nothing = undefined_name
answer = 1
local later = answer
`)
	reference := func(text string) Reference {
		result, ok := view.ReferenceOf(expressionAt(t, view, text))
		require.True(t, ok)
		return result
	}
	assert.Equal(t, ReferenceBuiltin, reference("math").Kind)
	assert.Equal(t, ReferenceExcluded, reference("coroutine").Kind)
	assert.Equal(t, "coroutine", reference("coroutine").ExcludedBy)
	assert.Equal(t, ReferenceUnknown, reference("undefined_name").Kind)
	assert.Equal(t, ReferenceScriptGlobal, reference("answer").Kind)
	assert.Equal(t, ReferenceBuiltin, reference("_VERSION").Kind)

	floor, ok := view.MemberOf(expressionAt(t, view, "math.floor"))
	require.True(t, ok)
	assert.Equal(t, MemberResolved, floor.Status)
	assert.Equal(t, "math.floor", floor.Member.Path())
	assert.Equal(t, "builtin math.floor", floor.Value.String())

	random, ok := view.MemberOf(expressionAt(t, view, "math.random"))
	require.True(t, ok)
	assert.Equal(t, MemberExcluded, random.Status)
	assert.Equal(t, "math.random", random.ExcludedBy)
	assert.False(t, random.Value.Known())

	aliased, ok := view.MemberOf(expressionAt(t, view, "_G.math.random"))
	require.True(t, ok)
	assert.Equal(t, MemberExcluded, aliased.Status)

	repeated, ok := view.CallOf(expressionAt(t, view, "text:rep(2)"))
	require.True(t, ok)
	require.NotNil(t, repeated.Member)
	assert.Equal(t, "string.rep", repeated.Member.Path(), "string methods reach the string library")
	upper, ok := view.MemberOf(expressionAt(t, view, `("y"):upper()`))
	require.True(t, ok)
	assert.Equal(t, "string.upper", upper.Member.Path())

	var libraryMembers []string
	for _, member := range view.Members(view.ValueOf(expressionAt(t, view, "math"))) {
		libraryMembers = append(libraryMembers, member.Name())
	}
	assert.Contains(t, libraryMembers, "floor")
	assert.NotContains(t, libraryMembers, "random")
}

func TestGatedMembersResolveWithTheirAvailability(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "examples", "profile.json"))
	require.NoError(t, err)
	declared := EmptyDocumentContext()
	declared.Conditions = map[string]Scalar{"kind": StringScalar("npc"), "level": IntegerScalar(2)}
	declared.Symbols = map[string][]Symbol{"quests": {{Name: "hunt"}}}
	context, err := profile.ValidateContext(declared)
	require.NoError(t, err)
	view, _ := analyzeSource(t, context, `
local npc = {}
function npc.on_option_chosen(ctx, option)
	local hunt = ctx.player:quest(quests.hunt)
	hunt:advance()
end
return npc`)
	advance, ok := view.MemberOf(expressionAt(t, view, "hunt:advance()"))
	require.True(t, ok)
	assert.Equal(t, MemberResolved, advance.Status)
	assert.False(t, advance.Member.Available(), "advance needs level 3")
	assert.Equal(t, When{"level": MinPredicate(3)}, advance.Member.When())

	members := view.Members(advance.Receiver)
	require.Len(t, members, 1)
	assert.False(t, members[0].Available())
}

func TestSetMembersKeepDeclarationOrder(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), "local set = pages")
	var names []string
	for _, member := range view.Members(view.ValueOf(expressionAt(t, view, "pages"))) {
		names = append(names, member.Name())
	}
	assert.Equal(t, []string{"end_conversation", "thanks"}, names)
}

func TestBranchesMergeConservatively(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_option_chosen(ctx, option)
	local hunt
	local before = hunt
	if option == options.hand_over then
		hunt = ctx.player:quest(quests.hunt)
	else
		hunt = ctx.player:quest(quests.hunt)
	end
	local both = hunt
	local partial
	if option == options.hand_over then
		partial = ctx.player
	end
	local one = partial
	local early = ctx.player
	if option then
		early = option
		return pages.thanks
	end
	local survived = early
	local shared
	local function assign() shared = ctx.player end
	shared = ctx.player.bag
	local volatile = shared
end
return npc`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "nil", value("before"))
	assert.Equal(t, "Quest", value("both"))
	assert.Equal(t, "unknown", value("one"))
	assert.Equal(t, "Player", value("survived"), "a branch that returns does not reach the code after it")
	assert.Equal(t, "unknown", value("volatile"), "a local assigned by a closure is never known")
}

func TestLiteralsAndOperatorsInferPrimitiveTypes(t *testing.T) {
	context, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	view, _ := analyzeSource(t, context, `
local a = 1
local b = 1.5
local c = 0x10
local d = "text"
local e = true
local f = nil
local g = a + 2
local h = a / 2
local i = a .. d
local j = a < b
local k = not a
local l = #d
local m = a + b
local n = d + a
local o = -a
local p = a or 2
local q = a and d
for index = 1, 3 do local r = index end
for index = 1, 3, 0.5 do local s = index end
`)
	want := map[string]string{
		"a": "integer", "b": "number", "c": "integer", "d": "string", "e": "boolean", "f": "nil",
		"g": "integer", "h": "number", "i": "string", "j": "boolean", "k": "boolean", "l": "integer",
		"m": "number", "n": "unknown", "o": "integer", "p": "integer", "q": "unknown", "r": "integer", "s": "number",
	}
	for name, expected := range want {
		assert.Equal(t, expected, view.BindingValue(view.BindingOf(findName(t, view, name))).String(), name)
	}
}

func TestLocalTableFieldsResolveSingleDefinitions(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.helper(bag) return bag end
function npc.on_notice(ctx)
	local direct = npc.helper(ctx.player.bag)
	local method = npc:twice(ctx.player.bag)
end
function npc:twice(bag) return bag, self end
return npc`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "Bag", value("direct"))
	assert.Equal(t, "Bag", value("method"))
	table := view.Module().Table
	require.NotNil(t, table)
	assert.Equal(t, []string{"helper", "on_notice", "twice"}, table.FieldNames())
	field, ok := table.Field("helper")
	require.True(t, ok)
	require.Len(t, field.Definitions, 1)
	require.NotNil(t, field.Value.Function())
}

// describeView renders every ordered result of a view, so two analyses of
// the same input can be compared exactly.
func describeView(view *SemanticView) string {
	var builder strings.Builder
	for _, binding := range view.Bindings() {
		fmt.Fprintf(&builder, "binding %d %s %s from %d = %s\n", binding.Index(), binding.Name(), binding.Kind(), binding.VisibleFrom(), view.BindingValue(binding))
	}
	for node := range view.Syntax().Root().Walk() {
		if node.Kind().IsExpression() {
			fmt.Fprintf(&builder, "value %v %s = %s\n", node.Span(), node.Kind(), view.ValueOf(node))
		}
		if reference, ok := view.ReferenceOf(node); ok {
			fmt.Fprintf(&builder, "reference %v %s\n", node.Span(), reference.Kind)
		}
		if access, ok := view.MemberOf(node); ok {
			fmt.Fprintf(&builder, "member %v %s %s\n", node.Span(), access.Name, access.Status)
		}
		if call, ok := view.CallOf(node); ok {
			fmt.Fprintf(&builder, "call %v %s -> %v open=%v\n", node.Span(), call.Callee, call.Results, call.ResultsOpen)
		}
	}
	for _, function := range view.Functions() {
		results, open := function.Results()
		fmt.Fprintf(&builder, "function %d %s entries=%v results=%v open=%v\n", function.Index(), functionName(function), function.Entries(), results, open)
	}
	module := view.Module()
	fmt.Fprintf(&builder, "module %s\n", module.Status)
	for _, entry := range module.Entries {
		fmt.Fprintf(&builder, "entry %s %s\n", entry.Name, entry.Status)
	}
	fmt.Fprintf(&builder, "limits %v\n", view.Limits())
	return builder.String()
}

func TestAnalysisIsDeterministicAndIsolated(t *testing.T) {
	context := exampleContext(t)
	source := `
local npc = {}
local function give(bag, amount) bag:take(items.pelt, amount) end
function npc.on_option_chosen(ctx, option)
	local hunt = ctx.player:quest(quests.hunt)
	if option == options.hand_over then
		give(ctx.player.bag, ctx.params.pelts)
		hunt:advance()
		return pages.thanks
	end
	return pages.end_conversation
end
function npc.on_notice(ctx) give(ctx.player.bag, 1) end
return npc`
	snapshot := mustParseSyntax(t, source)
	first, err := Analyze(snapshot, context, SemanticOptions{})
	require.NoError(t, err)
	expected := describeView(first)
	for range 20 {
		again, err := Analyze(snapshot, context, SemanticOptions{})
		require.NoError(t, err)
		require.Equal(t, expected, describeView(again))
	}

	_, err = Analyze(snapshot, context, SemanticOptions{MaxSteps: -1})
	require.Error(t, err)
	assert.Equal(t, expected, describeView(first), "a rejected analysis leaves an earlier view unchanged")

	reparsed := mustParseSyntax(t, source)
	other, err := Analyze(reparsed, context, SemanticOptions{})
	require.NoError(t, err)
	assert.Equal(t, expected, describeView(other))
}

func TestViewAccessorsReturnCopies(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.on_option_chosen(ctx, option)
	ctx.player.bag:take(items.pelt, 1)
end
return npc`)
	call, ok := view.CallOf(expressionAt(t, view, "ctx.player.bag:take(items.pelt, 1)"))
	require.True(t, ok)
	require.NotNil(t, call.Signature)
	call.Signature.Params[0].Name = "changed"
	call.Member.Effects()[0] = "changed"
	signature, _ := call.Member.Signature()
	signature.Params[0].Type = NamedType("changed")

	again, _ := view.CallOf(expressionAt(t, view, "ctx.player.bag:take(items.pelt, 1)"))
	assert.Equal(t, "item", again.Signature.Params[0].Name)
	assert.Equal(t, []string{"mutates-player"}, again.Member.Effects())
	assert.Equal(t, SymbolType("items"), again.Signature.Params[0].Type)

	bindings := view.Bindings()
	bindings[0] = nil
	assert.NotNil(t, view.Bindings()[0])
}

func TestUndefinedTableFieldsDoNotVanishAtMerges(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
local function give(bag) return bag end
function npc.on_notice(ctx)
	local bag = ctx.player.bag
	if ctx then bag = npc.nothing end
	local merged = bag
	give(ctx.player.bag)
	give(npc.nothing)
end
return npc`)
	assert.False(t, view.BindingValue(view.BindingOf(findName(t, view, "merged"))).Known())
	give := view.BindingValue(view.BindingOf(findName(t, view, "give"))).Function()
	assert.False(t, view.BindingValue(give.Parameters()[0]).Known(), "an undefined field is not the absence of a caller")
}

func TestUnfinishedMethodCallKeepsTheModuleUsable(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), `
local npc = {}
function npc.helper(bag) return bag end
function npc.on_notice(ctx)
	local bag = npc.helper(ctx.player.bag)
	npc:
end
return npc`)
	assert.Equal(t, "Bag", view.BindingValue(view.BindingOf(findName(t, view, "bag"))).String())
	assert.False(t, view.Module().Table.Open())
}

func TestEntrySharedByTwoEntriesKeepsWhatTheyAgreeOn(t *testing.T) {
	view, offset := analyzeSource(t, exampleContext(t), `
local function both(ctx, option)
	local player = ctx.player
	local choice = option
	return ▮
end
return { on_option_chosen = both, on_notice = both }`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "Player", value("player"))
	assert.Equal(t, "unknown", value("choice"), "one entry passes an option and the other nothing")
	_, ok := view.ExpectedAt(offset)
	assert.False(t, ok, "the two entries disagree about results")
	function := view.FunctionAt(offset)
	assert.Equal(t, []string{"on_notice", "on_option_chosen"}, function.Entries())
}

func TestOptionalAndMissingEntryParameters(t *testing.T) {
	declared := Profile{
		SchemaVersion: ProfileSchemaVersion,
		Types:         map[string]TypeDefinition{"Player": {}},
		Chunk: &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
			"run": {Params: []Parameter{
				{Name: "player", Type: NamedType("Player")},
				{Name: "delta", Type: NamedType(TypeNumber), Optional: true},
			}},
			"spread": {Params: []Parameter{{Name: "values", Type: NamedType(TypeInteger), Variadic: true}}},
		}},
	}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	view, _ := analyzeSource(t, context, `
return {
	run = function(player, delta, extra) end,
	spread = function(first, second) end,
}`)
	value := func(name string) string {
		return view.BindingValue(view.BindingOf(findName(t, view, name))).String()
	}
	assert.Equal(t, "Player", value("player"))
	assert.Equal(t, "optional(number)", value("delta"))
	assert.Equal(t, "nil", value("extra"), "the host passes nothing past the declared parameters")
	assert.Equal(t, "unknown", value("first"))
	assert.Equal(t, "unknown", value("second"))
}

func TestScopeExtentsCoverBlankSpaceAndRepeatConditions(t *testing.T) {
	context, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	view, offset := analyzeSource(t, context, "local outer = 1\nrepeat\n\tlocal inner = 2\nuntil inner ▮== 3\nlocal after = 4\n")
	names := func(position int) []string {
		var result []string
		for _, visible := range view.VisibleAt(position) {
			result = append(result, visible.Binding.Name())
		}
		return result
	}
	assert.Equal(t, []string{"inner", "outer"}, names(offset), "the until condition sees the body's locals")
	assert.Equal(t, []string{"after", "outer"}, names(len(view.Syntax().Source())))
	assert.Nil(t, view.VisibleAt(-1))
	assert.Nil(t, view.ScopeAt(len(view.Syntax().Source())+1))

	view, offset = analyzeSource(t, context, "local function f(a)\n\tlocal b = a\n\t▮")
	assert.Equal(t, []string{"b", "a", "f"}, func() []string {
		var result []string
		for _, visible := range view.VisibleAt(offset) {
			result = append(result, visible.Binding.Name())
		}
		return result
	}(), "an unterminated body reaches the end of the source")
	scope := view.ScopeAt(offset)
	assert.Equal(t, Span{Start: 19, End: offset}, scope.Extent())
	assert.Equal(t, "f", scope.Function().Name())

	view, offset = analyzeSource(t, context, "local x = 1\nlocal y = ▮\nlocal z = 2")
	var visible []string
	for _, binding := range view.VisibleAt(offset) {
		visible = append(visible, binding.Binding.Name())
	}
	assert.Equal(t, []string{"x"}, visible, "a local is not in scope inside its own unfinished initializer")
}

func TestResultsOfExpandsCallsOnly(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "testdata", "profile", "valid", "extensions.json"))
	require.NoError(t, err)
	declared := profile.Profile()
	declared.Compile = ProfileCompile{}
	declared.Chunk = &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
		"run": {Params: []Parameter{{Name: "player", Type: NamedType("Player")}}},
	}}
	profile, err = ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	view, _ := analyzeSource(t, context, "return { run = function(player, ...)\n\tlocal a = player:locate()\n\tlocal b = ...\n\tlocal c = player.nickname\nend }")

	values, open := view.ResultsOf(expressionAt(t, view, "player:locate()"))
	assert.False(t, open)
	require.Len(t, values, 3)
	assert.Equal(t, "number", values[0].String())
	var vararg *Node
	for node := range view.Syntax().Root().Walk() {
		if node.Kind() == NodeVarargExpression {
			vararg = node
		}
	}
	values, open = view.ResultsOf(vararg)
	assert.True(t, open)
	assert.Empty(t, values)
	values, open = view.ResultsOf(expressionAt(t, view, "player.nickname"))
	assert.False(t, open)
	require.Len(t, values, 1)
	assert.Equal(t, "optional(string)", values[0].String())
}

func BenchmarkAnalyze(b *testing.B) {
	context := exampleContext(b)
	hook := "local function give%d(bag, amount)\n  bag:take(items.pelt, amount)\nend\n" +
		"function npc.hook%d(ctx, option)\n  local hunt = ctx.player:quest(quests.hunt)\n" +
		"  if option == options.hand_over then\n    give%d(ctx.player.bag, ctx.params.pelts)\n    hunt:advance()\n  end\n" +
		"  return pages.thanks\nend\n"
	var builder strings.Builder
	builder.WriteString("local npc = {}\n")
	for index := 0; builder.Len() < 15*1024; index++ {
		fmt.Fprintf(&builder, hook, index, index, index)
	}
	builder.WriteString("function npc.on_option_chosen(ctx, option)\n  return npc.hook0(ctx, option)\nend\nreturn npc\n")
	snapshot, err := ParseSyntax([]byte(builder.String()), SyntaxOptions{})
	require.NoError(b, err)
	b.SetBytes(int64(builder.Len()))
	b.ReportAllocs()
	for b.Loop() {
		view, err := Analyze(snapshot, context, SemanticOptions{})
		if err != nil || !view.Complete() {
			b.Fatal(err, view.Limits())
		}
	}
}

func FuzzAnalyze(f *testing.F) {
	context := exampleContext(f)
	for _, seed := range []string{
		"local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n\tctx.player.",
		"return { on_notice = function(ctx) ctx.player.bag:take(items.pelt, 1) end }",
		"local a = {} a.b = a a.b.c = function(...) return ... end return a",
		"local function f(x) return f(x), g(x) end function g(y) return f(y) end",
		"for i = 1, 2 do while x do repeat local y = y until y end end goto done ::done::",
		"if a == then elseif b then else end return",
		"function npc.",
		"global x <const> = 1 global function f() end",
	} {
		f.Add(seed, 0)
	}
	f.Fuzz(func(t *testing.T, source string, offset int) {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: 4096})
		if err != nil {
			return
		}
		view, err := Analyze(snapshot, context, SemanticOptions{})
		require.NoError(t, err)
		again, err := Analyze(snapshot, context, SemanticOptions{})
		require.NoError(t, err)
		require.Equal(t, describeView(view), describeView(again))
		if len(source) > 0 {
			offset = ((offset % (len(source) + 1)) + len(source) + 1) % (len(source) + 1)
		} else {
			offset = 0
		}
		view.VisibleAt(offset)
		view.ExpectedAt(offset)
		view.CallAt(offset)
		view.ScopeAt(offset)
		view.FunctionAt(offset)
	})
}
