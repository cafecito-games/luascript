package analysis

import (
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"
)

var (
	// ErrSourceNotUTF8 reports source text that is not valid UTF-8. Editor
	// positions count UTF-16 code units, which are undefined for such text.
	ErrSourceNotUTF8 = errors.New("source is not valid UTF-8")
	// ErrOffsetOutOfBounds reports a byte offset before the start or after the
	// end of the source.
	ErrOffsetOutOfBounds = errors.New("byte offset is outside the source")
	// ErrOffsetInsideRune reports a byte offset that splits a UTF-8 sequence.
	ErrOffsetInsideRune = errors.New("byte offset is inside a UTF-8 sequence")
	// ErrPositionOutOfBounds reports a line that does not exist or a column
	// past the end of its line.
	ErrPositionOutOfBounds = errors.New("position is outside the source")
	// ErrPositionInsideRune reports a UTF-16 column that splits a surrogate
	// pair.
	ErrPositionInsideRune = errors.New("position is inside a surrogate pair")
	// ErrInvalidSpan reports a span or range whose end precedes its start.
	ErrInvalidSpan = errors.New("span ends before it starts")
)

// Span is a half-open range [Start, End) of UTF-8 byte offsets in a source.
type Span struct {
	Start int
	End   int
}

// Len returns the number of bytes the span covers.
func (span Span) Len() int {
	return span.End - span.Start
}

// Empty reports whether the span covers no bytes.
func (span Span) Empty() bool {
	return span.End <= span.Start
}

// Contains reports whether offset lies inside the half-open span.
func (span Span) Contains(offset int) bool {
	return span.Start <= offset && offset < span.End
}

// Position is a protocol position: a zero-based line and a zero-based count
// of UTF-16 code units from the start of that line. It encodes as the
// protocol's {"line":0,"character":0}.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is a half-open range between two protocol positions.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// ScannerPosition is a position as the compiler reports it: a one-based line
// and a one-based count of Unicode code points from the start of that line.
type ScannerPosition struct {
	Line   int
	Column int
}

// SourceMap converts between UTF-8 byte offsets, protocol positions and
// compiler positions of one immutable source text. It is safe for concurrent
// use.
//
// Protocol lines end at "\n", "\r\n" or a lone "\r". The compiler additionally
// treats "\n\r" as one line break, so the two line numberings can differ and
// are kept apart. A line never includes its terminator. The only offset that
// lies inside a terminator is the one between the two bytes of a two-byte
// terminator; converting it yields the end of the line it terminates.
type SourceMap struct {
	source             string
	protocolLineStarts []int
	scannerLineStarts  []int
	// Only long protocol lines need an index within the line.
	checkpoints map[int][]utf16Checkpoint
}

// A checkpoint is a rune boundary measured from the start of its line in
// both bytes and UTF-16 units. Queries can arrive in any order, especially
// the two ends of successive nested selection ranges.
type utf16Checkpoint struct {
	offset, character int
}

const checkpointBytes = 128

// NewSourceMap builds the source map of source, which must be valid UTF-8.
func NewSourceMap(source []byte) (*SourceMap, error) {
	if err := validateUTF8(source); err != nil {
		return nil, err
	}
	return newSourceMap(string(source)), nil
}

func validateUTF8(source []byte) error {
	if utf8.Valid(source) {
		return nil
	}
	offset := 0
	for offset < len(source) {
		decoded, width := utf8.DecodeRune(source[offset:])
		if decoded == utf8.RuneError && width == 1 {
			break
		}
		offset += width
	}
	return fmt.Errorf("%w: invalid byte at offset %d", ErrSourceNotUTF8, offset)
}

// newSourceMap indexes source, which the caller has verified to be valid UTF-8.
func newSourceMap(source string) *SourceMap {
	sourceMap := &SourceMap{
		source:             source,
		protocolLineStarts: []int{0},
		scannerLineStarts:  []int{0},
	}
	for offset := 0; offset < len(source); offset++ {
		current := source[offset]
		if current != '\n' && current != '\r' {
			continue
		}
		sourceMap.indexLine(offset)
		if current == '\r' && offset+1 < len(source) && source[offset+1] == '\n' {
			offset++
		}
		sourceMap.protocolLineStarts = append(sourceMap.protocolLineStarts, offset+1)
	}
	sourceMap.indexLine(len(source))
	for offset := 0; offset < len(source); offset++ {
		current := source[offset]
		if current != '\n' && current != '\r' {
			continue
		}
		if offset+1 < len(source) {
			following := source[offset+1]
			if (following == '\n' || following == '\r') && following != current {
				offset++
			}
		}
		sourceMap.scannerLineStarts = append(sourceMap.scannerLineStarts, offset+1)
	}
	return sourceMap
}

// indexLine records the first rune boundary at or after each multiple
// of checkpointBytes, including a boundary at the very end of the line.
func (sourceMap *SourceMap) indexLine(end int) {
	line := len(sourceMap.protocolLineStarts) - 1
	text := sourceMap.source[sourceMap.protocolLineStarts[line]:end]
	if len(text) < checkpointBytes {
		return
	}
	points := make([]utf16Checkpoint, len(text)/checkpointBytes)
	var previous utf16Checkpoint
	for index := range points {
		offset := (index + 1) * checkpointBytes
		for offset < len(text) && !utf8.RuneStart(text[offset]) {
			offset++
		}
		previous.character += utf16Length(text[previous.offset:offset])
		previous.offset = offset
		points[index] = previous
	}
	if sourceMap.checkpoints == nil {
		sourceMap.checkpoints = make(map[int][]utf16Checkpoint)
	}
	sourceMap.checkpoints[line] = points
}

// Len returns the source length in bytes.
func (sourceMap *SourceMap) Len() int {
	return len(sourceMap.source)
}

// LineCount returns the number of protocol lines. A source always has at
// least one line, and a trailing terminator starts a final empty line.
func (sourceMap *SourceMap) LineCount() int {
	return len(sourceMap.protocolLineStarts)
}

// ScannerLineCount returns the number of lines as the compiler counts them.
func (sourceMap *SourceMap) ScannerLineCount() int {
	return len(sourceMap.scannerLineStarts)
}

// End returns the protocol position of the end of the source.
func (sourceMap *SourceMap) End() Position {
	position, _ := sourceMap.OffsetToPosition(len(sourceMap.source))
	return position
}

// CheckOffset reports whether offset is a usable byte offset: inside the
// source or at its end, and not inside a UTF-8 sequence.
func (sourceMap *SourceMap) CheckOffset(offset int) error {
	if offset < 0 || offset > len(sourceMap.source) {
		return fmt.Errorf("%w: offset %d, source length %d", ErrOffsetOutOfBounds, offset, len(sourceMap.source))
	}
	if offset < len(sourceMap.source) && !utf8.RuneStart(sourceMap.source[offset]) {
		return fmt.Errorf("%w: offset %d", ErrOffsetInsideRune, offset)
	}
	return nil
}

// OffsetToPosition converts a byte offset to a protocol position.
func (sourceMap *SourceMap) OffsetToPosition(offset int) (Position, error) {
	if err := sourceMap.CheckOffset(offset); err != nil {
		return Position{}, err
	}
	line, content := locateLine(sourceMap.source, sourceMap.protocolLineStarts, offset)
	var from utf16Checkpoint
	if count := len(content) / checkpointBytes; count > 0 {
		// The offset is a rune boundary, so it cannot fall between a
		// multiple of checkpointBytes and its checkpoint.
		from = sourceMap.checkpoints[line][count-1]
	}
	return Position{Line: line, Character: from.character + utf16Length(content[from.offset:])}, nil
}

// PositionToOffset converts a protocol position to a byte offset.
func (sourceMap *SourceMap) PositionToOffset(position Position) (int, error) {
	if position.Line < 0 || position.Line >= len(sourceMap.protocolLineStarts) {
		return 0, fmt.Errorf("%w: line %d of %d", ErrPositionOutOfBounds, position.Line, len(sourceMap.protocolLineStarts))
	}
	if position.Character < 0 {
		return 0, fmt.Errorf("%w: character %d", ErrPositionOutOfBounds, position.Character)
	}
	line := lineContent(sourceMap.source, sourceMap.protocolLineStarts, position.Line)
	remaining := position.Character
	if points := sourceMap.checkpoints[position.Line]; len(points) > 0 {
		next := sort.Search(len(points), func(index int) bool { return points[index].character > position.Character })
		if next > 0 {
			from := points[next-1]
			remaining -= from.character
			line.start += from.offset
			line.text = line.text[from.offset:]
		}
	}
	for index, decoded := range line.text {
		if remaining == 0 {
			return line.start + index, nil
		}
		remaining -= utf16Width(decoded)
		if remaining < 0 {
			return 0, fmt.Errorf("%w: line %d, character %d", ErrPositionInsideRune, position.Line, position.Character)
		}
	}
	if remaining != 0 {
		return 0, fmt.Errorf("%w: line %d has no character %d", ErrPositionOutOfBounds, position.Line, position.Character)
	}
	return line.start + len(line.text), nil
}

// SpanToRange converts a byte span to a protocol range.
func (sourceMap *SourceMap) SpanToRange(span Span) (Range, error) {
	if span.End < span.Start {
		return Range{}, fmt.Errorf("%w: [%d, %d)", ErrInvalidSpan, span.Start, span.End)
	}
	start, err := sourceMap.OffsetToPosition(span.Start)
	if err != nil {
		return Range{}, err
	}
	if span.Start == span.End {
		return Range{Start: start, End: start}, nil
	}
	end, err := sourceMap.OffsetToPosition(span.End)
	if err != nil {
		return Range{}, err
	}
	return Range{Start: start, End: end}, nil
}

// RangeToSpan converts a protocol range to a byte span.
func (sourceMap *SourceMap) RangeToSpan(protocolRange Range) (Span, error) {
	start, err := sourceMap.PositionToOffset(protocolRange.Start)
	if err != nil {
		return Span{}, err
	}
	end, err := sourceMap.PositionToOffset(protocolRange.End)
	if err != nil {
		return Span{}, err
	}
	if end < start {
		return Span{}, fmt.Errorf("%w: [%d, %d)", ErrInvalidSpan, start, end)
	}
	return Span{Start: start, End: end}, nil
}

// OffsetToScannerPosition converts a byte offset to the line and column the
// compiler reports for it.
func (sourceMap *SourceMap) OffsetToScannerPosition(offset int) (ScannerPosition, error) {
	if err := sourceMap.CheckOffset(offset); err != nil {
		return ScannerPosition{}, err
	}
	line, content := locateLine(sourceMap.source, sourceMap.scannerLineStarts, offset)
	return ScannerPosition{Line: line + 1, Column: utf8.RuneCountInString(content) + 1}, nil
}

// ScannerPositionToOffset converts a compiler line and column to a byte
// offset. The column one past the last code point of a line is its end.
func (sourceMap *SourceMap) ScannerPositionToOffset(position ScannerPosition) (int, error) {
	if position.Line < 1 || position.Line > len(sourceMap.scannerLineStarts) {
		return 0, fmt.Errorf("%w: compiler line %d of %d", ErrPositionOutOfBounds, position.Line, len(sourceMap.scannerLineStarts))
	}
	if position.Column < 1 {
		return 0, fmt.Errorf("%w: compiler column %d", ErrPositionOutOfBounds, position.Column)
	}
	line := lineContent(sourceMap.source, sourceMap.scannerLineStarts, position.Line-1)
	remaining := position.Column - 1
	for index := range line.text {
		if remaining == 0 {
			return line.start + index, nil
		}
		remaining--
	}
	if remaining != 0 {
		return 0, fmt.Errorf("%w: compiler line %d has no column %d", ErrPositionOutOfBounds, position.Line, position.Column)
	}
	return line.start + len(line.text), nil
}

// ScannerLineSpan returns the byte span of a one-based compiler line without
// its terminator. It locates compiler errors that carry a line but no column.
func (sourceMap *SourceMap) ScannerLineSpan(line int) (Span, error) {
	if line < 1 || line > len(sourceMap.scannerLineStarts) {
		return Span{}, fmt.Errorf("%w: compiler line %d of %d", ErrPositionOutOfBounds, line, len(sourceMap.scannerLineStarts))
	}
	content := lineContent(sourceMap.source, sourceMap.scannerLineStarts, line-1)
	return Span{Start: content.start, End: content.start + len(content.text)}, nil
}

type sourceLine struct {
	start int
	text  string
}

// lineContent returns the line at a zero-based index of lineStarts without
// its terminator.
func lineContent(source string, lineStarts []int, index int) sourceLine {
	start := lineStarts[index]
	end := len(source)
	if index+1 < len(lineStarts) {
		// A line holds no terminator bytes of its own, so any that precede the
		// next line's start belong to this line's terminator.
		end = lineStarts[index+1] - 1
		if end > start && (source[end-1] == '\n' || source[end-1] == '\r') {
			end--
		}
	}
	return sourceLine{start: start, text: source[start:end]}
}

// locateLine returns the zero-based index of the line holding offset and the
// line's text before offset. An offset inside the line's terminator is
// treated as the end of the line.
func locateLine(source string, lineStarts []int, offset int) (int, string) {
	index := sort.Search(len(lineStarts), func(candidate int) bool {
		return lineStarts[candidate] > offset
	}) - 1
	line := lineContent(source, lineStarts, index)
	return index, line.text[:min(offset-line.start, len(line.text))]
}

func utf16Width(decoded rune) int {
	if decoded >= 0x10000 {
		return 2
	}
	return 1
}

func utf16Length(text string) int {
	length := 0
	for _, decoded := range text {
		length += utf16Width(decoded)
	}
	return length
}
