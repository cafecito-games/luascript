package lsp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func protocolPosition(line, character int) map[string]any {
	return map[string]any{"line": line, "character": character}
}

func protocolRange(startLine, startCharacter, endLine, endCharacter int) map[string]any {
	return map[string]any{"start": protocolPosition(startLine, startCharacter), "end": protocolPosition(endLine, endCharacter)}
}

func formatting(tabSize int, insertSpaces bool) map[string]any {
	return map[string]any{"options": map[string]any{"tabSize": tabSize, "insertSpaces": insertSpaces}}
}

// wholeRange is the protocol range of all of source.
func wholeRange(t testing.TB, source string) map[string]any {
	t.Helper()
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)
	return map[string]any{"range": map[string]any{"start": protocolPosition(0, 0), "end": sourceMap.End()}}
}

// The server must answer with exactly the bytes a Go host gets by encoding
// the value pkg/analysis returns for the same inputs.
func TestEditingRequestsEncodeTheValuesOfTheAnalysis(t *testing.T) {
	cases := []struct {
		name   string
		marked string
	}{
		{"an entry with a call", "local npc = {}\nfunction npc.on_option_chosen( ctx,option )\n  local bag=ctx.player.bag\n" +
			"if option == options.hand_over then\nbag:take( items.pe▮lt,1 )\n  end\n  return pages.thanks\nend\nreturn npc"},
		{"after non-BMP characters over CRLF", "local npc = {}\r\nlocal clef = \"𝄞 é\"   local  count=1 -- 𝄞\r\n" +
			"local function helper(first)\r\nreturn first, clef, [[𝄞\r\n𝄞]], co▮unt\r\nend\r\nreturn helper(count)"},
		{"incomplete source", "local npc = {}\nlocal function helper(bag) return bag end\nfunction npc.on_notice(ctx)\n  if helper(ctx.player.bag) then\n▮\nreturn npc"},
		{"empty source", "▮"},
	}
	session := startExample(t)
	for index, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source, position := cursor(t, wolfURI, testCase.marked)
			offset := byteOffset(testCase.marked)
			view := diagnose(t, exampleContextJSON(t), source).View
			snapshot := view.Syntax()
			if index == 0 {
				require.NoError(t, session.Open(wolfURI, 1, source))
			} else {
				require.NoError(t, session.Change(wolfURI, index+1, source))
			}

			result, err := session.Call("textDocument/foldingRange", document(wolfURI))
			require.NoError(t, err)
			assert.Equal(t, encode(t, snapshot.FoldingRanges()), string(result))

			selections, err := snapshot.SelectionRanges([]int{offset, 0, len(source)})
			require.NoError(t, err)
			result, err = session.Call("textDocument/selectionRange", with(document(wolfURI), map[string]any{
				"positions": []any{position["position"], protocolPosition(0, 0), snapshot.SourceMap().End()},
			}))
			require.NoError(t, err)
			assert.Equal(t, encode(t, selections), string(result))

			hints, err := view.InlayHints(analysis.Span{Start: 0, End: len(source)})
			require.NoError(t, err)
			result, err = session.Call("textDocument/inlayHint", with(document(wolfURI), wholeRange(t, source)))
			require.NoError(t, err)
			assert.Equal(t, encode(t, hints), string(result))

			for _, options := range []analysis.FormatOptions{{TabSize: 4}, {InsertSpaces: true, TabSize: 2}} {
				requested := formatting(options.TabSize, options.InsertSpaces)
				edits, err := snapshot.Format(options)
				require.NoError(t, err)
				result, err = session.Call("textDocument/formatting", with(document(wolfURI), requested))
				require.NoError(t, err)
				assert.Equal(t, encode(t, edits), string(result))

				line := snapshot.SourceMap().End().Line / 2
				lineStart, err := snapshot.SourceMap().PositionToOffset(analysis.Position{Line: line})
				require.NoError(t, err)
				edits, err = snapshot.FormatRange(analysis.Span{Start: lineStart, End: len(source)}, options)
				require.NoError(t, err)
				result, err = session.Call("textDocument/rangeFormatting", with(with(document(wolfURI), requested), map[string]any{
					"range": map[string]any{"start": protocolPosition(line, 0), "end": snapshot.SourceMap().End()},
				}))
				require.NoError(t, err)
				assert.Equal(t, encode(t, edits), string(result))

				edits, err = snapshot.FormatOnType(offset, "\n", options)
				require.NoError(t, err)
				result, err = session.Call("textDocument/onTypeFormatting", with(with(position, requested), map[string]any{"ch": "\n"}))
				require.NoError(t, err)
				assert.Equal(t, encode(t, edits), string(result))
			}
		})
	}
}

func TestFoldingSelectionAndHintsOverTheWire(t *testing.T) {
	session := startExample(t)
	source := optionHook("local bag = ctx.player.bag\nbag:take(items.pelt, 1)\nreturn pages.thanks")
	require.NoError(t, session.Open(wolfURI, 1, source))

	result, err := session.Call("textDocument/foldingRange", document(wolfURI))
	require.NoError(t, err)
	assert.JSONEq(t, `[{"startLine":1,"endLine":4}]`, string(result))

	result, err = session.Call("textDocument/inlayHint", with(document(wolfURI), wholeRange(t, source)))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"position":{"line":3,"character":9},"label":"item:","kind":2,"paddingRight":true},
		{"position":{"line":3,"character":21},"label":"count:","kind":2,"paddingRight":true}
	]`, string(result), "the receiver of bag:take takes no parameter name")
	result, err = session.Call("textDocument/inlayHint", with(document(wolfURI), map[string]any{"range": protocolRange(3, 10, 3, 400)}))
	require.NoError(t, err)
	assert.JSONEq(t, `[{"position":{"line":3,"character":21},"label":"count:","kind":2,"paddingRight":true}]`, string(result),
		"a character past the end of its line is the end of the line")

	result, err = session.Call("textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{protocolPosition(3, 16)}}))
	require.NoError(t, err)
	var selected []analysis.SelectionRange
	require.NoError(t, json.Unmarshal(result, &selected))
	require.Len(t, selected, 1)
	var widths []int
	for current := &selected[0]; current != nil; current = current.Parent {
		if current.Range.Start.Line == current.Range.End.Line {
			widths = append(widths, current.Range.End.Character-current.Range.Start.Character)
		}
	}
	assert.Equal(t, []int{len("pelt"), len("items.pelt"), len("(items.pelt, 1)"), len("bag:take(items.pelt, 1)")}, widths)

	result, err = session.Call("textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{}}))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
}

func TestFormattingOverTheWire(t *testing.T) {
	session := startExample(t)
	source := "do\r\nlocal a=1  \r\nend"
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/formatting", with(document(wolfURI), formatting(4, true)))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":0}},"newText":"    "},
		{"range":{"start":{"line":1,"character":7},"end":{"line":1,"character":7}},"newText":" "},
		{"range":{"start":{"line":1,"character":8},"end":{"line":1,"character":8}},"newText":" "},
		{"range":{"start":{"line":1,"character":9},"end":{"line":1,"character":11}},"newText":""}
	]`, string(result))

	// Further members of the options, which the one style does not read,
	// are accepted.
	result, err = session.Call("textDocument/formatting", with(document(wolfURI), map[string]any{"options": map[string]any{
		"tabSize": 8, "insertSpaces": false, "trimTrailingWhitespace": false, "insertFinalNewline": true, "custom": "x",
	}}))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"newText":"\t"`)

	result, err = session.Call("textDocument/rangeFormatting", with(with(document(wolfURI), formatting(4, false)), map[string]any{"range": protocolRange(2, 0, 2, 3)}))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result), "the last line is already formatted")

	// Source that is not complete is returned no edits, and neither is
	// formatted text.
	require.NoError(t, session.Change(wolfURI, 2, "do\nlocal a=1  \n"))
	result, err = session.Call("textDocument/formatting", with(document(wolfURI), formatting(4, true)))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
	require.NoError(t, session.Change(wolfURI, 3, "do\n\tlocal a = 1\nend\n"))
	result, err = session.Call("textDocument/formatting", with(document(wolfURI), formatting(4, false)))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
}

func TestOnTypeFormattingInsertsEndOverTheWire(t *testing.T) {
	session := startExample(t)
	typing, position := cursor(t, wolfURI, "local npc = {}\nfunction npc.on_notice(ctx)\n▮\nreturn npc")
	require.NoError(t, session.Open(wolfURI, 1, typing))
	request := with(with(position, formatting(4, false)), map[string]any{"ch": "\n"})
	result, err := session.Call("textDocument/onTypeFormatting", request)
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":0}},"newText":"\t"},
		{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":0}},"newText":"end\n"}
	]`, string(result))

	// The function has its end now, and the same key press adds no other.
	require.NoError(t, session.Change(wolfURI, 2, "local npc = {}\nfunction npc.on_notice(ctx)\n\t\nend\nreturn npc"))
	result, err = session.Call("textDocument/onTypeFormatting", with(with(lsptest.Position(wolfURI, 2, 1), formatting(4, false)), map[string]any{"ch": "\n"}))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))

	// Inside a comment a line break only continues the comment.
	inComment, position := cursor(t, wolfURI, "--[[ function npc.on_notice(ctx)\n▮\n]]")
	require.NoError(t, session.Change(wolfURI, 3, inComment))
	result, err = session.Call("textDocument/onTypeFormatting", with(with(position, formatting(4, false)), map[string]any{"ch": "\n"}))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))

	// Any other typed character is none of this request's business.
	result, err = session.Call("textDocument/onTypeFormatting", with(with(position, formatting(4, false)), map[string]any{"ch": "d"}))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
}

func TestEditingRequestsRejectUnusableParams(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "local clef = \"𝄞\"\nreturn clef"))
	position := lsptest.Position(wolfURI, 1, 0)
	options := formatting(4, false)
	tooMany := make([]any, analysis.MaxSelectionRangePositions+1)
	for index := range tooMany {
		tooMany[index] = protocolPosition(0, 0)
	}
	for name, testCase := range map[string]struct {
		method string
		params any
	}{
		"folding of a closed document":            {"textDocument/foldingRange", document(bearURI)},
		"folding without a document":              {"textDocument/foldingRange", map[string]any{}},
		"selection without positions":             {"textDocument/selectionRange", document(wolfURI)},
		"selection with null positions":           {"textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": nil})},
		"selection with a position without line":  {"textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{map[string]any{"character": 0}}})},
		"selection past the last line":            {"textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{protocolPosition(2, 0)}})},
		"selection inside a surrogate pair":       {"textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{protocolPosition(0, 15)}})},
		"selection of too many positions":         {"textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": tooMany})},
		"selection of a closed document":          {"textDocument/selectionRange", with(document(bearURI), map[string]any{"positions": []any{}})},
		"hints without a range":                   {"textDocument/inlayHint", document(wolfURI)},
		"hints with half a range":                 {"textDocument/inlayHint", with(document(wolfURI), map[string]any{"range": map[string]any{"start": protocolPosition(0, 0)}})},
		"hints with a range that ends first":      {"textDocument/inlayHint", with(document(wolfURI), map[string]any{"range": protocolRange(1, 0, 0, 0)})},
		"hints past the last line":                {"textDocument/inlayHint", with(document(wolfURI), map[string]any{"range": protocolRange(0, 0, 5, 0)})},
		"hints of a closed document":              {"textDocument/inlayHint", with(document(bearURI), map[string]any{"range": protocolRange(0, 0, 0, 0)})},
		"formatting without options":              {"textDocument/formatting", document(wolfURI)},
		"formatting without a tab size":           {"textDocument/formatting", with(document(wolfURI), map[string]any{"options": map[string]any{"insertSpaces": true}})},
		"formatting without insertSpaces":         {"textDocument/formatting", with(document(wolfURI), map[string]any{"options": map[string]any{"tabSize": 4}})},
		"formatting with a text tab size":         {"textDocument/formatting", with(document(wolfURI), map[string]any{"options": map[string]any{"tabSize": "4", "insertSpaces": true}})},
		"formatting with zero spaces":             {"textDocument/formatting", with(document(wolfURI), formatting(0, true))},
		"formatting with too many spaces":         {"textDocument/formatting", with(document(wolfURI), formatting(analysis.MaxFormatTabSize+1, true))},
		"formatting with a negative tab size":     {"textDocument/formatting", with(document(wolfURI), formatting(-1, false))},
		"formatting of a closed document":         {"textDocument/formatting", with(document(bearURI), options)},
		"formatting without a document":           {"textDocument/formatting", options},
		"range formatting without a range":        {"textDocument/rangeFormatting", with(document(wolfURI), options)},
		"range formatting without options":        {"textDocument/rangeFormatting", with(document(wolfURI), map[string]any{"range": protocolRange(0, 0, 1, 0)})},
		"range formatting that ends first":        {"textDocument/rangeFormatting", with(with(document(wolfURI), options), map[string]any{"range": protocolRange(1, 3, 1, 2)})},
		"range formatting in a surrogate pair":    {"textDocument/rangeFormatting", with(with(document(wolfURI), options), map[string]any{"range": protocolRange(0, 15, 1, 0)})},
		"on-type formatting without ch":           {"textDocument/onTypeFormatting", with(position, options)},
		"on-type formatting with a numeric ch":    {"textDocument/onTypeFormatting", with(with(position, options), map[string]any{"ch": 10})},
		"on-type formatting without options":      {"textDocument/onTypeFormatting", with(position, map[string]any{"ch": "\n"})},
		"on-type formatting without a position":   {"textDocument/onTypeFormatting", with(with(document(wolfURI), options), map[string]any{"ch": "\n"})},
		"on-type formatting past the last line":   {"textDocument/onTypeFormatting", with(with(lsptest.Position(wolfURI, 9, 0), options), map[string]any{"ch": "\n"})},
		"on-type formatting with zero spaces":     {"textDocument/onTypeFormatting", with(with(position, formatting(0, true)), map[string]any{"ch": "\n"})},
		"on-type formatting of a closed document": {"textDocument/onTypeFormatting", with(with(lsptest.Position(bearURI, 0, 0), options), map[string]any{"ch": "\n"})},
	} {
		_, err := session.Call(testCase.method, testCase.params)
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, name)
	}

	// The document still answers.
	result, err := session.Call("textDocument/foldingRange", document(wolfURI))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
}

// Text over the active limit is never analyzed, so nothing folds, grows or
// is laid out, and nothing stale is served in its place.
func TestEditingRequestsOfTextOverTheLimitAreNull(t *testing.T) {
	options := exampleOptions(t)
	options.Limits.MaxSourceBytes = 64
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, "do\nlocal count = 1\nend"))
	result, err := session.Call("textDocument/formatting", with(document(wolfURI), formatting(4, false)))
	require.NoError(t, err)
	require.NotEqual(t, "null", string(result))

	require.NoError(t, session.Change(wolfURI, 2, "do\nlocal count = 1\nend -- "+strings.Repeat("padding ", 16)))
	format := formatting(4, false)
	for method, params := range map[string]any{
		"textDocument/foldingRange":     document(wolfURI),
		"textDocument/selectionRange":   with(document(wolfURI), map[string]any{"positions": []any{protocolPosition(1, 0)}}),
		"textDocument/inlayHint":        with(document(wolfURI), map[string]any{"range": protocolRange(0, 0, 1, 0)}),
		"textDocument/formatting":       with(document(wolfURI), format),
		"textDocument/rangeFormatting":  with(with(document(wolfURI), format), map[string]any{"range": protocolRange(0, 0, 1, 0)}),
		"textDocument/onTypeFormatting": with(with(lsptest.Position(wolfURI, 1, 0), format), map[string]any{"ch": "\n"}),
	} {
		result, err := session.Call(method, params)
		require.NoError(t, err, method)
		assert.Equal(t, "null", string(result), method)
	}
}

// Formatting never grows a document past the limit it was admitted under:
// the request fails and names the limit instead.
func TestFormattingThatWouldExceedTheSourceLimitFails(t *testing.T) {
	source := "do\nlocal count = 1\nlocal b = 2\nend"
	require.Len(t, source, 34)
	options := exampleOptions(t)
	options.Limits.MaxSourceBytes = len(source)
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, source))

	for method, params := range map[string]any{
		"textDocument/formatting":       with(document(wolfURI), formatting(4, false)),
		"textDocument/rangeFormatting":  with(with(document(wolfURI), formatting(4, false)), map[string]any{"range": protocolRange(1, 0, 1, 0)}),
		"textDocument/onTypeFormatting": with(with(lsptest.Position(wolfURI, 1, 0), formatting(4, false)), map[string]any{"ch": "\n"}),
	} {
		_, err = session.Call(method, params)
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code, method)
		assert.Contains(t, failure.Message, "over the limit of 34 bytes", method)
		assert.JSONEq(t, `{"limit":"source-bytes","maximum":34}`, string(failure.Data), method)
	}
	// Folding the same text needs no room.
	result, err := session.Call("textDocument/foldingRange", document(wolfURI))
	require.NoError(t, err)
	assert.JSONEq(t, `[{"startLine":0,"endLine":2}]`, string(result))
}

// A selection that nests deeper than the limit is refused with the limit,
// never answered with steps left out.
func TestSelectionDeeperThanTheLimitFailsAndNamesIt(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "return "+strings.Repeat("a + ", 200)+"a"))
	_, err := session.Call("textDocument/selectionRange", with(document(wolfURI), map[string]any{
		"positions": []any{protocolPosition(0, 0), protocolPosition(0, 7)},
	}))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.Equal(t, "the selection at byte offset 7 nests 202 ranges deep, over the limit of 128", failure.Message)
	assert.JSONEq(t, `{"limit":"selection-range-depth","maximum":128}`, string(failure.Data))

	result, err := session.Call("textDocument/selectionRange", with(document(wolfURI), map[string]any{"positions": []any{protocolPosition(0, 0)}}))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"parent"`)
}

// Two documents are laid out independently, and repeated requests return
// the same bytes.
func TestEditingRequestsAreIsolatedPerDocumentAndRepeatable(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "do\nlocal a=1\nend"))
	require.NoError(t, session.Open(bearURI, 1, "do\n\tlocal a = 1\nend"))
	request := func(uri string) string {
		result, err := session.Call("textDocument/formatting", with(document(uri), formatting(4, false)))
		require.NoError(t, err)
		return string(result)
	}
	wolf := request(wolfURI)
	assert.NotEqual(t, "[]", wolf)
	assert.Equal(t, "[]", request(bearURI))
	for range 3 {
		assert.Equal(t, wolf, request(wolfURI))
	}
	// A request that fails leaves the document as it was.
	_, err := session.Call("textDocument/formatting", with(document(wolfURI), formatting(0, true)))
	require.Error(t, err)
	assert.Equal(t, wolf, request(wolfURI))
}

func TestInlayTypeHintsUseSessionOptionsAndLatestDocumentContext(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	source := optionHook("local found = ctx.params.preview\nlocal bag = ctx.player.bag\nbag:take(items.pelt, 1)")
	request := with(document(wolfURI), wholeRange(t, source))
	contextOf := func(typeName string) map[string]any {
		return map[string]any{
			"schema_version": 1,
			"conditions":     map[string]any{"kind": "npc", "level": 3},
			"symbols":        map[string]any{"items": []any{map[string]any{"name": "pelt"}}},
			"fields": map[string]any{
				"Context.params": map[string]any{"preview": map[string]any{"type": typeName}},
			},
		}
	}

	options := []any{nil, true, false}
	sessions := make([]*lsptest.Session, 0, len(options))
	for _, option := range options {
		session := start(t, server)
		sessions = append(sessions, session)
		initialize := map[string]any{"defaultContext": contextOf("Bag")}
		if option != nil {
			initialize["inlayTypeHints"] = option
		}
		_, err := session.Initialize(map[string]any{"initializationOptions": initialize})
		require.NoError(t, err)
		require.NoError(t, session.Open(wolfURI, 1, source))
	}
	for index, session := range sessions {
		read := func() []analysis.InlayHint {
			result, err := session.Call("textDocument/inlayHint", request)
			require.NoError(t, err)
			var hints []analysis.InlayHint
			require.NoError(t, json.Unmarshal(result, &hints))
			return hints
		}
		parameters := []analysis.InlayHint{
			{Position: analysis.Position{Line: 4, Character: 9}, Label: "item:", Kind: analysis.InlayHintParameter, PaddingRight: true},
			{Position: analysis.Position{Line: 4, Character: 21}, Label: "count:", Kind: analysis.InlayHintParameter, PaddingRight: true},
		}
		before, after := parameters, parameters
		if options[index] == true {
			found := analysis.InlayHint{Position: analysis.Position{Line: 2, Character: 11}, Label: ": Bag", Kind: analysis.InlayHintType}
			bag := analysis.InlayHint{Position: analysis.Position{Line: 3, Character: 9}, Label: ": Bag", Kind: analysis.InlayHintType}
			before = append([]analysis.InlayHint{found, bag}, parameters...)
			found.Label = ": Player"
			after = append([]analysis.InlayHint{found, bag}, parameters...)
		}
		assert.Equal(t, before, read())
		require.NoError(t, session.SetContext(wolfURI, contextOf("Player")))
		assert.Equal(t, after, read())
		assert.Equal(t, after, read())
	}
}

func TestInlayTypeHintsRejectMalformedSessionOptions(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	for _, raw := range []string{`null`, `"true"`, `1`, `[]`, `{}`} {
		t.Run(raw, func(t *testing.T) {
			session := start(t, server)
			_, err := session.Initialize(map[string]any{
				"initializationOptions": map[string]any{"inlayTypeHints": json.RawMessage(raw)},
			})
			failure := responseError(t, err)
			assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
			assert.Contains(t, failure.Message, "initializationOptions.inlayTypeHints")
			_, err = session.Initialize(nil)
			require.NoError(t, err)
		})
	}
}
