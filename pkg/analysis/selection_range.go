package analysis

import "fmt"

const (
	// MaxSelectionRangePositions is the largest number of positions one
	// SelectionRanges call takes.
	MaxSelectionRangePositions = 1024
	// MaxSelectionRangeDepth is the largest number of nested ranges one
	// position gets.
	MaxSelectionRangeDepth = 128
)

// SelectionTooDeepError reports a position whose ranges nest deeper than
// MaxSelectionRangeDepth. Nothing is answered for the request, because a
// chain with steps left out would grow a selection past text the user
// expects it to stop at.
type SelectionTooDeepError struct {
	// Offset is the first requested byte offset that nests too deep.
	Offset int
	// Limit is MaxSelectionRangeDepth and Actual the depth found.
	Limit  int
	Actual int
}

func (failure *SelectionTooDeepError) Error() string {
	return fmt.Sprintf("the selection at byte offset %d nests %d ranges deep, over the limit of %d", failure.Offset, failure.Actual, failure.Limit)
}

// SelectionRange is a range an editor can grow its selection to, with the
// next larger one as its parent. It encodes as the protocol's
// SelectionRange.
type SelectionRange struct {
	Range Range `json:"range"`
	// Parent strictly contains Range. The outermost range has none.
	Parent *SelectionRange `json:"parent,omitempty"`
}

// SelectionRanges returns, for each byte offset, the nested ranges of the
// syntax around it, innermost first: the token or comment the offset
// touches, then every syntax node that contains it, out to the whole
// document. So a cursor in an argument grows to the name, the argument,
// the argument list, the call, its statement, the block, the enclosing
// function and so on. A node that covers the same text as the one inside
// it adds no step.
//
// A position at the end of a token belongs to that token. Where one token
// ends and the next starts, a name, keyword or literal wins over an
// operator or delimiter, and otherwise the second token does. A position
// in the whitespace between two statements starts from the block or
// statement around it. Incomplete source answers from the tree as far as
// it was recovered.
//
// The result has one entry per offset, in the order given, and is never
// nil. It fails for an offset outside the source or inside a UTF-8
// sequence, with ErrInvalidQueryOptions for more than
// MaxSelectionRangePositions offsets, and with a *SelectionTooDeepError
// for a position whose ranges nest deeper than MaxSelectionRangeDepth,
// which only a very long chain of operators or suffixes does. No chain is
// ever shortened. The result depends only on the
// snapshot and the offsets.
func (snapshot *SyntaxSnapshot) SelectionRanges(offsets []int) ([]SelectionRange, error) {
	if len(offsets) > MaxSelectionRangePositions {
		return nil, fmt.Errorf("%w: %d positions, over the limit of %d", ErrInvalidQueryOptions, len(offsets), MaxSelectionRangePositions)
	}
	for _, offset := range offsets {
		if err := snapshot.sourceMap.CheckOffset(offset); err != nil {
			return nil, err
		}
	}
	ranges := make([]SelectionRange, len(offsets))
	for index, offset := range offsets {
		spans := snapshot.enclosingSpans(offset)
		if len(spans) > MaxSelectionRangeDepth {
			return nil, &SelectionTooDeepError{Offset: offset, Limit: MaxSelectionRangeDepth, Actual: len(spans)}
		}
		var outer *SelectionRange
		for position := len(spans) - 1; position >= 0; position-- {
			outer = &SelectionRange{Range: snapshot.rangeOf(spans[position]), Parent: outer}
		}
		ranges[index] = *outer
	}
	return ranges, nil
}

// enclosingSpans lists the spans around offset from the innermost out,
// each strictly larger than the one before. The last is the whole source.
func (snapshot *SyntaxSnapshot) enclosingSpans(offset int) []Span {
	var spans []Span
	add := func(span Span) {
		if len(spans) == 0 {
			spans = append(spans, span)
			return
		}
		inner := spans[len(spans)-1]
		if span.Start <= inner.Start && span.End >= inner.End && span.Len() > inner.Len() {
			spans = append(spans, span)
		}
	}
	var node *Node
	index, onToken := snapshot.tokenTouching(offset)
	if comment, onComment := snapshot.commentTouching(offset); onComment && (!onToken || comment.Span.Start < offset) {
		add(comment.Span)
		node = snapshot.NodeAt(offset)
	} else if onToken {
		add(snapshot.tokens[index].span)
		node = snapshot.root.tokenOwner(index)
	} else {
		node = snapshot.NodeAt(offset)
	}
	for ; node != nil; node = node.parent {
		if !node.span.Empty() {
			add(node.span)
		}
	}
	add(Span{Start: 0, End: len(snapshot.source)})
	return spans
}

// commentTouching returns the comment whose text holds offset or ends
// there.
func (snapshot *SyntaxSnapshot) commentTouching(offset int) (Comment, bool) {
	for low, high := 0, len(snapshot.comments); low < high; {
		middle := (low + high) / 2
		switch comment := snapshot.comments[middle]; {
		case comment.Span.End < offset:
			low = middle + 1
		case comment.Span.Start > offset:
			high = middle
		default:
			return comment, true
		}
	}
	return Comment{}, false
}

// tokenTouching returns the token that holds offset, or else the one that
// ends there. Where one token ends and the next starts, a name, keyword or
// literal wins over an operator or delimiter, and otherwise the second
// token does.
func (snapshot *SyntaxSnapshot) tokenTouching(offset int) (int, bool) {
	ending, ends := snapshot.TokenEndingAt(offset)
	holding, holds := snapshot.TokenAt(offset)
	if !holds {
		return ending, ends
	}
	if ends && snapshot.tokens[holding].kind == TokenPunctuation && snapshot.tokens[ending].kind != TokenPunctuation {
		return ending, true
	}
	return holding, true
}
