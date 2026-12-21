package analysis

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/scanner"
	"github.com/cafecito-games/luascript/internal/token"
)

func mustSourceMap(t *testing.T, source string) *SourceMap {
	t.Helper()
	sourceMap, err := NewSourceMap([]byte(source))
	require.NoError(t, err)
	return sourceMap
}

func TestSourceMapConvertsOffsetsToProtocolPositions(t *testing.T) {
	// "😀" is one code point, four UTF-8 bytes and two UTF-16 code units.
	// "e\u0301" is two code points, three bytes and two code units.
	source := "a😀b\r\ne\u0301x\nlast"
	sourceMap := mustSourceMap(t, source)

	cases := []struct {
		offset   int
		position Position
	}{
		{0, Position{0, 0}},
		{1, Position{0, 1}},
		{5, Position{0, 3}},
		{6, Position{0, 4}},
		{8, Position{1, 0}},
		{9, Position{1, 1}},
		{11, Position{1, 2}},
		{12, Position{1, 3}},
		{13, Position{2, 0}},
		{17, Position{2, 4}},
	}
	for _, testCase := range cases {
		position, err := sourceMap.OffsetToPosition(testCase.offset)
		require.NoError(t, err, "offset %d", testCase.offset)
		assert.Equal(t, testCase.position, position, "offset %d", testCase.offset)

		offset, err := sourceMap.PositionToOffset(testCase.position)
		require.NoError(t, err, "position %+v", testCase.position)
		assert.Equal(t, testCase.offset, offset, "position %+v", testCase.position)
	}
	assert.Equal(t, 3, sourceMap.LineCount())
	assert.Equal(t, len(source), sourceMap.Len())
	assert.Equal(t, Position{2, 4}, sourceMap.End())
}

func TestSourceMapRoundTripsEveryRuneBoundary(t *testing.T) {
	sources := []string{
		"",
		"\n",
		"\r\n",
		"\r",
		"a\nb\r\nc\rd",
		"local s = \"😀\"\r\nreturn s -- e\u0301\r\n",
		"x\n\ry\r\n\rz\n\n",
		"👩‍👩‍👧‍👦 = 1",
	}
	for _, source := range sources {
		sourceMap := mustSourceMap(t, source)
		for offset := 0; offset <= len(source); offset++ {
			if offset < len(source) && !utf8.RuneStart(source[offset]) {
				continue
			}
			insideTerminator := offset > 0 && offset < len(source) && source[offset-1] == '\r' && source[offset] == '\n'

			position, err := sourceMap.OffsetToPosition(offset)
			require.NoError(t, err, "%q offset %d", source, offset)
			back, err := sourceMap.PositionToOffset(position)
			require.NoError(t, err, "%q position %+v", source, position)
			if insideTerminator {
				assert.Equal(t, offset-1, back, "%q offset %d", source, offset)
			} else {
				assert.Equal(t, offset, back, "%q offset %d", source, offset)
			}
		}
	}
}

func TestSourceMapCountsUTF16CodeUnits(t *testing.T) {
	source := "a😀e\u0301\U0001F469\u200D\U0001F469z"
	sourceMap := mustSourceMap(t, source)
	for offset := range source {
		position, err := sourceMap.OffsetToPosition(offset)
		require.NoError(t, err)
		assert.Equal(t, len(utf16.Encode([]rune(source[:offset]))), position.Character, "offset %d", offset)
	}
}

func TestSourceMapRejectsUnusableOffsets(t *testing.T) {
	sourceMap := mustSourceMap(t, "a😀b")

	_, err := sourceMap.OffsetToPosition(-1)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = sourceMap.OffsetToPosition(7)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	for _, offset := range []int{2, 3, 4} {
		_, err = sourceMap.OffsetToPosition(offset)
		require.ErrorIs(t, err, ErrOffsetInsideRune, "offset %d", offset)
		_, err = sourceMap.OffsetToScannerPosition(offset)
		require.ErrorIs(t, err, ErrOffsetInsideRune, "offset %d", offset)
	}
	_, err = sourceMap.OffsetToPosition(6)
	require.NoError(t, err)
	_, err = sourceMap.OffsetToScannerPosition(8)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)

	_, err = sourceMap.SpanToRange(Span{Start: 1, End: 3})
	require.ErrorIs(t, err, ErrOffsetInsideRune)
	_, err = sourceMap.SpanToRange(Span{Start: 5, End: 1})
	require.ErrorIs(t, err, ErrInvalidSpan)
}

func TestSourceMapRejectsUnusablePositions(t *testing.T) {
	sourceMap := mustSourceMap(t, "a😀b\r\nc")

	cases := []struct {
		position Position
		expected error
	}{
		{Position{0, 2}, ErrPositionInsideRune},
		{Position{0, 5}, ErrPositionOutOfBounds},
		{Position{0, -1}, ErrPositionOutOfBounds},
		{Position{-1, 0}, ErrPositionOutOfBounds},
		{Position{2, 0}, ErrPositionOutOfBounds},
		{Position{1, 2}, ErrPositionOutOfBounds},
	}
	for _, testCase := range cases {
		_, err := sourceMap.PositionToOffset(testCase.position)
		require.ErrorIs(t, err, testCase.expected, "position %+v", testCase.position)
	}

	_, err := sourceMap.RangeToSpan(Range{Start: Position{1, 1}, End: Position{0, 0}})
	require.ErrorIs(t, err, ErrInvalidSpan)
	span, err := sourceMap.RangeToSpan(Range{Start: Position{0, 1}, End: Position{1, 1}})
	require.NoError(t, err)
	assert.Equal(t, Span{Start: 1, End: 9}, span)
	protocolRange, err := sourceMap.SpanToRange(span)
	require.NoError(t, err)
	assert.Equal(t, Range{Start: Position{0, 1}, End: Position{1, 1}}, protocolRange)
}

func TestSourceMapRejectsInvalidUTF8(t *testing.T) {
	_, err := NewSourceMap([]byte("ok \xff bad"))
	require.ErrorIs(t, err, ErrSourceNotUTF8)
	assert.Contains(t, err.Error(), "offset 3")

	_, err = NewSourceMap([]byte("truncated \xf0\x9f\x98"))
	require.ErrorIs(t, err, ErrSourceNotUTF8)
	assert.Contains(t, err.Error(), "offset 10")
}

func TestSourceMapDoesNotAliasCallerBytes(t *testing.T) {
	source := []byte("ab\ncd")
	sourceMap, err := NewSourceMap(source)
	require.NoError(t, err)
	source[2] = 'x'
	assert.Equal(t, 2, sourceMap.LineCount())
}

func TestSourceMapTreatsOffsetInsideTerminatorAsLineEnd(t *testing.T) {
	sourceMap := mustSourceMap(t, "ab\r\ncd")
	position, err := sourceMap.OffsetToPosition(3)
	require.NoError(t, err)
	assert.Equal(t, Position{0, 2}, position)

	scannerPosition, err := sourceMap.OffsetToScannerPosition(3)
	require.NoError(t, err)
	assert.Equal(t, ScannerPosition{Line: 1, Column: 3}, scannerPosition)
}

func TestSourceMapSeparatesProtocolAndCompilerLines(t *testing.T) {
	// The compiler reads "\n\r" as one line break; the protocol reads two.
	sourceMap := mustSourceMap(t, "a\n\rb")
	assert.Equal(t, 3, sourceMap.LineCount())
	assert.Equal(t, 2, sourceMap.ScannerLineCount())

	position, err := sourceMap.OffsetToPosition(3)
	require.NoError(t, err)
	assert.Equal(t, Position{2, 0}, position)

	scannerPosition, err := sourceMap.OffsetToScannerPosition(3)
	require.NoError(t, err)
	assert.Equal(t, ScannerPosition{Line: 2, Column: 1}, scannerPosition)
}

// scannerTokenPositions returns the position the compiler's scanner reports
// for every token of source, keyed by byte offset.
func scannerTokenPositions(source string) map[int]ScannerPosition {
	positions := map[int]ScannerPosition{}
	lexer := scanner.New("test", []byte(source))
	for {
		scanned := lexer.Scan()
		if scanned == nil {
			return positions
		}
		if scanned.Type == token.INVALID || scanned.Type == token.UNFINISHED {
			return positions
		}
		positions[scanned.Offset] = ScannerPosition{Line: scanned.Line, Column: scanned.Column}
		if scanned.Type == token.EOF {
			return positions
		}
	}
}

func TestSourceMapAgreesWithCompilerScanner(t *testing.T) {
	sources := []string{
		"local a = 1\nlocal b = 2\n",
		"local a = 1\r\nlocal b = 2\r\nreturn a + b",
		"local s = '😀e\u0301' return s\n\rlocal t = [[\nlong\r\n]] return t\r",
		"-- 😀 comment\n\n\nx = 1 --[[ multi\nline ]] y = 2\n",
		"a\n\r\nb\r\n\rc\r\rd\n\ne",
	}
	for _, source := range sources {
		sourceMap := mustSourceMap(t, source)
		positions := scannerTokenPositions(source)
		require.NotEmpty(t, positions)
		for offset, expected := range positions {
			actual, err := sourceMap.OffsetToScannerPosition(offset)
			require.NoError(t, err, "%q offset %d", source, offset)
			assert.Equal(t, expected, actual, "%q offset %d", source, offset)

			back, err := sourceMap.ScannerPositionToOffset(expected)
			require.NoError(t, err, "%q position %+v", source, expected)
			assert.Equal(t, offset, back, "%q position %+v", source, expected)
		}
	}
}

func TestSourceMapLocatesCompilerLines(t *testing.T) {
	sourceMap := mustSourceMap(t, "first\r\nsecond 😀\n\nlast")

	span, err := sourceMap.ScannerLineSpan(2)
	require.NoError(t, err)
	assert.Equal(t, Span{Start: 7, End: 18}, span)

	span, err = sourceMap.ScannerLineSpan(3)
	require.NoError(t, err)
	assert.Equal(t, Span{Start: 19, End: 19}, span)

	_, err = sourceMap.ScannerLineSpan(0)
	require.ErrorIs(t, err, ErrPositionOutOfBounds)
	_, err = sourceMap.ScannerLineSpan(5)
	require.ErrorIs(t, err, ErrPositionOutOfBounds)

	offset, err := sourceMap.ScannerPositionToOffset(ScannerPosition{Line: 2, Column: 9})
	require.NoError(t, err)
	assert.Equal(t, 18, offset)
	_, err = sourceMap.ScannerPositionToOffset(ScannerPosition{Line: 2, Column: 10})
	require.ErrorIs(t, err, ErrPositionOutOfBounds)
	_, err = sourceMap.ScannerPositionToOffset(ScannerPosition{Line: 2, Column: 0})
	require.ErrorIs(t, err, ErrPositionOutOfBounds)
}

func FuzzSourceMapRoundTrip(f *testing.F) {
	for _, seed := range []string{"", "a\r\nb", "😀\n\re\u0301", "\r\r\n\n", strings.Repeat("é\n", 8)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		sourceMap, err := NewSourceMap([]byte(source))
		if !utf8.ValidString(source) {
			require.ErrorIs(t, err, ErrSourceNotUTF8)
			return
		}
		require.NoError(t, err)
		for offset := -1; offset <= len(source)+1; offset++ {
			position, err := sourceMap.OffsetToPosition(offset)
			scannerPosition, scannerErr := sourceMap.OffsetToScannerPosition(offset)
			switch {
			case offset < 0 || offset > len(source):
				require.ErrorIs(t, err, ErrOffsetOutOfBounds)
				require.ErrorIs(t, scannerErr, ErrOffsetOutOfBounds)
				continue
			case offset < len(source) && !utf8.RuneStart(source[offset]):
				require.ErrorIs(t, err, ErrOffsetInsideRune)
				require.ErrorIs(t, scannerErr, ErrOffsetInsideRune)
				continue
			}
			require.NoError(t, err)
			require.NoError(t, scannerErr)

			back, err := sourceMap.PositionToOffset(position)
			require.NoError(t, err)
			scannerBack, err := sourceMap.ScannerPositionToOffset(scannerPosition)
			require.NoError(t, err)

			// Only the offset between the bytes of a two-byte terminator is
			// reported as the preceding line end.
			require.LessOrEqual(t, back, offset)
			require.GreaterOrEqual(t, back, offset-1)
			if back != offset {
				require.Equal(t, "\r\n", source[offset-1:offset+1])
			}
			require.LessOrEqual(t, scannerBack, offset)
			require.GreaterOrEqual(t, scannerBack, offset-1)
			if scannerBack != offset {
				require.Contains(t, []string{"\r\n", "\n\r"}, source[offset-1:offset+1])
			}
		}
	})
}

func TestSourceMapIndexesLongLinesAtRuneBoundaries(t *testing.T) {
	// Split surrogate pairs and other multibyte runes across the byte
	// intervals, including a final rune that ends on a line boundary.
	lines := []string{
		strings.Repeat("a", checkpointBytes),
		strings.Repeat("b", checkpointBytes-1) + "😀",
		strings.Repeat("é𝄞中", 90),
		"",
		strings.Repeat("x", checkpointBytes+1) + "😀",
	}
	sourceMap := mustSourceMap(t, strings.Join(lines, "\r\n"))
	start := 0
	for line, text := range lines {
		character := 0
		for offset, decoded := range text {
			position, err := sourceMap.OffsetToPosition(start + offset)
			require.NoError(t, err)
			require.Equal(t, Position{Line: line, Character: character}, position)
			back, err := sourceMap.PositionToOffset(position)
			require.NoError(t, err)
			require.Equal(t, start+offset, back)
			if utf16.RuneLen(decoded) == 2 {
				_, err = sourceMap.PositionToOffset(Position{Line: line, Character: character + 1})
				require.ErrorIs(t, err, ErrPositionInsideRune)
			}
			character += utf16.RuneLen(decoded)
		}
		end := start + len(text)
		expected := Position{Line: line, Character: character}
		offset, err := sourceMap.PositionToOffset(expected)
		require.NoError(t, err)
		require.Equal(t, end, offset)
		for index := end; index <= min(end+1, sourceMap.Len()); index++ {
			position, err := sourceMap.OffsetToPosition(index)
			require.NoError(t, err)
			require.Equal(t, expected, position)
		}
		_, err = sourceMap.PositionToOffset(Position{Line: line, Character: character + 1})
		require.ErrorIs(t, err, ErrPositionOutOfBounds)
		start = end + len("\r\n")
	}
}
