package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/compiler"
)

var (
	tabs      = FormatOptions{}
	twoSpaces = FormatOptions{InsertSpaces: true, TabSize: 2}
)

// applyTextEdits applies protocol edits to source the way a client does,
// and fails unless they are ordered, disjoint and inside the source.
func applyTextEdits(t testing.TB, source string, edits []TextEdit) string {
	t.Helper()
	sourceMap, err := NewSourceMap([]byte(source))
	require.NoError(t, err)
	var builder strings.Builder
	position := 0
	for _, edit := range edits {
		span, err := sourceMap.RangeToSpan(edit.Range)
		require.NoError(t, err)
		require.GreaterOrEqual(t, span.Start, position, "edits must be ordered and must not overlap")
		builder.WriteString(source[position:span.Start])
		builder.WriteString(edit.NewText)
		position = span.End
	}
	builder.WriteString(source[position:])
	return builder.String()
}

func formatted(t testing.TB, source string, options FormatOptions) string {
	t.Helper()
	edits, err := mustParseSyntax(t, source).Format(options)
	require.NoError(t, err)
	require.NotNil(t, edits)
	return applyTextEdits(t, source, edits)
}

func TestFormatAppliesTheFixedStyle(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"blocks indent their bodies",
			"function npc.on_notice( ctx )\nif ctx then\nreturn 1\nelseif other then\nreturn 2\nelse\nreturn 3\nend\nend",
			"function npc.on_notice(ctx)\n\tif ctx then\n\t\treturn 1\n\telseif other then\n\t\treturn 2\n\telse\n\t\treturn 3\n\tend\nend"},
		{"loops",
			"for i=1,10 do\nwhile x do\nrepeat\nx=x-1\nuntil x<0\nend\nend\ndo\nlocal y\nend",
			"for i = 1, 10 do\n\twhile x do\n\t\trepeat\n\t\t\tx = x - 1\n\t\tuntil x < 0\n\tend\nend\ndo\n\tlocal y\nend"},
		{"brackets indent their lines",
			"local t={\na=1,\nb={\n2,\n},\n}\ncall(\none,\ntwo\n)",
			"local t = {\n\ta = 1,\n\tb = {\n\t\t2,\n\t},\n}\ncall(\n\tone,\n\ttwo\n)"},
		{"openers of one line indent once",
			"call(function()\nreturn 1\nend)\ncall(a, {\nb = 1,\n})",
			"call(function()\n\treturn 1\nend)\ncall(a, {\n\tb = 1,\n})"},
		{"a continued statement indents once more",
			"local total = first\n+ second\n+ third\nlocal chained = builder\n:add(1)\n:build()\nreturn total",
			"local total = first\n\t+ second\n\t+ third\nlocal chained = builder\n\t:add(1)\n\t:build()\nreturn total"},
		{"a block inside a continued statement",
			"local handler = fallback\nor function()\nreturn 1\nend",
			"local handler = fallback\n\tor function()\n\t\treturn 1\n\tend"},
		{"a multiline condition",
			"if first and\nsecond then\nreturn\nend",
			"if first and\n\tsecond then\n\treturn\nend"},
		{"spacing inside a line",
			"local  a,b=1 ,2\nt [ 1 ] = f ( a , b )\nx.y : z ( )\nlocal n=- 1+- -a* # t\nlocal o = not  p and ~ q\nlocal c = a..b .. 'x'",
			"local a, b = 1, 2\nt[1] = f(a, b)\nx.y:z()\nlocal n = -1 + - -a * #t\nlocal o = not p and ~q\nlocal c = a .. b .. 'x'"},
		{"tables, strings and functions as arguments",
			"f{ 1,2 }\ng'text'\nlocal h = function ( ... ) return ... end\nlocal e = { }",
			"f {1, 2}\ng 'text'\nlocal h = function(...) return ... end\nlocal e = {}"},
		{"labels and attributes",
			"local limit < const > = 5\n:: top ::\ngoto  top",
			"local limit <const> = 5\n::top::\ngoto top"},
		{"tokens that would fuse keep their space",
			"local a = b - -c\nlocal d = t[ [[key]] ]\nlocal e = 1 .. 2",
			"local a = b - -c\nlocal d = t[ [[key]]]\nlocal e = 1 .. 2"},
		{"comments take the indentation of the code they precede",
			"if a then\n-- body\nwork()\n-- still body\nend\nlocal sum = one\n-- why\n+ two",
			"if a then\n\t-- body\n\twork()\n\t-- still body\nend\nlocal sum = one\n\t-- why\n\t+ two"},
		{"trailing whitespace and blank lines",
			"local a = 1  \t\n   \n\t\nlocal b = 2 \n  ",
			"local a = 1\n\n\nlocal b = 2\n"},
		{"the gap before a trailing comment is kept",
			"local a = 1      -- aligned\nlocal bb = 2     -- aligned\nf( a ) --[[ inline ]]  g( a )",
			"local a = 1      -- aligned\nlocal bb = 2     -- aligned\nf(a) --[[ inline ]]  g(a)"},
		{"a leading comment",
			"   -- header\n  local a = 1",
			"-- header\nlocal a = 1"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, formatted(t, testCase.source, tabs))
			assert.Equal(t, strings.ReplaceAll(testCase.want, "\t", "  "), formatted(t, testCase.source, twoSpaces))
		})
	}
}

func TestFormatLeavesCommentsStringsAndLineEndingsAsTheyAre(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"a long string keeps every byte",
			"if a then\nlocal text = [[\n  first   \n\tsecond\n]]   \nend",
			"if a then\n\tlocal text = [[\n  first   \n\tsecond\n]]\nend"},
		{"a long comment keeps every byte",
			"do\n--[==[ one   \n   two ]==]   local a = 1\nend",
			"do\n\t--[==[ one   \n   two ]==]   local a = 1\nend"},
		{"a line comment keeps its trailing whitespace",
			"do\nlocal a = 1 -- note   \n-- alone  \t\nend",
			"do\n\tlocal a = 1 -- note   \n\t-- alone  \t\nend"},
		{"a quoted string that continues on the next line",
			"do\nlocal text = \"one\\\n  two\"  \nlocal skip = 'a\\z\n     b'\nend",
			"do\n\tlocal text = \"one\\\n  two\"\n\tlocal skip = 'a\\z\n     b'\nend"},
		{"CRLF line endings",
			"if a then  \r\nwork( )\r\n  \r\nend\r\n",
			"if a then\r\n\twork()\r\n\r\nend\r\n"},
		{"lone CR and mixed line endings",
			"if a then\rwork( )\r\nmore( )\n  end",
			"if a then\r\twork()\r\n\tmore()\nend"},
		{"text without a final line break gets none, and text with one keeps it",
			"do\nend\n\n",
			"do\nend\n\n"},
		{"non-BMP characters before the edited text",
			"do\nlocal clef = \"𝄞\"  ;  local   n=1 -- 𝄞\nend",
			"do\n\tlocal clef = \"𝄞\"; local n = 1 -- 𝄞\nend"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, formatted(t, testCase.source, tabs))
		})
	}
}

func TestFormatReturnsNoEditsForSourceThatIsNotComplete(t *testing.T) {
	for _, source := range []string{
		"if a then\nwork( )",
		"local a = = 1\nwork( )",
		"local text = \"unfinished\nwork( )",
		"work( ) --[[ unfinished",
		"call( a,\nwork( )",
		"end\nwork( )",
		strings.Repeat("(", DefaultMaxSyntaxDepth+1) + "1" + strings.Repeat(")", DefaultMaxSyntaxDepth+1),
	} {
		snapshot := mustParseSyntax(t, source)
		require.False(t, snapshot.Complete(), source)
		edits, err := snapshot.Format(tabs)
		require.NoError(t, err)
		assert.Equal(t, []TextEdit{}, edits, source)
		edits, err = snapshot.FormatRange(Span{Start: 0, End: len(source)}, tabs)
		require.NoError(t, err)
		assert.Equal(t, []TextEdit{}, edits, source)
	}
}

func TestFormatRejectsOptionsItCannotHonor(t *testing.T) {
	snapshot := mustParseSyntax(t, "local a = 1")
	for _, options := range []FormatOptions{
		{InsertSpaces: true}, {InsertSpaces: true, TabSize: -1}, {InsertSpaces: true, TabSize: MaxFormatTabSize + 1}, {TabSize: -1},
	} {
		_, err := snapshot.Format(options)
		require.ErrorIs(t, err, ErrInvalidQueryOptions)
		_, err = snapshot.FormatRange(Span{}, options)
		require.ErrorIs(t, err, ErrInvalidQueryOptions)
		_, err = snapshot.FormatOnType(0, OnTypeFormatTrigger, options)
		require.ErrorIs(t, err, ErrInvalidQueryOptions)
	}
	for _, options := range []FormatOptions{{TabSize: 400}, {InsertSpaces: true, TabSize: 1}, {InsertSpaces: true, TabSize: MaxFormatTabSize}} {
		_, err := snapshot.Format(options)
		require.NoError(t, err)
	}
}

func TestFormatFailsRatherThanGrowTextOverTheSourceLimit(t *testing.T) {
	source := "do\nlocal a\nend"
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: len(source) + 1})
	require.NoError(t, err)
	edits, err := snapshot.Format(tabs)
	require.NoError(t, err)
	assert.Equal(t, "do\n\tlocal a\nend", applyTextEdits(t, source, edits))

	var tooLarge *SourceTooLargeError
	_, err = snapshot.Format(twoSpaces)
	require.ErrorAs(t, err, &tooLarge)
	assert.Equal(t, SourceTooLargeError{Limit: len(source) + 1, Actual: len(source) + 2}, *tooLarge)
	_, err = snapshot.FormatRange(Span{Start: 0, End: len(source)}, twoSpaces)
	require.ErrorAs(t, err, &tooLarge)
}

func TestFormatRangeEditsOnlyTheLinesItTouches(t *testing.T) {
	source := "if a then\nwork( 1 )\nwork( 2 )\nwork( 3 )\nend"
	lines := strings.SplitAfter(source, "\n")
	lineSpan := func(first, last int) Span {
		start := len(strings.Join(lines[:first], ""))
		return Span{Start: start, End: start + len(strings.TrimSuffix(strings.Join(lines[first:last+1], ""), "\n"))}
	}
	snapshot := mustParseSyntax(t, source)
	rangeFormatted := func(span Span) string {
		edits, err := snapshot.FormatRange(span, tabs)
		require.NoError(t, err)
		require.NotNil(t, edits)
		return applyTextEdits(t, source, edits)
	}
	assert.Equal(t, "if a then\nwork( 1 )\n\twork(2)\nwork( 3 )\nend", rangeFormatted(lineSpan(2, 2)))
	assert.Equal(t, "if a then\n\twork(1)\n\twork(2)\nwork( 3 )\nend", rangeFormatted(lineSpan(1, 2)))
	// A range that ends at the start of a line leaves that line alone.
	untilThird := lineSpan(1, 2)
	untilThird.End++
	assert.Equal(t, "if a then\n\twork(1)\n\twork(2)\nwork( 3 )\nend", rangeFormatted(untilThird))
	// An empty range formats the line it is on.
	assert.Equal(t, "if a then\nwork( 1 )\nwork( 2 )\n\twork(3)\nend", rangeFormatted(Span{Start: lineSpan(3, 3).Start, End: lineSpan(3, 3).Start}))
	assert.Equal(t, formatted(t, source, tabs), rangeFormatted(Span{Start: 0, End: len(source)}))

	for _, span := range []Span{{Start: -1, End: 2}, {Start: 0, End: len(source) + 1}, {Start: 3, End: 2}} {
		_, err := snapshot.FormatRange(span, tabs)
		require.Error(t, err)
	}
	_, err := mustParseSyntax(t, "local clef = '𝄞'").FormatRange(Span{Start: 0, End: 15}, tabs)
	require.ErrorIs(t, err, ErrOffsetInsideRune)
}

// lexicalContent lists the tokens and comments of a text, and its line
// breaks, which are everything a formatter must not change.
func lexicalContent(t testing.TB, source string, reservedGlobal bool) (tokens, comments []string, lineBreaks string) {
	t.Helper()
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: max(len(source), 1), ReservedGlobal: reservedGlobal})
	require.NoError(t, err)
	for _, lexical := range snapshot.Tokens() {
		tokens = append(tokens, lexical.Kind.String()+" "+lexical.Text)
	}
	for comment := range snapshot.Comments() {
		text, err := snapshot.Text(comment.Span)
		require.NoError(t, err)
		comments = append(comments, text)
	}
	var breaks strings.Builder
	for index := range len(source) {
		if isLineBreakByte(source[index]) {
			breaks.WriteByte(source[index])
		}
	}
	return tokens, comments, breaks.String()
}

// editorLines is the number of lines the protocol sees in source.
func editorLines(t testing.TB, source string) int {
	t.Helper()
	sourceMap, err := NewSourceMap([]byte(source))
	require.NoError(t, err)
	return sourceMap.End().Line
}

// compilerLines is the number of line breaks the Lua scanner sees, which
// takes "\r\n" and "\n\r" as one each.
func compilerLines(source string) int {
	lines := 0
	for len(source) > 0 {
		switch {
		case strings.HasPrefix(source, "\r\n"), strings.HasPrefix(source, "\n\r"):
			lines++
			source = source[2:]
		case source[0] == '\r', source[0] == '\n':
			lines++
			source = source[1:]
		default:
			source = source[1:]
		}
	}
	return lines
}

// compiledCode compiles source and returns its bytecode with its line
// table and constants, or the compiler's error.
func compiledCode(source string, reservedGlobal bool) ([]byte, error) {
	unit, err := compiler.Compile("chunk", []byte(source), compiler.Options{ReservedGlobal: reservedGlobal})
	if err != nil {
		return nil, err
	}
	return code.MarshalUnit(code.BinaryMetadata{Name: "chunk"}, unit.Code)
}

// requireSafeFormat formats source under every option and checks what the
// formatter promises: the same tokens, comments and line breaks, the same
// compiled code, a second run without edits, and no edits at all for
// source that is not complete.
func requireSafeFormat(t testing.TB, source string, reservedGlobal, compile bool) {
	t.Helper()
	parseOptions := SyntaxOptions{MaxSourceBytes: 4*len(source) + 64, ReservedGlobal: reservedGlobal}
	snapshot, err := ParseSyntax([]byte(source), parseOptions)
	require.NoError(t, err)
	for _, options := range []FormatOptions{tabs, twoSpaces} {
		edits, err := snapshot.Format(options)
		require.NoError(t, err)
		require.NotNil(t, edits)
		if !snapshot.Complete() {
			require.Empty(t, edits, "incomplete source must not be edited: %q", source)
			continue
		}
		if options == tabs {
			for index, edit := range snapshot.layoutEdits("\t") {
				require.Equal(t, snapshot.rangeOf(edit.span), edits[index].Range)
			}
		}
		result := applyTextEdits(t, source, edits)
		tokens, comments, lineBreaks := lexicalContent(t, source, reservedGlobal)
		formattedTokens, formattedComments, formattedBreaks := lexicalContent(t, result, reservedGlobal)
		require.Equal(t, tokens, formattedTokens, "tokens of %q", source)
		require.Equal(t, comments, formattedComments, "comments of %q", source)
		require.Equal(t, lineBreaks, formattedBreaks, "line breaks of %q", source)
		require.Equal(t, editorLines(t, source), editorLines(t, result), "lines an editor counts in %q", source)
		require.Equal(t, compilerLines(source), compilerLines(result), "lines the compiler counts in %q", source)

		reformatted, err := ParseSyntax([]byte(result), parseOptions)
		require.NoError(t, err)
		require.True(t, reformatted.Complete())
		again, err := reformatted.Format(options)
		require.NoError(t, err)
		require.Empty(t, again, "formatting twice must change nothing: %q became %q", source, result)

		repeated, err := snapshot.Format(options)
		require.NoError(t, err)
		require.Equal(t, edits, repeated)

		whole, err := snapshot.FormatRange(Span{Start: 0, End: len(source)}, options)
		require.NoError(t, err)
		require.Equal(t, edits, whole)

		if !compile {
			continue
		}
		before, beforeErr := compiledCode(source, reservedGlobal)
		after, afterErr := compiledCode(result, reservedGlobal)
		if beforeErr != nil {
			var expected, actual *compiler.Error
			require.ErrorAs(t, beforeErr, &expected)
			require.ErrorAs(t, afterErr, &actual, "the formatted text must fail like the original")
			require.Equal(t, expected.Line, actual.Line)
			require.Equal(t, expected.Message, actual.Message)
			continue
		}
		require.NoError(t, afterErr)
		require.Equal(t, before, after, "the formatted text must compile to the same code: %q", source)
	}
}

func TestFormatIsSafeOnEverySeedAndItsTruncations(t *testing.T) {
	for _, seed := range syntaxSeeds {
		for end := 0; end <= len(seed); end++ {
			if end < len(seed) && !utf8.RuneStart(seed[end]) {
				continue
			}
			for _, reservedGlobal := range []bool{false, true} {
				requireSafeFormat(t, seed[:end], reservedGlobal, true)
			}
		}
	}
}

// unformatted rewrites the whitespace between tokens so that a formatter
// has something to do everywhere: every run of spaces and tabs outside
// tokens and comments becomes two spaces and a tab.
func unformatted(t testing.TB, source string) string {
	t.Helper()
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: max(len(source), 1)})
	require.NoError(t, err)
	var builder strings.Builder
	position := 0
	write := func(end int) {
		gap := source[position:end]
		for len(gap) > 0 {
			run := len(gap) - len(strings.TrimLeft(gap, " \t"))
			if run > 0 {
				builder.WriteString("  \t")
				gap = gap[run:]
				continue
			}
			builder.WriteByte(gap[0])
			gap = gap[1:]
		}
	}
	tokenIndex, comments := 0, snapshot.comments
	for tokenIndex < snapshot.significantCount || len(comments) > 0 {
		var span Span
		if len(comments) == 0 || (tokenIndex < snapshot.significantCount && snapshot.tokens[tokenIndex].span.Start < comments[0].Span.Start) {
			span = snapshot.tokens[tokenIndex].span
			tokenIndex++
		} else {
			span, comments = comments[0].Span, comments[1:]
		}
		write(span.Start)
		builder.WriteString(source[span.Start:span.End])
		position = span.End
	}
	write(len(source))
	return builder.String()
}

func luaCorpus(t testing.TB) map[string]string {
	t.Helper()
	corpus := map[string]string{}
	for _, pattern := range []string{
		filepath.Join("..", "..", "conformance", "testdata", "lua-5.5.0-tests", "*.lua"),
		filepath.Join("..", "..", "conformance", "testdata", "lua-5.5.0-tests", "*", "*.lua"),
		filepath.Join("..", "headless", "parity", "fixtures", "v1", "*", "source.lua"),
		filepath.Join("..", "..", "cmd", "luascript", "testdata", "*.lua"),
	} {
		files, err := filepath.Glob(pattern)
		require.NoError(t, err)
		for _, file := range files {
			source, err := os.ReadFile(file)
			require.NoError(t, err)
			if utf8.Valid(source) {
				corpus[file] = strings.ReplaceAll(string(source), cursorMarker, "")
			}
		}
	}
	return corpus
}

// The Lua sources this repository tests with are formatted as they are and
// with their whitespace scrambled. Either way the tokens, comments, line
// breaks and compiled code stay what they were.
func TestFormatIsSafeOnTheLuaSourcesOfTheRepository(t *testing.T) {
	corpus := luaCorpus(t)
	require.NotEmpty(t, corpus)
	complete := 0
	for file, source := range corpus {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: max(len(source), 1)})
		require.NoError(t, err, file)
		if snapshot.Complete() {
			complete++
		}
		requireSafeFormat(t, source, false, true)
		requireSafeFormat(t, unformatted(t, source), false, true)
	}
	t.Logf("%d of %d sources are complete and were formatted", complete, len(corpus))
	assert.Positive(t, complete)
}

func FuzzFormat(f *testing.F) {
	for _, seed := range syntaxSeeds {
		f.Add(seed, false)
		f.Add(seed, true)
	}
	f.Add("local a = b - -c\nlocal d = t[ [[key]] ]\r\nlocal e = 1 .. 2\rreturn ...", false)
	f.Add("call(function()\nreturn 1\nend, {\n1,\n})\nlocal s = builder\n:add(1)", false)
	f.Add("local a = 1\r \n\r\t\nreturn a\n \r", false)
	f.Add("do work()\nnext(first(1),\nx)\nend", false)
	f.Fuzz(func(t *testing.T, source string, reservedGlobal bool) {
		if !utf8.ValidString(source) || len(source) > 1<<12 {
			return
		}
		requireSafeFormat(t, source, reservedGlobal, false)
	})
}

func TestFormatKeepsCommentRunsAtTheRightDepth(t *testing.T) {
	source := "do\n-- first\n-- second\n--[[ inline ]] end"
	assert.Equal(t, "do\n\t-- first\n\t-- second\n--[[ inline ]] end", formatted(t, source, tabs))

	source = "local sum = 1\n-- first\n-- second\n+ 2"
	assert.Equal(t, "local sum = 1\n\t-- first\n\t-- second\n\t+ 2", formatted(t, source, tabs))
}

func TestFormatChecksSizeAfterAllSelectedEdits(t *testing.T) {
	// The first edit grows the source beyond the limit, but deleting
	// trailing whitespace on the next line makes the full layout fit.
	source := "do\nwork()\nend  "
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: len(source)})
	require.NoError(t, err)
	edits, err := snapshot.Format(twoSpaces)
	require.NoError(t, err)
	assert.Equal(t, "do\n  work()\nend", applyTextEdits(t, source, edits))

	_, err = snapshot.FormatRange(Span{Start: 3, End: 9}, twoSpaces)
	var tooLarge *SourceTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	assert.Equal(t, len(source)+2, tooLarge.Actual)
	edits, err = snapshot.FormatRange(Span{Start: 10, End: len(source)}, twoSpaces)
	require.NoError(t, err)
	assert.Equal(t, "do\nwork()\nend", applyTextEdits(t, source, edits))
}
