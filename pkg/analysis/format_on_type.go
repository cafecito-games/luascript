package analysis

import (
	"sort"
	"strings"
)

// OnTypeFormatTrigger is the one typed character FormatOnType acts on: the
// line break that starts a new line.
const OnTypeFormatTrigger = "\n"

// FormatOnType returns the edits that follow a line break the user has just
// typed, with the cursor at offset on the new line. It indents the new
// line and, after the "then", "do" or parameter list that opens a block
// with no "end" yet, inserts that "end".
//
// # Indentation
//
// The whitespace at the start of the cursor's line is replaced by the
// indentation Format gives that line: one unit for each block and bracket
// open there, and one more when the line continues a statement. On a line
// with nothing after the cursor the level is the one a statement typed
// there would get, or one more where the syntax before the cursor still
// expects an operand, as after "local total =".
//
// # Inserting "end"
//
// The line below the cursor gets an "end", indented like the line the
// block's statement starts on, when all of this holds:
//
//   - The last token before the cursor is on the line above it and is the
//     "then" of an "if" or "elseif", the "do" of a "do", "while" or "for",
//     or the ")" that closes the parameter list of a function.
//   - Only whitespace surrounds the cursor on its line.
//   - That statement or function has no "end": it runs to the end of the
//     source, or the "end" that closes it is indented differently from the
//     line it starts on while a construct around it has none, which is how
//     a block borrows the "end" of the one it was typed into.
//   - The document scans: it holds no unfinished string or comment, no
//     stray character and no syntax nested past the depth limit, any of
//     which leaves the structure after it unknown.
//   - The edited text, parsed again, has exactly one "end"-closed construct
//     fewer without its "end", no more recoveries than before and no more
//     unexpected text than before, and exactly one line more. An "end"
//     that would be a duplicate fails this and is not inserted.
//
// # When nothing is returned
//
// For any other typed text, for a cursor on the first line, for a cursor
// with anything but whitespace before it on its line, and for a cursor
// inside a comment or a string, which a line break only continues. The
// edits are also withheld if the edited text does not scan to the same
// tokens and comments as the original, plus the inserted "end".
//
// The result is never nil and is ordered by position. It fails for an
// offset outside the source or inside a UTF-8 sequence, for invalid
// options and, with a *SourceTooLargeError, when the edited text would be
// over the snapshot's source limit. The result depends only on the
// snapshot, the offset, the typed text and the options.
func (snapshot *SyntaxSnapshot) FormatOnType(offset int, typed string, options FormatOptions) ([]TextEdit, error) {
	if err := snapshot.sourceMap.CheckOffset(offset); err != nil {
		return nil, err
	}
	unit, err := options.indentUnit()
	if err != nil {
		return nil, err
	}
	source := snapshot.source
	line := snapshot.lineOf(offset)
	if typed != OnTypeFormatTrigger || line == 0 || snapshot.insideCommentOrToken(offset) {
		return []TextEdit{}, nil
	}
	content := lineContent(source, snapshot.sourceMap.protocolLineStarts, line)
	lineEnd := content.start + len(content.text)
	if !isBlank(source[content.start:offset]) || snapshot.insideCommentOrToken(content.start) {
		return []TextEdit{}, nil
	}
	indentEnd := offset
	for indentEnd < lineEnd && strings.IndexByte(" \t\v\f", source[indentEnd]) >= 0 {
		indentEnd++
	}

	// before counts the tokens that end at or before the cursor.
	before := sort.Search(snapshot.significantCount, func(candidate int) bool {
		return snapshot.tokens[candidate].span.End > offset
	})
	engine := newLayoutEngine(snapshot)
	for index := range before {
		statementFirst := engine.arrive(index)
		if snapshot.startsItsLine(index) {
			// Format asks for the level of every line, which is where a
			// continuation opens.
			engine.lineLevel(index, statementFirst)
		}
		engine.leave(index)
	}
	level := engine.depth
	if before < snapshot.significantCount && snapshot.startsWithin(before, indentEnd, lineEnd) {
		level = engine.lineLevel(before, engine.arrive(before))
	} else if engine.insideStatement() || (before > 0 && engine.top().opensNoBracket() && snapshot.expectsMoreAfter(before-1)) {
		level++
	}

	var indent []layoutEdit
	if indentation := strings.Repeat(unit, level); source[content.start:indentEnd] != indentation {
		indent = []layoutEdit{{span: Span{Start: content.start, End: indentEnd}, text: indentation}}
	}
	if insertion, found := snapshot.missingEndInsertion(before, line, indentEnd); found {
		withEnd := append(append([]layoutEdit(nil), indent...), insertion)
		if len(indent) > 0 && indent[0].span.End == insertion.span.Start {
			// An insertion that touches the indentation is one edit with
			// it, so that no client has to order two edits at one place.
			withEnd = []layoutEdit{{span: indent[0].span, text: indent[0].text + insertion.text}}
		}
		edited := snapshot.applyEdits(withEnd)
		if len(edited) > snapshot.options.MaxSourceBytes {
			return nil, &SourceTooLargeError{Limit: snapshot.options.MaxSourceBytes, Actual: len(edited)}
		}
		if snapshot.closesOneBlock(edited, before) {
			return snapshot.textEdits(withEnd), nil
		}
	}
	return snapshot.acceptLayout(indent)
}

// opensNoBracket reports whether a line inside the entry is not an element
// of a bracketed list, which never takes a continuation.
func (entry *layoutEntry) opensNoBracket() bool {
	return entry == nil || entry.kind == layoutBlock
}

// insideCommentOrToken reports whether text inserted at offset would
// become part of a comment or of a token, such as a string that spans
// lines or one that is not closed yet.
func (snapshot *SyntaxSnapshot) insideCommentOrToken(offset int) bool {
	if _, inside := snapshot.CommentAt(offset); inside {
		return true
	}
	if index, found := snapshot.TokenAt(offset); found && snapshot.tokens[index].span.Start < offset {
		return true
	}
	// A string that is not closed takes the text up to the end of the
	// source, and anything typed there as well.
	if index, found := snapshot.TokenEndingAt(offset); found && offset == len(snapshot.source) {
		return snapshot.tokens[index].malformed && snapshot.tokens[index].kind == TokenString
	}
	return false
}

// startsItsLine reports whether the token is the first on its line, with
// nothing before it there but whitespace and comments that start on that
// line. A token after a string or a comment that began on an earlier line
// does not start one.
func (snapshot *SyntaxSnapshot) startsItsLine(index int) bool {
	start := snapshot.tokens[index].span.Start
	lineStart := snapshot.sourceMap.protocolLineStarts[snapshot.lineOf(start)]
	if index > 0 && snapshot.tokens[index-1].span.End > lineStart {
		return false
	}
	comments := snapshot.comments
	found := sort.Search(len(comments), func(candidate int) bool { return comments[candidate].Span.End > lineStart })
	return found == len(comments) || comments[found].Span.Start >= lineStart
}

// startsWithin reports whether the token starts in [from, end).
func (snapshot *SyntaxSnapshot) startsWithin(index, from, end int) bool {
	start := snapshot.tokens[index].span.Start
	return start >= from && start < end
}

// expectsMoreAfter reports whether the syntax is missing something
// directly after a token, such as the value after "=" or the operand after
// "+".
func (snapshot *SyntaxSnapshot) expectsMoreAfter(index int) bool {
	point := snapshot.tokens[index].span.End
	found := sort.Search(len(snapshot.missing), func(candidate int) bool {
		return snapshot.missing[candidate].span.Start >= point
	})
	return found < len(snapshot.missing) && snapshot.missing[found].span.Start == point
}

// closedByEnd reports whether a node of the kind ends with "end".
func closedByEnd(kind NodeKind) bool {
	switch kind {
	case NodeDoStatement, NodeWhileStatement, NodeIfStatement, NodeNumericForStatement, NodeGenericForStatement,
		NodeFunctionStatement, NodeLocalFunctionStatement, NodeGlobalFunctionStatement, NodeFunctionExpression:
		return true
	}
	return false
}

// unclosedBlocks counts the constructs that lack their "end".
func (snapshot *SyntaxSnapshot) unclosedBlocks() int {
	count := 0
	for node := range snapshot.root.Walk() {
		if closedByEnd(node.kind) && node.unterminated {
			count++
		}
	}
	return count
}

// recoveryCount counts the recoveries of one kind.
func (snapshot *SyntaxSnapshot) recoveryCount(kind RecoveryKind) int {
	count := 0
	for _, recovery := range snapshot.recoveries {
		if recovery.Kind == kind {
			count++
		}
	}
	return count
}

// scansCleanly reports whether every token of the snapshot is one the
// scanner accepts and all of its syntax was parsed. Past an unfinished
// string, a stray character or the depth limit the tree says little about
// what the author meant.
func (snapshot *SyntaxSnapshot) scansCleanly() bool {
	return snapshot.recoveryCount(RecoveryMalformedToken) == 0 && !snapshot.depthLimitHit
}

// tokenOwner returns the innermost node that covers the token at index.
func (snapshot *SyntaxSnapshot) tokenOwner(index int) *Node {
	current := snapshot.root
	for {
		children := current.children
		next := sort.Search(len(children), func(candidate int) bool {
			return children[candidate].endToken > index
		})
		if next == len(children) || children[next].firstToken > index {
			return current
		}
		current = children[next]
	}
}

// indentationOf returns the whitespace that starts the line holding
// offset.
func (snapshot *SyntaxSnapshot) indentationOf(offset int) string {
	content := lineContent(snapshot.source, snapshot.sourceMap.protocolLineStarts, snapshot.lineOf(offset))
	return content.text[:len(content.text)-len(strings.TrimLeft(content.text, " \t\v\f"))]
}

// blockOpenedBy returns the construct whose block the token opens: the
// statement of a "then" or "do", or the function of the ")" that closes
// its parameter list.
func (snapshot *SyntaxSnapshot) blockOpenedBy(index int) *Node {
	owner := snapshot.tokenOwner(index)
	switch text := snapshot.tokenText(index); {
	case text == "then" && (owner.kind == NodeIfClause || owner.kind == NodeElseIfClause):
		return owner.parent
	case text == "do" && closedByEnd(owner.kind):
		return owner
	case text == ")" && owner.kind == NodeParameterList && !owner.unterminated:
		return owner.parent
	}
	return nil
}

// missingEndInsertion returns the edit that gives the block opened by the
// last token before the cursor its "end" on the line below the cursor,
// when the document shows that the block has none. before is the number of
// tokens before the cursor, line the cursor's line and blankFrom the
// offset from which the rest of that line has to be blank.
func (snapshot *SyntaxSnapshot) missingEndInsertion(before, line, blankFrom int) (layoutEdit, bool) {
	source := snapshot.source
	starts := snapshot.sourceMap.protocolLineStarts
	content := lineContent(source, starts, line)
	lineEnd := content.start + len(content.text)
	if before == 0 || blankFrom != lineEnd || !snapshot.scansCleanly() {
		return layoutEdit{}, false
	}
	opener := before - 1
	if snapshot.tokens[opener].kind == TokenInvalid || snapshot.lineOf(snapshot.tokens[opener].span.End) != line-1 {
		return layoutEdit{}, false
	}
	construct := snapshot.blockOpenedBy(opener)
	if construct == nil || !closedByEnd(construct.kind) {
		return layoutEdit{}, false
	}
	indentation := snapshot.indentationOf(construct.span.Start)
	if !construct.unterminated {
		// The construct found an "end", which may be the one of a
		// construct around it that now has none.
		borrowed := false
		for ancestor := construct.parent; ancestor != nil && !borrowed; ancestor = ancestor.parent {
			borrowed = closedByEnd(ancestor.kind) && ancestor.unterminated
		}
		closing := snapshot.tokens[construct.endToken-1].span.Start
		if !borrowed || snapshot.indentationOf(closing) == indentation {
			return layoutEdit{}, false
		}
	}
	if line+1 < len(starts) {
		next := starts[line+1]
		return layoutEdit{span: Span{Start: next, End: next}, text: indentation + "end" + source[lineEnd:next]}, true
	}
	previous := lineContent(source, starts, line-1)
	lineBreak := source[previous.start+len(previous.text) : content.start]
	return layoutEdit{span: Span{Start: lineEnd, End: lineEnd}, text: lineBreak + indentation + "end"}, true
}

// closesOneBlock reports whether edited is the snapshot's text with one
// "end" inserted as token number inserted, which closes exactly one
// construct and adds nothing the parser has to recover from.
func (snapshot *SyntaxSnapshot) closesOneBlock(edited string, inserted int) bool {
	reparsed, err := ParseSyntax([]byte(edited), snapshot.options)
	if err != nil || !reparsed.scansCleanly() || len(reparsed.recoveries) > len(snapshot.recoveries) ||
		reparsed.recoveryCount(RecoveryUnexpected) > snapshot.recoveryCount(RecoveryUnexpected) {
		return false
	}
	scanned := scannedSyntax{tokens: reparsed.tokens, comments: reparsed.comments}
	return snapshot.sameLexicalContent(scanned, edited, inserted) && reparsed.unclosedBlocks() == snapshot.unclosedBlocks()-1 &&
		lineBreakCount(edited, false) == lineBreakCount(snapshot.source, false)+1 &&
		lineBreakCount(edited, true) == lineBreakCount(snapshot.source, true)+1
}
