package analysis

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// MaxFormatTabSize is the largest FormatOptions.TabSize.
const MaxFormatTabSize = 16

// MaxFormatRanges is the most spans one FormatRanges request accepts.
const MaxFormatRanges = 1024

// FormatOptions says how the editor indents. It is the only thing about
// the style a caller chooses. The values are those of the protocol's
// FormattingOptions.
type FormatOptions struct {
	// InsertSpaces indents with TabSize spaces a level. Without it a level
	// is one tab.
	InsertSpaces bool
	// TabSize is the number of spaces of one level, from 1 to
	// MaxFormatTabSize. It is only read with InsertSpaces, and must not be
	// negative without it.
	TabSize int
}

func (options FormatOptions) indentUnit() (string, error) {
	switch {
	case !options.InsertSpaces && options.TabSize >= 0:
		return "\t", nil
	case options.InsertSpaces && options.TabSize >= 1 && options.TabSize <= MaxFormatTabSize:
		return strings.Repeat(" ", options.TabSize), nil
	}
	return "", fmt.Errorf("%w: a tab size of %d; it must be from 1 to %d", ErrInvalidQueryOptions, options.TabSize, MaxFormatTabSize)
}

// Format returns the edits that put the document in the one style this
// package formats to. The style has no options beyond the indentation unit
// of FormatOptions.
//
// # What changes
//
// Only spaces and tabs between tokens change. Every token, every comment
// and every line break stays byte for byte what it was, and no token moves
// to another line, so the formatted text compiles to the same code with the
// same line numbers.
//
//   - Indentation. A line that starts with a token or a comment is indented
//     by one unit for each block ("function", "then", "else", "do" and
//     "repeat" bodies) and each bracket ("(", "[" and "{") that is open at
//     its start. A line that starts with what closes one, such as "end",
//     "else", "until" or ")", is indented one unit less than the lines
//     inside it. A bracket followed on its line by another bracket or by
//     a block that stays open past the line gives its unit to that one,
//     so the body of "call(function()" and of "call({" is one level deep
//     and "end)" and "})" close both. A line that continues a statement begun on an earlier line,
//     outside any bracket, is indented one unit more than that statement
//     for as long as the statement lasts.
//   - A comment on a line of its own is indented like the next line of
//     code, unless that line closes a block or bracket, in which case the
//     comment is indented like the code before it.
//   - Spacing inside a line. Two tokens with only spaces or tabs between
//     them are set one space apart, except that nothing is left after "(",
//     "[" and "{", before ")", "]", "}", "," and ";", around the "." and
//     ":" of a member or method, before the "(" of a call or a parameter
//     list, before the "[" of an index, after a unary "-", "#" or "~",
//     inside "::label::" and "<const>", and between "..." and the name of a
//     named vararg parameter. A space is kept wherever two tokens would
//     otherwise read as one, as in "- -x".
//   - Whitespace at the end of a line is removed, and a line of only
//     whitespace becomes empty.
//
// # What never changes
//
// The inside of a comment or a string, including the trailing whitespace
// of a line comment and every line of a long string or long comment; the
// space between a token and a comment on the same line, so aligned
// trailing comments stay aligned; blank lines; line endings, whichever of
// "\n", "\r\n" and "\r" each line has; and whether the text ends with a
// line break. Whitespace between a "\r" and a "\n" that are two line
// breaks is kept as well, since without it they would read as one.
//
// # When nothing is returned
//
// A document that is not Complete is returned no edits: where syntax is
// missing or unexpected the structure is a guess, and so would its layout
// be. The edits are also withheld if the formatted text does not scan to
// the same tokens and comments as the original or does not have its
// lines, which the rules above rule out and which is checked all the same.
//
// The result is never nil, is ordered by position, and its edits do not
// overlap. Formatting the formatted text returns no edits. It fails for
// invalid options and, with a *SourceTooLargeError, when the formatted
// text would be over the snapshot's source limit. The result depends only
// on the snapshot and the options.
func (snapshot *SyntaxSnapshot) Format(options FormatOptions) ([]TextEdit, error) {
	unit, err := options.indentUnit()
	if err != nil {
		return nil, err
	}
	if !snapshot.Complete() {
		return []TextEdit{}, nil
	}
	return snapshot.acceptLayout(snapshot.layoutEdits(unit))
}

// FormatRange returns the edits of Format that fall on the lines a span
// touches. A span that ends at the very start of a line does not touch
// that line, unless it is empty. Every edit of Format lies within one
// line, so the lines outside the span keep their text.
//
// It fails as Format does, and for a span outside the source, inside a
// UTF-8 sequence or ending before it starts.
func (snapshot *SyntaxSnapshot) FormatRange(span Span, options FormatOptions) ([]TextEdit, error) {
	return snapshot.FormatRanges([]Span{span}, options)
}

// FormatRanges returns the edits of Format on the union of the lines the
// spans touch, with the same selection rules as FormatRange. Span order
// and overlap do not affect the result. An empty list selects no lines.
//
// It fails as FormatRange does for any invalid span, and with
// ErrInvalidQueryOptions for more than MaxFormatRanges spans.
func (snapshot *SyntaxSnapshot) FormatRanges(spans []Span, options FormatOptions) ([]TextEdit, error) {
	unit, err := options.indentUnit()
	if err != nil {
		return nil, err
	}
	if len(spans) > MaxFormatRanges {
		return nil, fmt.Errorf("%w: %d ranges, over the limit of %d", ErrInvalidQueryOptions, len(spans), MaxFormatRanges)
	}
	if len(spans) == 0 {
		return []TextEdit{}, nil
	}
	var single [1]Span
	lines := single[:]
	if len(spans) > 1 {
		lines = make([]Span, len(spans))
	}
	for index, span := range spans {
		if _, err := snapshot.sourceMap.SpanToRange(span); err != nil {
			return nil, err
		}
		lines[index] = snapshot.touchedLines(span)
	}
	if !snapshot.Complete() {
		return []TextEdit{}, nil
	}
	if len(lines) > 1 {
		lines = mergeLineSpans(lines)
	}

	edits := snapshot.layoutEdits(unit)
	selected := edits[:0]
	for _, edit := range edits {
		for len(lines) > 0 && lines[0].End <= edit.span.Start {
			lines = lines[1:]
		}
		if len(lines) == 0 {
			break
		}
		if lines[0].Start <= edit.span.Start {
			selected = append(selected, edit)
		}
	}
	return snapshot.acceptLayout(selected)
}

// touchedLines expands a checked span to half-open byte bounds of the
// selected lines. The final line includes the end-of-source position.
func (snapshot *SyntaxSnapshot) touchedLines(span Span) Span {
	starts := snapshot.sourceMap.protocolLineStarts
	first, last := snapshot.lineOf(span.Start), snapshot.lineOf(span.End)
	if last > first && starts[last] == span.End {
		last--
	}
	end := len(snapshot.source) + 1
	if last+1 < len(starts) {
		end = starts[last+1]
	}
	return Span{Start: starts[first], End: end}
}

// mergeLineSpans sorts and compacts the selected line spans in place.
func mergeLineSpans(lines []Span) []Span {
	slices.SortFunc(lines, func(left, right Span) int { return cmp.Compare(left.Start, right.Start) })
	merged := lines[:1]
	for _, span := range lines[1:] {
		last := &merged[len(merged)-1]
		if span.Start <= last.End {
			last.End = max(last.End, span.End)
		} else {
			merged = append(merged, span)
		}
	}
	return merged
}

// layoutEdit replaces a run of whitespace with other whitespace, or with
// nothing.
type layoutEdit struct {
	span Span
	text string
}

// lineOf returns the zero-based protocol line that holds offset.
func (snapshot *SyntaxSnapshot) lineOf(offset int) int {
	starts := snapshot.sourceMap.protocolLineStarts
	return sort.Search(len(starts), func(candidate int) bool { return starts[candidate] > offset }) - 1
}

// rangeOf converts a span of the snapshot's own source, which is always
// valid for a span taken from its tokens or from a checked offset.
func (snapshot *SyntaxSnapshot) rangeOf(span Span) Range {
	converted, err := snapshot.sourceMap.SpanToRange(span)
	if err != nil {
		panic("analysis: span outside its own source: " + err.Error())
	}
	return converted
}

func (snapshot *SyntaxSnapshot) tokenText(index int) string {
	span := snapshot.tokens[index].span
	return snapshot.source[span.Start:span.End]
}

// applyEdits checks the final size before building the edited text. Deep
// indentation can make a small input grow far beyond the source limit.
func (snapshot *SyntaxSnapshot) applyEdits(edits []layoutEdit) (string, error) {
	size := len(snapshot.source)
	for _, edit := range edits {
		size += len(edit.text) - edit.span.Len()
	}
	if size > snapshot.options.MaxSourceBytes {
		return "", &SourceTooLargeError{Limit: snapshot.options.MaxSourceBytes, Actual: size}
	}
	var builder strings.Builder
	builder.Grow(size)
	position := 0
	for _, edit := range edits {
		builder.WriteString(snapshot.source[position:edit.span.Start])
		builder.WriteString(edit.text)
		position = edit.span.End
	}
	builder.WriteString(snapshot.source[position:])
	return builder.String(), nil
}

// acceptLayout turns whitespace edits into the result of a format request,
// after proving on the edited text that they changed nothing but
// whitespace between tokens.
func (snapshot *SyntaxSnapshot) acceptLayout(edits []layoutEdit) ([]TextEdit, error) {
	if len(edits) == 0 {
		return []TextEdit{}, nil
	}
	formatted, err := snapshot.applyEdits(edits)
	if err != nil {
		return nil, err
	}
	if !snapshot.sameLexicalContent(scanSyntaxTokens(formatted, snapshot.options.ReservedGlobal), formatted, noToken) ||
		lineBreakCount(formatted, false) != lineBreakCount(snapshot.source, false) ||
		lineBreakCount(formatted, true) != lineBreakCount(snapshot.source, true) {
		return []TextEdit{}, nil
	}
	return snapshot.textEdits(edits), nil
}

// lineBreakCount counts the line breaks of text. An editor reads "\r\n"
// as one break and every other "\r" and "\n" as one each. The compiler
// also reads "\n\r" as one, which eitherOrder counts, so that the two
// counts together say whether both still see the same lines.
func lineBreakCount(text string, eitherOrder bool) int {
	count := 0
	for index := 0; index < len(text); index++ {
		if !isLineBreakByte(text[index]) {
			continue
		}
		count++
		if index+1 < len(text) && isLineBreakByte(text[index+1]) && text[index+1] != text[index] && (eitherOrder || text[index] == '\r') {
			index++
		}
	}
	return count
}

// joinsLineBreaks reports whether removing source[runStart:runEnd], a run
// of whitespace between two line break bytes, would make one line break
// of two, for an editor or for the compiler.
func joinsLineBreaks(source string, runStart, runEnd int) bool {
	if runStart == 0 || source[runStart-1] == source[runEnd] {
		return false
	}
	if source[runStart-1] == '\r' {
		// An editor pairs "\r" with a "\n" that follows it.
		return true
	}
	// The compiler pairs a break byte with the other one after it, from
	// the left, so the last of the bytes before the run is free to pair
	// only if the one before it did not take it.
	first := runStart
	for first > 0 && isLineBreakByte(source[first-1]) {
		first--
	}
	free := false
	for index := first; index < runStart; index++ {
		free = true
		if index+1 < runStart && source[index+1] != source[index] {
			index++
			free = false
		}
	}
	return free
}

// textEdits converts ordered edits to protocol edits in one pass over the
// source, so that many edits on one long line cost no more than the line.
func (snapshot *SyntaxSnapshot) textEdits(edits []layoutEdit) []TextEdit {
	source, starts := snapshot.source, snapshot.sourceMap.protocolLineStarts
	line, counted, character := 0, 0, 0
	positionOf := func(offset int) Position {
		if line+1 < len(starts) && starts[line+1] <= offset {
			line = snapshot.lineOf(offset)
			counted, character = starts[line], 0
		}
		content := lineContent(source, starts, line)
		if target := min(offset, content.start+len(content.text)); target > counted {
			character += utf16Length(source[counted:target])
			counted = target
		}
		return Position{Line: line, Character: character}
	}
	converted := make([]TextEdit, len(edits))
	for index, edit := range edits {
		start := positionOf(edit.span.Start)
		converted[index] = TextEdit{Range: Range{Start: start, End: positionOf(edit.span.End)}, NewText: edit.text}
	}
	return converted
}

// sameLexicalContent reports whether other, scanned from text, holds the
// tokens and comments of the snapshot with the same text in the same
// order. With inserted set, other must hold one more token there: the
// keyword "end".
func (snapshot *SyntaxSnapshot) sameLexicalContent(other scannedSyntax, text string, inserted int) bool {
	expected := snapshot.significantCount
	if inserted != noToken {
		expected++
	}
	if len(other.tokens)-1 != expected || len(other.comments) != len(snapshot.comments) {
		return false
	}
	original := 0
	for index := range expected {
		scanned := other.tokens[index]
		found := text[scanned.span.Start:scanned.span.End]
		if index == inserted {
			if scanned.kind != TokenKeyword || found != "end" {
				return false
			}
			continue
		}
		own := snapshot.tokens[original]
		if scanned.lexical != own.lexical || scanned.malformed != own.malformed || found != snapshot.tokenText(original) {
			return false
		}
		original++
	}
	for index, comment := range other.comments {
		own := snapshot.comments[index]
		if comment.Long != own.Long || comment.Unterminated != own.Unterminated ||
			text[comment.Span.Start:comment.Span.End] != snapshot.source[own.Span.Start:own.Span.End] {
			return false
		}
	}
	return true
}

func isLineBreakByte(value byte) bool {
	return value == '\n' || value == '\r'
}

func containsLineBreak(text string) bool {
	return strings.ContainsAny(text, "\r\n")
}

// isBlank reports whether text holds nothing but the whitespace a line can
// hold: space, tab, vertical tab and form feed.
func isBlank(text string) bool {
	return strings.Trim(text, " \t\v\f") == ""
}

// layoutEdits computes the edits of Format for a complete snapshot, in
// source order, leaving out those that would change nothing.
func (snapshot *SyntaxSnapshot) layoutEdits(unit string) []layoutEdit {
	source := snapshot.source
	engine := newLayoutEngine(snapshot)
	var edits []layoutEdit
	// Share indentation across lines, even for a layout too big to apply.
	var indentation string
	indent := func(level int) string {
		if level*len(unit) > len(indentation) {
			indentation = strings.Repeat(unit, max(level, 2*len(indentation)/len(unit)))
		}
		return indentation[:level*len(unit)]
	}
	// A run of leading comments shares one depth until the next token.
	// Only comments on earlier lines keep that depth when it dedents.
	var pending []int
	earlier := 0
	settle := func(depth, level int) {
		for index, edit := range pending {
			if index < earlier && level < depth {
				edits[edit].text = indent(depth)
			} else {
				edits[edit].text = indent(level)
			}
		}
		pending = pending[:0]
		earlier = 0
	}
	// whitespaceRuns removes every run of whitespace in a gap that a line
	// break follows, and returns where the run after the last break starts.
	// A run between "\r" and "\n" stays: it is all that keeps two line
	// breaks from becoming one.
	whitespaceRuns := func(start, end int) int {
		runStart := start
		for offset := start; offset < end; offset++ {
			if !isLineBreakByte(source[offset]) {
				continue
			}
			if offset > runStart && !joinsLineBreaks(source, runStart, offset) {
				edits = append(edits, layoutEdit{span: Span{Start: runStart, End: offset}})
			}
			runStart = offset + 1
		}
		return runStart
	}

	previousEnd, previousToken := 0, noToken
	// fresh reports that no token has started on the current line yet.
	fresh := true
	tokenIndex, commentIndex := 0, 0
	for tokenIndex < snapshot.significantCount || commentIndex < len(snapshot.comments) {
		isToken := commentIndex == len(snapshot.comments) ||
			(tokenIndex < snapshot.significantCount && snapshot.tokens[tokenIndex].span.Start < snapshot.comments[commentIndex].Span.Start)
		var span Span
		if isToken {
			span = snapshot.tokens[tokenIndex].span
		} else {
			span = snapshot.comments[commentIndex].Span
		}
		first := previousEnd == 0 && tokenIndex == 0 && commentIndex == 0
		startsLine := first
		indentStart := previousEnd
		if containsLineBreak(source[previousEnd:span.Start]) {
			earlier = len(pending)
			indentStart = whitespaceRuns(previousEnd, span.Start)
			startsLine, fresh = true, true
		} else if !first && isToken && previousToken != noToken {
			gap := engine.plan.gapBetween(previousToken, tokenIndex)
			if source[previousEnd:span.Start] != gap {
				edits = append(edits, layoutEdit{span: Span{Start: previousEnd, End: span.Start}, text: gap})
			}
		}
		indentSpan := Span{Start: indentStart, End: span.Start}

		if isToken {
			depthBefore := engine.depth
			statementFirst := engine.arrive(tokenIndex)
			if fresh {
				level := engine.lineLevel(tokenIndex, statementFirst)
				settle(depthBefore, level)
				if startsLine {
					edits = append(edits, layoutEdit{span: indentSpan, text: indent(level)})
				}
			} else {
				settle(depthBefore, depthBefore)
			}
			engine.leave(tokenIndex)
			fresh = false
			previousToken = tokenIndex
			tokenIndex++
		} else {
			if startsLine {
				pending = append(pending, len(edits))
				edits = append(edits, layoutEdit{span: indentSpan})
			}
			if containsLineBreak(source[span.Start:span.End]) {
				// Code after a comment that ends on a later line starts
				// no line.
				fresh = false
			}
			previousToken = noToken
			commentIndex++
		}
		previousEnd = span.End
	}
	settle(engine.depth, engine.depth)
	if runStart := whitespaceRuns(previousEnd, len(source)); runStart < len(source) {
		edits = append(edits, layoutEdit{span: Span{Start: runStart, End: len(source)}})
	}

	changed := edits[:0]
	for _, edit := range edits {
		if source[edit.span.Start:edit.span.End] != edit.text {
			changed = append(changed, edit)
		}
	}
	return changed
}
