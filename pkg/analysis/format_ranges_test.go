package analysis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatRangesCombinesTouchedLines(t *testing.T) {
	source := "do\r\n-- 🎵 note  \r\nf( '🎵' )\r\ng( 1 )\r\n  \r\nh( 2 )\r\nend"
	snapshot := mustParseSyntax(t, source)
	comment, first, skipped := strings.Index(source, "--"), strings.Index(source, "f("), strings.Index(source, "g(")
	blank, last := strings.Index(source, "\r\n  "), strings.Index(source, "h(")
	firstSelection := Span{Start: comment + 1, End: skipped}
	lastSelection := Span{Start: blank + 2, End: last}
	point := Span{Start: last + 1, End: last + 1}
	edits, err := snapshot.FormatRanges([]Span{point, lastSelection, firstSelection,
		{Start: first, End: first + 1}, firstSelection, {Start: first + 2, End: first + 3}}, tabs)
	require.NoError(t, err)

	want := "do\r\n\t-- 🎵 note  \r\n\tf('🎵')\r\ng( 1 )\r\n\r\n\th(2)\r\nend"
	assert.Equal(t, want, applyTextEdits(t, source, edits))

	// A second pass over the same lines, with offsets updated, has no edits.
	adjusted := mustParseSyntax(t, want)
	again, err := adjusted.FormatRanges([]Span{
		{Start: strings.Index(want, "\t--"), End: strings.Index(want, "g(")},
		{Start: strings.Index(want, "\r\n\r\n") + 2, End: strings.Index(want, "\r\nend")},
	}, tabs)
	require.NoError(t, err)
	assert.Empty(t, again)

	single, err := snapshot.FormatRange(firstSelection, tabs)
	require.NoError(t, err)
	one, err := snapshot.FormatRanges([]Span{firstSelection}, tabs)
	require.NoError(t, err)
	assert.Equal(t, single, one)
}

func TestFormatRangesValidatesEverySpan(t *testing.T) {
	source := "return   '🎵'"
	snapshot := mustParseSyntax(t, source)
	emoji := strings.Index(source, "🎵")
	for _, invalid := range []struct {
		span Span
		err  error
	}{
		{Span{Start: 3, End: 1}, ErrInvalidSpan},
		{Span{Start: -1, End: 0}, ErrOffsetOutOfBounds},
		{Span{Start: 0, End: len(source) + 1}, ErrOffsetOutOfBounds},
		{Span{Start: emoji + 1, End: len(source)}, ErrOffsetInsideRune},
		{Span{Start: 0, End: emoji + 2}, ErrOffsetInsideRune},
	} {
		edits, err := snapshot.FormatRanges([]Span{{Start: 0, End: len(source)}, invalid.span}, tabs)
		require.ErrorIs(t, err, invalid.err)
		assert.Nil(t, edits)
	}

	edits, err := snapshot.FormatRanges(nil, tabs)
	require.NoError(t, err)
	assert.Equal(t, []TextEdit{}, edits)
	point, err := snapshot.FormatRange(Span{}, tabs)
	require.NoError(t, err)
	require.NotEmpty(t, point)
	edits, err = snapshot.FormatRanges(make([]Span, MaxFormatRanges), tabs)
	require.NoError(t, err)
	assert.Equal(t, point, edits)
	edits, err = snapshot.FormatRanges(make([]Span, MaxFormatRanges+1), tabs)
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
	assert.Nil(t, edits)
	_, err = snapshot.FormatRanges(nil, FormatOptions{TabSize: -1})
	require.ErrorIs(t, err, ErrInvalidQueryOptions)

	incomplete := mustParseSyntax(t, "if true then\nreturn  1")
	edits, err = incomplete.FormatRanges([]Span{{Start: 0, End: 15}}, tabs)
	require.NoError(t, err)
	assert.Equal(t, []TextEdit{}, edits)
	_, err = incomplete.FormatRanges([]Span{{Start: 0, End: 99}}, tabs)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
}

func TestFormatRangesChecksCombinedSourceGrowth(t *testing.T) {
	source := "do\nlocal a\nlocal b\nend"
	snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: len(source) + 1})
	require.NoError(t, err)
	selections := []Span{
		{Start: strings.Index(source, "local a"), End: strings.Index(source, "local a")},
		{Start: strings.Index(source, "local b"), End: strings.Index(source, "local b")},
	}
	for _, span := range selections {
		edits, err := snapshot.FormatRange(span, tabs)
		require.NoError(t, err)
		require.Len(t, edits, 1)
	}
	edits, err := snapshot.FormatRanges(selections, tabs)
	var tooLarge *SourceTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	assert.Equal(t, SourceTooLargeError{Limit: len(source) + 1, Actual: len(source) + 2}, *tooLarge)
	assert.Nil(t, edits)
}

func BenchmarkFormatRange16KiB(b *testing.B) {
	const (
		size  = 16 * 1024
		line  = "f( 123456789 )\n"
		first = "do\n"
		last  = "end -- "
	)
	body := strings.Repeat(line, (size-len(first)-len(last))/len(line))
	source := first + body + last
	source += strings.Repeat(" ", size-len(source))
	snapshot := mustParseSyntax(b, source)
	require.True(b, snapshot.Complete())
	var spans [32]Span
	for index := range spans {
		start := len(first) + index*len(line)*16
		spans[index] = Span{Start: start, End: start + len(line)}
	}
	for _, count := range []int{1, len(spans)} {
		b.Run(fmt.Sprintf("Ranges/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := snapshot.FormatRanges(spans[:count], tabs); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("RepeatedRange/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, span := range spans[:count] {
					if _, err := snapshot.FormatRange(span, tabs); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
