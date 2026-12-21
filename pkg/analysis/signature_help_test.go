package analysis

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signatureAt(t testing.TB, context *ValidatedContext, source string, options SignatureHelpOptions) *SignatureHelp {
	t.Helper()
	view, offset := analyzeSource(t, context, source)
	require.GreaterOrEqual(t, offset, 0, "source has no cursor marker")
	help, err := view.SignatureHelp(offset, options)
	require.NoError(t, err)
	return help
}

func bagHook(body string) string {
	return optionHook("local bag = ctx.player.bag\n" + body)
}

func parameterTexts(information SignatureInformation) []string {
	texts := make([]string, len(information.Parameters))
	for index, parameter := range information.Parameters {
		texts[index] = parameter.Label.Text
	}
	return texts
}

func TestSignatureHelpSelectsTheInnermostCallAndActiveParameter(t *testing.T) {
	context := exampleContext(t)
	cases := []struct {
		source string
		label  string
		active int
	}{
		{bagHook("bag:take(▮"), "bag:take(item, count)", 0},
		{bagHook("bag:take(▮)"), "bag:take(item, count)", 0},
		{bagHook("bag:take(items.pelt,▮"), "bag:take(item, count)", 1},
		{bagHook("bag:take(items.pelt, 1▮)"), "bag:take(item, count)", 1},
		{bagHook("bag:take(ctx.player:quest(▮), 1)"), `Player:quest(q: symbol("quests")) -> (Quest)`, 0},
		{bagHook("bag:take(ctx.player:quest(quests.hunt)▮, 1)"), "bag:take(item, count)", 0},
		{bagHook("bag:take(\"a,b\", ▮)"), "bag:take(item, count)", 1},
		{bagHook("bag:take(\"a,b▮\", 1)"), "bag:take(item, count)", 0},
		{bagHook("bag:take(1, --[[ a, b ]] ▮)"), "bag:take(item, count)", 1},
		{bagHook("bag:take({1, 2}, (3), ▮)"), "bag:take(item, count)", 2},
	}
	for _, testCase := range cases {
		help := signatureAt(t, context, testCase.source, SignatureHelpOptions{})
		require.NotNil(t, help, testCase.source)
		require.Len(t, help.Signatures, 1, testCase.source)
		assert.Equal(t, 0, help.ActiveSignature, testCase.source)
		assert.Equal(t, testCase.label, help.Signatures[0].Label, testCase.source)
		assert.Equal(t, testCase.active, help.ActiveParameter, testCase.source)
	}
}

func TestSignatureHelpLabelsParameters(t *testing.T) {
	context := exampleContext(t)
	help := signatureAt(t, context, bagHook("bag:take(items.pelt, ▮"), SignatureHelpOptions{DocumentationFormat: MarkupMarkdown})
	require.NotNil(t, help)
	take := help.Signatures[0]
	assert.Equal(t, []string{"item", "count"}, parameterTexts(take))
	assert.Equal(t, &MarkupContent{Kind: MarkupMarkdown, Value: "Remove items from the bag."}, take.Documentation)

	offsets := signatureAt(t, context, bagHook("bag:take(items.pelt, ▮"), SignatureHelpOptions{LabelOffsetSupport: true})
	require.NotNil(t, offsets)
	encoded, err := json.Marshal(offsets)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"signatures": [{
			"label": "bag:take(item, count)",
			"documentation": {"kind": "plaintext", "value": "Remove items from the bag."},
			"parameters": [{"label": [9, 13]}, {"label": [15, 20]}]
		}],
		"activeSignature": 0,
		"activeParameter": 1
	}`, string(encoded))

	encoded, err = json.Marshal(help)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"signatures": [{
			"label": "bag:take(item, count)",
			"documentation": {"kind": "markdown", "value": "Remove items from the bag."},
			"parameters": [{"label": "item"}, {"label": "count"}]
		}],
		"activeSignature": 0,
		"activeParameter": 1
	}`, string(encoded))

	quest := signatureAt(t, context, optionHook("ctx.player:quest(▮"), SignatureHelpOptions{LabelOffsetSupport: true})
	require.NotNil(t, quest)
	assert.Equal(t, `Player:quest(q: symbol("quests")) -> (Quest)`, quest.Signatures[0].Label)
	assert.Equal(t, []string{`q: symbol("quests")`}, parameterTexts(quest.Signatures[0]))
	assert.Equal(t, ParameterLabel{Text: `q: symbol("quests")`, Start: 13, End: 32, Offsets: true}, quest.Signatures[0].Parameters[0].Label)
	assert.Nil(t, quest.Signatures[0].Documentation)

	advance := signatureAt(t, context, optionHook("local hunt = ctx.player:quest(quests.hunt)\nhunt:advance(▮)"), SignatureHelpOptions{})
	require.NotNil(t, advance)
	assert.Equal(t, "Quest:advance() -> ()", advance.Signatures[0].Label)
	assert.Empty(t, advance.Signatures[0].Parameters)
	encoded, err = json.Marshal(advance)
	require.NoError(t, err)
	assert.JSONEq(t, `{"signatures": [{"label": "Quest:advance() -> ()", "parameters": []}], "activeSignature": 0, "activeParameter": 0}`, string(encoded))
}

func TestSignatureHelpHandlesImplicitSelf(t *testing.T) {
	context := exampleContext(t)

	dotted := signatureAt(t, context, bagHook("bag.take(▮"), SignatureHelpOptions{})
	require.NotNil(t, dotted)
	assert.Equal(t, `Bag.take(self: Bag, item: symbol("items"), count: integer) -> ()`, dotted.Signatures[0].Label)
	assert.Equal(t, []string{"self: Bag", `item: symbol("items")`, "count: integer"}, parameterTexts(dotted.Signatures[0]))
	assert.Equal(t, 0, dotted.ActiveParameter)

	alias := signatureAt(t, context, bagHook("local take = bag.take\ntake(bag, ▮"), SignatureHelpOptions{})
	require.NotNil(t, alias)
	assert.Equal(t, 1, alias.ActiveParameter, "after self comes the first declared parameter")
	assert.Equal(t, `item: symbol("items")`, parameterTexts(alias.Signatures[0])[alias.ActiveParameter])

	colon := signatureAt(t, context, bagHook("bag:take(items.pelt, ▮"), SignatureHelpOptions{})
	require.NotNil(t, colon)
	assert.Equal(t, "count", parameterTexts(colon.Signatures[0])[colon.ActiveParameter], "a colon call counts no self")

	past := signatureAt(t, context, bagHook("bag:take(items.pelt, 1, ▮"), SignatureHelpOptions{})
	require.NotNil(t, past)
	assert.Equal(t, 2, past.ActiveParameter, "an undeclared argument selects no parameter")
}

func TestSignatureHelpForVariadicBuiltinAndDocumentFunctions(t *testing.T) {
	profile := DefaultProfile()
	profile.Globals = map[string]Global{"log": {
		Type: FunctionType(Signature{Params: []Parameter{
			{Name: "format", Type: NamedType(TypeString)},
			{Name: "level", Type: NamedType(TypeInteger), Optional: true},
			{Name: "values", Type: NamedType(TypeString), Variadic: true},
		}, Returns: []Type{NamedType(TypeBoolean)}}),
		Summary:       "Write a line.",
		Documentation: "Uses **host** logging.",
		Signature:     "log(fmt, ...)",
	}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	context, err := validated.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)

	help := signatureAt(t, context, "log(\"a\", 1, \"b\", ▮", SignatureHelpOptions{DocumentationFormat: MarkupMarkdown})
	require.NotNil(t, help)
	assert.Equal(t, "log(format: string, level?: integer, values...: string) -> (boolean)", help.Signatures[0].Label,
		"a display signature that does not name every parameter is not used")
	assert.Equal(t, []string{"format: string", "level?: integer", "values...: string"}, parameterTexts(help.Signatures[0]))
	assert.Equal(t, 2, help.ActiveParameter, "further arguments stay on the variadic parameter")
	assert.Equal(t, &MarkupContent{Kind: MarkupMarkdown, Value: "Write a line.\n\nUses **host** logging."}, help.Signatures[0].Documentation)

	builtin := signatureAt(t, context, "string.rep(\"a\", ▮", SignatureHelpOptions{LabelOffsetSupport: true})
	require.NotNil(t, builtin)
	assert.Equal(t, "string.rep(s, n, sep)", builtin.Signatures[0].Label)
	assert.Equal(t, []string{"s", "n", "sep"}, parameterTexts(builtin.Signatures[0]))
	assert.Equal(t, ParameterLabel{Text: "n", Start: 14, End: 15, Offsets: true}, builtin.Signatures[0].Parameters[1].Label)
	assert.Equal(t, 1, builtin.ActiveParameter)
	require.NotNil(t, builtin.Signatures[0].Documentation)

	method := signatureAt(t, context, "local s = \"a\"\ns:rep(▮", SignatureHelpOptions{})
	require.NotNil(t, method)
	assert.Equal(t, "string.rep(s, n, sep)", method.Signatures[0].Label)
	assert.Equal(t, 1, method.ActiveParameter, "the receiver of a colon call is the first parameter")

	format := signatureAt(t, context, "string.format(\"%d %d\", 1, ▮", SignatureHelpOptions{})
	require.NotNil(t, format)
	assert.Equal(t, []string{"s", "..."}, parameterTexts(format.Signatures[0]))
	assert.Equal(t, 1, format.ActiveParameter)

	named := signatureAt(t, context, "local function helper(first, ...rest) end\nhelper(1, 2, ▮", SignatureHelpOptions{})
	require.NotNil(t, named)
	assert.Equal(t, "helper(first, ...rest)", named.Signatures[0].Label)
	assert.Equal(t, []string{"first", "...rest"}, parameterTexts(named.Signatures[0]))
	assert.Equal(t, 1, named.ActiveParameter)

	local := signatureAt(t, context, "local function helper(first, second, ...) end\nhelper(1, ▮", SignatureHelpOptions{})
	require.NotNil(t, local)
	assert.Equal(t, "helper(first, second, ...)", local.Signatures[0].Label)
	assert.Equal(t, []string{"first", "second", "..."}, parameterTexts(local.Signatures[0]))
	assert.Equal(t, 1, local.ActiveParameter)

	colon := "local t = {}\nfunction t:scale(factor) end\n"
	declared := signatureAt(t, context, colon+"t:scale(▮", SignatureHelpOptions{})
	require.NotNil(t, declared)
	assert.Equal(t, "t:scale(factor)", declared.Signatures[0].Label)
	assert.Equal(t, 0, declared.ActiveParameter)
	dotted := signatureAt(t, context, colon+"t.scale(t, ▮", SignatureHelpOptions{})
	require.NotNil(t, dotted)
	assert.Equal(t, "t.scale(self, factor)", dotted.Signatures[0].Label)
	assert.Equal(t, 1, dotted.ActiveParameter)
}

func TestSignatureHelpForReturnedFunctionValues(t *testing.T) {
	profile := DefaultProfile()
	handler := FunctionType(Signature{Params: []Parameter{
		{Name: "item", Type: NamedType(TypeString)},
		{Name: "count", Type: NamedType(TypeInteger)},
	}})
	profile.Globals = map[string]Global{"makeHandler": {Type: FunctionType(Signature{Returns: []Type{handler}})}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	context, err := validated.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)

	named := signatureAt(t, context, "local handler = makeHandler()\nhandler(1, ▮", SignatureHelpOptions{})
	require.NotNil(t, named)
	assert.Equal(t, "handler(item: string, count: integer) -> ()", named.Signatures[0].Label)
	assert.Equal(t, 1, named.ActiveParameter)
	assert.Nil(t, named.Signatures[0].Documentation)

	direct := signatureAt(t, context, "makeHandler()(▮", SignatureHelpOptions{})
	require.NotNil(t, direct)
	assert.Equal(t, "function(item: string, count: integer) -> ()", direct.Signatures[0].Label)
}

func TestSignatureHelpIsNullOutsideKnownCalls(t *testing.T) {
	context := exampleContext(t)
	for _, source := range []string{
		bagHook("bag:take()▮"),
		bagHook("bag▮:take()"),
		bagHook("bag:take(function() ▮ end)"),
		bagHook("ctx.unknown(▮"),
		bagHook("local x = (▮1)"),
		"▮",
	} {
		view, offset := analyzeSource(t, context, source)
		help, err := view.SignatureHelp(offset, SignatureHelpOptions{})
		require.NoError(t, err, source)
		assert.Nil(t, help, source)
		encoded, err := json.Marshal(help)
		require.NoError(t, err)
		assert.Equal(t, "null", string(encoded))
	}
}

func TestSignatureHelpSurvivesSyntaxErrorsElsewhere(t *testing.T) {
	context := exampleContext(t)
	broken := "\nlocal function broken(\nlocal x = = 3\nif then\n"
	for _, body := range []string{"bag:take(▮)", "bag:take(items.pelt, ▮)", "bag:take(ctx.player:quest(▮), 1)"} {
		clean := signatureAt(t, context, bagHook(body), SignatureHelpOptions{LabelOffsetSupport: true})
		require.NotNil(t, clean, body)
		assert.Equal(t, clean, signatureAt(t, context, bagHook(body)+broken, SignatureHelpOptions{LabelOffsetSupport: true}), body)
	}
}

func TestSignatureHelpRejectsInvalidInput(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), "local s = \"😀\"")
	_, err := view.SignatureHelp(-3, SignatureHelpOptions{})
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = view.SignatureHelp(12, SignatureHelpOptions{})
	require.ErrorIs(t, err, ErrOffsetInsideRune)
	_, err = view.SignatureHelp(0, SignatureHelpOptions{DocumentationFormat: "html"})
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
}
