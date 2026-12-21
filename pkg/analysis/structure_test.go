package analysis

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// folds renders folding ranges as "start-end" with the kind appended.
func folds(snapshot *SyntaxSnapshot) []string {
	rendered := []string{}
	for _, folding := range snapshot.FoldingRanges() {
		text := fmt.Sprintf("%d-%d", folding.StartLine, folding.EndLine)
		if folding.Kind != "" {
			text += " " + string(folding.Kind)
		}
		rendered = append(rendered, text)
	}
	return rendered
}

func TestFoldingRangesNestWithTheBlocksOfTheDocument(t *testing.T) {
	source := strings.Join([]string{
		/* 0 */ "local npc = {}",
		/* 1 */ "function npc.on_option_chosen(ctx, option)",
		/* 2 */ "  if option == options.hand_over then",
		/* 3 */ "    for index = 1, 3 do",
		/* 4 */ "      ctx.player.bag:take(items.pelt, 1)",
		/* 5 */ "    end",
		/* 6 */ "  elseif option then",
		/* 7 */ "    while busy do",
		/* 8 */ "      wait()",
		/* 9 */ "    end",
		/* 10 */ "  else",
		/* 11 */ "    repeat",
		/* 12 */ "      wait()",
		/* 13 */ "    until ready",
		/* 14 */ "  end",
		/* 15 */ "  local helper = function()",
		/* 16 */ "    return 1",
		/* 17 */ "  end",
		/* 18 */ "  do",
		/* 19 */ "    helper()",
		/* 20 */ "  end",
		/* 21 */ "  return pages.thanks",
		/* 22 */ "end",
		/* 23 */ "return npc",
	}, "\n")
	assert.Equal(t, []string{"1-21", "2-5", "3-4", "6-9", "7-8", "10-13", "11-12", "15-16", "18-19"}, folds(mustParseSyntax(t, source)))
}

func TestFoldingRangesCoverTablesArgumentsStringsAndComments(t *testing.T) {
	source := strings.Join([]string{
		/* 0 */ "-- one",
		/* 1 */ "-- two",
		/* 2 */ "-- three",
		/* 3 */ "local t = {",
		/* 4 */ "  a = 1, -- not part of a run",
		/* 5 */ "  b = {",
		/* 6 */ "    2,",
		/* 7 */ "  },",
		/* 8 */ "}",
		/* 9 */ "call(",
		/* 10 */ "  one,",
		/* 11 */ "  two",
		/* 12 */ ")",
		/* 13 */ "local text = [[",
		/* 14 */ "long",
		/* 15 */ "]]",
		/* 16 */ "--[[ a long",
		/* 17 */ "comment ]]",
		/* 18 */ "-- alone",
		/* 19 */ "",
		/* 20 */ "-- another",
		/* 21 */ "-- run",
		/* 22 */ "call(function()",
		/* 23 */ "  return 1",
		/* 24 */ "end, {",
		/* 25 */ "  3,",
		/* 26 */ "})",
		/* 27 */ "local one = { 1 } call(2) local s = [[x]] --[[ y ]]",
	}, "\n")
	assert.Equal(t, []string{
		"0-2 comment", "3-7", "5-6", "9-11", "13-15", "16-17 comment", "20-21 comment", "22-25", "24-25",
	}, folds(mustParseSyntax(t, source)))

	crlf := mustParseSyntax(t, strings.ReplaceAll(source, "\n", "\r\n"))
	assert.Equal(t, folds(mustParseSyntax(t, source)), folds(crlf))
}

func TestFoldingRangesLeaveOutWhatIsNotClosed(t *testing.T) {
	assert.Equal(t, []string{"0-1"}, folds(mustParseSyntax(t, "if a then\n  one()\nelse\n  two()\n")),
		"the first clause ends at else; the second has no end")
	assert.Empty(t, folds(mustParseSyntax(t, "function a()\n  work()\n")))
	assert.Empty(t, folds(mustParseSyntax(t, "local t = {\n  1,\n")))
	assert.Empty(t, folds(mustParseSyntax(t, "call(\n  1,\n")))
	assert.Empty(t, folds(mustParseSyntax(t, "--[[ unfinished\ncomment\n")))
	assert.Empty(t, folds(mustParseSyntax(t, "local text = [[ unfinished\nstring\n")))
	assert.Empty(t, folds(mustParseSyntax(t, "")))
	assert.Empty(t, folds(mustParseSyntax(t, "do end")))

	encoded, err := json.Marshal(mustParseSyntax(t, "").FoldingRanges())
	require.NoError(t, err)
	assert.JSONEq(t, `[]`, string(encoded))
	encoded, err = json.Marshal(mustParseSyntax(t, "-- a\n-- b\ndo\nend\ndo\n\nend").FoldingRanges())
	require.NoError(t, err)
	assert.JSONEq(t, `[{"startLine":0,"endLine":1,"kind":"comment"},{"startLine":4,"endLine":5}]`, string(encoded))
}

// selections renders the nested ranges of one position as source texts,
// innermost first.
func selections(t testing.TB, snapshot *SyntaxSnapshot, offset int) []string {
	t.Helper()
	ranges, err := snapshot.SelectionRanges([]int{offset})
	require.NoError(t, err)
	require.Len(t, ranges, 1)
	var texts []string
	var inner *Span
	for current := &ranges[0]; current != nil; current = current.Parent {
		span, err := snapshot.SourceMap().RangeToSpan(current.Range)
		require.NoError(t, err)
		if inner != nil {
			require.True(t, span.Start <= inner.Start && span.End >= inner.End && span.Len() > inner.Len(),
				"a parent must strictly contain its child")
		}
		inner = &span
		texts = append(texts, snapshot.Source()[span.Start:span.End])
	}
	return texts
}

func selectionsAt(t testing.TB, marked string) []string {
	t.Helper()
	offset := strings.Index(marked, cursorMarker)
	require.GreaterOrEqual(t, offset, 0)
	source := marked[:offset] + marked[offset+len(cursorMarker):]
	return selections(t, mustParseSyntax(t, source), offset)
}

func TestSelectionRangesGrowThroughTheSyntaxAroundAPosition(t *testing.T) {
	body := "local bag = ctx.player.bag\n  bag:take(items.pelt, 1)"
	function := "function npc.on_notice(ctx)\n  " + body + "\nend"
	source := "local npc = {}\n" + function + "\nreturn npc"
	marked := strings.Replace(source, "items.pelt", "items.pe▮lt", 1)
	assert.Equal(t, []string{
		"pelt", "items.pelt", "(items.pelt, 1)", "bag:take(items.pelt, 1)", body, function, source,
	}, selectionsAt(t, marked))

	assert.Equal(t, []string{"1", "1 + 2", "(1 + 2)", "(1 + 2) * 3", "x = (1 + 2) * 3"}, selectionsAt(t, "x = (▮1 + 2) * 3"))
	assert.Equal(t, []string{"b", "a.b", "a.b.c", "return a.b.c"}, selectionsAt(t, "return a.▮b.c"))
	assert.Equal(t, []string{"then", "if a then b()", "if a then b() end", "do if a then b() end end"},
		selectionsAt(t, "do if a th▮en b() end end"), "a clause is a step of its own")
	assert.Equal(t, []string{"'two'", "b = 'two'", "{a = 1, b = 'two'}", "local t = {a = 1, b = 'two'}"},
		selectionsAt(t, "local t = {a = 1, b = 't▮wo'}"))
}

func TestSelectionRangesStartFromCommentsTokensAndGaps(t *testing.T) {
	assert.Equal(t, []string{"-- note", "do\n  -- note\n  work()\nend"}, selectionsAt(t, "do\n  -- no▮te\n  work()\nend"))
	assert.Equal(t, []string{"do\n  work()\n\nend"}, selectionsAt(t, "do\n  work()\n▮\nend"),
		"a blank line after the statements of a block starts from the statement that holds the block")
	assert.Equal(t, []string{"one()\n\n  two()", "do\n  one()\n\n  two()\nend"}, selectionsAt(t, "do\n  one()\n▮\n  two()\nend"),
		"a blank line between two statements starts from the block")
	assert.Equal(t, []string{"work", "work()", "work() -- note"}, selectionsAt(t, "work▮() -- note"),
		"a name wins over the delimiter after it")
	assert.Equal(t, []string{")", "()", "work()", "work() -- note"}, selectionsAt(t, "work(▮) -- note"),
		"between two delimiters the position belongs to the second")
	assert.Equal(t, []string{"1", "(1)", "work(1)"}, selectionsAt(t, "work(▮1)"))
	assert.Equal(t, []string{"1", "(1)", "work(1)"}, selectionsAt(t, "work(1▮)"), "a literal wins over the delimiter after it")
	assert.Equal(t, []string{")", "()", "work()", "work()-- note"}, selectionsAt(t, "work()▮-- note"),
		"a token that ends where a comment starts wins")
	assert.Equal(t, []string{"-- note", "work() -- note"}, selectionsAt(t, "work() ▮-- note"))
	assert.Equal(t, []string{""}, selectionsAt(t, "▮"))
	assert.Equal(t, []string{"   "}, selectionsAt(t, " ▮  "))
	assert.Equal(t, []string{"player", "ctx.player", "ctx.player.", "local a = ctx.player.", "local a = ctx.player.\nreturn a"},
		selectionsAt(t, "local a = ctx.pl▮ayer.\nreturn a"), "incomplete source answers from the recovered tree")
}

func TestSelectionRangesAnswerEveryPositionInOrder(t *testing.T) {
	source := "local first = 1\nlocal second = '𝄞' .. first"
	snapshot := mustParseSyntax(t, source)
	offsets := []int{strings.Index(source, "second"), strings.Index(source, "first"), len(source), strings.Index(source, "second")}
	ranges, err := snapshot.SelectionRanges(offsets)
	require.NoError(t, err)
	require.Len(t, ranges, len(offsets))
	assert.Equal(t, Range{Start: Position{Line: 1, Character: 6}, End: Position{Line: 1, Character: 12}}, ranges[0].Range)
	assert.Equal(t, Range{Start: Position{Line: 0, Character: 6}, End: Position{Line: 0, Character: 11}}, ranges[1].Range)
	// The clef is one code point, four bytes and two UTF-16 units.
	assert.Equal(t, Range{Start: Position{Line: 1, Character: 23}, End: Position{Line: 1, Character: 28}}, ranges[2].Range)
	assert.Equal(t, ranges[0], ranges[3])

	encoded, err := json.Marshal(ranges[1])
	require.NoError(t, err)
	assert.JSONEq(t, `{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},
		"parent":{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":15}},
		"parent":{"range":{"start":{"line":0,"character":0},"end":{"line":1,"character":28}}}}}`, string(encoded))

	none, err := snapshot.SelectionRanges(nil)
	require.NoError(t, err)
	assert.Equal(t, []SelectionRange{}, none)
}

func TestSelectionRangesRejectPositionsOutsideTheSourceAndTooMany(t *testing.T) {
	snapshot := mustParseSyntax(t, "local clef = '𝄞'")
	_, err := snapshot.SelectionRanges([]int{0, -1})
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = snapshot.SelectionRanges([]int{100})
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = snapshot.SelectionRanges([]int{15})
	require.ErrorIs(t, err, ErrOffsetInsideRune)

	_, err = snapshot.SelectionRanges(make([]int, MaxSelectionRangePositions))
	require.NoError(t, err)
	_, err = snapshot.SelectionRanges(make([]int, MaxSelectionRangePositions+1))
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
}

func TestSelectionRangesOfADeepChainKeepTheInnermostAndOutermostRanges(t *testing.T) {
	source := "return " + strings.Repeat("a + ", 3*MaxSelectionRangeDepth) + "a"
	snapshot := mustParseSyntax(t, source)
	texts := selections(t, snapshot, len("return "))
	require.Len(t, texts, MaxSelectionRangeDepth)
	assert.Equal(t, "a", texts[0])
	assert.Equal(t, "a + a", texts[1])
	assert.Equal(t, source, texts[len(texts)-1])
	assert.Equal(t, source[len("return "):], texts[len(texts)-2])

	half := MaxSelectionRangeDepth / 2
	assert.Equal(t, strings.Repeat("a + ", half-1)+"a", texts[half-1], "the inner half grows one operand a step")
	assert.Equal(t, strings.Repeat("a + ", 3*MaxSelectionRangeDepth+2-half)+"a", texts[half], "the outer half follows")

	fitting := "return " + strings.Repeat("a + ", MaxSelectionRangeDepth-2) + "a"
	shallow := selections(t, mustParseSyntax(t, fitting), len("return "))
	require.Len(t, shallow, MaxSelectionRangeDepth, "a chain that fits is not shortened")
	for index := range MaxSelectionRangeDepth - 1 {
		assert.Equal(t, strings.Repeat("a + ", index)+"a", shallow[index])
	}
}

// hints renders inlay hints as "line:character label".
func hints(t testing.TB, context *ValidatedContext, source string) []string {
	t.Helper()
	view, _ := analyzeSource(t, context, source)
	found, err := view.InlayHints(Span{Start: 0, End: len(view.Syntax().Source())})
	require.NoError(t, err)
	require.NotNil(t, found)
	rendered := []string{}
	for _, hint := range found {
		assert.Equal(t, InlayHintParameter, hint.Kind)
		assert.True(t, hint.PaddingRight)
		offset, err := view.Syntax().SourceMap().PositionToOffset(hint.Position)
		require.NoError(t, err)
		rest := view.Syntax().Source()[offset:]
		if end := strings.IndexAny(rest, ",)\n"); end >= 0 {
			rest = rest[:end]
		}
		rendered = append(rendered, hint.Label+" "+rest)
	}
	return rendered
}

func TestInlayHintsNameArgumentsAndNeverTheImplicitReceiver(t *testing.T) {
	context := exampleContext(t)
	assert.Equal(t, []string{"item: items.pelt", "count: 1"}, hints(t, context, bagHook("bag:take(items.pelt, 1)")),
		"a method call names its arguments from the first declared parameter")
	assert.Equal(t, []string{"item: items.pelt", "count: 1"}, hints(t, context, bagHook("bag.take(bag, items.pelt, 1)")),
		"a receiver written as the first argument of a dot call gets no hint")
	assert.Equal(t, []string{"q: quests.hunt"}, hints(t, context, optionHook("return ctx.player:quest(quests.hunt)")))
	assert.Equal(t, []string{"item: ctx.player:quest(quests.hunt", "q: quests.hunt", "count: 2"},
		hints(t, context, bagHook("bag:take(ctx.player:quest(quests.hunt), 2)")), "nested calls are hinted in source order")
}

func TestInlayHintsNameArgumentsOfDocumentFunctionsAndBuiltins(t *testing.T) {
	context := exampleContext(t)
	source := "local function helper(first, second, ...)\nend\nhelper(1, 2, 3, 4)\n" +
		"local object = {}\nfunction object:method(amount)\nend\nfunction object.plain(target, amount)\nend\n" +
		"object:method(5)\nobject.method(object, 6)\nobject:plain(7)\nobject.plain(object, 8)\n"
	assert.Equal(t, []string{
		"first: 1", "second: 2", // helper(1, 2, 3, 4): the vararg has no name
		"amount: 5", // object:method(5)
		"amount: 6", // object.method(object, 6): the receiver is written out
		"amount: 7", // object:plain(7): the receiver is the first declared parameter
		"target: object", "amount: 8",
	}, hints(t, context, source))

	assert.Equal(t, []string{"s: \"ab\"", "n: 3"}, hints(t, context, "return string.rep(\"ab\", 3)"))
	assert.Equal(t, []string{"n: 3"}, hints(t, context, "return (\"ab\"):rep(3)"),
		"a string method call does not name its receiver")
}

func TestInlayHintsAreLeftOutWhereTheyWouldSayNothing(t *testing.T) {
	context := exampleContext(t)
	assert.Empty(t, hints(t, context, "unknown(1, 2)"), "an unknown callee declares no parameters")
	assert.Empty(t, hints(t, context, "local f = function(a) end\nlocal g = f\nprint()"))
	assert.Equal(t, []string{"second: other"}, hints(t, context,
		"local function helper(first, second)\nend\nlocal first, other = 1, 2\nhelper(first, other)"),
		"a variable named like its parameter needs no hint")
	assert.Empty(t, hints(t, context, bagHook("local stock = {item = items.pelt, count = 1}\nbag:take(stock.item, stock.count)")),
		"nor does a member named like it")
	assert.Equal(t, []string{"first: 1"}, hints(t, context, "local function helper(first, second)\nend\nhelper(1, )"),
		"an absent argument gets no hint")
	assert.Equal(t, []string{"first: 1"}, hints(t, context, "local function helper(first)\nend\nhelper(1, 2, 3)"),
		"arguments past the declared parameters get no hint")
	assert.Equal(t, []string{"first: {1}"}, hints(t, context, "local function helper(first)\nend\nhelper {1}"))
}

func TestInlayHintsCoverOnlyTheRequestedSpan(t *testing.T) {
	context := exampleContext(t)
	source := bagHook("bag:take(items.pelt, 1)\nbag:take(items.pelt, 2)")
	view, _ := analyzeSource(t, context, source)
	first := strings.Index(source, "items.pelt")
	second := strings.LastIndex(source, "items.pelt")

	within := func(span Span) []string {
		found, err := view.InlayHints(span)
		require.NoError(t, err)
		labels := []string{}
		for _, hint := range found {
			labels = append(labels, fmt.Sprintf("%d:%d %s", hint.Position.Line, hint.Position.Character, hint.Label))
		}
		return labels
	}
	assert.Equal(t, []string{"3:9 item:", "3:21 count:", "4:9 item:", "4:21 count:"}, within(Span{Start: 0, End: len(source)}))
	assert.Equal(t, []string{"3:9 item:", "3:21 count:"}, within(Span{Start: 0, End: second}), "the span is half-open")
	assert.Equal(t, []string{"4:9 item:", "4:21 count:"}, within(Span{Start: first + 1 + len("items.pelt, 1"), End: len(source)}))
	assert.Equal(t, []string{"3:21 count:", "4:9 item:"}, within(Span{Start: first + 1, End: second + 1}))
	assert.Equal(t, []string{}, within(Span{Start: 0, End: 0}))

	encoded, err := json.Marshal(func() []InlayHint { found, _ := view.InlayHints(Span{Start: first, End: first + 1}); return found }())
	require.NoError(t, err)
	assert.JSONEq(t, `[{"position":{"line":3,"character":9},"label":"item:","kind":2,"paddingRight":true}]`, string(encoded))

	for _, span := range []Span{{Start: -1, End: 1}, {Start: 0, End: len(source) + 1}, {Start: 2, End: 1}} {
		_, err := view.InlayHints(span)
		require.Error(t, err)
	}
}

func TestInlayHintPositionsCountUTF16AfterNonBMPCharacters(t *testing.T) {
	context := exampleContext(t)
	view, _ := analyzeSource(t, context, "local function helper(first)\r\nend\r\nlocal clef = \"𝄞\" helper(1)")
	found, err := view.InlayHints(Span{Start: 0, End: len(view.Syntax().Source())})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, Position{Line: 2, Character: 25}, found[0].Position)
}
