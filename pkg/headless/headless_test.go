package headless_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
)

const hook = "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n  ctx.player.bag:take(items.pelte, 1)\n  return pages.thanks\nend\nreturn npc\n"

func exampleContext(t testing.TB) *analysis.ValidatedContext {
	t.Helper()
	profileJSON, err := os.ReadFile("../analysis/examples/profile.json")
	require.NoError(t, err)
	profile, err := analysis.LoadProfile(profileJSON)
	require.NoError(t, err)
	contextJSON, err := os.ReadFile("../analysis/examples/context.json")
	require.NoError(t, err)
	documentContext, err := profile.LoadContext(contextJSON)
	require.NoError(t, err)
	return documentContext
}

func query(t testing.TB, name string) headless.Query {
	t.Helper()
	found, ok := headless.Lookup(name)
	require.True(t, ok, name)
	return found
}

func encode(t testing.TB, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func TestQueriesAreNamedOnceAndFoundByName(t *testing.T) {
	names := map[string]bool{}
	for _, listed := range headless.Queries() {
		assert.NotEmpty(t, listed.Summary, listed.Name)
		assert.NotEmpty(t, listed.Method, listed.Name)
		assert.False(t, names[listed.Name], "%s is listed twice", listed.Name)
		names[listed.Name] = true
		found, ok := headless.Lookup(listed.Name)
		require.True(t, ok)
		assert.Equal(t, listed.Method, found.Method)
	}
	assert.Equal(t, map[string]bool{
		"complete": true, "inline-completion": true, "hover": true, "signature-help": true, "diagnose": true, "code-actions": true,
		"semantic-tokens": true, "document-symbols": true, "definition": true, "references": true,
		"highlight": true, "prepare-rename": true, "rename": true, "symbol-references": true,
		"symbol-at-position":     true,
		"prepare-call-hierarchy": true, "incoming-calls": true, "outgoing-calls": true,
		"folding-ranges": true, "selection-ranges": true, "inlay-hints": true,
		"format": true, "format-range": true, "format-ranges": true, "format-on-type": true,
	}, names)
	_, ok := headless.Lookup("reformat")
	assert.False(t, ok)

	// The list is a copy: a caller cannot change what Lookup finds.
	headless.Queries()[0].Name = "changed"
	assert.Equal(t, "complete", headless.Queries()[0].Name)
	query(t, "rename").Arguments[0].Name = "changed"
	assert.Equal(t, "newName", query(t, "rename").Arguments[0].Name)
}

// Each answer is the encoding of the value pkg/analysis returns under the
// options of a snippet-capable Markdown client. There is no other
// implementation to drift from it.
func TestAnswersEncodeTheValuesOfTheAnalysis(t *testing.T) {
	documentContext := exampleContext(t)
	diagnosis, err := analysis.Diagnose([]byte(hook), documentContext, analysis.DiagnoseOptions{})
	require.NoError(t, err)
	markdown := analysis.MarkupMarkdown

	for _, offset := range []int{0, strings.Index(hook, "take") + 2, strings.Index(hook, "items.pelte"), strings.Index(hook, "pelte") + 2, len(hook)} {
		input := headless.Input{Source: []byte(hook), Offset: offset, Context: documentContext}

		list, err := diagnosis.View.Completion(offset, analysis.CompletionOptions{SnippetSupport: true, DocumentationFormat: markdown, MaxItems: analysis.DefaultMaxCompletionItems})
		require.NoError(t, err)
		answer, err := query(t, "complete").Answer(input)
		require.NoError(t, err)
		assert.Equal(t, encode(t, list), string(answer))

		hover, err := diagnosis.View.Hover(offset, analysis.HoverOptions{ContentFormat: markdown})
		require.NoError(t, err)
		answer, err = query(t, "hover").Answer(input)
		require.NoError(t, err)
		assert.Equal(t, encode(t, hover), string(answer))

		help, err := diagnosis.View.SignatureHelp(offset, analysis.SignatureHelpOptions{DocumentationFormat: markdown, LabelOffsetSupport: true})
		require.NoError(t, err)
		answer, err = query(t, "signature-help").Answer(input)
		require.NoError(t, err)
		assert.Equal(t, encode(t, help), string(answer))

		answer, err = query(t, "diagnose").Answer(input)
		require.NoError(t, err)
		assert.Equal(t, encode(t, diagnosis.Diagnostics), string(answer))

		for given, named := range map[string]string{"": headless.DefaultURI, "uzirworld-script:/wolf-hunt": "uzirworld-script:/wolf-hunt"} {
			actions, err := diagnosis.View.CodeActions(analysis.CodeActionOptions{
				URI: named, Span: analysis.Span{Start: offset, End: offset}, Diagnostics: diagnosis.Diagnostics,
			})
			require.NoError(t, err)
			input.URI = given
			answer, err = query(t, "code-actions").Answer(input)
			require.NoError(t, err)
			assert.Equal(t, encode(t, actions), string(answer))
		}
	}
}

// The code actions at an offset are the fixes for the diagnostics the
// source has there now, and applying one removes its finding.
func TestCodeActionsFixTheFindingAtTheCursor(t *testing.T) {
	documentContext := exampleContext(t)
	ask := func(source string, offset int) []analysis.TextEdit {
		answer, err := query(t, "code-actions").Answer(headless.Input{Source: []byte(source), Offset: offset, Context: documentContext})
		require.NoError(t, err)
		var actions []struct {
			Title string `json:"title"`
			Edit  struct {
				Changes map[string][]analysis.TextEdit `json:"changes"`
			} `json:"edit"`
		}
		require.NoError(t, json.Unmarshal(answer, &actions))
		require.NotNil(t, actions, "no action is an empty array")
		if len(actions) == 0 {
			return nil
		}
		require.Len(t, actions, 1)
		require.Len(t, actions[0].Edit.Changes[headless.DefaultURI], 1)
		return actions[0].Edit.Changes[headless.DefaultURI]
	}
	assert.Empty(t, ask(hook, 0))
	assert.Empty(t, ask(hook, strings.Index(hook, "take")))

	edits := ask(hook, strings.Index(hook, "pelte")+2)
	require.Len(t, edits, 1)
	sourceMap, err := analysis.NewSourceMap([]byte(hook))
	require.NoError(t, err)
	span, err := sourceMap.RangeToSpan(edits[0].Range)
	require.NoError(t, err)
	fixed := hook[:span.Start] + edits[0].NewText + hook[span.End:]
	assert.Equal(t, strings.Replace(hook, "pelte", "pelt", 1), fixed)
	answer, err := query(t, "diagnose").Answer(headless.Input{Source: []byte(fixed), Context: documentContext})
	require.NoError(t, err)
	assert.Equal(t, "[]", string(answer))
}

func TestNoResultIsNullAndNoFindingIsAnEmptyArray(t *testing.T) {
	input := headless.Input{Source: []byte("local npc = {}\nreturn npc\n"), Context: exampleContext(t)}

	answer, err := query(t, "hover").Answer(input)
	require.NoError(t, err)
	assert.Equal(t, "null", string(answer))

	answer, err = query(t, "signature-help").Answer(input)
	require.NoError(t, err)
	assert.Equal(t, "null", string(answer))

	answer, err = query(t, "diagnose").Answer(input)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(answer))

	answer, err = query(t, "complete").Answer(headless.Input{Source: []byte("-- note"), Offset: 7, Context: exampleContext(t)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"isIncomplete":false,"items":[]}`, string(answer))
}

func TestInvalidInputIsRejectedWithItsReason(t *testing.T) {
	documentContext := exampleContext(t)
	source := []byte("local wolf = \"🐺\"\nreturn {}\n")
	emoji := strings.Index(string(source), "🐺")
	cases := []struct {
		name   string
		input  headless.Input
		reason error
	}{
		{"past the end", headless.Input{Source: source, Offset: len(source) + 1, Context: documentContext}, analysis.ErrOffsetOutOfBounds},
		{"negative", headless.Input{Source: source, Offset: -1, Context: documentContext}, analysis.ErrOffsetOutOfBounds},
		{"inside a rune", headless.Input{Source: source, Offset: emoji + 2, Context: documentContext}, analysis.ErrOffsetInsideRune},
		{"not UTF-8", headless.Input{Source: []byte("return \"\xff\""), Context: documentContext}, analysis.ErrSourceNotUTF8},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			for _, name := range []string{"complete", "hover", "signature-help"} {
				answer, err := query(t, name).Answer(testCase.input)
				require.ErrorIs(t, err, headless.ErrInvalidInput, name)
				require.ErrorIs(t, err, testCase.reason, name)
				assert.Nil(t, answer)
			}
		})
	}

	// A query about the whole document has no offset to reject.
	answer, err := query(t, "diagnose").Answer(headless.Input{Source: source, Offset: -1, Context: documentContext})
	require.NoError(t, err)
	assert.Equal(t, "[]", string(answer))
	_, err = query(t, "diagnose").Answer(headless.Input{Source: []byte("\xff"), Context: documentContext})
	require.ErrorIs(t, err, headless.ErrInvalidInput)

	// The end of the source is a cursor position like any other.
	_, err = query(t, "complete").Answer(headless.Input{Source: source, Offset: len(source), Context: documentContext})
	require.NoError(t, err)

	_, err = headless.Query{Name: "format"}.Answer(headless.Input{Source: source, Context: documentContext})
	require.ErrorIs(t, err, headless.ErrInvalidInput)

	// A missing context is a defect of the calling program, not of its input.
	_, err = query(t, "diagnose").Answer(headless.Input{Source: source})
	require.Error(t, err)
	assert.NotErrorIs(t, err, headless.ErrInvalidInput)
}

// The example profile lowers the source limit to 16384 bytes. Text over it
// is diagnosed as a whole and never analyzed, so it has no cursor to ask
// about, and no query answers from a truncated prefix.
func TestSourceOverTheActiveLimitIsNeverAnalyzed(t *testing.T) {
	documentContext := exampleContext(t)
	source := []byte(strings.Repeat("-- padding\n", 1500))
	require.Greater(t, len(source), 16384)

	answer, err := query(t, "diagnose").Answer(headless.Input{Source: source, Context: documentContext})
	require.NoError(t, err)
	assert.Equal(t, encode(t, []analysis.Diagnostic{analysis.SourceLimitDiagnostic(16384, len(source))}), string(answer))

	for _, name := range []string{"complete", "hover", "signature-help", "definition", "highlight", "semantic-tokens", "document-symbols"} {
		_, err := query(t, name).Answer(headless.Input{Source: source, Offset: 3, URI: documentURI, Context: documentContext})
		require.ErrorIs(t, err, headless.ErrInvalidInput, name)
		require.ErrorContains(t, err, "over the limit of 16384 bytes", name)
	}
	_, err = query(t, "symbol-references").Answer(headless.Input{
		Source: source, URI: documentURI, Arguments: headless.Arguments{"set": "items", "name": "pelt"}, Context: documentContext,
	})
	require.ErrorIs(t, err, headless.ErrInvalidInput)
	require.ErrorContains(t, err, "over the limit of 16384 bytes")

	// A host that raises nothing but lowers its own ceiling gets the same
	// treatment from the limit it passed.
	answer, err = query(t, "diagnose").Answer(headless.Input{
		Source: []byte("return 1"), Context: documentContext, Limits: analysis.DiagnoseOptions{MaxSourceBytes: 4},
	})
	require.NoError(t, err)
	assert.Equal(t, encode(t, []analysis.Diagnostic{analysis.SourceLimitDiagnostic(4, 8)}), string(answer))
}

// The capabilities are what make a language server negotiate the options
// the headless queries use. They must not ask for related information,
// which would add a member the headless diagnostics cannot carry.
func TestClientCapabilitiesAnnounceTheHeadlessClient(t *testing.T) {
	encoded := encode(t, headless.ClientCapabilities())
	assert.JSONEq(t, `{"textDocument":{
		"completion":{"completionItem":{"snippetSupport":true,"documentationFormat":["markdown","plaintext"]}},
		"inlineCompletion":{},
		"hover":{"contentFormat":["markdown","plaintext"]},
		"signatureHelp":{"signatureInformation":{"documentationFormat":["markdown","plaintext"],"parameterInformation":{"labelOffsetSupport":true}}},
		"documentSymbol":{"hierarchicalDocumentSymbolSupport":true},
		"rangeFormatting":{"rangesSupport":true},
		"rename":{"prepareSupport":true}
	}}`, encoded)

	changed := headless.ClientCapabilities()
	changed["textDocument"] = nil
	assert.Equal(t, encoded, encode(t, headless.ClientCapabilities()))
}

const documentURI = "uzirworld-script:/wolf-hunt"

const navigated = "local npc = {}\nlocal function helper(bag)\n  return bag:take(items.pelt, 1)\nend\n" +
	"function npc.on_option_chosen(ctx, option)\n  helper(ctx.player.bag)\n  return pages.thanks\nend\nreturn npc\n"

// The navigation queries are the encodings of the analysis too, each with
// the URI and the arguments it was given.
func TestNavigationAnswersEncodeTheValuesOfTheAnalysis(t *testing.T) {
	documentContext := exampleContext(t)
	diagnosis, err := analysis.Diagnose([]byte(navigated), documentContext, analysis.DiagnoseOptions{})
	require.NoError(t, err)
	view := diagnosis.View
	offset := strings.Index(navigated, "helper(ctx")
	input := func(arguments headless.Arguments) headless.Input {
		return headless.Input{Source: []byte(navigated), Offset: offset, URI: documentURI, Arguments: arguments, Context: documentContext}
	}

	answer, err := query(t, "semantic-tokens").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, encode(t, view.SemanticTokens()), string(answer))

	answer, err = query(t, "document-symbols").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, encode(t, view.DocumentSymbols()), string(answer))

	definition, err := view.Definition(offset, documentURI)
	require.NoError(t, err)
	require.NotNil(t, definition)
	answer, err = query(t, "definition").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, encode(t, definition), string(answer))

	for _, includeDeclaration := range []bool{false, true} {
		references, err := view.References(offset, analysis.ReferenceOptions{URI: documentURI, IncludeDeclaration: includeDeclaration})
		require.NoError(t, err)
		require.Len(t, references, map[bool]int{false: 1, true: 2}[includeDeclaration])
		answer, err = query(t, "references").Answer(input(headless.Arguments{"includeDeclaration": includeDeclaration}))
		require.NoError(t, err)
		assert.Equal(t, encode(t, references), string(answer))
	}
	// The optional argument defaults to false.
	withoutDeclaration, err := query(t, "references").Answer(input(headless.Arguments{"includeDeclaration": false}))
	require.NoError(t, err)
	answer, err = query(t, "references").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, string(withoutDeclaration), string(answer))

	highlights, err := view.DocumentHighlights(offset)
	require.NoError(t, err)
	answer, err = query(t, "highlight").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, encode(t, highlights), string(answer))

	prepared, err := view.PrepareRename(offset)
	require.NoError(t, err)
	answer, err = query(t, "prepare-rename").Answer(input(nil))
	require.NoError(t, err)
	assert.Equal(t, encode(t, prepared), string(answer))

	edit, err := view.Rename(offset, analysis.RenameOptions{URI: documentURI, NewName: "grab"})
	require.NoError(t, err)
	answer, err = query(t, "rename").Answer(input(headless.Arguments{"newName": "grab"}))
	require.NoError(t, err)
	assert.Equal(t, encode(t, edit), string(answer))
	assert.Contains(t, string(answer), `{"changes":{"uzirworld-script:/wolf-hunt":[`)

	symbols, err := view.SymbolReferences(documentURI, "items", "pelt")
	require.NoError(t, err)
	require.Len(t, symbols, 1)
	answer, err = query(t, "symbol-references").Answer(input(headless.Arguments{"set": "items", "name": "pelt"}))
	require.NoError(t, err)
	assert.Equal(t, encode(t, symbols), string(answer))
}

func TestArgumentsAreCheckedBeforeAnything(t *testing.T) {
	documentContext := exampleContext(t)
	offset := strings.Index(navigated, "helper(ctx")
	cases := []struct {
		name, query string
		input       headless.Input
		reason      string
	}{
		{"an undeclared argument", "hover", headless.Input{Arguments: headless.Arguments{"newName": "x"}}, `hover takes no argument "newName"`},
		{"a missing required argument", "rename", headless.Input{URI: documentURI}, `rename needs the argument "newName"`},
		{"a string where a boolean belongs", "references", headless.Input{URI: documentURI, Arguments: headless.Arguments{"includeDeclaration": "yes"}}, `argument "includeDeclaration" must be a boolean`},
		{"a number where a string belongs", "rename", headless.Input{URI: documentURI, Arguments: headless.Arguments{"newName": 3}}, `argument "newName" must be a string`},
		{"one of two required arguments", "symbol-references", headless.Input{URI: documentURI, Arguments: headless.Arguments{"set": "items"}}, `symbol-references needs the argument "name"`},
		{"a rename the analysis rejects", "rename", headless.Input{URI: documentURI, Arguments: headless.Arguments{"newName": "npc"}}, "would change what the name at line 5"},
		{"a name that is no identifier", "rename", headless.Input{URI: documentURI, Arguments: headless.Arguments{"newName": "two words"}}, "is not a valid name"},
		{"an unknown symbol set", "symbol-references", headless.Input{URI: documentURI, Arguments: headless.Arguments{"set": "weapons", "name": "pelt"}}, `unknown symbol set: "weapons"`},
		{"an empty symbol name", "symbol-references", headless.Input{URI: documentURI, Arguments: headless.Arguments{"set": "items", "name": ""}}, "the symbol name is empty"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := testCase.input
			input.Source, input.Offset, input.Context = []byte(navigated), offset, documentContext
			answer, err := query(t, testCase.query).Answer(input)
			require.ErrorIs(t, err, headless.ErrInvalidInput)
			require.ErrorContains(t, err, testCase.reason)
			assert.Nil(t, answer)
		})
	}

	// A query that does not name the document ignores a URI it is given.
	_, err := query(t, "highlight").Answer(headless.Input{Source: []byte(navigated), Offset: offset, URI: documentURI, Context: documentContext})
	require.NoError(t, err)
}

func TestDecodeArgumentsReadsOneStrictObject(t *testing.T) {
	rename := query(t, "rename")
	arguments, err := rename.DecodeArguments([]byte(` {"newName": "total"} `))
	require.NoError(t, err)
	assert.Equal(t, headless.Arguments{"newName": "total"}, arguments)

	references := query(t, "references")
	arguments, err = references.DecodeArguments([]byte(`{"includeDeclaration": true}`))
	require.NoError(t, err)
	assert.Equal(t, headless.Arguments{"includeDeclaration": true}, arguments)
	for _, empty := range [][]byte{nil, []byte("  "), []byte("{}")} {
		arguments, err = references.DecodeArguments(empty)
		require.NoError(t, err)
		assert.Empty(t, arguments)
		assert.NotNil(t, arguments)
	}

	for data, reason := range map[string]string{
		`{"newName": "a", "newName": "b"}`: `argument "newName" is given twice`,
		`{"newName": "a"} {}`:              "content follows the arguments",
		`["total"]`:                        "the arguments must be a JSON object",
		`null`:                             "the arguments must be a JSON object",
		`{"newName": 3}`:                   `argument "newName" must be a string`,
		`{"newName": null}`:                `argument "newName" must be a string`,
		`{"newName": "a", "other": 1}`:     `rename takes no argument "other"`,
		`{}`:                               `rename needs the argument "newName"`,
		``:                                 `rename needs the argument "newName"`,
		`{"newName": `:                     "invalid input",
	} {
		_, err := rename.DecodeArguments([]byte(data))
		require.ErrorIs(t, err, headless.ErrInvalidInput, data)
		require.ErrorContains(t, err, reason, data)
	}

	// An integer argument takes a JSON number without a fraction.
	sized := headless.Query{Name: "sized", Arguments: []headless.Argument{{Name: "tabSize", Flag: "tab-size", Kind: headless.ArgumentInteger}}}
	arguments, err = sized.DecodeArguments([]byte(`{"tabSize": 4}`))
	require.NoError(t, err)
	assert.Equal(t, 4, arguments.Integer("tabSize"))
	assert.Equal(t, 0, headless.Arguments{}.Integer("tabSize"))
	for _, data := range []string{`{"tabSize": 4.5}`, `{"tabSize": "4"}`, `{"tabSize": 1e2}`, `{"tabSize": 99999999999999999999}`} {
		_, err = sized.DecodeArguments([]byte(data))
		require.ErrorContains(t, err, `argument "tabSize" must be an integer`, data)
	}
}

func TestRequestParamsPlaceArgumentsWhereTheRequestTakesThem(t *testing.T) {
	sourceMap, err := analysis.NewSourceMap([]byte(navigated))
	require.NoError(t, err)
	offset := strings.Index(navigated, "helper(ctx")
	for name, testCase := range map[string]struct {
		arguments headless.Arguments
		expected  string
	}{
		"hover":              {nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"position":{"line":5,"character":2}}`},
		"semantic-tokens":    {nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"}}`},
		"document-symbols":   {nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"}}`},
		"references":         {headless.Arguments{"includeDeclaration": true}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"position":{"line":5,"character":2},"context":{"includeDeclaration":true}}`},
		"prepare-rename":     {nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"position":{"line":5,"character":2}}`},
		"rename":             {headless.Arguments{"newName": "grab"}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"position":{"line":5,"character":2},"newName":"grab"}`},
		"symbol-references":  {headless.Arguments{"set": "items", "name": "pelt"}, `{"uri":"uzirworld-script:/wolf-hunt","set":"items","name":"pelt"}`},
		"symbol-at-position": {nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"position":{"line":5,"character":2}}`},
	} {
		params, err := query(t, name).RequestParams(documentURI, sourceMap, offset, testCase.arguments)
		require.NoError(t, err, name)
		assert.JSONEq(t, testCase.expected, encode(t, params), name)
	}

	// The request always states includeDeclaration, as the protocol requires.
	params, err := query(t, "references").RequestParams(documentURI, sourceMap, offset, nil)
	require.NoError(t, err)
	assert.Contains(t, encode(t, params), `"context":{"includeDeclaration":false}`)

	params, err = query(t, "diagnose").RequestParams(documentURI, nil, 0, nil)
	require.NoError(t, err)
	assert.Nil(t, params, "diagnostics are published, not requested")

	_, err = query(t, "rename").RequestParams(documentURI, sourceMap, offset, nil)
	require.ErrorIs(t, err, headless.ErrInvalidInput)

	// A position is the place of a byte offset, so one that is no place in
	// the source has no request.
	for _, outside := range []int{-1, len(navigated) + 1} {
		_, err = query(t, "hover").RequestParams(documentURI, sourceMap, outside, nil)
		require.ErrorIs(t, err, headless.ErrInvalidInput)
	}
	_, err = query(t, "hover").RequestParams(documentURI, nil, 0, nil)
	require.ErrorIs(t, err, headless.ErrInvalidInput)
}

// Every declared argument must be usable as a command line flag next to
// the flags every query has.
func TestDeclaredArgumentsAreWellFormed(t *testing.T) {
	reserved := map[string]bool{"json": true, "profile": true, "context": true, "offset": true, "uri": true, "help": true, "h": true}
	for _, listed := range headless.Queries() {
		names, flags := map[string]bool{}, map[string]bool{}
		for _, argument := range listed.Arguments {
			assert.NotEmpty(t, argument.Name, listed.Name)
			assert.Regexp(t, `^[a-z][a-z0-9]*(-[a-z0-9]+)*$`, argument.Flag, listed.Name)
			assert.NotEmpty(t, argument.Summary, listed.Name)
			assert.Contains(t, []headless.ArgumentKind{
				headless.ArgumentString, headless.ArgumentBoolean, headless.ArgumentInteger,
				headless.ArgumentOffset, headless.ArgumentOffsets,
			}, argument.Kind)
			assert.False(t, reserved[argument.Flag], "%s: --%s is taken", listed.Name, argument.Flag)
			assert.False(t, names[argument.Name] || flags[argument.Flag], "%s declares %s twice", listed.Name, argument.Name)
			names[argument.Name], flags[argument.Flag] = true, true
		}
	}
}
