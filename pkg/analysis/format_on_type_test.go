package analysis

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// typed returns the text after the edits FormatOnType answers a line break
// with, for a cursor at the marker.
func typed(t testing.TB, marked string, options FormatOptions) (result string, edits []TextEdit) {
	t.Helper()
	offset := strings.Index(marked, cursorMarker)
	require.GreaterOrEqual(t, offset, 0, "the source needs a cursor marker")
	source := marked[:offset] + marked[offset+len(cursorMarker):]
	edits, err := mustParseSyntax(t, source).FormatOnType(offset, OnTypeFormatTrigger, options)
	require.NoError(t, err)
	require.NotNil(t, edits)
	return applyTextEdits(t, source, edits), edits
}

func TestALineBreakAfterABlockOpenerInsertsItsEnd(t *testing.T) {
	cases := []struct {
		name, marked, want string
	}{
		{"then", "if ready then\n▮", "if ready then\n\t\nend"},
		{"then with a comment after it", "if ready then -- soon\n▮", "if ready then -- soon\n\t\nend"},
		{"elseif then", "if a then\n\twork()\nelseif b then\n▮", "if a then\n\twork()\nelseif b then\n\t\nend"},
		{"do", "do\n▮", "do\n\t\nend"},
		{"while do", "while busy do\n▮", "while busy do\n\t\nend"},
		{"numeric for do", "for index = 1, 10 do\n▮", "for index = 1, 10 do\n\t\nend"},
		{"generic for do", "for key, value in pairs(t) do\n▮", "for key, value in pairs(t) do\n\t\nend"},
		{"function statement", "function npc.on_notice(ctx)\n▮", "function npc.on_notice(ctx)\n\t\nend"},
		{"local function", "local function helper(a, b)\n▮", "local function helper(a, b)\n\t\nend"},
		{"method", "function npc:greet()\n▮", "function npc:greet()\n\t\nend"},
		{"function expression", "local handler = function()\n▮", "local handler = function()\n\t\nend"},
		{"function expression in an open call", "call(function()\n▮", "call(function()\n\t\nend"},
		{"function expression in a closed call", "call(function()\n▮\n)", "call(function()\n\t\nend\n)"},
		{"before code that follows", "function npc.on_notice(ctx)\n▮\nreturn npc", "function npc.on_notice(ctx)\n\t\nend\nreturn npc"},
		{"with the indentation of the opening line", "do\n    if ready then\n▮\nend", "do\n    if ready then\n\t\t\n    end\nend"},
		{"inside a block that lent its end", "function npc.on_notice(ctx)\n\tif ready then\n\t▮\nend", "function npc.on_notice(ctx)\n\tif ready then\n\t\t\n\tend\nend"},
		{"in front of statements of the enclosing block", "function a()\n\tif ready then\n\t▮\n\twork()\nend", "function a()\n\tif ready then\n\t\t\n\tend\n\twork()\nend"},
		{"both blocks open at the end of the source", "function a()\n\tif ready then\n▮", "function a()\n\tif ready then\n\t\t\n\tend"},
		{"over CRLF", "if ready then\r\n▮", "if ready then\r\n\t\r\nend"},
		{"over CRLF before code", "do\r\n▮\r\nwork()", "do\r\n\t\r\nend\r\nwork()"},
		{"keeping whitespace the editor already typed", "if ready then\n\t▮", "if ready then\n\t\nend"},
		{"although text elsewhere is unexpected", "local a = = 1\nif ready then\n▮", "local a = = 1\nif ready then\n\t\nend"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result, _ := typed(t, testCase.marked, tabs)
			assert.Equal(t, testCase.want, result)
			spaced, _ := typed(t, testCase.marked, FormatOptions{InsertSpaces: true, TabSize: 4})
			assert.Equal(t, strings.Count(result, "end"), strings.Count(spaced, "end"))
		})
	}
}

func TestALineBreakNeverInsertsASecondEnd(t *testing.T) {
	cases := []struct {
		name, marked, want string
	}{
		{"the block is closed", "if ready then\n▮\nend", "if ready then\n\t\nend"},
		{"the block is closed and holds code", "while busy do\n▮\n\twork()\nend", "while busy do\n\t\n\twork()\nend"},
		{"the function is closed", "local function helper()\n▮\nend\nreturn helper", "local function helper()\n\t\nend\nreturn helper"},
		{"every block is closed", "function a()\n\tif ready then\n\t▮\n\tend\nend", "function a()\n\tif ready then\n\t\t\n\tend\nend"},
		{"the inner block has its own end and the outer one has none", "function a()\n\tif ready then\n\t▮\n\tend\n", "function a()\n\tif ready then\n\t\t\n\tend\n"},
		{"an end too many follows", "if ready then\n▮\nend\nend", "if ready then\n\t\nend\nend"},
		{"the block continues on the cursor's line", "if ready then\n▮work()", "if ready then\n\twork()"},
		{"the block is closed on the cursor's line", "if ready then\n▮end", "if ready then\nend"},
		{"else opens no new statement", "if a then\n\twork()\nelse\n▮\nend", "if a then\n\twork()\nelse\n\t\nend"},
		{"repeat ends with until", "repeat\n▮", "repeat\n\t"},
		{"an unfinished parameter list opens no block", "local function helper(a,\n▮", "local function helper(a,\n\t"},
		{"the opener is not on the line above", "if ready then\n\n▮", "if ready then\n\n\t"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result, _ := typed(t, testCase.marked, tabs)
			assert.Equal(t, testCase.want, result)
		})
	}
}

func TestALineBreakInsideACommentOrAStringChangesNothing(t *testing.T) {
	for name, marked := range map[string]string{
		"a long comment":                    "--[[ if ready then\n▮\n]]",
		"an unfinished long comment":        "--[[ if ready then\n▮",
		"a long string":                     "local text = [[ if ready then\n▮\n]]",
		"an unfinished long string":         "local text = [==[ while busy do\n▮",
		"a continued quoted string":         "local text = \"function a()\\\n▮\"",
		"an unfinished continued string":    "local text = \"function a()\\\n▮",
		"a string skipping whitespace":      "local text = 'if ready then\\z\n   ▮ end'",
		"the line after a line comment":     "-- if ready then\n▮",
		"a keyword that is a comment's":     "local a = 1 -- while busy do\n▮",
		"a keyword that is a string's":      "local a = 'if ready then'\n▮",
		"a keyword that is a long string's": "local a = [[\nif ready then]]\n▮",
	} {
		t.Run(name, func(t *testing.T) {
			_, edits := typed(t, marked, tabs)
			assert.Empty(t, edits)
		})
	}
}

func TestALineBreakInMalformedSourceInsertsNoEnd(t *testing.T) {
	cases := []struct {
		name, marked, want string
	}{
		{"an unfinished string before the block", "local text = 'unfinished\nif ready then\n▮", "local text = 'unfinished\nif ready then\n\t"},
		{"a stray character before the block", "local a = $\nif ready then\n▮", "local a = $\nif ready then\n\t"},
		{"a malformed number before the block", "local a = 3x\nwhile busy do\n▮", "local a = 3x\nwhile busy do\n\t"},
		{"an unfinished comment after the block", "function a()\n▮\n--[[ unfinished", "function a()\n\t\n--[[ unfinished"},
		{"syntax past the depth limit", strings.Repeat("do ", DefaultMaxSyntaxDepth+2) + "\nif ready then\n▮", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result, _ := typed(t, testCase.marked, tabs)
			assert.NotContains(t, result, "end")
			if testCase.want != "" {
				assert.Equal(t, testCase.want, result)
			}
		})
	}
}

func TestALineBreakIndentsTheNewLine(t *testing.T) {
	cases := []struct {
		name, marked, want string
	}{
		{"after a finished statement", "local a = 1\n   ▮", "local a = 1\n"},
		{"inside a block", "do\n\tlocal a = 1\n▮\nend", "do\n\tlocal a = 1\n\t\nend"},
		{"inside a bracket", "call(\n▮", "call(\n\t"},
		{"inside a table", "local t = {\n\ta = 1,\n▮\n}", "local t = {\n\ta = 1,\n\t\n}"},
		{"where an operand is still expected", "local total =\n▮", "local total =\n\t"},
		{"after a binary operator", "local total = first +\n▮", "local total = first +\n\t"},
		{"code moved to the new line", "call(first,\n▮second)", "call(first,\n\tsecond)"},
		{"a closing bracket moved to the new line", "call(first\n    ▮)", "call(first\n)"},
		{"a continued statement", "local total = first\n▮+ second", "local total = first\n\t+ second"},
		{"replacing what the editor typed", "do\n        ▮\nend", "do\n\t\nend"},
		{"with spaces", "do\n▮\nend", "do\n  \nend"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			options := tabs
			if testCase.name == "with spaces" {
				options = twoSpaces
			}
			result, _ := typed(t, testCase.marked, options)
			assert.Equal(t, testCase.want, result)
		})
	}
}

func TestOnTypeFormattingActsOnlyOnALineBreakAtTheStartOfALine(t *testing.T) {
	source := "if ready then\n"
	snapshot := mustParseSyntax(t, source)
	for _, other := range []string{"", "d", "\r\n", "end", "\n\n"} {
		edits, err := snapshot.FormatOnType(len(source), other, tabs)
		require.NoError(t, err)
		assert.Equal(t, []TextEdit{}, edits, "%q", other)
	}
	// The first line follows no line break, and a cursor after text on
	// its line is not where a line break leaves it.
	for _, offset := range []int{0, 2, len("if ready then")} {
		edits, err := snapshot.FormatOnType(offset, OnTypeFormatTrigger, tabs)
		require.NoError(t, err)
		assert.Equal(t, []TextEdit{}, edits)
	}
	_, edits := typed(t, "if ready then\nwork() ▮", tabs)
	assert.Empty(t, edits)

	_, err := snapshot.FormatOnType(len(source)+1, OnTypeFormatTrigger, tabs)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = mustParseSyntax(t, "local clef = '𝄞'").FormatOnType(15, OnTypeFormatTrigger, tabs)
	require.ErrorIs(t, err, ErrOffsetInsideRune)
}

func TestOnTypeFormattingFailsRatherThanGrowTextOverTheSourceLimit(t *testing.T) {
	source := "if ready then\n"
	for limit, fits := range map[int]bool{len(source) + len("\t\nend"): true, len(source) + len("\t\nend") - 1: false} {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: limit})
		require.NoError(t, err)
		edits, err := snapshot.FormatOnType(len(source), OnTypeFormatTrigger, tabs)
		if fits {
			require.NoError(t, err)
			assert.Equal(t, "if ready then\n\t\nend", applyTextEdits(t, source, edits))
			continue
		}
		var tooLarge *SourceTooLargeError
		require.ErrorAs(t, err, &tooLarge)
		assert.Equal(t, limit, tooLarge.Limit)
	}
}

func countEnds(t testing.TB, source string, reservedGlobal bool) (ends int, others []string) {
	t.Helper()
	tokens, _, _ := lexicalContent(t, source, reservedGlobal)
	for _, lexical := range tokens {
		if lexical == "Keyword end" {
			ends++
			continue
		}
		others = append(others, lexical)
	}
	return ends, others
}

// requireSafeOnType checks what on-type formatting promises at one cursor:
// the tokens and comments stay, except for at most one new "end", which
// leaves one construct fewer unclosed.
func requireSafeOnType(t testing.TB, source string, offset int, reservedGlobal bool) {
	t.Helper()
	options := SyntaxOptions{MaxSourceBytes: 4*len(source) + 64, ReservedGlobal: reservedGlobal}
	snapshot, err := ParseSyntax([]byte(source), options)
	require.NoError(t, err)
	edits, err := snapshot.FormatOnType(offset, OnTypeFormatTrigger, twoSpaces)
	require.NoError(t, err)
	require.NotNil(t, edits)
	repeated, err := snapshot.FormatOnType(offset, OnTypeFormatTrigger, twoSpaces)
	require.NoError(t, err)
	require.Equal(t, edits, repeated)
	result := applyTextEdits(t, source, edits)
	requireTheIndentationOfFormat(t, snapshot, offset, result)
	if len(edits) == 0 {
		return
	}
	ends, others := countEnds(t, source, reservedGlobal)
	resultEnds, resultOthers := countEnds(t, result, reservedGlobal)
	require.Equal(t, others, resultOthers, "tokens of %q at %d", source, offset)
	_, comments, _ := lexicalContent(t, source, reservedGlobal)
	_, resultComments, _ := lexicalContent(t, result, reservedGlobal)
	require.Equal(t, comments, resultComments, "comments of %q at %d", source, offset)
	if resultEnds == ends {
		return
	}
	require.Equal(t, ends+1, resultEnds, "at most one end is inserted: %q at %d", source, offset)
	edited, err := ParseSyntax([]byte(result), options)
	require.NoError(t, err)
	require.Equal(t, snapshot.unclosedBlocks()-1, edited.unclosedBlocks(), "%q at %d became %q", source, offset, result)
	require.LessOrEqual(t, edited.RecoveryCount(), snapshot.RecoveryCount(), "%q at %d became %q", source, offset, result)
	if snapshot.Complete() {
		require.Fail(t, "a complete document lacks no end", "%q at %d became %q", source, offset, result)
	}
}

// requireTheIndentationOfFormat checks that a line break in front of code
// in a complete document leaves that line indented as Format indents it.
func requireTheIndentationOfFormat(t testing.TB, snapshot *SyntaxSnapshot, offset int, result string) {
	t.Helper()
	source := snapshot.Source()
	line := snapshot.lineOf(offset)
	lineStart := snapshot.sourceMap.protocolLineStarts[line]
	code := offset + len(source[offset:]) - len(strings.TrimLeft(source[offset:], " \t\v\f"))
	index, onToken := snapshot.TokenAt(code)
	if !snapshot.Complete() || line == 0 || !isBlank(source[lineStart:offset]) || snapshot.insideCommentOrToken(lineStart) ||
		snapshot.insideCommentOrToken(offset) || !onToken || snapshot.tokens[index].span.Start != code {
		return
	}
	edits, err := snapshot.Format(twoSpaces)
	require.NoError(t, err)
	indentation := func(text string) string {
		sourceMap, err := NewSourceMap([]byte(text))
		require.NoError(t, err)
		start, err := sourceMap.PositionToOffset(Position{Line: line})
		require.NoError(t, err)
		return text[start : len(text)-len(strings.TrimLeft(text[start:], " \t\v\f"))]
	}
	require.Equal(t, indentation(applyTextEdits(t, source, edits)), indentation(result), "line %d of %q", line, source)
}

func TestOnTypeFormattingIsSafeAtEveryLineStartOfEverySeed(t *testing.T) {
	sources := append([]string{}, syntaxSeeds...)
	for _, source := range luaCorpus(t) {
		if len(source) < 8<<10 {
			sources = append(sources, source)
		}
	}
	for _, source := range sources {
		for offset := 1; offset <= len(source); offset++ {
			if !isLineBreakByte(source[offset-1]) {
				continue
			}
			requireSafeOnType(t, source, offset, false)
			// The same cursor in a document that ends there, as it does
			// while the text is being typed.
			requireSafeOnType(t, source[:offset], offset, false)
		}
	}
}

func FuzzFormatOnType(f *testing.F) {
	for _, seed := range syntaxSeeds {
		f.Add(seed, len(seed)/2, false)
	}
	f.Add("function a()\n\tif ready then\n\t\nend", 29, false)
	f.Add("call(function()\n\n)", 16, true)
	f.Fuzz(func(t *testing.T, source string, offset int, reservedGlobal bool) {
		if !utf8.ValidString(source) || len(source) > 1<<12 || offset < 0 || offset > len(source) {
			return
		}
		if offset < len(source) && !utf8.RuneStart(source[offset]) {
			return
		}
		requireSafeOnType(t, source, offset, reservedGlobal)
	})
}
