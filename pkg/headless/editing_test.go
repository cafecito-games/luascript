package headless_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
)

const unformatted = "local npc = {}\nfunction npc.on_option_chosen( ctx,option )\n  local bag=ctx.player.bag\n" +
	"if option == options.hand_over then\nbag:take( items.pelt,1 )\n  end\n  return pages.thanks\nend\nreturn npc\n"

// The editing queries are the encodings of the analysis too, each with the
// places and options it was given.
func TestEditingAnswersEncodeTheValuesOfTheAnalysis(t *testing.T) {
	documentContext := exampleContext(t)
	diagnosis, err := analysis.Diagnose([]byte(unformatted), documentContext, analysis.DiagnoseOptions{})
	require.NoError(t, err)
	snapshot, view := diagnosis.Syntax, diagnosis.View
	answer := func(name string, offset int, arguments headless.Arguments) string {
		result, err := query(t, name).Answer(headless.Input{Source: []byte(unformatted), Offset: offset, Arguments: arguments, Context: documentContext})
		require.NoError(t, err, name)
		return string(result)
	}
	take, pelt := strings.Index(unformatted, "bag:take"), strings.Index(unformatted, "pelt")

	assert.Equal(t, encode(t, snapshot.FoldingRanges()), answer("folding-ranges", 0, nil))
	assert.NotEqual(t, "[]", answer("folding-ranges", 0, nil))

	selections, err := snapshot.SelectionRanges([]int{pelt, 0})
	require.NoError(t, err)
	assert.Equal(t, encode(t, selections), answer("selection-ranges", 0, headless.Arguments{"positions": []int{pelt, 0}}))

	hints, err := view.InlayHints(analysis.Span{Start: 0, End: len(unformatted)})
	require.NoError(t, err)
	require.Len(t, hints, 2)
	assert.Equal(t, encode(t, hints), answer("inlay-hints", 0, nil), "without a range the whole source is asked about")
	assert.Equal(t, encode(t, hints), answer("inlay-hints", 0, headless.Arguments{headless.InlayTypeHintsArgument: false}))
	mixed, err := view.InlayHintsWithOptions(analysis.Span{End: len(unformatted)}, analysis.InlayHintOptions{TypeHints: true})
	require.NoError(t, err)
	require.Len(t, mixed, 3)
	assert.Equal(t, encode(t, mixed), answer("inlay-hints", 0, headless.Arguments{headless.InlayTypeHintsArgument: true}))
	hints, err = view.InlayHints(analysis.Span{Start: pelt + 1, End: len(unformatted)})
	require.NoError(t, err)
	require.Len(t, hints, 1)
	assert.Equal(t, encode(t, hints), answer("inlay-hints", 0, headless.Arguments{"start": pelt + 1}))
	hints, err = view.InlayHints(analysis.Span{Start: 0, End: take})
	require.NoError(t, err)
	assert.Equal(t, "[]", encode(t, hints))
	assert.Equal(t, "[]", answer("inlay-hints", 0, headless.Arguments{"end": take}))

	for _, options := range []analysis.FormatOptions{{}, {TabSize: 8}, {InsertSpaces: true, TabSize: 2}} {
		arguments := func(further headless.Arguments) headless.Arguments {
			if options.InsertSpaces {
				further["insertSpaces"] = true
			}
			if options.TabSize != 0 {
				further["tabSize"] = options.TabSize
			}
			return further
		}
		edits, err := snapshot.Format(options)
		require.NoError(t, err)
		require.NotEmpty(t, edits)
		assert.Equal(t, encode(t, edits), answer("format", 0, arguments(headless.Arguments{})))

		edits, err = snapshot.FormatRange(analysis.Span{Start: take, End: take + 1}, options)
		require.NoError(t, err)
		require.NotEmpty(t, edits)
		assert.Equal(t, encode(t, edits), answer("format-range", 0, arguments(headless.Arguments{"start": take, "end": take + 1})))
		edits, err = snapshot.FormatRange(analysis.Span{Start: 0, End: len(unformatted)}, options)
		require.NoError(t, err)
		assert.Equal(t, encode(t, edits), answer("format-range", 0, arguments(headless.Arguments{})))

		edits, err = snapshot.FormatOnType(take, "\n", options)
		require.NoError(t, err)
		require.NotEmpty(t, edits)
		assert.Equal(t, encode(t, edits), answer("format-on-type", take, arguments(headless.Arguments{})), "a line feed is the typed text unless another is given")
		assert.Equal(t, encode(t, edits), answer("format-on-type", take, arguments(headless.Arguments{"ch": "\n"})))
		assert.Equal(t, "[]", answer("format-on-type", take, arguments(headless.Arguments{"ch": "x"})))
	}
}

func TestFormatOnTypeAnswersWithTheMissingEnd(t *testing.T) {
	source := "local npc = {}\nfunction npc.on_notice(ctx)\n\nreturn npc\n"
	offset := strings.Index(source, "\nreturn")
	result, err := query(t, "format-on-type").Answer(headless.Input{Source: []byte(source), Offset: offset, Context: exampleContext(t)})
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":0}},"newText":"\t"},
		{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":0}},"newText":"end\n"}
	]`, string(result))

	// Source that is not complete is never laid out as a whole.
	result, err = query(t, "format").Answer(headless.Input{Source: []byte(source), Context: exampleContext(t)})
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
}

func TestEditingInputIsCheckedAndRejectedWithItsReason(t *testing.T) {
	documentContext := exampleContext(t)
	limited := "do\nlocal count = 1\nend"
	cases := []struct {
		name, query string
		source      string
		input       headless.Input
		reason      string
	}{
		{"selection without offsets", "selection-ranges", unformatted, headless.Input{}, `selection-ranges needs the argument "positions"`},
		{"selection with an empty list", "selection-ranges", unformatted, headless.Input{Arguments: headless.Arguments{"positions": []int{}}}, `argument "positions" must be one or more offsets`},
		{"selection with one integer", "selection-ranges", unformatted, headless.Input{Arguments: headless.Arguments{"positions": 3}}, `argument "positions" must be one or more offsets`},
		{"selection past the end", "selection-ranges", unformatted, headless.Input{Arguments: headless.Arguments{"positions": []int{0, len(unformatted) + 1}}}, `argument "positions": byte offset is outside the source`},
		{"selection inside a character", "selection-ranges", "return \"é\"", headless.Input{Arguments: headless.Arguments{"positions": []int{9}}}, `argument "positions": byte offset is inside a UTF-8 sequence`},
		{"selection of too many offsets", "selection-ranges", unformatted, headless.Input{Arguments: headless.Arguments{"positions": make([]int, analysis.MaxSelectionRangePositions+1)}}, "over the limit of 1024"},
		{"selection in a chain deeper than the limit", "selection-ranges", "return " + strings.Repeat("a + ", 200) + "a", headless.Input{Arguments: headless.Arguments{"positions": []int{7}}}, "nests 202 ranges deep, over the limit of 128"},
		{"hints from a negative start", "inlay-hints", unformatted, headless.Input{Arguments: headless.Arguments{"start": -1}}, `argument "start": byte offset is outside the source`},
		{"hints with a text start", "inlay-hints", unformatted, headless.Input{Arguments: headless.Arguments{"start": "0"}}, `argument "start" must be an offset`},
		{"hints of a range that ends first", "inlay-hints", unformatted, headless.Input{Arguments: headless.Arguments{"start": 9, "end": 3}}, "span ends before it starts"},
		{"a range format that ends first", "format-range", unformatted, headless.Input{Arguments: headless.Arguments{"start": 9, "end": 3}}, "span ends before it starts"},
		{"a format with zero spaces", "format", unformatted, headless.Input{Arguments: headless.Arguments{"insertSpaces": true}}, "a tab size of 0; it must be from 1 to 16"},
		{"a format with too many spaces", "format", unformatted, headless.Input{Arguments: headless.Arguments{"insertSpaces": true, "tabSize": 17}}, "a tab size of 17"},
		{"a format with a negative tab size", "format-range", unformatted, headless.Input{Arguments: headless.Arguments{"tabSize": -1}}, "a tab size of -1"},
		{"a format with a text tab size", "format", unformatted, headless.Input{Arguments: headless.Arguments{"tabSize": "4"}}, `argument "tabSize" must be an integer`},
		{"an on-type format with bad options", "format-on-type", unformatted, headless.Input{Arguments: headless.Arguments{"insertSpaces": true, "tabSize": 0}}, "a tab size of 0"},
		{"an on-type format past the end", "format-on-type", unformatted, headless.Input{Offset: len(unformatted) + 1}, "byte offset is outside the source"},
		{"an on-type format with a numeric ch", "format-on-type", unformatted, headless.Input{Arguments: headless.Arguments{"ch": 10}}, `argument "ch" must be a string`},
		{"a format that outgrows the limit", "format", limited, headless.Input{Limits: analysis.DiagnoseOptions{MaxSourceBytes: len(limited)}}, "over the limit of 22 bytes"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := testCase.input
			input.Source, input.Context = []byte(testCase.source), documentContext
			answer, err := query(t, testCase.query).Answer(input)
			require.ErrorIs(t, err, headless.ErrInvalidInput)
			require.ErrorContains(t, err, testCase.reason)
			assert.Nil(t, answer)
		})
	}
}

func TestPlacesBecomePositionsInRequestParams(t *testing.T) {
	// "𝄞" is four bytes and two UTF-16 code units.
	source := "local clef = \"𝄞\" local a = 1\r\nreturn a"
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)
	second, last := strings.Index(source, "local a"), strings.Index(source, "return")
	for name, testCase := range map[string]struct {
		offset    int
		arguments headless.Arguments
		expected  string
	}{
		"folding-ranges":   {0, nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"}}`},
		"selection-ranges": {0, headless.Arguments{"positions": []int{last, second}}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"positions":[{"line":1,"character":0},{"line":0,"character":18}]}`},
		"inlay-hints":      {0, nil, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"range":{"start":{"line":0,"character":0},"end":{"line":1,"character":8}}}`},
		"format":           {0, headless.Arguments{"tabSize": 2, "insertSpaces": true}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},"options":{"tabSize":2,"insertSpaces":true}}`},
		"format-range": {0, headless.Arguments{"start": second, "end": last}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},
			"range":{"start":{"line":0,"character":18},"end":{"line":1,"character":0}},"options":{"tabSize":0,"insertSpaces":false}}`},
		"format-on-type": {last, headless.Arguments{"tabSize": 4}, `{"textDocument":{"uri":"uzirworld-script:/wolf-hunt"},
			"position":{"line":1,"character":0},"ch":"\n","options":{"tabSize":4,"insertSpaces":false}}`},
	} {
		params, err := query(t, name).RequestParams(documentURI, sourceMap, testCase.offset, testCase.arguments)
		require.NoError(t, err, name)
		assert.JSONEq(t, testCase.expected, encode(t, params), name)
	}

	for name, arguments := range map[string]headless.Arguments{
		"selection-ranges": {"positions": []int{len(source) + 1}},
		"inlay-hints":      {"end": strings.Index(source, "𝄞") + 1},
		"format-range":     {"start": -1},
	} {
		_, err := query(t, name).RequestParams(documentURI, sourceMap, 0, arguments)
		require.ErrorIs(t, err, headless.ErrInvalidInput, name)
	}
}

// A place in the source is marked there, so the JSON arguments of a fixture
// neither hold one nor miss a required one.
func TestDecodeArgumentsLeavesPlacesToTheSource(t *testing.T) {
	arguments, err := query(t, "selection-ranges").DecodeArguments(nil)
	require.NoError(t, err)
	assert.Empty(t, arguments)
	require.ErrorContains(t, query(t, "selection-ranges").CheckArguments(arguments), `selection-ranges needs the argument "positions"`)

	for name, data := range map[string]string{
		"selection-ranges": `{"positions": [1, 2]}`,
		"inlay-hints":      `{"start": 3}`,
		"format-range":     `{"tabSize": 2, "end": 3}`,
	} {
		_, err := query(t, name).DecodeArguments([]byte(data))
		require.ErrorIs(t, err, headless.ErrInvalidInput, name)
		require.ErrorContains(t, err, "is a place in the source", name)
	}

	arguments, err = query(t, "format-range").DecodeArguments([]byte(`{"tabSize": 2, "insertSpaces": true}`))
	require.NoError(t, err)
	assert.Equal(t, headless.Arguments{"tabSize": 2, "insertSpaces": true}, arguments)

	assert.True(t, headless.ArgumentOffset.IsPlace())
	assert.True(t, headless.ArgumentOffsets.IsPlace())
	assert.False(t, headless.ArgumentInteger.IsPlace())
	assert.Equal(t, "offset", headless.ArgumentOffset.String())
	assert.Equal(t, "offsets", headless.ArgumentOffsets.String())
	assert.Equal(t, 7, headless.Arguments{}.Offset("start", 7))
	assert.Equal(t, 0, headless.Arguments{"start": 0}.Offset("start", 7))
	assert.Nil(t, headless.Arguments{}.Offsets("positions"))
}

func TestInlayTypeHintArgumentsRequireBooleanValues(t *testing.T) {
	for _, raw := range []string{`null`, `"true"`, `1`, `[]`, `{}`} {
		_, err := query(t, "inlay-hints").DecodeArguments([]byte(`{"inlayTypeHints":` + raw + `}`))
		require.ErrorIs(t, err, headless.ErrInvalidInput, raw)
		require.ErrorContains(t, err, `argument "inlayTypeHints" must be a boolean`, raw)
	}
}

func TestFormatRangesValidatesHeadlessRangePairs(t *testing.T) {
	query := query(t, "format-ranges")
	sourceMap, err := analysis.NewSourceMap([]byte("return  '🎵'"))
	require.NoError(t, err)
	params, err := query.RequestParams(headless.DefaultURI, sourceMap, 0, headless.Arguments{"ranges": []int{}})
	require.NoError(t, err)
	assert.Equal(t, "[]", encode(t, params["ranges"]))

	for _, testCase := range []struct {
		ranges any
		detail string
	}{
		{"0,0", "a list of offsets"},
		{[]int{0}, "give a start and end byte offset for every range"},
		{[]int{1, 0}, "span ends before it starts"},
		{make([]int, 2*analysis.MaxFormatRanges+2), "give at most 1024 ranges"},
		{[]int{0, 10}, "byte offset is inside a UTF-8 sequence"},
	} {
		params, err := query.RequestParams(headless.DefaultURI, sourceMap, 0, headless.Arguments{"ranges": testCase.ranges})
		require.ErrorIs(t, err, headless.ErrInvalidInput)
		require.ErrorContains(t, err, testCase.detail)
		assert.Nil(t, params)
	}
}
