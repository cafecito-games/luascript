package analysis

import "sort"

// FoldingRangeKind names what a folding range holds. The values are the
// protocol's.
type FoldingRangeKind string

// FoldingRangeComment is the kind of a folded comment. Folded code has no
// kind.
const FoldingRangeComment FoldingRangeKind = "comment"

// FoldingRange is a run of lines an editor can collapse to its first line.
// It encodes as the protocol's FoldingRange, without character offsets, so
// it means the same to a client that folds whole lines and to one that
// does not.
type FoldingRange struct {
	// StartLine is the zero-based line that stays visible.
	StartLine int `json:"startLine"`
	// EndLine is the last line that is hidden.
	EndLine int              `json:"endLine"`
	Kind    FoldingRangeKind `json:"kind,omitempty"`
}

// FoldingRanges returns the parts of the document that span lines and can
// be collapsed:
//
//   - the body of a function, of "do", "while", "for" and "repeat", and of
//     each clause of an "if", from the line the clause or statement starts
//     on to the line before the keyword that ends the body, so that "end",
//     "else", "elseif" and "until" stay visible,
//   - a table constructor and a parenthesized argument list, up to the
//     line before the closing bracket,
//   - a long string and a long comment, to their last line,
//   - two or more consecutive lines that each hold only a line comment.
//
// A body, table or argument list that is not closed is left out, because
// where it ends is a guess, and so is a long comment without its closing
// bracket. A body is closed by the keyword that belongs to its construct
// and by no other: "until" after the body of a "do" closes nothing. Of several ranges that start on one line only the longest is
// kept, since an editor offers one fold a line. The result is ordered by
// start line, is never nil, and depends only on the snapshot.
func (snapshot *SyntaxSnapshot) FoldingRanges() []FoldingRange {
	ranges := []FoldingRange{}
	add := func(startOffset, lastOffset int, kind FoldingRangeKind) {
		if start, end := snapshot.lineOf(startOffset), snapshot.lineOf(lastOffset); end > start {
			ranges = append(ranges, FoldingRange{StartLine: start, EndLine: end, Kind: kind})
		}
	}
	// beforeLineOf is the last offset of the line before the one a closing
	// token starts on, or the token's own start on the first line.
	beforeLineOf := func(closing int) int {
		starts := snapshot.sourceMap.protocolLineStarts
		return max(starts[snapshot.lineOf(snapshot.tokens[closing].span.Start)]-1, 0)
	}
	for node := range snapshot.root.Walk() {
		switch node.kind {
		case NodeBlock:
			if node.parent.kind == NodeChunk || node.endToken >= snapshot.significantCount {
				continue
			}
			if snapshot.endsBody(node) {
				add(node.parent.span.Start, beforeLineOf(node.endToken), "")
			}
		case NodeTableExpression, NodeArgumentList:
			if node.unterminated || node.endToken-node.firstToken < 2 {
				continue
			}
			opening, closing := snapshot.tokenText(node.firstToken), snapshot.tokenText(node.endToken-1)
			if (opening == "(" && closing == ")") || (opening == "{" && closing == "}") {
				add(snapshot.tokens[node.firstToken].span.Start, beforeLineOf(node.endToken-1), "")
			}
		}
	}
	for index := range snapshot.significantCount {
		if scanned := snapshot.tokens[index]; scanned.kind == TokenString && !scanned.malformed {
			add(scanned.span.Start, scanned.span.End, "")
		}
	}
	runStart, runEnd, runLine := 0, 0, -2
	flush := func() {
		if runLine >= 0 {
			add(runStart, runEnd, FoldingRangeComment)
		}
		runLine = -2
	}
	for _, comment := range snapshot.comments {
		if comment.Long {
			flush()
			if !comment.Unterminated {
				add(comment.Span.Start, comment.Span.End, FoldingRangeComment)
			}
			continue
		}
		line := snapshot.lineOf(comment.Span.Start)
		alone := isBlank(snapshot.source[snapshot.sourceMap.protocolLineStarts[line]:comment.Span.Start])
		if !alone || line != runLine+1 {
			flush()
		}
		if !alone {
			continue
		}
		if runLine < 0 {
			runStart = comment.Span.Start
		}
		runEnd, runLine = comment.Span.End, line
	}
	flush()

	sort.SliceStable(ranges, func(left, right int) bool {
		if ranges[left].StartLine != ranges[right].StartLine {
			return ranges[left].StartLine < ranges[right].StartLine
		}
		if ranges[left].EndLine != ranges[right].EndLine {
			return ranges[left].EndLine > ranges[right].EndLine
		}
		return ranges[left].Kind < ranges[right].Kind
	})
	kept := ranges[:0]
	for _, candidate := range ranges {
		if len(kept) == 0 || kept[len(kept)-1].StartLine != candidate.StartLine {
			kept = append(kept, candidate)
		}
	}
	return kept
}

// endsBody reports whether the token after a body is the keyword that
// ends it: "until" for a repeat loop, "else", "elseif" or the "end" of
// the statement for a clause of an "if", and the construct's own "end"
// for everything else.
func (snapshot *SyntaxSnapshot) endsBody(body *Node) bool {
	owner := body.parent
	closing := snapshot.tokens[body.endToken]
	if closing.kind != TokenKeyword {
		return false
	}
	text := snapshot.tokenText(body.endToken)
	switch owner.kind {
	case NodeRepeatStatement:
		return text == "until"
	case NodeIfClause, NodeElseIfClause:
		if text == "else" || text == "elseif" {
			return true
		}
		owner = owner.parent
	case NodeElseClause:
		owner = owner.parent
	}
	return text == "end" && closedByEnd(owner.kind) && !owner.unterminated && owner.endToken == body.endToken+1
}
