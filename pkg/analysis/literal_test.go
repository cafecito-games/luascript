package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiteralDeclarationsAgreeInGoJSONAndSchemas(t *testing.T) {
	choice := OptionalType(UnionType(LiteralType(""), LiteralType("it's\nready"), LiteralType("🌟")))
	const wire = `{"optional":{"union":[{"literal":""},{"literal":"it's\nready"},{"literal":"🌟"}]}}`
	encoded, err := json.Marshal(choice)
	require.NoError(t, err)
	assert.JSONEq(t, wire, string(encoded))
	require.Equal(t, TypeKindLiteral, choice.Optional.Union[0].Kind())
	assert.Equal(t, `""`, choice.Optional.Union[0].String())

	profileJSON := []byte(`{"schema_version":1,"types":{"Actor":{}},"globals":{"state":{"type":` + wire + `}}}`)
	contextJSON := []byte(`{"schema_version":1,"fields":{"Actor":{"state":{"type":` + wire + `}}}}`)
	assert.True(t, loadSchema(t, ProfileSchema()).accepts(decodeLoose(t, profileJSON)))
	assert.True(t, loadSchema(t, DocumentContextSchema()).accepts(decodeLoose(t, contextJSON)))
	profile, err := LoadProfile(profileJSON)
	require.NoError(t, err)
	doc, err := profile.LoadContext(contextJSON)
	require.NoError(t, err)
	assert.Equal(t, choice, profile.Profile().Globals["state"].Type)
	assert.Equal(t, choice, doc.Context().Fields["Actor"]["state"].Type)

	input := profile.Profile()
	input.Globals["state"] = Global{Type: choice}
	validated, err := ValidateProfile(input)
	require.NoError(t, err)
	*choice.Optional.Union[1].Literal = "changed"
	*validated.Profile().Globals["state"].Type.Optional.Union[1].Literal = "also changed"
	assert.Equal(t, profile.Profile(), validated.Profile())
}

func TestInvalidLiteralDeclarationsHavePathsAndReasons(t *testing.T) {
	schema := loadSchema(t, ProfileSchema())
	for _, tc := range []struct{ wire, path, reason string }{
		{`{"literal":null}`, ".literal", "string"},
		{`{"literal":true}`, ".literal", "string"},
		{`{"literal":["a","b"]}`, ".literal", "string"},
		{`{"literal":"x","optional":"string"}`, "", "exactly one"},
		{`{"union":[{"literal":"a"},{"literal":"\u0061"}]}`, ".union[1]", `duplicate union alternative "a"`},
	} {
		data := []byte(`{"schema_version":1,"globals":{"value":{"type":` + tc.wire + `}}}`)
		_, err := LoadProfile(data)
		requireValidationError(t, err, "profile", "$.globals.value.type"+tc.path, tc.reason)
		assert.False(t, schema.accepts(decodeLoose(t, data)))
	}
	for _, tc := range []struct {
		expression   Type
		path, reason string
	}{
		{Type{Name: TypeString, Literal: new("a")}, "", "exactly one"},
		{LiteralType("\xff"), ".literal", "valid UTF-8"},
		{UnionType(LiteralType(""), LiteralType("")), ".union[1]", "duplicate union alternative"},
	} {
		_, err := ValidateProfile(Profile{SchemaVersion: 1, Globals: map[string]Global{"value": {Type: tc.expression}}})
		requireValidationError(t, err, "profile", "$.globals.value.type"+tc.path, tc.reason)
	}
}

func literalContext(t *testing.T, stance Type) *ValidatedContext {
	t.Helper()
	status := UnionType(LiteralType("success"), LiteralType("failure"), LiteralType("running"))
	profile, err := ValidateProfile(Profile{
		SchemaVersion: 1,
		Globals: map[string]Global{
			"order":  {Type: FunctionType(Signature{Params: []Parameter{{Name: "stance", Type: stance}}})},
			"say":    {Type: FunctionType(Signature{Params: []Parameter{{Name: "text", Type: NamedType(TypeString)}}})},
			"status": {Type: status},
			"ready":  {Type: LiteralType("success")},
			"input":  {Type: NamedType(TypeString)},
		},
		Chunk: &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
			"tick": {Params: []Parameter{{Name: "stance", Type: stance}}, Returns: []Type{status}},
		}},
	})
	require.NoError(t, err)
	context, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	return context
}

func tick(body string) string {
	return "local m = {}\nfunction m.tick(s)\n" + body + "\nend\nreturn m\n"
}

func TestMatchingUsesDecodedLuaValuesThroughAliases(t *testing.T) {
	context := literalContext(t, UnionType(LiteralType("hold"), LiteralType("go")))
	source := tick(`
local a = "h\x6fld"
local b = (a)
order(b)
order('g\111')
order([[hold]])
order([=[
go]=])
say('hello')
say(ready)
say(status)
if s == 'h\u{6f}ld' then return "succ\z
    ess" end
if 'go' ~= s then return 'failure' end
return [[running]]`)
	assert.Empty(t, diagnose(t, context, source))
	view, _ := analyzeSource(t, context, source)
	for _, text := range []string{`"h\x6fld"`, "(a)", "[[hold]]", `'h\u{6f}ld'`} {
		value := view.ValueOf(expressionAt(t, view, text))
		assert.Equal(t, TypeString, value.String(), "source strings keep their primitive type")
		literal, known := value.StringLiteral()
		require.True(t, known)
		assert.Equal(t, "hold", literal)
	}

	for _, body := range []string{
		`order(input) return input`,
		`order("b" .. "ad") return s .. "!"`,
		`local x = "bad" if input then x = "hold" end order(x) return status`,
		`if s == input then order(s) end return ready`,
		`if "not" == "equal" then order("go") end return "success"`,
	} {
		assert.Empty(t, diagnose(t, context, tick(body)), body)
	}
}

func TestLiteralMismatchReportsTheExpectedSetAtEachUse(t *testing.T) {
	context := literalContext(t, UnionType(LiteralType("hold"), LiteralType("go")))
	source := tick(`local wrong = "su\099cesz"
order("succesz")
order(wrong)
if 'hld' ~= s then return wrong end
return "succesz"`)
	diagnostics := diagnose(t, context, source)
	require.Len(t, diagnostics, 5)
	for i, tc := range []struct {
		code                         DiagnosticCode
		underlined, expected, actual string
	}{
		{CodeArgumentType, `"succesz"`, `union("hold", "go")`, `"succesz"`},
		{CodeArgumentType, "wrong", `union("hold", "go")`, `"succesz"`},
		{CodeComparisonType, `'hld'`, `union("hold", "go")`, `"hld"`},
		{CodeReturnType, "wrong", `union("success", "failure", "running")`, `"succesz"`},
		{CodeReturnType, `"succesz"`, `union("success", "failure", "running")`, `"succesz"`},
	} {
		got := diagnostics[i]
		assert.Equal(t, tc.code, got.Code)
		assert.Equal(t, tc.underlined, underlined(t, source, got))
		assert.Contains(t, got.Message, tc.expected+", got "+tc.actual)
	}
}

func TestLiteralAssignabilityPreservesStringAndSymbolBoundaries(t *testing.T) {
	want := UnionType(LiteralType("yes"), LiteralType("no"))
	for _, tc := range []struct {
		actual, expected Type
		want             verdict
	}{
		{LiteralType("yes"), want, verdictCompatible},
		{LiteralType("Yes"), want, verdictMismatch},
		{want, NamedType(TypeString), verdictCompatible},
		{NamedType(TypeString), want, verdictUnknown},
		{LiteralType("yes"), SymbolType("answers"), verdictMismatch},
		{SymbolType("answers"), want, verdictMismatch},
		{NamedType(TypeNil), OptionalType(want), verdictCompatible},
		{LiteralType("maybe"), OptionalType(want), verdictMismatch},
		{LiteralType("maybe"), UnionType(want, NamedType(TypeString)), verdictCompatible},
		{UnionType(LiteralType("yes"), LiteralType("maybe")), want, verdictUnknown},
		{UnionType(LiteralType("a"), LiteralType("b")), want, verdictMismatch},
	} {
		assert.Equal(t, tc.want, typeAssignability(tc.actual, tc.expected), "%s as %s", tc.actual, tc.expected)
	}
}

func TestLiteralTypesKeepStringMembersAndOperators(t *testing.T) {
	context := literalContext(t, UnionType(LiteralType("hold"), LiteralType("go")))
	for _, name := range []string{"ready", "s", "status"} {
		method := name + ":upper()"
		length := "#" + name
		view, _ := analyzeSource(t, context, tick("local a = "+method+"\nlocal b = "+length+"\nreturn ready"))
		member, ok := view.MemberOf(expressionAt(t, view, method))
		require.True(t, ok)
		require.Equal(t, MemberResolved, member.Status)
		assert.Equal(t, "string.upper", member.Member.Path())
		assert.Equal(t, TypeInteger, valueText(view, expressionAt(t, view, length)))
		list := completeAt(t, context, tick(name+":▮"), CompletionOptions{})
		assert.Contains(t, completionLabels(list), "upper")
	}
}

func TestCompletionOffersLiteralChoicesAndReplacesTheirWholeToken(t *testing.T) {
	context := literalContext(t, OptionalType(UnionType(LiteralType("hold"), LiteralType("go"), OptionalType(LiteralType("hold")))))
	for _, tc := range []struct {
		source, fixed string
		choices       []string
	}{
		{`order("ho▮ld")`, `order("hold")`, []string{`"hold"`, `"go"`}},
		{`order('h▮')`, `order('hold')`, []string{`'hold'`, `'go'`}},
		{`order("▮`, `order("hold"`, []string{`"hold"`, `"go"`}},
		{`order("h▮); say(input)`, `order("hold"); say(input)`, []string{`"hold"`, `"go"`}},
		{`order('▮, 2)`, `order('hold', 2)`, []string{`'hold'`, `'go'`}},
		{`order(▮"old")`, `order("hold")`, []string{`"hold"`, `"go"`}},
		{`order "h▮"`, `order "hold"`, []string{`"hold"`, `"go"`}},
		{`if s == 'h▮' then end`, `if s == 'hold' then end`, []string{`'hold'`, `'go'`}},
		{`if "▮" ~= s then end`, `if "hold" ~= s then end`, []string{`"hold"`, `"go"`}},
		{`return ("su▮")`, `return ("success")`, []string{`"success"`, `"failure"`, `"running"`}},
		{`return '▮`, `return 'success'`, []string{`'success'`, `'failure'`, `'running'`}},
	} {
		view, offset := analyzeSource(t, context, tick(tc.source))
		list, err := view.Completion(offset, CompletionOptions{})
		require.NoError(t, err)
		require.Equal(t, tc.choices, completionLabels(list), tc.source)
		replaced, err := view.CompletionRange(offset)
		require.NoError(t, err)
		for _, item := range list.Items {
			assert.Equal(t, CompletionKindEnumMember, item.Kind)
			assert.Equal(t, item.Label, item.TextEdit.NewText)
			assert.Equal(t, replaced, item.TextEdit.Range)
		}
		assert.Equal(t, tick(tc.fixed), applyEdits(t, view.Syntax().Source(), []TextEdit{list.Items[0].TextEdit}))
	}
	for _, body := range []string{"order(▮)", "if s == ▮ then end", "return ▮"} {
		list := completeAt(t, context, tick(body), CompletionOptions{})
		require.NotEmpty(t, list.Items)
		assert.Equal(t, CompletionKindEnumMember, list.Items[0].Kind)
	}
	assert.Empty(t, completeAt(t, context, tick(`say("h▮")`), CompletionOptions{}).Items)
}

func TestLiteralHoverAndSignatureHelpShowTheExpectedChoices(t *testing.T) {
	context := literalContext(t, UnionType(LiteralType("hold"), LiteralType("go")))
	view, offset := analyzeSource(t, context, tick(`order("h▮old")`))
	expected, ok := view.ExpectedAt(offset)
	require.True(t, ok)
	assert.Equal(t, ExpectedArgument, expected.Kind)
	hover, err := view.Hover(offset, HoverOptions{})
	require.NoError(t, err)
	require.NotNil(t, hover)
	assert.Equal(t, `union("hold", "go")`, hover.Contents.Value)
	help, err := view.SignatureHelp(offset, SignatureHelpOptions{})
	require.NoError(t, err)
	require.NotNil(t, help)
	assert.Equal(t, `order(stance: union("hold", "go")) -> ()`, help.Signatures[0].Label)
}

func TestLiteralFixesAreUniqueQuotedAndConfinedToTheSourceToken(t *testing.T) {
	context := literalContext(t, UnionType(LiteralType("don't"), LiteralType("think"), LiteralType("thank")))
	for _, tc := range []struct{ before, after string }{
		{`local a = "😊" order(('dont')) -- comment`, `local a = "😊" order(('don\'t')) -- comment`},
		{`order("thnik")`, `order("think")`},
		{`if s == [[dont]] then end`, `if s == "don't" then end`},
		{`return ("su\x63ess") -- comment`, `return ("success") -- comment`},
	} {
		source := tick(tc.before)
		if !strings.HasPrefix(tc.before, "return") {
			source = tick(tc.before + "\nreturn ready")
		}
		actions, diagnostics := actionsFor(t, context, source)
		require.Len(t, diagnostics, 1)
		require.Len(t, actions, 1, tc.before)
		assert.Equal(t, strings.Replace(source, tc.before, tc.after, 1), requireFixed(t, context, source, actions[0]))
	}
	for _, body := range []string{`order("thunk") return ready`, `local a = "succesz" return a`} {
		actions, diagnostics := actionsFor(t, context, tick(body))
		require.Len(t, diagnostics, 1)
		assert.Empty(t, actions)
	}
}

func TestLiteralCompletionEscapesArbitraryStringsAsLua(t *testing.T) {
	for _, value := range []string{"", "\"\\'\n\t", "🐺\u2028", "\x007\x1f", "$1}"} {
		context := literalContext(t, LiteralType(value))
		view, offset := analyzeSource(t, context, tick(`order('▮') return ready`))
		list, err := view.Completion(offset, CompletionOptions{SnippetSupport: true})
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		assert.Equal(t, InsertTextPlain, list.Items[0].InsertTextFormat)
		fixed := applyEdits(t, view.Syntax().Source(), []TextEdit{list.Items[0].TextEdit})
		assert.Empty(t, diagnose(t, context, fixed), fixed)
	}
}
