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
	assert.Equal(t, map[string]bool{"complete": true, "hover": true, "signature-help": true, "diagnose": true, "code-actions": true}, names)
	_, ok := headless.Lookup("format")
	assert.False(t, ok)

	// The list is a copy: a caller cannot change what Lookup finds.
	headless.Queries()[0].Name = "changed"
	assert.Equal(t, "complete", headless.Queries()[0].Name)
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

	for _, name := range []string{"complete", "hover", "signature-help"} {
		_, err := query(t, name).Answer(headless.Input{Source: source, Offset: 3, Context: documentContext})
		require.ErrorIs(t, err, headless.ErrInvalidInput, name)
		require.ErrorContains(t, err, "over the limit of 16384 bytes", name)
	}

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
		"hover":{"contentFormat":["markdown","plaintext"]},
		"signatureHelp":{"signatureInformation":{"documentationFormat":["markdown","plaintext"],"parameterInformation":{"labelOffsetSupport":true}}}
	}}`, encoded)

	changed := headless.ClientCapabilities()
	changed["textDocument"] = nil
	assert.Equal(t, encoded, encode(t, headless.ClientCapabilities()))
}
