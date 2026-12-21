package analysis

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// variantContext validates the example profile and context after the given
// changes. Either change may be nil.
func variantContext(t testing.TB, changeProfile func(*Profile), changeContext func(*DocumentContext)) *ValidatedContext {
	t.Helper()
	base := exampleContext(t)
	declared := base.Profile().Profile()
	if changeProfile != nil {
		changeProfile(&declared)
	}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	document := base.Context()
	if changeContext != nil {
		changeContext(&document)
	}
	context, err := profile.ValidateContext(document)
	require.NoError(t, err)
	return context
}

func diagnose(t testing.TB, context *ValidatedContext, source string) []Diagnostic {
	t.Helper()
	diagnosis, err := Diagnose([]byte(source), context, DiagnoseOptions{})
	require.NoError(t, err)
	require.NotNil(t, diagnosis.Diagnostics)
	for _, diagnostic := range diagnosis.Diagnostics {
		assert.Equal(t, DiagnosticSource, diagnostic.Source)
		assert.NotEmpty(t, diagnostic.Message)
		assert.NotZero(t, diagnostic.Severity)
		encoded, err := json.Marshal(diagnostic.Data)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(string(encoded), "{"), "data of %s is not an object: %s", diagnostic.Code, encoded)
	}
	return diagnosis.Diagnostics
}

// renderDiagnostics renders each diagnostic as "code line:character-line:character data".
func renderDiagnostics(diagnostics []Diagnostic) []string {
	rendered := make([]string, len(diagnostics))
	for index, diagnostic := range diagnostics {
		data, _ := json.Marshal(diagnostic.Data)
		rendered[index] = fmt.Sprintf("%s %d:%d-%d:%d %s", diagnostic.Code,
			diagnostic.Range.Start.Line, diagnostic.Range.Start.Character,
			diagnostic.Range.End.Line, diagnostic.Range.End.Character, data)
	}
	return rendered
}

func underlined(t testing.TB, source string, diagnostic Diagnostic) string {
	t.Helper()
	require.LessOrEqual(t, diagnostic.Span.End, len(source))
	return source[diagnostic.Span.Start:diagnostic.Span.End]
}

// hook wraps statements in the on_option_chosen entry of a module.
func hook(body string) string {
	return "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n" + body + "\nend\nreturn npc\n"
}

func TestCompileErrorsComeFromTheCompilerWithProfileOptions(t *testing.T) {
	source := "local global = 1\nreturn {}\n"
	assert.Empty(t, diagnose(t, exampleContext(t), source))

	reserved := variantContext(t, func(profile *Profile) { profile.Compile.ReservedGlobal = true }, nil)
	diagnostics := diagnose(t, reserved, source)
	require.Len(t, diagnostics, 1)
	_, compileError := luascript.Compile("chunk", []byte(source), luascript.CompileOptions{ReservedGlobal: true})
	var expected *luascript.CompileError
	require.ErrorAs(t, compileError, &expected)
	assert.Equal(t, CodeCompileError, diagnostics[0].Code)
	assert.Equal(t, SeverityError, diagnostics[0].Severity)
	assert.Equal(t, expected.Message, diagnostics[0].Message)
	assert.Equal(t, CompileErrorData{Line: expected.Line, Column: expected.Column}, diagnostics[0].Data)
	assert.Equal(t, "global", underlined(t, source, diagnostics[0]))
}

func TestCompileErrorAtEndOfSourceIsAZeroWidthInsertionPoint(t *testing.T) {
	source := hook("\tlocal bag = ctx.player.bag\n\tif option then")
	source = strings.TrimSuffix(source, "\nend\nreturn npc\n")
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeCompileError, diagnostics[0].Code)
	assert.Equal(t, Span{Start: len(source), End: len(source)}, diagnostics[0].Span)
	assert.Equal(t, diagnostics[0].Range.Start, diagnostics[0].Range.End)
}

func TestCompileErrorsWithoutAColumnUseTheLineOrTheDocumentStart(t *testing.T) {
	snapshot := mustParseSyntax(t, "local a = 1\r\n\tlocal 😀b = 2\nlocal c = 3")

	lineOnly := snapshot.compileErrorDiagnostic(&luascript.CompileError{Line: 2, Message: "too many registers"})
	assert.Equal(t, "too many registers", lineOnly.Message)
	assert.Equal(t, Range{Start: Position{Line: 1}, End: Position{Line: 1, Character: 14}}, lineOnly.Range)
	assert.Equal(t, CompileErrorData{Line: 2}, lineOnly.Data)

	unlocated := snapshot.compileErrorDiagnostic(&luascript.CompileError{Message: "internal compiler error"})
	assert.Equal(t, Range{}, unlocated.Range)
	assert.Equal(t, CompileErrorData{}, unlocated.Data)
	encoded, err := json.Marshal(unlocated.Data)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(encoded))

	columnOnly := snapshot.compileErrorDiagnostic(&luascript.CompileError{Column: 4, Message: "no line"})
	assert.Equal(t, Range{}, columnOnly.Range)
	assert.Equal(t, CompileErrorData{}, columnOnly.Data)

	pastTheLine := snapshot.compileErrorDiagnostic(&luascript.CompileError{Line: 3, Column: 99, Message: "bad column"})
	assert.Equal(t, Range{Start: Position{Line: 2}, End: Position{Line: 2, Character: 11}}, pastTheLine.Range)

	pastTheSource := snapshot.compileErrorDiagnostic(&luascript.CompileError{Line: 9, Column: 1, Message: "bad line"})
	assert.Equal(t, Range{}, pastTheSource.Range)
	assert.Equal(t, CompileErrorData{Line: 9, Column: 1}, pastTheSource.Data)

	located := snapshot.compileErrorDiagnostic(&luascript.CompileError{Line: 2, Column: 8, Message: "bad name"})
	assert.Equal(t, Range{Start: Position{Line: 1, Character: 7}, End: Position{Line: 1, Character: 9}}, located.Range,
		"the column counts code points and the range counts UTF-16 code units")
}

func TestSourceOverTheByteLimitGetsOnlySourceLimit(t *testing.T) {
	context := exampleContext(t)
	atLimit := "return {}" + strings.Repeat(" ", 16384-len("return {}"))
	assert.Empty(t, diagnose(t, context, atLimit))

	oversize := "return items.pelte" + strings.Repeat(" ", 16384)
	diagnosis, err := Diagnose([]byte(oversize), context, DiagnoseOptions{})
	require.NoError(t, err)
	assert.Nil(t, diagnosis.Syntax)
	assert.Nil(t, diagnosis.View)
	require.Len(t, diagnosis.Diagnostics, 1)
	limit := diagnosis.Diagnostics[0]
	assert.Equal(t, CodeSourceLimit, limit.Code)
	assert.Equal(t, SeverityError, limit.Severity)
	assert.Equal(t, DiagnosticSource, limit.Source)
	assert.Equal(t, Range{}, limit.Range)
	assert.Equal(t, SourceLimitData{Limit: 16384, Actual: len(oversize)}, limit.Data)
	assert.Contains(t, limit.Message, "16384")

	hostCeiling, err := Diagnose([]byte("return {}"), context, DiagnoseOptions{MaxSourceBytes: 8})
	require.NoError(t, err)
	assert.Equal(t, []string{`source-limit 0:0-0:0 {"limit":8,"actual":9}`}, renderDiagnostics(hostCeiling.Diagnostics))

	raised, err := Diagnose([]byte(oversize), context, DiagnoseOptions{MaxSourceBytes: 1 << 20})
	require.NoError(t, err)
	assert.Equal(t, SourceLimitData{Limit: 16384, Actual: len(oversize)}, raised.Diagnostics[0].Data,
		"a host ceiling above the profile limit does not raise it")
}

func TestDiagnoseRejectsInvalidInputAtItsBoundary(t *testing.T) {
	context := exampleContext(t)
	_, err := Diagnose([]byte("return {}"), nil, DiagnoseOptions{})
	require.ErrorIs(t, err, ErrInvalidSemanticInput)
	_, err = Diagnose([]byte("return \xff"), context, DiagnoseOptions{})
	require.ErrorIs(t, err, ErrSourceNotUTF8)
	_, err = Diagnose([]byte("return {}"), context, DiagnoseOptions{MaxSourceBytes: -1})
	require.ErrorIs(t, err, ErrInvalidSyntaxOptions)
	_, err = Diagnose([]byte("return {}"), context, DiagnoseOptions{MaxDepth: -1})
	require.ErrorIs(t, err, ErrInvalidSyntaxOptions)
	_, err = Diagnose([]byte("return {}"), context, DiagnoseOptions{Semantic: SemanticOptions{MaxSteps: -1}})
	require.ErrorIs(t, err, ErrInvalidSemanticOptions)
}

func TestRangesCountUTF16CodeUnitsAcrossLineEndings(t *testing.T) {
	source := "local npc = {}\r\nlocal s = \"😀😀\"; local y = items.pelte\r\nreturn npc\r\n"
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "pelte", underlined(t, source, diagnostics[0]))
	assert.Equal(t, Range{Start: Position{Line: 1, Character: 34}, End: Position{Line: 1, Character: 39}}, diagnostics[0].Range)
	assert.Equal(t, strings.Index(source, "pelte"), diagnostics[0].Span.Start)
}

func TestMisspelledSymbolSuggestsTheClosestMemberOfTheSameSet(t *testing.T) {
	source := hook("\tctx.player.bag:take(items.pelte, 1)\n\treturn pages.thanks")
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1, "the misspelled symbol keeps its set type, so the call reports nothing more")
	assert.Equal(t, CodeUnknownSymbol, diagnostics[0].Code)
	assert.Equal(t, "pelte", underlined(t, source, diagnostics[0]))
	assert.Equal(t, UnknownSymbolData{Set: "items", Name: "pelte", Suggestion: "pelt"}, diagnostics[0].Data)
	encoded, err := json.Marshal(diagnostics[0].Data)
	require.NoError(t, err)
	assert.JSONEq(t, `{"set":"items","name":"pelte","suggestion":"pelt"}`, string(encoded))

	farOff := diagnose(t, exampleContext(t), hook("\tlocal item = items.dragon_scale\n\treturn pages.thanks"))
	require.Len(t, farOff, 1)
	assert.Equal(t, UnknownSymbolData{Set: "items", Name: "dragon_scale"}, farOff[0].Data, "a poor match is not suggested")

	otherSet := diagnose(t, exampleContext(t), hook("\tlocal item = items.hunt\n\treturn pages.thanks"))
	require.Len(t, otherSet, 1)
	assert.Equal(t, UnknownSymbolData{Set: "items", Name: "hunt"}, otherSet[0].Data, "members of another set are not suggested")
}

func TestEmptyingASetForOneDocumentLeavesOthersAlone(t *testing.T) {
	source := hook("\tctx.player.bag:take(items.pelt, 1)\n\treturn pages.thanks")
	full := exampleContext(t)
	emptied := variantContext(t, nil, func(context *DocumentContext) { context.Symbols["items"] = nil })

	before := diagnose(t, full, source)
	assert.Empty(t, before)
	assert.Equal(t, []string{`unknown-symbol 2:27-2:31 {"set":"items","name":"pelt"}`}, renderDiagnostics(diagnose(t, emptied, source)))
	assert.Equal(t, before, diagnose(t, full, source), "replacing one document's context leaks into no other analysis")
}

func TestUnknownGlobalsAndMembersReportNameAndReceiver(t *testing.T) {
	source := hook(strings.Join([]string{
		"\tlocal bag = ctx.player.bga",
		"\tlocal count = optoin",
		"\tlocal floor = math.flor(1.5)",
		"\tlocal upper = (\"x\"):uper()",
		"\tlocal size = count.size",
		"\tlocal environment = _ENV",
		"\tundeclared_thing()",
		"\treturn pages.thanks",
	}, "\n"))
	assert.Equal(t, []string{
		`unknown-member 2:24-2:27 {"name":"bga","receiver":"Player","suggestion":"bag"}`,
		`unknown-global 3:15-3:21 {"name":"optoin","suggestion":"option"}`,
		`unknown-member 4:20-4:24 {"name":"flor","receiver":"math","suggestion":"floor"}`,
		`unknown-member 5:21-5:25 {"name":"uper","receiver":"string","suggestion":"upper"}`,
		`unknown-global 8:1-8:17 {"name":"undeclared_thing"}`,
	}, renderDiagnostics(diagnose(t, exampleContext(t), source)))
}

func TestGlobalsTheDocumentAssignsAreNotUnknown(t *testing.T) {
	source := "counter = 0\nlocal function bump() counter = counter + 1 end\nreturn {}\n"
	assert.Empty(t, diagnose(t, exampleContext(t), source))
}

func TestUndeclaredGlobalTheCompilerRejectsIsReportedOnce(t *testing.T) {
	source := "global declared\ndeclared = 1\nlocal sum = declared + undeclared\nreturn {}\n"
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1, "%v", renderDiagnostics(diagnostics))
	assert.Equal(t, CodeCompileError, diagnostics[0].Code)
	assert.Equal(t, "undeclared", underlined(t, source, diagnostics[0]))
}

func TestUnknownTypesDoNotCascade(t *testing.T) {
	source := hook(strings.Join([]string{
		"\tlocal thing = missing.child.grandchild:call(1, 2, 3)",
		"\tthing.field:method(items.pelt)",
		"\tctx.player.bga:take(1)",
		"\tctx.player.bga.deeper.still = thing",
		"\treturn thing",
	}, "\n"))
	assert.Equal(t, []string{
		`unknown-global 2:15-2:22 {"name":"missing"}`,
		`unknown-member 4:12-4:15 {"name":"bga","receiver":"Player","suggestion":"bag"}`,
		`unknown-member 5:12-5:15 {"name":"bga","receiver":"Player","suggestion":"bag"}`,
	}, renderDiagnostics(diagnose(t, exampleContext(t), source)))
}

func TestIncompleteSyntaxReportsOnlyTheCompilerError(t *testing.T) {
	for _, body := range []string{
		"\tctx.player.",
		"\tctx.player.bag:take(items.pelt,",
		"\tctx.player.bag:take(",
		"\tctx.player:",
		"\treturn",
		"\tlocal bag = ctx.player.bag\n\tbag:take(items.",
	} {
		source := "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n" + body
		diagnostics := diagnose(t, exampleContext(t), source)
		require.Len(t, diagnostics, 1, "source %q: %v", body, renderDiagnostics(diagnostics))
		assert.Equal(t, CodeCompileError, diagnostics[0].Code)
	}

	source := "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n\tctx.player.bga.x = 1\n\tctx.player.\nend\nreturn npc\n"
	assert.Equal(t, []string{
		`unknown-member 2:12-2:15 {"name":"bga","receiver":"Player","suggestion":"bag"}`,
		`compile-error 4:0-4:3 {"line":5,"column":1}`,
	}, renderDiagnostics(diagnose(t, exampleContext(t), source)), "valid code around the error is still checked")
}

func TestGatedMemberReportsTheFailedCondition(t *testing.T) {
	source := hook("\tlocal hunt = ctx.player:quest(quests.hunt)\n\thunt:advance()\n\treturn pages.thanks")
	assert.Empty(t, diagnose(t, exampleContext(t), source))

	levelTwo := variantContext(t, nil, func(context *DocumentContext) { context.Conditions["level"] = IntegerScalar(2) })
	diagnostics := diagnose(t, levelTwo, source)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeUnavailable, diagnostics[0].Code)
	assert.Equal(t, "advance", underlined(t, source, diagnostics[0]))
	assert.Contains(t, diagnostics[0].Message, "level is 2, requires at least 3")
	encoded, err := json.Marshal(diagnostics[0].Data)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"advance","failed":[{"condition":"level","min":3,"actual":2}]}`, string(encoded))

	unset := variantContext(t, nil, func(context *DocumentContext) { delete(context.Conditions, "level") })
	assert.Equal(t, []string{`unavailable 3:6-3:13 {"name":"advance","failed":[{"condition":"level","min":3}]}`},
		renderDiagnostics(diagnose(t, unset, source)))
}

func TestGatedEntryGlobalAndSetReportUnavailableNotUnknown(t *testing.T) {
	context := variantContext(t, func(profile *Profile) {
		profile.Globals["items"] = Global{Type: SetType("items"), When: When{"level": MinPredicate(5)}}
		set := profile.SymbolSets["quests"]
		set.When = When{"kind": InPredicate(StringScalar("npc"), StringScalar("shop")), "level": MinPredicate(1)}
		profile.SymbolSets["quests"] = set
	}, func(context *DocumentContext) { context.Conditions["kind"] = StringScalar("item") })
	source := hook("\tlocal item = items.pelt\n\tlocal quest = quests.hunt\n\treturn pages.thanks")
	assert.Equal(t, []string{
		`unavailable 1:13-1:29 {"name":"on_option_chosen","failed":[{"condition":"kind","in":["npc"],"actual":"item"}]}`,
		`unavailable 2:14-2:19 {"name":"items","failed":[{"condition":"level","min":5,"actual":3}]}`,
		`unavailable 3:22-3:26 {"name":"hunt","failed":[{"condition":"kind","in":["npc","shop"],"actual":"item"}]}`,
	}, renderDiagnostics(diagnose(t, context, source)))
}

func TestExcludedBuiltinsReportUnavailableOnly(t *testing.T) {
	source := hook(strings.Join([]string{
		"\tlocal routine = coroutine.create(function() end)",
		"\tlocal roll = math.random(6)",
		"\tlocal seeded = _G.math.randomseed",
		"\tlocal floor = math.floor(1.5)",
		"\treturn pages.thanks",
	}, "\n"))
	diagnostics := diagnose(t, exampleContext(t), source)
	assert.Equal(t, []string{
		`unavailable 2:17-2:26 {"name":"coroutine","excluded":"coroutine","exclusion":"coroutine"}`,
		`unavailable 3:19-3:25 {"name":"random","excluded":"math.random","exclusion":"math.random"}`,
		`unavailable 4:24-4:34 {"name":"randomseed","excluded":"math.randomseed","exclusion":"math.randomseed"}`,
	}, renderDiagnostics(diagnostics))
	for _, diagnostic := range diagnostics {
		assert.Contains(t, diagnostic.Message, "excluded")
	}

	stock, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	assert.Empty(t, diagnose(t, stock, "local roll = math.random(6)\nreturn coroutine.create(function() end)\n"),
		"the stock profile excludes nothing and imposes no chunk contract")
}

func TestArgumentCountAndTypeAgainstHostSignatures(t *testing.T) {
	source := hook(strings.Join([]string{
		"\tlocal bag = ctx.player.bag",
		"\tbag:take(items.pelt)",
		"\tbag:take(items.pelt, 1, 2)",
		"\tbag:take(quests.hunt, \"one\")",
		"\tbag.take(bag, items.pelt, 1)",
		"\tbag.take(items.pelt, 1)",
		"\tbag:take(items.pelt, ctx.params.pelts)",
		"\tbag:take(items.pelt, 1.5)",
		"\tbag:take(items.pelt, nil)",
		"\tbag:take({}, function() end)",
		"\tbag:take(ctx.player:quest(quests.hunt):advance())",
		"\tbag:take(items.pelt, select(1, 2))",
		"\treturn pages.thanks",
	}, "\n"))
	assert.Equal(t, []string{
		`argument-count 3:9-3:21 {"expected":{"min":2,"max":2},"actual":1,"callee":"Bag:take"}`,
		`argument-count 4:25-4:26 {"expected":{"min":2,"max":2},"actual":3,"callee":"Bag:take"}`,
		`argument-type 5:10-5:21 {"expected":"symbol(\"items\")","actual":"symbol(\"quests\")","argument":0,"parameter":"item","callee":"Bag:take"}`,
		`argument-type 5:23-5:28 {"expected":"integer","actual":"string","argument":1,"parameter":"count","callee":"Bag:take"}`,
		`argument-count 7:9-7:24 {"expected":{"min":3,"max":3},"actual":2,"callee":"Bag:take"}`,
		`argument-type 7:10-7:20 {"expected":"Bag","actual":"symbol(\"items\")","argument":0,"parameter":"self","callee":"Bag:take"}`,
		`argument-type 7:22-7:23 {"expected":"symbol(\"items\")","actual":"integer","argument":1,"parameter":"item","callee":"Bag:take"}`,
		`argument-type 10:22-10:25 {"expected":"integer","actual":"nil","argument":1,"parameter":"count","callee":"Bag:take"}`,
		`argument-type 11:10-11:12 {"expected":"symbol(\"items\")","actual":"table","argument":0,"parameter":"item","callee":"Bag:take"}`,
		`argument-type 11:14-11:28 {"expected":"integer","actual":"function","argument":1,"parameter":"count","callee":"Bag:take"}`,
		`argument-count 12:9-12:50 {"expected":{"min":2,"max":2},"actual":0,"callee":"Bag:take"}`,
	}, renderDiagnostics(diagnose(t, exampleContext(t), source)))
}

func TestOptionalVariadicAndFunctionFieldArguments(t *testing.T) {
	context := variantContext(t, func(profile *Profile) {
		player := profile.Types["Player"]
		player.Methods["say"] = Method{
			Params: []Parameter{
				{Name: "text", Type: NamedType(TypeString)},
				{Name: "volume", Type: NamedType(TypeInteger), Optional: true},
			},
			Returns: []Type{},
		}
		player.Methods["give"] = Method{
			Params: []Parameter{
				{Name: "first", Type: SymbolType("items")},
				{Name: "more", Type: SymbolType("items"), Variadic: true},
			},
			Returns: []Type{},
		}
		player.Fields["notify"] = Field{Type: FunctionType(Signature{
			Params:  []Parameter{{Name: "target", Type: UnionType(NamedType("Player"), NamedType(TypeString))}},
			Returns: []Type{},
		})}
		player.Fields["nickname"] = Field{Type: OptionalType(NamedType(TypeString))}
		profile.Types["Player"] = player
	}, nil)
	source := hook(strings.Join([]string{
		"\tlocal player = ctx.player",
		"\tplayer:say(\"hi\")",
		"\tplayer:say(\"hi\", 3)",
		"\tplayer:say(\"hi\", nil)",
		"\tplayer:say(\"hi\", \"loud\")",
		"\tplayer:say()",
		"\tplayer:say(player.nickname)",
		"\tplayer:give(items.pelt)",
		"\tplayer:give(items.pelt, items.pelt, 3)",
		"\tplayer:give()",
		"\tplayer.notify(\"everyone\")",
		"\tplayer.notify(player)",
		"\tplayer.notify(3)",
		"\tplayer:notify()",
		"\tplayer:notify(1)",
		"\treturn pages.thanks",
	}, "\n"))
	assert.Equal(t, []string{
		`argument-type 5:18-5:21 {"expected":"integer","actual":"nil","argument":1,"parameter":"volume","callee":"Player:say"}`,
		`argument-type 6:18-6:24 {"expected":"integer","actual":"string","argument":1,"parameter":"volume","callee":"Player:say"}`,
		`argument-count 7:11-7:13 {"expected":{"min":1,"max":2},"actual":0,"callee":"Player:say"}`,
		`argument-type 10:37-10:38 {"expected":"symbol(\"items\")","actual":"integer","argument":2,"parameter":"more","callee":"Player:give"}`,
		`argument-count 11:12-11:14 {"expected":{"min":1},"actual":0,"callee":"Player:give"}`,
		`argument-type 14:15-14:16 {"expected":"union(Player, string)","actual":"integer","argument":0,"parameter":"target","callee":"Player.notify"}`,
		`argument-count 16:15-16:16 {"expected":{"min":0,"max":0},"actual":1,"callee":"Player.notify"}`,
	}, renderDiagnostics(diagnose(t, context, source)))
}

func TestExpandedResultsAndNullableArgumentsAreCheckedPerValue(t *testing.T) {
	context := variantContext(t, func(profile *Profile) {
		player := profile.Types["Player"]
		player.Methods["pair"] = Method{Params: []Parameter{}, Returns: []Type{SymbolType("items"), NamedType(TypeString)}}
		player.Methods["weigh"] = Method{
			Params:  []Parameter{{Name: "weight", Type: OptionalType(NamedType(TypeInteger))}},
			Returns: []Type{},
		}
		player.Fields["nickname"] = Field{Type: OptionalType(NamedType(TypeString))}
		player.Fields["rank"] = Field{Type: OptionalType(NamedType(TypeInteger))}
		profile.Types["Player"] = player
	}, nil)
	source := hook(strings.Join([]string{
		"\tlocal player = ctx.player",
		"\tplayer.bag:take(player:pair())",
		"\tplayer:weigh(player.nickname)",
		"\tplayer:weigh(player.rank)",
		"\tplayer:weigh(nil)",
		"\tplayer:weigh(\"heavy\")",
		"\treturn pages.thanks",
	}, "\n"))
	assert.Equal(t, []string{
		`argument-type 3:17-3:30 {"expected":"integer","actual":"string","argument":1,"parameter":"count","callee":"Bag:take"}`,
		`argument-type 7:14-7:21 {"expected":"optional(integer)","actual":"string","argument":0,"parameter":"weight","callee":"Player:weigh"}`,
	}, renderDiagnostics(diagnose(t, context, source)), "two nullable types share nil, which proves no mismatch")
}

func TestEntryReturnTypesArityAndFallthrough(t *testing.T) {
	module := func(functions string) string {
		return "local npc = {}\n" + functions + "\nreturn npc\n"
	}
	cases := []struct {
		name     string
		source   string
		expected []string
	}{
		{"matching symbol", module("function npc.on_option_chosen(ctx, option)\n\treturn pages.thanks\nend"), nil},
		{"constant of the set", module("function npc.on_option_chosen(ctx, option)\n\treturn pages.end_conversation\nend"), nil},
		{"wrong type", module("function npc.on_option_chosen(ctx, option)\n\treturn \"thanks\"\nend"), []string{
			`return-type 2:8-2:16 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":["string"],"index":0}`,
		}},
		{"other set", module("function npc.on_option_chosen(ctx, option)\n\treturn option\nend"), []string{
			`return-type 2:8-2:14 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":["symbol(\"options\")"],"index":0}`,
		}},
		{"too many values", module("function npc.on_option_chosen(ctx, option)\n\treturn pages.thanks, 2\nend"), []string{
			`return-type 2:1-2:23 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":["symbol(\"pages\")","integer"]}`,
		}},
		{"bare return", module("function npc.on_option_chosen(ctx, option)\n\treturn\nend"), []string{
			`return-type 2:1-2:7 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"value from an entry without results", module("function npc.on_notice(ctx)\n\treturn 1\nend"), []string{
			`return-type 2:1-2:9 {"entry":"on_notice","expected":[],"actual":["integer"]}`,
		}},
		{"unknown value", module("function npc.on_option_chosen(ctx, option)\n\treturn ctx.params[option]\nend"), nil},
		{"definite fallthrough", module("function npc.on_option_chosen(ctx, option)\n\tlocal bag = ctx.player.bag\n\tbag:take(items.pelt, 1)\nend"), []string{
			`return-type 4:0-4:3 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"assigned function literal", module("npc.on_option_chosen = function(ctx, option)\n\tdo local x = 1 end\n\tfor index = 1, 3 do x = index end\nend"), []string{
			`return-type 4:0-4:3 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"fallthrough after branches that fall through", module("function npc.on_option_chosen(ctx, option)\n\tif option == options.hand_over then\n\t\tlocal x = 1\n\telse\n\t\tlocal y = 2\n\tend\nend"), []string{
			`return-type 7:0-7:3 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"conditional return is not definite", module("function npc.on_option_chosen(ctx, option)\n\tif option == options.hand_over then\n\t\treturn pages.thanks\n\tend\nend"), nil},
		{"every branch returns", module("function npc.on_option_chosen(ctx, option)\n\tif option == options.hand_over then\n\t\treturn pages.thanks\n\telse\n\t\treturn pages.end_conversation\n\tend\nend"), nil},
		{"loop that may return", module("function npc.on_option_chosen(ctx, option)\n\twhile true do\n\t\tlocal x = 1\n\tend\nend"), nil},
		{"error never returns", module("function npc.on_option_chosen(ctx, option)\n\terror(\"unsupported\")\nend"), nil},
		{"helper that never returns", module("local function fail(reason)\n\terror(reason)\nend\nfunction npc.on_option_chosen(ctx, option)\n\tfail(\"unsupported\")\nend"), nil},
		{"error in an initializer", module("function npc.on_option_chosen(ctx, option)\n\tlocal result = error(\"unsupported\")\nend"), nil},
		{"unknown callee in a condition", module("function npc.on_option_chosen(ctx, option)\n\tif ctx.params[option]() then\n\t\tlocal x = 1\n\tend\nend"), nil},
		{"known call in an initializer", module("function npc.on_option_chosen(ctx, option)\n\tlocal hunt = ctx.player:quest(quests.hunt)\n\tlocal later = function() error(\"later\") end\nend"), []string{
			`return-type 4:0-4:3 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"helper that raises in an initializer", module("local function fail()\n\tlocal x = error(\"unsupported\")\nend\nfunction npc.on_option_chosen(ctx, option)\n\tlocal result = fail()\nend"), nil},
		{"helper that may raise in a branch", module("local function check(ctx)\n\tif ctx then\n\t\tctx.params[1]()\n\tend\n\treturn 1\nend\nfunction npc.on_option_chosen(ctx, option)\n\tcheck(ctx)\nend"), nil},
		{"helper that always comes back", module("local function count(bag)\n\tif bag then\n\t\treturn 1\n\tend\n\treturn 2\nend\nfunction npc.on_option_chosen(ctx, option)\n\tlocal total = count(ctx.player.bag)\nend"), []string{
			`return-type 9:0-9:3 {"entry":"on_option_chosen","expected":["symbol(\"pages\")"],"actual":[]}`,
		}},
		{"unknown callee may not return", module("function npc.on_option_chosen(ctx, option)\n\tctx.params[option]()\nend"), nil},
		{"goto is not followed", module("function npc.on_option_chosen(ctx, option)\n\tgoto done\n\t::done::\nend"), nil},
		{"entry without results may fall through", module("function npc.on_notice(ctx)\n\tlocal bag = ctx.player.bag\nend"), nil},
		{"helper is not an entry", module("local function helper()\n\treturn 1, 2, 3\nend\nfunction npc.on_notice(ctx)\n\thelper()\nend"), nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rendered := renderDiagnostics(diagnose(t, exampleContext(t), testCase.source))
			if testCase.expected == nil {
				assert.Empty(t, rendered)
				return
			}
			assert.Equal(t, testCase.expected, rendered)
		})
	}
}

func TestOptionalResultsAcceptNilAndMissingValues(t *testing.T) {
	context := variantContext(t, func(profile *Profile) {
		profile.Chunk.Entries["on_inspect"] = Entry{
			Params:  []Parameter{{Name: "ctx", Type: NamedType("Context")}},
			Returns: []Type{NamedType(TypeString), OptionalType(SymbolType("pages"))},
		}
	}, nil)
	module := func(body string) string {
		return "local npc = {}\nfunction npc.on_inspect(ctx)\n" + body + "\nend\nreturn npc\n"
	}
	assert.Empty(t, diagnose(t, context, module("\treturn \"a pelt\"")))
	assert.Empty(t, diagnose(t, context, module("\treturn \"a pelt\", nil")))
	assert.Empty(t, diagnose(t, context, module("\treturn \"a pelt\", pages.thanks")))
	assert.Equal(t, []string{
		`return-type 2:18-2:19 {"entry":"on_inspect","expected":["string","optional(symbol(\"pages\"))"],"actual":["string","integer"],"index":1}`,
	}, renderDiagnostics(diagnose(t, context, module("\treturn \"a pelt\", 3"))))
	assert.Equal(t, []string{
		`return-type 3:0-3:3 {"entry":"on_inspect","expected":["string","optional(symbol(\"pages\"))"],"actual":[]}`,
	}, renderDiagnostics(diagnose(t, context, module("\tlocal x = 1"))))
}

func TestChunkShapeRequiresAModuleTable(t *testing.T) {
	context := exampleContext(t)
	cases := []struct {
		name     string
		source   string
		expected []string
	}{
		{"module", "local npc = {}\nreturn npc\n", nil},
		{"constructor", "return { on_notice = function(ctx) end }\n", nil},
		{"number", "return 5\n", []string{`chunk-shape 0:7-0:8 {"expected":"module","actual":"integer"}`}},
		{"function", "return function() end\n", []string{`chunk-shape 0:7-0:21 {"expected":"module","actual":"function"}`}},
		{"nil", "return nil\n", []string{`chunk-shape 0:7-0:10 {"expected":"module","actual":"nil"}`}},
		{"bare return", "local npc = {}\nreturn\n", []string{`chunk-shape 1:0-1:6 {"expected":"module","actual":"nil"}`}},
		{"no return", "local npc = {}\nfunction npc.on_notice(ctx) end\n", []string{`chunk-shape 2:0-2:0 {"expected":"module","actual":"nil"}`}},
		{"empty", "", []string{`chunk-shape 0:0-0:0 {"expected":"module","actual":"nil"}`}},
		{"unknown value", "return some_module\n", []string{`unknown-global 0:7-0:18 {"name":"some_module"}`}},
		{"two tables", "local a, b = {}, {}\nif a then return a end\nreturn b\n", nil},
		{"entry that is not a function", "local npc = { on_notice = 3 }\nnpc.on_option_chosen = \"later\"\nreturn npc\n", []string{
			`chunk-shape 0:14-0:23 {"expected":"function","actual":"integer","entry":"on_notice"}`,
			`chunk-shape 1:4-1:20 {"expected":"function","actual":"string","entry":"on_option_chosen"}`,
		}},
		{"entry defined twice", "local npc = {}\nfunction npc.on_notice(ctx) end\nnpc.on_notice = 3\nreturn npc\n", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rendered := renderDiagnostics(diagnose(t, context, testCase.source))
			if testCase.expected == nil {
				assert.Empty(t, rendered)
				return
			}
			assert.Equal(t, testCase.expected, rendered)
		})
	}
}

func TestRequiredEntriesMustBeDefinedWhenAvailable(t *testing.T) {
	required := func(profile *Profile) {
		for _, name := range []string{"on_notice", "on_option_chosen"} {
			entry := profile.Chunk.Entries[name]
			entry.Required = true
			profile.Chunk.Entries[name] = entry
		}
	}
	context := variantContext(t, required, nil)
	source := "local npc = {}\nfunction npc.on_notice(ctx) end\nreturn npc\n"
	diagnostics := diagnose(t, context, source)
	assert.Equal(t, []string{`missing-entry 2:7-2:10 {"entry":"on_option_chosen"}`}, renderDiagnostics(diagnostics))
	assert.Equal(t, "npc", underlined(t, source, diagnostics[0]))

	assert.Equal(t, []string{
		`missing-entry 0:7-0:9 {"entry":"on_notice"}`,
		`missing-entry 0:7-0:9 {"entry":"on_option_chosen"}`,
	}, renderDiagnostics(diagnose(t, context, "return {}\n")))

	gatedOff := variantContext(t, required, func(context *DocumentContext) { context.Conditions["kind"] = StringScalar("item") })
	assert.Empty(t, diagnose(t, gatedOff, source), "an entry whose gate fails is not required")

	assert.Empty(t, diagnose(t, exampleContext(t), source), "entries are optional unless marked required")

	computed := "local npc = {}\nfunction npc.on_notice(ctx) end\nnpc[\"on_\" .. \"option_chosen\"] = function() end\nreturn npc\n"
	assert.Empty(t, diagnose(t, context, computed), "a computed key may have defined the entry")

	unfinished := "local npc = {}\nfunction npc.on_notice(ctx) end\nreturn npc."
	rendered := renderDiagnostics(diagnose(t, context, unfinished))
	require.Len(t, rendered, 1)
	assert.Contains(t, rendered[0], "compile-error", "a provisional module supports no missing entry")
}

func TestExhaustedBudgetsReportAnalysisLimit(t *testing.T) {
	context := exampleContext(t)
	source := hook("\tctx.player.bag:take(items.pelte, 1)\n\tlocal x = undeclared\n\treturn pages.thanks")
	diagnosis, err := Diagnose([]byte(source), context, DiagnoseOptions{Semantic: SemanticOptions{MaxSteps: 5}})
	require.NoError(t, err)
	assert.Equal(t, []string{
		`analysis-limit 0:0-0:0 {"limit":"inference-steps","maximum":5}`,
		`unknown-global 3:11-3:21 {"name":"undeclared"}`,
	}, renderDiagnostics(diagnosis.Diagnostics), "lexical findings survive, inferred ones are withheld")
	assert.Equal(t, SeverityWarning, diagnosis.Diagnostics[0].Severity)
	assert.Equal(t, SeverityError, diagnosis.Diagnostics[1].Severity)

	deep := "return " + strings.Repeat("{", 20) + strings.Repeat("}", 20) + "\n"
	limited, err := Diagnose([]byte(deep), context, DiagnoseOptions{MaxDepth: 8})
	require.NoError(t, err)
	assert.Equal(t, []string{`analysis-limit 0:0-0:0 {"limit":"syntax-depth","maximum":8}`}, renderDiagnostics(limited.Diagnostics))
}

func TestDiagnosticsAreOrderedAndRepeatable(t *testing.T) {
	context := exampleContext(t)
	source := hook(strings.Join([]string{
		"\tctx.player.bag:take(1, 'x', 3) coroutine.wrap(math.random)",
		"\tlocal item = items.pelte",
		"\tzeta() alpha()",
	}, "\n"))
	first := diagnose(t, context, source)
	require.Greater(t, len(first), 6)
	assert.True(t, slices.IsSortedFunc(first, func(left, right Diagnostic) int {
		if left.Span.Start != right.Span.Start {
			return left.Span.Start - right.Span.Start
		}
		if left.Span.End != right.Span.End {
			return left.Span.End - right.Span.End
		}
		return strings.Compare(string(left.Code), string(right.Code))
	}), "%v", renderDiagnostics(first))
	for range 5 {
		assert.Equal(t, first, diagnose(t, context, source))
	}

	reversed := slices.Clone(first)
	slices.Reverse(reversed)
	assert.Equal(t, first, MergeDiagnostics(reversed[:3], nil, reversed[3:]), "the order does not depend on the order of the passes")
	assert.Equal(t, first, MergeDiagnostics(first, reversed), "identical findings are reported once")
}

func TestMergeDiagnosticsBreaksTiesByCodeMessageAndData(t *testing.T) {
	at := func(line int, code DiagnosticCode, message string, data any) Diagnostic {
		position := Position{Line: line}
		return Diagnostic{Range: Range{Start: position, End: position}, Severity: SeverityError, Code: code, Source: DiagnosticSource, Message: message, Data: data}
	}
	wide := at(0, CodeUnknownGlobal, "a", UnknownGlobalData{Name: "a"})
	wide.Range.End.Character = 4
	ordered := []Diagnostic{
		at(0, CodeMissingEntry, "a", MissingEntryData{Entry: "a"}),
		at(0, CodeMissingEntry, "a", MissingEntryData{Entry: "b"}),
		at(0, CodeMissingEntry, "b", MissingEntryData{Entry: "a"}),
		at(0, CodeUnknownGlobal, "a", UnknownGlobalData{Name: "a"}),
		wide,
		at(1, CodeArgumentCount, "a", ArgumentCountData{}),
	}
	shuffled := []Diagnostic{ordered[5], ordered[2], ordered[4], ordered[0], ordered[3], ordered[1]}
	assert.Equal(t, ordered, MergeDiagnostics(shuffled))
	assert.Empty(t, MergeDiagnostics())
	assert.NotNil(t, MergeDiagnostics())
}

func TestContextReplacementLeavesNoState(t *testing.T) {
	source := hook("\tlocal hunt = ctx.player:quest(quests.hunt)\n\thunt:advance()\n\tctx.player.bag:take(items.pelt, ctx.params.pelts)\n\treturn pages.thanks")
	levelThree := exampleContext(t)
	levelTwo := variantContext(t, nil, func(context *DocumentContext) {
		context.Conditions["level"] = IntegerScalar(2)
		context.Symbols["items"] = nil
		context.Fields = nil
	})

	snapshot := mustParseSyntax(t, source)
	firstView, err := Analyze(snapshot, levelThree, SemanticOptions{})
	require.NoError(t, err)
	before := firstView.Diagnostics()
	assert.Empty(t, before)

	replaced, err := Analyze(snapshot, levelTwo, SemanticOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{
		`unavailable 3:6-3:13 {"name":"advance","failed":[{"condition":"level","min":3,"actual":2}]}`,
		`unknown-symbol 4:27-4:31 {"set":"items","name":"pelt"}`,
		`unknown-member 4:44-4:49 {"name":"pelts","receiver":"Params"}`,
	}, renderDiagnostics(replaced.Diagnostics()))

	assert.Equal(t, before, firstView.Diagnostics(), "the first view is unchanged by a later one over the same snapshot")
	restored, err := Analyze(snapshot, levelThree, SemanticOptions{})
	require.NoError(t, err)
	assert.Equal(t, before, restored.Diagnostics())
}

func TestDiagnosticEncodesAsAProtocolDiagnostic(t *testing.T) {
	source := hook("\treturn pages.thankz")
	diagnostics := diagnose(t, exampleContext(t), source)
	require.Len(t, diagnostics, 1)
	encoded, err := json.Marshal(diagnostics[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"range": {"start": {"line": 2, "character": 14}, "end": {"line": 2, "character": 20}},
		"severity": 1,
		"code": "unknown-symbol",
		"source": "luascript",
		"message": "\"thankz\" is not a symbol of set \"pages\"; did you mean \"thanks\"?",
		"data": {"set": "pages", "name": "thankz", "suggestion": "thanks"}
	}`, string(encoded))
}

func TestRankNamesIsDeterministicAndSuppressesPoorMatches(t *testing.T) {
	candidates := []string{"pelt", "belt", "pelts", "felt", "pelt", "", "dragon_scale", "PELTE"}
	matches := RankNames("pelte", candidates)
	assert.Equal(t, []NameMatch{
		{Name: "PELTE", Distance: 0},
		{Name: "pelt", Distance: 1},
		{Name: "pelts", Distance: 1},
	}, matches, "belt and felt are two edits from a four character name, which allows one")
	reversed := slices.Clone(candidates)
	slices.Reverse(reversed)
	assert.Equal(t, matches, RankNames("pelte", reversed))

	suggestion, ok := SuggestName("pelte", []string{"pelt", "belt"})
	assert.True(t, ok)
	assert.Equal(t, "pelt", suggestion)

	swapped, ok := SuggestName("hnut", []string{"hunt", "hut"})
	assert.True(t, ok)
	assert.Equal(t, "hunt", swapped, "a swap of adjacent characters is one edit")

	_, ok = SuggestName("x", []string{"y", "xy"})
	assert.False(t, ok, "a single character is never a typo of another name")
	_, ok = SuggestName("pelt", []string{"pelt"})
	assert.False(t, ok, "a name is not its own correction")
	_, ok = SuggestName("pelte", nil)
	assert.False(t, ok)
	_, ok = SuggestName(strings.Repeat("a", MaxSuggestionNameLength+1), []string{strings.Repeat("a", MaxSuggestionNameLength)})
	assert.False(t, ok, "names past the length bound are not ranked")

	assert.Equal(t, []int{0, 0, 1, 1, 2, 2, 3}, []int{
		SuggestionThreshold(0), SuggestionThreshold(1), SuggestionThreshold(2), SuggestionThreshold(4),
		SuggestionThreshold(5), SuggestionThreshold(8), SuggestionThreshold(9),
	})
}

func TestFailedConditionsExplainAGate(t *testing.T) {
	gate := When{
		"level":  MinPredicate(3),
		"kind":   InPredicate(StringScalar("npc"), StringScalar("shop")),
		"active": InPredicate(BooleanScalar(true)),
	}
	conditions := map[string]Scalar{"level": IntegerScalar(2), "kind": StringScalar("npc")}
	failures := gate.Failures(conditions)
	require.Len(t, failures, 2)
	assert.Equal(t, []string{failures[0].Condition, failures[1].Condition}, gate.Unmet(conditions))
	assert.Equal(t, "active is not set, requires true", failures[0].String())
	assert.Nil(t, failures[0].Actual)
	assert.Equal(t, "level is 2, requires at least 3", failures[1].String())
	assert.True(t, failures[1].Actual.Equal(IntegerScalar(2)))
	assert.False(t, failures[1].Predicate().Matches(*failures[1].Actual, true))

	conditions["kind"] = StringScalar("item")
	assert.Equal(t, `kind is "item", requires one of "npc", "shop"`, gate.Failures(conditions)[1].String())

	assert.Empty(t, gate.Failures(map[string]Scalar{"level": IntegerScalar(3), "kind": StringScalar("shop"), "active": BooleanScalar(true)}))
	assert.Empty(t, When(nil).Failures(nil))

	context := variantContext(t, nil, func(context *DocumentContext) { context.Conditions["level"] = IntegerScalar(1) })
	assert.Equal(t, gate.Failures(context.Conditions()), context.FailedConditions(gate))

	failures[1].In = append(failures[1].In, StringScalar("mutated"))
	*failures[1].Min = 99
	assert.Equal(t, int64(3), *gate["level"].Min, "failures hold copies of the gate")
}

func FuzzDiagnose(f *testing.F) {
	for _, seed := range []string{
		"",
		"return {}",
		hook("\tctx.player.bag:take(items.pelte, 1)\n\treturn pages.thanks"),
		hook("\tctx.player."),
		"local s = \"😀\"\r\nreturn items.",
		"return coroutine.create(math.random)",
	} {
		f.Add(seed)
	}
	context := exampleContext(f)
	f.Fuzz(func(t *testing.T, source string) {
		diagnosis, err := Diagnose([]byte(source), context, DiagnoseOptions{Semantic: SemanticOptions{MaxSteps: 200_000}})
		if err != nil {
			require.ErrorIs(t, err, ErrSourceNotUTF8)
			return
		}
		again, err := Diagnose([]byte(source), context, DiagnoseOptions{Semantic: SemanticOptions{MaxSteps: 200_000}})
		require.NoError(t, err)
		require.Equal(t, diagnosis.Diagnostics, again.Diagnostics)
		if diagnosis.Syntax == nil {
			require.Len(t, diagnosis.Diagnostics, 1)
			return
		}
		sourceMap := diagnosis.Syntax.SourceMap()
		for _, diagnostic := range diagnosis.Diagnostics {
			converted, err := sourceMap.SpanToRange(diagnostic.Span)
			require.NoError(t, err)
			require.Equal(t, converted, diagnostic.Range)
			_, err = json.Marshal(diagnostic)
			require.NoError(t, err)
		}
	})
}

func BenchmarkDiagnose(b *testing.B) {
	context := exampleContext(b)
	var builder strings.Builder
	builder.WriteString("local npc = {}\n")
	for index := 0; builder.Len() < 16000; index++ {
		fmt.Fprintf(&builder, "local function helper%d(ctx, option)\n\tlocal bag = ctx.player.bag\n\tbag:take(items.pelt, ctx.params.pelts)\n\tif option == options.hand_over then\n\t\treturn pages.thanks\n\tend\n\treturn pages.end_conversation\nend\n", index)
	}
	builder.WriteString("function npc.on_option_chosen(ctx, option)\n\treturn helper0(ctx, option)\nend\nreturn npc\n")
	source := []byte(builder.String())
	require.LessOrEqual(b, len(source), 16384)
	b.ReportAllocs()
	for b.Loop() {
		diagnosis, err := Diagnose(source, context, DiagnoseOptions{})
		if err != nil || len(diagnosis.Diagnostics) != 0 {
			b.Fatalf("unexpected result: %v %v", err, renderDiagnostics(diagnosis.Diagnostics))
		}
	}
}
