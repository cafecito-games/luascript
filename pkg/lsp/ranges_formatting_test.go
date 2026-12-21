package lsp_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const rangesFormattingMethod = "textDocument/rangesFormatting"

func TestRangesFormattingNegotiatesPerSession(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	for _, testCase := range []struct {
		name       string
		setting    map[string]any
		advertised string
	}{
		{"supported", map[string]any{"rangesSupport": true}, `"documentRangeFormattingProvider":{"rangesSupport":true}`},
		{"disabled", map[string]any{"rangesSupport": false}, `"documentRangeFormattingProvider":true`},
		{"absent", nil, `"documentRangeFormattingProvider":true`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			session := start(t, server)
			params := snippetClient(exampleContextJSON(t))
			if testCase.setting != nil {
				params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["rangeFormatting"] = testCase.setting
			}
			caps, err := session.Initialize(params)
			require.NoError(t, err)
			assert.Contains(t, string(caps), testCase.advertised)

			source := "do\r\nf( '🎵' )\r\ng( 2 )\r\nend"
			require.NoError(t, session.Open(wolfURI, 1, source))
			base := with(document(wolfURI), formatting(2, true))
			selection := protocolRange(1, 6, 2, 0)
			single, err := session.Call("textDocument/rangeFormatting", with(base, map[string]any{"range": selection}))
			require.NoError(t, err)
			assert.Contains(t, string(single), `"newText":"  "`)
			if testCase.setting["rangesSupport"] == true {
				several, err := session.Call(rangesFormattingMethod, with(base, map[string]any{"ranges": []any{selection}}))
				require.NoError(t, err)
				assert.Equal(t, string(single), string(several))
			}
		})
	}
}

func TestRangesFormattingReplaysTheHeadlessWireRequest(t *testing.T) {
	const source = "do\r\nf( '🎵' )\r\ng( 2 )\r\nh( 3 )\r\nend"
	query, ok := headless.Lookup("format-ranges")
	require.True(t, ok)
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)
	afterEmoji := strings.Index(source, "' )")
	unselected := strings.Index(source, "g(")
	point := strings.Index(source, "h(")
	arguments := headless.Arguments{"ranges": []int{point, point, afterEmoji, unselected}}
	params, err := query.RequestParams(wolfURI, sourceMap, 0, arguments)
	require.NoError(t, err)
	generated, err := json.MarshalIndent(lsptest.RequestMessage(901, rangesFormattingMethod, params), "", "  ")
	require.NoError(t, err)
	request, err := os.ReadFile("testdata/ranges_formatting_request.json")
	require.NoError(t, err)
	require.Equal(t, append(generated, '\n'), request)

	session := start(t, newServer(t, exampleOptions(t)))
	_, err = session.Initialize(map[string]any{"capabilities": headless.ClientCapabilities()})
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.WriteMessage(request))
	response, err := session.AwaitMessage("the multi-range edits", func(message lsptest.Message) bool {
		return message.IsResponse() && string(message.ID) == "901"
	})
	require.NoError(t, err)
	require.Nil(t, response.Error)
	snapshot, err := analysis.ParseSyntax([]byte(source), analysis.SyntaxOptions{})
	require.NoError(t, err)
	want, err := snapshot.FormatRanges([]analysis.Span{
		{Start: point, End: point}, {Start: afterEmoji, End: unselected},
	}, analysis.FormatOptions{})
	require.NoError(t, err)
	assert.Equal(t, encode(t, want), string(response.Result))
}

func TestRangesFormattingRejectsInvalidRequests(t *testing.T) {
	session := startExample(t)
	source := "do\r\nf( '🎵' )\r\ng( 2 )\r\nend"
	require.NoError(t, session.Open(wolfURI, 1, source))
	base := with(document(wolfURI), formatting(2, true))
	valid := protocolRange(2, 0, 2, 0)
	maximum := make([]any, analysis.MaxFormatRanges+1)
	for index := range maximum {
		maximum[index] = valid
	}
	for _, testCase := range []struct {
		name  string
		extra map[string]any
	}{
		{"missing ranges", nil},
		{"null ranges", map[string]any{"ranges": nil}},
		{"missing end", map[string]any{"ranges": []any{valid, map[string]any{"start": protocolPosition(0, 0)}}}},
		{"null range", map[string]any{"ranges": []any{valid, nil}}},
		{"negative column", map[string]any{"ranges": []any{valid, protocolRange(1, -1, 1, 0)}}},
		{"missing line", map[string]any{"ranges": []any{valid, protocolRange(1, 0, 4, 0)}}},
		{"surrogate half", map[string]any{"ranges": []any{valid, protocolRange(1, 5, 2, 0)}}},
		{"end before start", map[string]any{"ranges": []any{valid, protocolRange(2, 0, 1, 0)}}},
		{"reversed columns past the line end", map[string]any{"ranges": []any{valid, protocolRange(2, 99, 2, 98)}}},
		{"too many ranges", map[string]any{"ranges": maximum}},
		{"invalid formatting options", with(formatting(0, true), map[string]any{"ranges": []any{}})},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			result, err := session.Call(rangesFormattingMethod, with(base, testCase.extra))
			assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
			assert.Empty(t, result)
		})
	}

	call := func(ranges []any) string {
		t.Helper()
		result, err := session.Call(rangesFormattingMethod, with(base, map[string]any{"ranges": ranges}))
		require.NoError(t, err)
		return string(result)
	}
	assert.Equal(t, "[]", call([]any{}))
	point := call([]any{valid})
	assert.NotEqual(t, "[]", point)
	assert.Equal(t, point, call(maximum[:analysis.MaxFormatRanges]))
}

func TestRangesFormattingChecksCombinedSourceGrowth(t *testing.T) {
	const source = "do\ng(2)\nh(3)\nend"
	options := exampleOptions(t)
	options.Limits.MaxSourceBytes = len(source) + 1
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, source))
	base := with(document(wolfURI), formatting(4, false))
	points := []any{protocolRange(1, 0, 1, 0), protocolRange(2, 0, 2, 0)}
	for _, point := range points {
		result, err := session.Call(rangesFormattingMethod, with(base, map[string]any{"ranges": []any{point}}))
		require.NoError(t, err)
		assert.Contains(t, string(result), `"newText":"\t"`)
	}
	result, err := session.Call(rangesFormattingMethod, with(base, map[string]any{"ranges": points}))
	assert.Empty(t, result)
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.Contains(t, failure.Message, "the formatted ")
	assert.JSONEq(t, `{"limit":"source-bytes","maximum":17}`, string(failure.Data))
}
