package analysis

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hoverAt(t testing.TB, context *ValidatedContext, source string, options HoverOptions) *Hover {
	t.Helper()
	view, offset := analyzeSource(t, context, source)
	require.GreaterOrEqual(t, offset, 0, "source has no cursor marker")
	hover, err := view.Hover(offset, options)
	require.NoError(t, err)
	return hover
}

func TestHoverDescribesHostMembersInMarkdown(t *testing.T) {
	context := exampleContext(t)
	markdown := HoverOptions{ContentFormat: MarkupMarkdown}

	hover := hoverAt(t, context, optionHook("ctx.player.bag:ta▮ke(items.pelt, 1)"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, cursorRange(2, 15, 19), hover.Range)
	assert.Equal(t, MarkupContent{
		Kind: MarkupMarkdown,
		Value: "```lua\nbag:take(item, count)\nBag:take(item: symbol(\"items\"), count: integer) -> ()\n```\n\n" +
			"Remove items from the bag.",
	}, hover.Contents)

	plain := hoverAt(t, context, optionHook("ctx.player.bag:ta▮ke(items.pelt, 1)"), HoverOptions{})
	require.NotNil(t, plain)
	assert.Equal(t, MarkupContent{
		Kind:  MarkupPlainText,
		Value: "bag:take(item, count)\nBag:take(item: symbol(\"items\"), count: integer) -> ()\n\nRemove items from the bag.",
	}, plain.Contents)

	hover = hoverAt(t, context, optionHook("local hunt = ctx.player:▮quest(quests.hunt)"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, cursorRange(2, 24, 29), hover.Range)
	assert.Equal(t, "```lua\nPlayer:quest(q: symbol(\"quests\")) -> (Quest)\n```", hover.Contents.Value)

	hover = hoverAt(t, context, optionHook("local bag = ctx.pla▮yer.bag"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nContext.player: Player\n```", hover.Contents.Value)

	hover = hoverAt(t, context, optionHook("local set = it▮ems"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nitems: set(\"items\")\n```", hover.Contents.Value)
}

func TestHoverCarriesDocumentDetailAndAvailability(t *testing.T) {
	context := exampleContext(t)
	markdown := HoverOptions{ContentFormat: MarkupMarkdown}

	hover := hoverAt(t, context, optionHook("ctx.player.bag:take(items.pe▮lt, 1)"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, cursorRange(2, 26, 30), hover.Range)
	assert.Equal(t, "```lua\nitems.pelt: symbol(\"items\")\n```\n\nA quest item.\n\nWolf Pelt", hover.Contents.Value)

	hover = hoverAt(t, context, optionHook("local count = ctx.params.pel▮ts"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nParams.pelts: integer\n```\n\nRange 1…10", hover.Contents.Value)

	source := optionHook("local hunt = ctx.player:quest(quests.hunt)\nhunt:adv▮ance()")
	hover = hoverAt(t, context, source, markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nQuest:advance() -> ()\n```", hover.Contents.Value)

	levelTwo := contextWith(t, func(context *DocumentContext) {
		context.Conditions["level"] = IntegerScalar(2)
	})
	hover = hoverAt(t, levelTwo, source, markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nQuest:advance() -> ()\n```\n\n**Unavailable:** level is 2, requires at least 3", hover.Contents.Value)
	plain := hoverAt(t, levelTwo, source, HoverOptions{})
	require.NotNil(t, plain)
	assert.Equal(t, "Quest:advance() -> ()\n\nUnavailable: level is 2, requires at least 3", plain.Contents.Value)

	starred := contextWith(t, func(context *DocumentContext) {
		context.Symbols["items"] = []Symbol{{Name: "pelt", Detail: "*Wolf* [Pelt]"}}
	})
	hover = hoverAt(t, starred, optionHook("local item = items.pe▮lt"), markdown)
	require.NotNil(t, hover)
	assert.Equal(t, "```lua\nitems.pelt: symbol(\"items\")\n```\n\n\\*Wolf\\* \\[Pelt\\]", hover.Contents.Value,
		"plain document detail is escaped in Markdown")
	plain = hoverAt(t, starred, optionHook("local item = items.pe▮lt"), HoverOptions{})
	require.NotNil(t, plain)
	assert.Equal(t, "items.pelt: symbol(\"items\")\n\n*Wolf* [Pelt]", plain.Contents.Value)
}

func TestHoverDescribesBindingsFunctionsAndBuiltins(t *testing.T) {
	context := exampleContext(t)
	markdown := HoverOptions{ContentFormat: MarkupMarkdown}
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"local reference", optionHook("local bag = ctx.player.bag\nba▮g:take(items.pelt, 1)"), "```lua\nlocal bag: Bag\n```"},
		{"local declaration", optionHook("local ba▮g = ctx.player.bag"), "```lua\nlocal bag: Bag\n```"},
		{"parameter", optionHook("local bag = ct▮x.player.bag"), "```lua\nparameter ctx: Context\n```"},
		{"parameter declaration", "local npc = {}\nfunction npc.on_option_chosen(ctx, opt▮ion)\nend\nreturn npc", "```lua\nparameter option: symbol(\"options\")\n```"},
		{"unknown local", optionHook("local thing = ctx.unknown\nthi▮ng()"), "```lua\nlocal thing\n```"},
		{"reassigned local at the reference", optionHook("local value = 1\nvalue = \"text\"\nprint(val▮ue)"), "```lua\nlocal value: string\n```"},
		{"local function", optionHook("local function helper(a, b) end\nhel▮per(1, 2)"), "```lua\nlocal function helper(a, b)\n```"},
		{"detail through alias", optionHook("local count = ctx.params.pelts\nprint(cou▮nt)"), "```lua\nlocal count: integer\n```\n\nRange 1…10"},
		{"entry function", "local npc = {}\nfunction npc.on_opt▮ion_chosen(ctx, option)\nend\nreturn npc",
			"```lua\nfunction npc.on_option_chosen(ctx, option)\nentry on_option_chosen(ctx: Context, option: symbol(\"options\")) -> (symbol(\"pages\"))\n```"},
		{"plain function", "local util = {}\nfunction util.he▮lp(a, ...)\nend", "```lua\nfunction util.help(a, ...)\n```"},
		{"module table local", "local np▮c = {}\nreturn npc", "```lua\nlocal npc: table\n```"},
		{"library", optionHook("local m = ma▮th"), "```lua\nmath\n```\n\nSandboxed, deterministic Lua 5.5 math library."},
		{"library function", optionHook("local n = math.flo▮or(1.5)"),
			"```lua\n---@param x number\n---@return integer\nfunction math.floor(x)\n```\n\nReturns the largest integral value less than or equal to `x`."},
		{"string method", optionHook("local s = \"abc\"\nlocal u = s:upp▮er()"), "```lua\n---@param s string|number\n---@return string\nfunction string.upper(s)\n```\n\n" + stringUpperSummary(t)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			hover := hoverAt(t, context, testCase.source, markdown)
			require.NotNil(t, hover)
			assert.Equal(t, testCase.want, hover.Contents.Value)
		})
	}
}

func stringUpperSummary(t testing.TB) string {
	t.Helper()
	entry, ok := LiveCatalog().Lookup("string.upper")
	require.True(t, ok)
	require.NotEmpty(t, entry.Summary)
	return entry.Summary
}

func TestHoverIsNullWhenUnresolved(t *testing.T) {
	context := exampleContext(t)
	for _, source := range []string{
		optionHook("ctx.unkn▮own()"),
		optionHook("ctx.player.bag:gi▮ve()"),
		optionHook("local item = items.pel▮te"),
		optionHook("undefi▮ned()"),
		optionHook("local co = corou▮tine"),
		optionHook("local n = math.ran▮dom()"),
		optionHook("retu▮rn pages.thanks"),
		optionHook("return pages.thanks ▮"),
		optionHook("-- ct▮x"),
		optionHook("local text = \"ct▮x\""),
		optionHook("local count = 1▮2"),
		optionHook("local t = { na▮me = 1 }"),
		optionHook("local x = (▮1)"),
		"▮",
	} {
		view, offset := analyzeSource(t, context, source)
		hover, err := view.Hover(offset, HoverOptions{ContentFormat: MarkupMarkdown})
		require.NoError(t, err, source)
		assert.Nil(t, hover, source)
		encoded, err := json.Marshal(hover)
		require.NoError(t, err)
		assert.Equal(t, "null", string(encoded))
	}
}

func TestHoverTouchesTheIdentifierAtEitherEnd(t *testing.T) {
	context := exampleContext(t)
	markdown := HoverOptions{ContentFormat: MarkupMarkdown}
	start := hoverAt(t, context, optionHook("local bag = ▮ctx.player.bag"), markdown)
	require.NotNil(t, start)
	assert.Equal(t, cursorRange(2, 12, 15), start.Range)
	end := hoverAt(t, context, optionHook("local bag = ctx▮.player.bag"), markdown)
	require.NotNil(t, end)
	assert.Equal(t, start, end)
	next := hoverAt(t, context, optionHook("local bag = ctx.▮player.bag"), markdown)
	require.NotNil(t, next)
	assert.Equal(t, cursorRange(2, 16, 22), next.Range)
}

func TestHoverRangeCountsUTF16AndSurvivesSyntaxErrors(t *testing.T) {
	context := exampleContext(t)
	markdown := HoverOptions{ContentFormat: MarkupMarkdown}
	body := "local label = \"😀😀\"; ctx.player.bag:ta▮ke(items.pelt, 1)"
	clean := hoverAt(t, context, optionHook(body), markdown)
	require.NotNil(t, clean)
	assert.Equal(t, cursorRange(2, 37, 41), clean.Range)
	damaged := hoverAt(t, context, optionHook(body)+"\nlocal function broken(\nlocal x = = 3\nif then\n", markdown)
	assert.Equal(t, clean, damaged)

	encoded, err := json.Marshal(clean)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"contents": {"kind": "markdown", "value": "`+"```"+`lua\nbag:take(item, count)\nBag:take(item: symbol(\"items\"), count: integer) -> ()\n`+"```"+`\n\nRemove items from the bag."},
		"range": {"start": {"line": 2, "character": 37}, "end": {"line": 2, "character": 41}}
	}`, string(encoded))
}

func TestHoverRejectsInvalidInput(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), "local s = \"😀\"")
	_, err := view.Hover(99, HoverOptions{})
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = view.Hover(12, HoverOptions{})
	require.ErrorIs(t, err, ErrOffsetInsideRune)
	_, err = view.Hover(0, HoverOptions{ContentFormat: "html"})
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
}

func TestHoverFencesCodeThatContainsBackticks(t *testing.T) {
	profile := DefaultProfile()
	profile.Globals = map[string]Global{"shout": {
		Type:      FunctionType(Signature{Params: []Parameter{{Name: "text", Type: NamedType(TypeString)}}}),
		Signature: "shout(```text```)",
	}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	context, err := validated.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	hover := hoverAt(t, context, "sho▮ut(\"x\")", HoverOptions{ContentFormat: MarkupMarkdown})
	require.NotNil(t, hover)
	assert.Equal(t, "````lua\nshout(```text```)\nshout(text: string) -> ()\n````", hover.Contents.Value)
}
