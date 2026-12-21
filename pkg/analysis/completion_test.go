package analysis

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contextWith returns the example context after mutate changed a copy of
// its declarations.
func contextWith(t testing.TB, mutate func(context *DocumentContext)) *ValidatedContext {
	t.Helper()
	example := exampleContext(t)
	declared := example.Context()
	mutate(&declared)
	context, err := example.Profile().ValidateContext(declared)
	require.NoError(t, err)
	return context
}

func optionHook(body string) string {
	return "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n" + body + "\nend\nreturn npc"
}

func noticeHook(body string) string {
	return "local npc = {}\nfunction npc.on_notice(ctx)\n" + body + "\nend\nreturn npc"
}

func completeAt(t testing.TB, context *ValidatedContext, source string, options CompletionOptions) *CompletionList {
	t.Helper()
	view, offset := analyzeSource(t, context, source)
	require.GreaterOrEqual(t, offset, 0, "source has no cursor marker")
	list, err := view.Completion(offset, options)
	require.NoError(t, err)
	require.NotNil(t, list)
	return list
}

func completionLabels(list *CompletionList) []string {
	labels := make([]string, len(list.Items))
	for index, item := range list.Items {
		labels[index] = item.Label
	}
	return labels
}

func completionItem(t testing.TB, list *CompletionList, label string) CompletionItem {
	t.Helper()
	for _, item := range list.Items {
		if item.Label == label {
			return item
		}
	}
	t.Fatalf("no completion item %q among %v", label, completionLabels(list))
	return CompletionItem{}
}

func cursorRange(line, start, end int) Range {
	return Range{Start: Position{Line: line, Character: start}, End: Position{Line: line, Character: end}}
}

func TestCompletionOffersGatedMethodOnlyWhenAvailable(t *testing.T) {
	source := optionHook("local hunt = ctx.player:quest(quests.hunt)\nhunt:▮")
	list := completeAt(t, exampleContext(t), source, CompletionOptions{})
	require.Equal(t, []string{"advance"}, completionLabels(list))
	advance := list.Items[0]
	assert.Equal(t, CompletionKindMethod, advance.Kind)
	assert.Equal(t, cursorRange(3, 5, 5), advance.TextEdit.Range)
	assert.Equal(t, "advance", advance.TextEdit.NewText)
	assert.Equal(t, InsertTextPlain, advance.InsertTextFormat)
	assert.Equal(t, "Quest:advance() -> ()", advance.Detail)
	assert.Equal(t, &CompletionLabelDetails{Detail: "()"}, advance.LabelDetails)
	assert.False(t, list.IsIncomplete)

	alias := optionHook("local hunt = ctx.player:quest(quests.hunt)\nlocal same = hunt\nsame:adv▮")
	aliased := completeAt(t, exampleContext(t), alias, CompletionOptions{})
	require.Equal(t, []string{"advance"}, completionLabels(aliased))
	assert.Equal(t, cursorRange(4, 5, 8), aliased.Items[0].TextEdit.Range)

	levelTwo := contextWith(t, func(context *DocumentContext) {
		context.Conditions["level"] = IntegerScalar(2)
	})
	assert.Empty(t, completeAt(t, levelTwo, source, CompletionOptions{}).Items)
	assert.Empty(t, completeAt(t, levelTwo, alias, CompletionOptions{}).Items)

	view, _ := analyzeSource(t, levelTwo, optionHook("local hunt = ctx.player:quest(quests.hunt)\nhunt:advance()\nreturn pages.thanks"))
	var codes []DiagnosticCode
	for _, diagnostic := range view.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Equal(t, []DiagnosticCode{CodeUnavailable}, codes, "an existing call is unavailable at level 2")
}

func TestCompletionRanksExpectedSymbolsFirst(t *testing.T) {
	context := exampleContext(t)
	options := CompletionOptions{DocumentationFormat: MarkupMarkdown}

	list := completeAt(t, context, optionHook("local bag = ctx.player.bag\nbag:take(▮"), options)
	require.NotEmpty(t, list.Items)
	pelt := list.Items[0]
	assert.Equal(t, "items.pelt", pelt.Label)
	assert.Equal(t, CompletionKindEnumMember, pelt.Kind)
	assert.Equal(t, "Wolf Pelt", pelt.Detail)
	assert.Equal(t, &CompletionLabelDetails{Description: "Wolf Pelt"}, pelt.LabelDetails)
	assert.Equal(t, &MarkupContent{Kind: MarkupMarkdown, Value: "A quest item."}, pelt.Documentation)
	assert.Equal(t, TextEdit{Range: cursorRange(3, 9, 9), NewText: "items.pelt"}, pelt.TextEdit)
	assert.Equal(t, "00000", pelt.SortText)
	assert.Equal(t, "bag", list.Items[1].Label, "the nearest local follows the expected symbols")

	list = completeAt(t, context, optionHook("return ▮"), options)
	assert.Equal(t, []string{"pages.end_conversation", "pages.thanks"}, completionLabels(list)[:2])

	list = completeAt(t, context, optionHook("if option == ▮"), options)
	assert.Equal(t, "options.hand_over", list.Items[0].Label)

	list = completeAt(t, context, optionHook("local bag = ctx.player.bag\nbag:take(items.pelt, ▮"), options)
	assert.Equal(t, "bag", list.Items[0].Label, "an integer argument expects no symbol")
}

func TestCompletionRespectsColonVersusDot(t *testing.T) {
	context := exampleContext(t)
	source := "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\nctx.player.▮\nreturn npc"
	view, offset := analyzeSource(t, context, source)
	list, err := view.Completion(offset, CompletionOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"bag"}, completionLabels(list))
	bag := list.Items[0]
	assert.Equal(t, CompletionKindField, bag.Kind)
	assert.Equal(t, "Player.bag: Bag", bag.Detail)
	assert.Equal(t, &CompletionLabelDetails{Description: "Bag"}, bag.LabelDetails)
	compileErrors := view.Syntax().CompileDiagnostics()
	require.Len(t, compileErrors, 1, "the missing end is still a real compiler error")
	assert.Equal(t, CodeCompileError, compileErrors[0].Code)

	list = completeAt(t, context, optionHook("ctx.player:▮"), CompletionOptions{})
	require.Equal(t, []string{"quest"}, completionLabels(list))
	quest := list.Items[0]
	assert.Equal(t, CompletionKindMethod, quest.Kind)
	assert.Equal(t, `Player:quest(q: symbol("quests")) -> (Quest)`, quest.Detail)
	assert.Equal(t, &CompletionLabelDetails{Detail: "(q)", Description: "Quest"}, quest.LabelDetails)

	list = completeAt(t, context, optionHook("ctx.player.bag:▮"), CompletionOptions{})
	require.Equal(t, []string{"take"}, completionLabels(list))
	assert.Equal(t, "bag:take(item, count)", list.Items[0].Detail, "a declared display signature is the headline")
	assert.Equal(t, &MarkupContent{Kind: MarkupPlainText, Value: "Remove items from the bag."}, list.Items[0].Documentation)

	list = completeAt(t, context, optionHook("ctx.player.   ▮"), CompletionOptions{})
	assert.Equal(t, []string{"bag"}, completionLabels(list), "blank space after the dot keeps the receiver")

	list = completeAt(t, context, optionHook("ctx.params.▮"), CompletionOptions{})
	require.Equal(t, []string{"pelts"}, completionLabels(list))
	assert.Equal(t, "Range 1…10", list.Items[0].Detail)
	assert.Equal(t, &CompletionLabelDetails{Description: "Range 1…10"}, list.Items[0].LabelDetails)

	list = completeAt(t, context, optionHook("items.▮"), CompletionOptions{})
	assert.Equal(t, []string{"pelt"}, completionLabels(list))
	list = completeAt(t, context, optionHook("pages.▮"), CompletionOptions{})
	assert.Equal(t, []string{"end_conversation", "thanks"}, completionLabels(list), "constants precede document symbols")
	list = completeAt(t, context, optionHook("items:▮"), CompletionOptions{})
	assert.Empty(t, list.Items, "a symbol set has no methods")
}

func TestCompletionOffersStringMethodsByAccessStyle(t *testing.T) {
	context := exampleContext(t)
	colon := completionLabels(completeAt(t, context, "local s = \"abc\"\ns:▮", CompletionOptions{}))
	assert.Contains(t, colon, "upper")
	assert.Contains(t, colon, "format")
	assert.Empty(t, completeAt(t, context, "local s = \"abc\"\ns.▮", CompletionOptions{}).Items)

	library := completeAt(t, context, "string.▮", CompletionOptions{})
	assert.Contains(t, completionLabels(library), "upper")
	upper := completionItem(t, library, "upper")
	assert.Equal(t, CompletionKindFunction, upper.Kind)
	assert.Equal(t, "function string.upper(s)", upper.Detail)
	assert.Empty(t, completeAt(t, context, "string:▮", CompletionOptions{}).Items)
}

func TestCompletionHidesAliasesOfForbiddenFunctionGlobals(t *testing.T) {
	declared := exampleContext(t).Profile().Profile()
	declared.Globals["save"] = Global{Type: OptionalType(FunctionType(Signature{})), Effects: []string{"mutates-player"}}
	declared.Globals["store"] = Global{Type: FunctionType(Signature{}), Effects: []string{"mutates-player"}}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	context, err := profile.ValidateContext(exampleContext(t).Context())
	require.NoError(t, err)

	body := "local persist = save\nlocal keep = store\n▮"
	forbidden := completionLabels(completeAt(t, context, noticeHook(body), CompletionOptions{}))
	for _, hidden := range []string{"persist", "keep", "save", "store"} {
		assert.NotContains(t, forbidden, hidden)
	}
	permitted := completionLabels(completeAt(t, context, optionHook(body), CompletionOptions{}))
	for _, offered := range []string{"persist", "keep", "save", "store"} {
		assert.Contains(t, permitted, offered)
	}
}

func TestCompletionSkipsTableKeysThatAreNotIdentifiers(t *testing.T) {
	context := exampleContext(t)
	source := "local t = {[\"full name\"] = 1, [\"end\"] = 2, [\"global\"] = 3, size = 4}\nreturn t.▮"
	assert.Equal(t, []string{"global", "size"}, completionLabels(completeAt(t, context, source, CompletionOptions{})))
}

func TestCompletionHidesExcludedBuiltins(t *testing.T) {
	context := exampleContext(t)
	general := completionLabels(completeAt(t, context, optionHook("▮"), CompletionOptions{}))
	assert.NotContains(t, general, "coroutine")
	assert.Contains(t, general, "math")
	assert.Contains(t, general, "pairs")
	library := completionLabels(completeAt(t, context, optionHook("math.▮"), CompletionOptions{}))
	assert.NotContains(t, library, "random")
	assert.NotContains(t, library, "randomseed")
	assert.Contains(t, library, "floor")

	stock, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	assert.Contains(t, completionLabels(completeAt(t, stock, "▮", CompletionOptions{})), "coroutine")
	assert.Contains(t, completionLabels(completeAt(t, stock, "math.▮", CompletionOptions{})), "random")
}

func TestCompletionHidesForbiddenMembers(t *testing.T) {
	context := exampleContext(t)
	assert.Empty(t, completeAt(t, context, noticeHook("ctx.player.bag:▮"), CompletionOptions{}).Items)
	assert.Equal(t, []string{"take"}, completionLabels(completeAt(t, context, optionHook("ctx.player.bag:▮"), CompletionOptions{})))

	alias := "local take = ctx.player.bag.take\nlocal bag = ctx.player.bag\nta▮"
	forbidden := completionLabels(completeAt(t, context, noticeHook(alias), CompletionOptions{}))
	assert.NotContains(t, forbidden, "take", "an alias of a forbidden method is as forbidden")
	assert.Contains(t, forbidden, "bag")
	assert.Contains(t, completionLabels(completeAt(t, context, optionHook(alias), CompletionOptions{})), "take")

	helper := "local npc = {}\nlocal function drain(bag)\nbag:▮\nend\n"
	reached := helper + "function npc.on_notice(ctx)\ndrain(ctx.player.bag)\nend\nreturn npc"
	assert.Empty(t, completeAt(t, context, reached, CompletionOptions{}).Items)
	permitted := helper + "function npc.on_option_chosen(ctx, option)\ndrain(ctx.player.bag)\nend\nreturn npc"
	assert.Equal(t, []string{"take"}, completionLabels(completeAt(t, context, permitted, CompletionOptions{})))
}

func TestCompletionHidesGatedGlobalsAndSets(t *testing.T) {
	declared := exampleContext(t).Profile().Profile()
	declared.Globals["debug_log"] = Global{
		Type: FunctionType(Signature{Params: []Parameter{{Name: "text", Type: NamedType(TypeString)}}}),
		When: When{"level": MinPredicate(5)},
	}
	set := declared.SymbolSets["items"]
	set.When = When{"level": MinPredicate(3)}
	declared.SymbolSets["items"] = set
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	build := func(level int64) *ValidatedContext {
		context := exampleContext(t).Context()
		context.Conditions["level"] = IntegerScalar(level)
		validated, err := profile.ValidateContext(context)
		require.NoError(t, err)
		return validated
	}
	argument := optionHook("local bag = ctx.player.bag\nbag:take(▮")

	levelFive := completionLabels(completeAt(t, build(5), argument, CompletionOptions{}))
	assert.Contains(t, levelFive, "debug_log")
	assert.Equal(t, "items.pelt", levelFive[0])
	assert.Equal(t, []string{"pelt"}, completionLabels(completeAt(t, build(5), optionHook("items.▮"), CompletionOptions{})))

	levelThree := completionLabels(completeAt(t, build(3), argument, CompletionOptions{}))
	assert.NotContains(t, levelThree, "debug_log")
	assert.Equal(t, "items.pelt", levelThree[0])

	levelTwo := completionLabels(completeAt(t, build(2), argument, CompletionOptions{}))
	assert.NotContains(t, levelTwo, "items.pelt", "the symbols of a gated set are not expected")
	assert.Empty(t, completeAt(t, build(2), optionHook("items.▮"), CompletionOptions{}).Items)
}

func TestCompletionOffersOnlyMissingAvailableEntries(t *testing.T) {
	context := exampleContext(t)
	snippets := CompletionOptions{SnippetSupport: true}

	list := completeAt(t, context, "local npc = {}\nfunction npc.▮", snippets)
	require.Equal(t, []string{"on_notice", "on_option_chosen"}, completionLabels(list))
	notice := list.Items[0]
	assert.Equal(t, CompletionKindFunction, notice.Kind)
	assert.Equal(t, InsertTextSnippet, notice.InsertTextFormat)
	assert.Equal(t, TextEdit{Range: cursorRange(1, 13, 13), NewText: "on_notice(ctx)\n\t$0\nend"}, notice.TextEdit)
	assert.Equal(t, "on_notice(ctx: Context) -> ()", notice.Detail)
	assert.Equal(t, &CompletionLabelDetails{Detail: "(ctx)", Description: "entry"}, notice.LabelDetails)
	chosen := list.Items[1]
	assert.Equal(t, "on_option_chosen(ctx, option)\n\t$0\nend", chosen.TextEdit.NewText)
	assert.Equal(t, `on_option_chosen(ctx: Context, option: symbol("options")) -> (symbol("pages"))`, chosen.Detail)

	plain := completeAt(t, context, "local npc = {}\nfunction npc.▮", CompletionOptions{})
	assert.Equal(t, InsertTextPlain, plain.Items[0].InsertTextFormat)
	assert.Equal(t, "on_notice(ctx)\n\t\nend", plain.Items[0].TextEdit.NewText)

	defined := "local npc = {}\nfunction npc.on_notice(ctx)\nend\nfunction npc.▮\nreturn npc"
	assert.Equal(t, []string{"on_option_chosen"}, completionLabels(completeAt(t, context, defined, snippets)))

	assigned := "local npc = {}\nnpc.on_notice = function(ctx) end\nfunction npc.▮\nreturn npc"
	assert.Equal(t, []string{"on_option_chosen"}, completionLabels(completeAt(t, context, assigned, snippets)))

	item := contextWith(t, func(context *DocumentContext) {
		context.Conditions["kind"] = StringScalar("item")
	})
	assert.Equal(t, []string{"on_notice"}, completionLabels(completeAt(t, item, "local npc = {}\nfunction npc.▮", snippets)),
		"an entry whose gate fails is not offered")

	partial := completeAt(t, context, "local npc = {}\nfunction npc.on_no▮\nreturn npc", snippets)
	require.Equal(t, []string{"on_notice", "on_option_chosen"}, completionLabels(partial))
	assert.Equal(t, cursorRange(1, 13, 18), partial.Items[0].TextEdit.Range)

	renamed := completeAt(t, context, "local npc = {}\nfunction npc.on_no▮tice(ctx)\nend\nreturn npc", snippets)
	require.Equal(t, []string{"on_notice", "on_option_chosen"}, completionLabels(renamed),
		"the entry the statement itself defines is still offered")
	assert.Equal(t, TextEdit{Range: cursorRange(1, 13, 22), NewText: "on_notice"}, renamed.Items[0].TextEdit,
		"an existing parameter list is kept")
	assert.Equal(t, InsertTextPlain, renamed.Items[0].InsertTextFormat)

	spaced := completeAt(t, context, "local npc = {}\nfunction npc.on_no▮tice --[[ kept ]] (ctx)\nend\nreturn npc", CompletionOptions{})
	require.Equal(t, []string{"on_notice", "on_option_chosen"}, completionLabels(spaced))
	assert.Equal(t, "on_notice", spaced.Items[0].TextEdit.NewText, "blank space before the parameter list still keeps it")
	emptied := completeAt(t, context, "local npc = {}\nfunction npc.▮(ctx)\nend\nreturn npc", snippets)
	require.NotEmpty(t, emptied.Items)
	assert.Equal(t, "on_notice", emptied.Items[0].TextEdit.NewText)

	assert.Empty(t, completeAt(t, context, "local npc = {}\nfunction npc:▮", snippets).Items)

	dynamic := "local npc = {}\nnpc[select(1, \"on_notice\")] = print\nfunction npc.▮\nreturn npc"
	assert.Empty(t, completeAt(t, context, dynamic, snippets).Items,
		"a computed write may have defined any entry")

	other := "local npc = {}\nlocal util = {}\nfunction util.▮\nfunction npc.on_notice(ctx) end\nreturn npc"
	assert.Empty(t, completeAt(t, context, other, snippets).Items, "entries belong to the module table only")
}

func TestEntrySnippetHelpers(t *testing.T) {
	entry := Entry{Params: []Parameter{
		{Name: "ctx", Type: NamedType("Context")},
		{Name: "rest", Type: NamedType(TypeString), Variadic: true},
	}}
	assert.Equal(t, EntrySnippet{Text: "on_event(ctx, ...)\n\t$0\nend", Format: InsertTextSnippet}, EntryDefinitionSnippet("on_event", entry, true))
	assert.Equal(t, EntrySnippet{Text: "on_event(ctx, ...)\n\t\nend", Format: InsertTextPlain}, EntryDefinitionSnippet("on_event", entry, false))
	assert.Equal(t, EntrySnippet{Text: "function npc.on_event(ctx, ...)\n\t$0\nend", Format: InsertTextSnippet}, EntryFunctionSnippet("npc", "on_event", entry, true))
	assert.Equal(t, EntrySnippet{Text: "function npc.on_event(ctx, ...)\n\t\nend", Format: InsertTextPlain}, EntryFunctionSnippet("npc", "on_event", entry, false))
	assert.Equal(t, "function a\\$b.c\\}d()\n\t$0\nend", EntryFunctionSnippet("a$b", "c}d", Entry{}, true).Text,
		"snippet syntax in a name is escaped")
	assert.Equal(t, "function a$b.c}d()\n\t\nend", EntryFunctionSnippet("a$b", "c}d", Entry{}, false).Text)
}

func TestMissingEntriesListsAvailableUndefinedEntries(t *testing.T) {
	context := exampleContext(t)
	names := func(source string) []string {
		view, _ := analyzeSource(t, context, source)
		var missing []string
		for _, entry := range view.MissingEntries() {
			missing = append(missing, entry.Name)
		}
		return missing
	}
	assert.Equal(t, []string{"on_notice", "on_option_chosen"}, names("local npc = {}\nreturn npc"))
	assert.Equal(t, []string{"on_option_chosen"}, names("local npc = {}\nfunction npc.on_notice(ctx) end\nreturn npc"))
	assert.Empty(t, names("return 1"))
}

func TestCompletionReplacesTheWholeIdentifierInUTF16(t *testing.T) {
	context := exampleContext(t)
	list := completeAt(t, context, optionHook("local label = \"😀😀\"; return op▮tion"), CompletionOptions{})
	option := completionItem(t, list, "option")
	assert.Equal(t, cursorRange(2, 29, 35), option.TextEdit.Range, "each emoji is two UTF-16 units")

	list = completeAt(t, context, optionHook("local label = \"😀\"; ctx.player.b▮ag:take(items.pelt, 1)"), CompletionOptions{})
	require.Equal(t, []string{"bag"}, completionLabels(list))
	assert.Equal(t, cursorRange(2, 31, 34), list.Items[0].TextEdit.Range)

	list = completeAt(t, context, optionHook("return ▮option"), CompletionOptions{})
	assert.Equal(t, cursorRange(2, 7, 13), completionItem(t, list, "option").TextEdit.Range,
		"an identifier that starts at the cursor is replaced")

	list = completeAt(t, context, optionHook("ctx.player.▮\nlocal after = 1"), CompletionOptions{})
	assert.Equal(t, cursorRange(2, 11, 11), list.Items[0].TextEdit.Range, "a keyword after the cursor is not replaced")
}

func TestCompletionListsScopeGlobalsLibrariesAndKeywords(t *testing.T) {
	context := exampleContext(t)
	source := "local npc = {}\nlocal shared = 1\nfunction npc.on_option_chosen(ctx, option)\n" +
		"local bag = ctx.player.bag\nlocal function helper(a, b) end\nlocal late▮\nlocal after = 2\nend\nreturn npc"
	list := completeAt(t, context, strings.Replace(source, "local late▮", "▮", 1), CompletionOptions{})
	labels := completionLabels(list)
	require.GreaterOrEqual(t, len(labels), 6)
	assert.Equal(t, []string{"helper", "bag", "option", "ctx", "shared", "npc"}, labels[:6], "nearest binding first")
	assert.NotContains(t, labels, "after")

	position := make(map[string]int)
	for index, item := range list.Items {
		_, duplicate := position[item.Label]
		require.False(t, duplicate, "duplicate label %q", item.Label)
		position[item.Label] = index
		if index > 0 {
			assert.Less(t, list.Items[index-1].SortText, item.SortText)
		}
	}
	for _, label := range []string{"items", "pages", "math", "string", "pairs", "tostring", "_G", "and", "function", "local", "return", "while"} {
		assert.Contains(t, position, label)
	}
	assert.NotContains(t, position, "global", "global is a keyword only when the profile reserves it")
	assert.Less(t, position["npc"], position["items"], "locals precede host globals")
	assert.Less(t, position["quests"], position["_G"], "host globals precede builtins")
	assert.Less(t, position["xpcall"], position["and"], "builtins precede keywords")
	assert.Less(t, position["math"], position["pairs"], "builtins are ordered by name")

	helper := completionItem(t, list, "helper")
	assert.Equal(t, CompletionKindFunction, helper.Kind)
	assert.Equal(t, "local function helper(a, b)", helper.Detail)
	assert.Equal(t, &CompletionLabelDetails{Detail: "(a, b)"}, helper.LabelDetails)
	bag := completionItem(t, list, "bag")
	assert.Equal(t, CompletionKindVariable, bag.Kind)
	assert.Equal(t, "local bag: Bag", bag.Detail)
	assert.Equal(t, &CompletionLabelDetails{Description: "Bag"}, bag.LabelDetails)
	assert.Equal(t, "parameter ctx: Context", completionItem(t, list, "ctx").Detail)
	assert.Equal(t, "local shared: integer", completionItem(t, list, "shared").Detail)
	items := completionItem(t, list, "items")
	assert.Equal(t, CompletionKindEnum, items.Kind)
	assert.Equal(t, `items: set("items")`, items.Detail)
	assert.Equal(t, CompletionKindModule, completionItem(t, list, "math").Kind)
	assert.Equal(t, CompletionKindFunction, completionItem(t, list, "pairs").Kind)
	assert.Equal(t, CompletionKindConstant, completionItem(t, list, "_VERSION").Kind)
	keyword := completionItem(t, list, "while")
	assert.Equal(t, CompletionKindKeyword, keyword.Kind)
	assert.Nil(t, keyword.LabelDetails)
	assert.Nil(t, keyword.Documentation)
	assert.Empty(t, keyword.Detail)
}

func TestCompletionKeywordsMatchTheScanner(t *testing.T) {
	for _, reserved := range []bool{false, true} {
		for _, keyword := range completionKeywords(reserved) {
			snapshot, err := ParseSyntax([]byte(keyword), SyntaxOptions{ReservedGlobal: reserved})
			require.NoError(t, err)
			require.Equal(t, 1, snapshot.TokenCount(), keyword)
			assert.Equal(t, TokenKeyword, snapshot.Token(0).Kind, keyword)
		}
	}
	assert.NotContains(t, completionKeywords(false), "global")
	assert.Contains(t, completionKeywords(true), "global")
	snapshot, err := ParseSyntax([]byte("global"), SyntaxOptions{})
	require.NoError(t, err)
	assert.Equal(t, TokenIdentifier, snapshot.Token(0).Kind)
}

func TestCompletionHidesShadowedGlobals(t *testing.T) {
	context := exampleContext(t)
	list := completeAt(t, context, optionHook("local items = 1\nlocal math = 2\nlocal bag = ctx.player.bag\nbag:take(▮"), CompletionOptions{})
	labels := completionLabels(list)
	assert.NotContains(t, labels, "items.pelt", "a local hides the global that names the set")
	count := 0
	for _, label := range labels {
		if label == "items" || label == "math" {
			count++
		}
	}
	assert.Equal(t, 2, count)
	assert.Equal(t, "local items: integer", completionItem(t, list, "items").Detail)
}

func TestCompletionIsEmptyWhereNoNameIsExpected(t *testing.T) {
	context := exampleContext(t)
	for _, source := range []string{
		optionHook("-- a comment ▮"),
		optionHook("local text = \"abc▮\""),
		optionHook("local text = \"abc▮"),
		optionHook("local count = 12▮"),
		optionHook("local count = 1.▮"),
		optionHook("local ▮"),
		optionHook("local na▮"),
		optionHook("local first, ▮"),
		optionHook("local function ▮"),
		optionHook("for ▮"),
		optionHook("for key, ▮"),
		optionHook("for ind▮ = 1, 2 do end"),
		optionHook("local f = function(▮"),
		optionHook("local f = function(first, ▮"),
		optionHook("local f = function(fir▮st) end"),
		optionHook("goto ▮"),
		optionHook("local t = { na▮me = 1 }"),
		optionHook("ctx.unknown.▮"),
		optionHook("ctx.player.bag.▮"),
		"function ▮",
	} {
		assert.Empty(t, completeAt(t, context, source, CompletionOptions{}).Items, source)
	}
	for _, source := range []string{
		optionHook("local first, second = 1, ▮"),
		optionHook("for key, value in ▮"),
		optionHook("local t = { ▮ }"),
		optionHook("local text = \"abc\" .. ▮"),
		optionHook("local f = function(first) ▮ end"),
	} {
		assert.Contains(t, completionLabels(completeAt(t, context, source, CompletionOptions{})), "ctx", source)
	}
}

func TestCompletionOrderSurvivesSyntaxErrorsElsewhere(t *testing.T) {
	context := exampleContext(t)
	broken := "\nlocal function broken(\nlocal x = = 3\nif then\n"
	for _, body := range []string{
		"local bag = ctx.player.bag\nbag:take(▮)",
		"return ▮",
		"local hunt = ctx.player:quest(quests.hunt)\nhunt:▮",
		"ctx.player.▮",
	} {
		clean := completeAt(t, context, optionHook(body), CompletionOptions{})
		damaged := completeAt(t, context, optionHook(body)+broken, CompletionOptions{})
		require.NotEmpty(t, clean.Items, body)
		assert.Equal(t, clean, damaged, body)
	}
}

func TestCompletionIsDeterministicAndIsolated(t *testing.T) {
	context := exampleContext(t)
	source := optionHook("local bag = ctx.player.bag\nbag:take(▮")
	options := CompletionOptions{SnippetSupport: true, DocumentationFormat: MarkupMarkdown}
	first, err := json.Marshal(completeAt(t, context, source, options))
	require.NoError(t, err)

	emptied := contextWith(t, func(context *DocumentContext) {
		context.Symbols["items"] = nil
	})
	other := completeAt(t, emptied, source, options)
	assert.NotContains(t, completionLabels(other), "items.pelt")

	view, offset := analyzeSource(t, context, source)
	_, err = view.Completion(len(view.Syntax().Source())+1, options)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)

	again, err := view.Completion(offset, options)
	require.NoError(t, err)
	second, err := json.Marshal(again)
	require.NoError(t, err)
	assert.JSONEq(t, string(first), string(second))
	assert.Equal(t, string(first), string(second))
}

func TestCompletionRejectsInvalidInput(t *testing.T) {
	context := exampleContext(t)
	view, _ := analyzeSource(t, context, "local s = \"😀\"")
	_, err := view.Completion(-1, CompletionOptions{})
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = view.Completion(12, CompletionOptions{})
	require.ErrorIs(t, err, ErrOffsetInsideRune)
	_, err = view.Completion(0, CompletionOptions{DocumentationFormat: "html"})
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
	_, err = view.Completion(0, CompletionOptions{MaxItems: -1})
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
}

func TestCompletionSurfacesTruncation(t *testing.T) {
	context := contextWith(t, func(context *DocumentContext) {
		context.Symbols["items"] = []Symbol{{Name: "pelt"}, {Name: "plank"}, {Name: "rope"}, {Name: "sword"}}
	})
	full := completeAt(t, context, optionHook("items.▮"), CompletionOptions{})
	assert.False(t, full.IsIncomplete)
	assert.Len(t, full.Items, 4)

	truncated := completeAt(t, context, optionHook("items.▮"), CompletionOptions{MaxItems: 2})
	assert.True(t, truncated.IsIncomplete)
	assert.Equal(t, []string{"pelt", "plank"}, completionLabels(truncated))

	narrowed := completeAt(t, context, optionHook("items.S▮"), CompletionOptions{MaxItems: 2})
	assert.Equal(t, []string{"sword"}, completionLabels(narrowed), "over the limit, the typed text narrows the candidates first")
	assert.True(t, narrowed.IsIncomplete, "the client must ask again when the typed text changes")

	fits := completeAt(t, context, optionHook("items.s▮"), CompletionOptions{MaxItems: 4})
	assert.Len(t, fits.Items, 4, "a list within the limit is left for the client to filter")
	assert.False(t, fits.IsIncomplete)

	view, offset := analyzeSource(t, context, optionHook("items.▮"))
	limited, err := Analyze(view.Syntax(), context, SemanticOptions{MaxSteps: 1})
	require.NoError(t, err)
	require.False(t, limited.Complete())
	list, err := limited.Completion(offset, CompletionOptions{})
	require.NoError(t, err)
	assert.True(t, list.IsIncomplete, "an exhausted analysis budget may have hidden items")
}

func TestCompletionEncodesAsProtocolJSON(t *testing.T) {
	context := exampleContext(t)
	list := completeAt(t, context, optionHook("local bag = ctx.player.bag\nbag:take(▮"), CompletionOptions{DocumentationFormat: MarkupMarkdown, MaxItems: 1})
	encoded, err := json.Marshal(list)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"isIncomplete": true,
		"items": [{
			"label": "items.pelt",
			"labelDetails": {"description": "Wolf Pelt"},
			"kind": 20,
			"detail": "Wolf Pelt",
			"documentation": {"kind": "markdown", "value": "A quest item."},
			"sortText": "00000",
			"insertTextFormat": 1,
			"textEdit": {"range": {"start": {"line": 3, "character": 9}, "end": {"line": 3, "character": 9}}, "newText": "items.pelt"}
		}]
	}`, string(encoded))

	empty, err := json.Marshal(completeAt(t, context, "-- ▮", CompletionOptions{}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"isIncomplete": false, "items": []}`, string(empty))
}

// BenchmarkCursorQueries measures each interactive query on a document of
// about 16 KiB whose view is already built.
func BenchmarkCursorQueries(b *testing.B) {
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
	builder.WriteString("function npc.on_option_chosen(ctx, option)\n  local bag = ctx.player.bag\n  bag:take(")
	offset := builder.Len()
	builder.WriteString("items.pelt, 1)\n  return pages.thanks\nend\nreturn npc\n")
	snapshot, err := ParseSyntax([]byte(builder.String()), SyntaxOptions{})
	require.NoError(b, err)
	view, err := Analyze(snapshot, context, SemanticOptions{})
	require.NoError(b, err)
	b.Run("completion", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			list, err := view.Completion(offset, CompletionOptions{SnippetSupport: true, DocumentationFormat: MarkupMarkdown})
			if err != nil || list.Items[0].Label != "items.pelt" {
				b.Fatal(err)
			}
		}
	})
	b.Run("hover", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			hover, err := view.Hover(offset-2, HoverOptions{ContentFormat: MarkupMarkdown})
			if err != nil || hover == nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("signature help", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			help, err := view.SignatureHelp(offset, SignatureHelpOptions{LabelOffsetSupport: true})
			if err != nil || help == nil {
				b.Fatal(err)
			}
		}
	})
}

func FuzzCompletionHoverAndSignatureHelp(f *testing.F) {
	f.Add("local npc = {}\nfunction npc.on_option_chosen(ctx, option)\nctx.player.bag:take(items.pelt, 1)\nend\nreturn npc", 70)
	f.Add("local npc = {}\nfunction npc.", 28)
	f.Add("local s = \"😀\" s:rep(", 20)
	context := exampleContext(f)
	f.Fuzz(func(t *testing.T, source string, offset int) {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{})
		if err != nil {
			return
		}
		view, err := Analyze(snapshot, context, SemanticOptions{})
		if err != nil {
			return
		}
		if len(source) > 0 {
			offset %= len(source) + 1
		}
		options := CompletionOptions{SnippetSupport: true, DocumentationFormat: MarkupMarkdown}
		list, err := view.Completion(offset, options)
		if err != nil {
			require.Error(t, snapshot.SourceMap().CheckOffset(offset))
			return
		}
		again, err := view.Completion(offset, options)
		require.NoError(t, err)
		require.Equal(t, list, again)
		for _, item := range list.Items {
			_, err := snapshot.SourceMap().RangeToSpan(item.TextEdit.Range)
			require.NoError(t, err)
		}
		hover, err := view.Hover(offset, HoverOptions{ContentFormat: MarkupMarkdown})
		require.NoError(t, err)
		if hover != nil {
			_, err := snapshot.SourceMap().RangeToSpan(hover.Range)
			require.NoError(t, err)
		}
		_, err = view.SignatureHelp(offset, SignatureHelpOptions{LabelOffsetSupport: true})
		require.NoError(t, err)
	})
}

func TestCompletionRangeIsTheRangeEveryItemReplaces(t *testing.T) {
	context := exampleContext(t)
	for _, source := range []string{
		optionHook("ctx.pla▮yer"),
		optionHook("ctx.player.▮"),
		optionHook("local note = \"𝄞\" ctx.▮player"),
	} {
		view, offset := analyzeSource(t, context, source)
		list, err := view.Completion(offset, CompletionOptions{})
		require.NoError(t, err)
		require.NotEmpty(t, list.Items)
		replaced, err := view.CompletionRange(offset)
		require.NoError(t, err)
		assert.Equal(t, list.Items[0].TextEdit.Range, replaced)
	}

	view, offset := analyzeSource(t, context, optionHook("local note = \"wo▮lf\""))
	replaced, err := view.CompletionRange(offset)
	require.NoError(t, err)
	assert.Equal(t, replaced.Start, replaced.End, "nothing is replaced inside a string")
	position, err := view.Syntax().SourceMap().OffsetToPosition(offset)
	require.NoError(t, err)
	assert.Equal(t, position, replaced.Start)

	_, err = view.CompletionRange(len(view.Syntax().Source()) + 1)
	assert.Error(t, err)
}
