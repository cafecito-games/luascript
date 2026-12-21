package analysis

import "slices"

// layoutPlan is what the layout of a document reads off its syntax tree:
// where blocks open and close, where statements start and end, and which
// tokens sit tight against a neighbor.
type layoutPlan struct {
	snapshot *SyntaxSnapshot
	// blockOpensAfter[index] reports that a block starts after the token,
	// and headerEndsAt[index] that the block is the body of a statement
	// whose header the token ends, as "then" and "do" are. The block of a
	// function expression is part of an expression instead.
	blockOpensAfter []bool
	headerEndsAt    []bool
	// blockClosesBefore[index] counts the blocks that end before the token.
	// The index one past the last token is the end of the source.
	blockClosesBefore []int
	// statements are the token ranges of every statement, ordered by first
	// token with an enclosing statement before the ones inside it.
	statements []layoutStatement
	// noSpaceBefore and noSpaceAfter mark the tokens that the syntax, and
	// not just their text, sets tight: a member dot, a call parenthesis, a
	// unary operator.
	noSpaceBefore []bool
	noSpaceAfter  []bool
}

type layoutStatement struct {
	first, end int
}

func newLayoutPlan(snapshot *SyntaxSnapshot) *layoutPlan {
	count := snapshot.significantCount
	plan := &layoutPlan{
		snapshot:          snapshot,
		blockOpensAfter:   make([]bool, count+1),
		headerEndsAt:      make([]bool, count+1),
		blockClosesBefore: make([]int, count+1),
		noSpaceBefore:     make([]bool, count+1),
		noSpaceAfter:      make([]bool, count+1),
	}
	for node := range snapshot.root.Walk() {
		if node.kind.IsStatement() && node.endToken > node.firstToken {
			plan.statements = append(plan.statements, layoutStatement{first: node.firstToken, end: node.endToken})
		}
		switch node.kind {
		case NodeBlock:
			// The chunk's own block is the top level and indents nothing.
			// The token before any other block is the one that opens it:
			// "then", "else", "do", "repeat" or the ")" of a parameter
			// list.
			if node.parent.kind != NodeChunk && node.firstToken > 0 {
				plan.blockOpensAfter[node.firstToken-1] = true
				plan.headerEndsAt[node.firstToken-1] = node.parent.kind != NodeFunctionExpression
				plan.blockClosesBefore[node.endToken]++
			}
		case NodeMemberExpression, NodeMethodCallExpression, NodeFunctionStatement:
			for index, own := range node.OwnTokens() {
				if own.Kind == TokenPunctuation && (own.Text == "." || own.Text == ":") {
					plan.noSpaceBefore[index], plan.noSpaceAfter[index] = true, true
				}
			}
		case NodeArgumentList, NodeParameterList:
			if node.endToken > node.firstToken && snapshot.tokenText(node.firstToken) == "(" {
				plan.noSpaceBefore[node.firstToken] = true
			}
		case NodeIndexExpression:
			for index, own := range node.OwnTokens() {
				if own.Text == "[" {
					plan.noSpaceBefore[index] = true
				}
			}
		case NodeUnaryExpression:
			if node.token != noToken && snapshot.tokenText(node.token) != "not" {
				plan.noSpaceAfter[node.token] = true
			}
		case NodeLabelStatement:
			opening := true
			for index := range node.OwnTokens() {
				if opening {
					plan.noSpaceAfter[index] = true
				} else {
					plan.noSpaceBefore[index] = true
				}
				opening = false
			}
		case NodeAttribute:
			for index, own := range node.OwnTokens() {
				switch own.Text {
				case "<":
					plan.noSpaceAfter[index] = true
				case ">":
					plan.noSpaceBefore[index] = true
				}
			}
		case NodeVarargParameter:
			if len(node.children) > 0 && node.endToken > node.firstToken {
				plan.noSpaceAfter[node.firstToken] = true
			}
		}
	}
	return plan
}

func (plan *layoutPlan) isPunctuation(index int, anyOf ...string) bool {
	if plan.snapshot.tokens[index].kind != TokenPunctuation {
		return false
	}
	return slices.Contains(anyOf, plan.snapshot.tokenText(index))
}

func (plan *layoutPlan) opensBracket(index int) bool {
	return plan.isPunctuation(index, "(", "[", "{")
}

func (plan *layoutPlan) closesBracket(index int) bool {
	return plan.isPunctuation(index, ")", "]", "}")
}

// isBlockKeyword reports whether the token is a keyword that opens or
// closes a block, which lines up with the statement it belongs to even
// when it starts a line in the middle of that statement.
func (plan *layoutPlan) isBlockKeyword(index int) bool {
	if plan.snapshot.tokens[index].kind != TokenKeyword {
		return false
	}
	switch plan.snapshot.tokenText(index) {
	case "then", "do", "end", "else", "elseif", "until":
		return true
	}
	return false
}

// gapBetween returns what belongs between two tokens of one line: nothing
// or one space.
func (plan *layoutPlan) gapBetween(left, right int) string {
	tight := plan.noSpaceAfter[left] || plan.noSpaceBefore[right] ||
		plan.opensBracket(left) || plan.closesBracket(right) || plan.isPunctuation(right, ",", ";")
	if tight && !plan.wouldFuse(left, right) {
		return ""
	}
	return " "
}

// wouldFuse reports whether two tokens written without a space between
// them would scan as anything but those two tokens, as "-" and "-x" would
// become a comment and "[" and "[[x]]" a different string.
func (plan *layoutPlan) wouldFuse(left, right int) bool {
	snapshot := plan.snapshot
	leftText, rightText := snapshot.tokenText(left), snapshot.tokenText(right)
	if leftText == "" || rightText == "" {
		return true
	}
	leftByte, rightByte := leftText[len(leftText)-1], rightText[0]
	leftWord, rightWord := isIdentifierByte(leftByte), isIdentifierByte(rightByte)
	isName := func(index int) bool {
		kind := snapshot.tokens[index].kind
		return kind == TokenIdentifier || kind == TokenKeyword
	}
	switch {
	case leftWord && rightWord:
		return true
	case isName(left) && !rightWord, isName(right) && snapshot.tokens[left].kind == TokenPunctuation:
		// A name ends at the first byte that cannot be part of one, and
		// no operator or delimiter absorbs the start of one.
		return false
	}
	joined := leftText + rightText
	scanned := scanSyntaxTokens(joined, snapshot.options.ReservedGlobal)
	if len(scanned.tokens) != 3 || len(scanned.comments) != 0 || len(scanned.recoveries) != 0 {
		// A token the snapshot holds as malformed is not set tight against
		// anything either.
		return true
	}
	return scanned.tokens[0].span != (Span{Start: 0, End: len(leftText)}) ||
		scanned.tokens[1].span != (Span{Start: len(leftText), End: len(joined)})
}

type layoutEntryKind int

const (
	layoutBlock layoutEntryKind = iota + 1
	layoutBracket
	layoutContinuation
)

// layoutEntry is one open construct that may indent the lines inside it.
type layoutEntry struct {
	kind layoutEntryKind
	// line is the line the construct opened on.
	line int
	// indents reports that the construct adds a level. A block always
	// does. A bracket gives its level to a bracket or block that opens
	// later on the same line, which took it.
	indents bool
	took    bool
	// until is the token index a continuation ends before: the end of the
	// statement it continues.
	until int
	// statements is the number of statements that were open when a block
	// opened, so that one open now and not then is a statement of the
	// block.
	statements int
}

// layoutEngine tracks the open blocks, brackets and statements while the
// tokens of a document are visited in order. For each token, arrive is
// called before the token is placed and leave after.
type layoutEngine struct {
	snapshot *SyntaxSnapshot
	plan     *layoutPlan
	stack    []layoutEntry
	// depth is the number of entries that indent.
	depth int
	// open indexes the statements the current token is inside, outermost
	// first.
	open          []int
	nextStatement int
	// line is the line of the token last arrived at.
	line int
}

func newLayoutEngine(snapshot *SyntaxSnapshot) *layoutEngine {
	return &layoutEngine{snapshot: snapshot, plan: newLayoutPlan(snapshot)}
}

func (engine *layoutEngine) push(entry layoutEntry) {
	if entry.kind != layoutContinuation && len(engine.stack) > 0 {
		top := &engine.stack[len(engine.stack)-1]
		if top.kind == layoutBracket && top.line == entry.line && top.indents {
			top.indents = false
			engine.depth--
			entry.took = true
		}
	}
	entry.indents = true
	engine.depth++
	engine.stack = append(engine.stack, entry)
}

// pop closes the innermost entry. One that closes on the line it opened
// on gives the level it took back to the bracket around it, whose later
// lines are indented again. One that closes on a later line keeps it, so
// that what follows "end" in "call(function() ... end, ...)" lines up
// with the call.
func (engine *layoutEngine) pop() {
	last := len(engine.stack) - 1
	closed := engine.stack[last]
	if closed.indents {
		engine.depth--
	}
	engine.stack = engine.stack[:last]
	if closed.took && closed.line == engine.line && last > 0 && !engine.stack[last-1].indents {
		engine.stack[last-1].indents = true
		engine.depth++
	}
}

// popBlock closes the innermost open block and whatever was left open
// inside it, which in a complete document is nothing.
func (engine *layoutEngine) popBlock() {
	for index := len(engine.stack) - 1; index >= 0; index-- {
		if engine.stack[index].kind != layoutBlock {
			continue
		}
		for len(engine.stack) > index {
			engine.pop()
		}
		return
	}
}

func (engine *layoutEngine) top() *layoutEntry {
	if len(engine.stack) == 0 {
		return nil
	}
	return &engine.stack[len(engine.stack)-1]
}

// arrive closes what the token closes and reports whether the token is
// the first of a statement.
func (engine *layoutEngine) arrive(index int) (statementFirst bool) {
	starts := engine.snapshot.sourceMap.protocolLineStarts
	start := engine.snapshot.tokens[index].span.Start
	for engine.line+1 < len(starts) && starts[engine.line+1] <= start {
		engine.line++
	}
	for range engine.plan.blockClosesBefore[index] {
		engine.popBlock()
	}
	if top := engine.top(); top != nil && top.kind == layoutBracket && engine.plan.closesBracket(index) {
		engine.pop()
	}
	statements := engine.plan.statements
	for engine.nextStatement < len(statements) && statements[engine.nextStatement].first <= index {
		if statements[engine.nextStatement].first == index {
			engine.open = append(engine.open, engine.nextStatement)
			statementFirst = true
		}
		engine.nextStatement++
	}
	return statementFirst
}

// leave opens what the token opens and ends the statements and
// continuations that end with it.
func (engine *layoutEngine) leave(index int) {
	if engine.plan.opensBracket(index) {
		engine.push(layoutEntry{kind: layoutBracket, line: engine.line})
	}
	if engine.plan.blockOpensAfter[index] {
		// A header that ran over several lines is over, and its body is
		// indented from where the statement starts.
		for top := engine.top(); engine.plan.headerEndsAt[index] && top != nil && top.kind == layoutContinuation; top = engine.top() {
			engine.pop()
		}
		engine.push(layoutEntry{kind: layoutBlock, line: engine.line, statements: len(engine.open)})
	}
	statements := engine.plan.statements
	for len(engine.open) > 0 && statements[engine.open[len(engine.open)-1]].end <= index+1 {
		engine.open = engine.open[:len(engine.open)-1]
	}
	for top := engine.top(); top != nil && top.kind == layoutContinuation && top.until <= index+1; top = engine.top() {
		engine.pop()
	}
}

// insideStatement reports whether a statement of the innermost block is
// open, with nothing bracketed in between.
func (engine *layoutEngine) insideStatement() bool {
	top := engine.top()
	switch {
	case top == nil:
		return len(engine.open) > 0
	case top.kind == layoutBlock:
		return len(engine.open) > top.statements
	}
	return false
}

// lineLevel returns the indentation level of the line a token starts,
// after arrive. A token that continues a statement begun on an earlier
// line opens a continuation, which indents its line and the rest of the
// statement.
func (engine *layoutEngine) lineLevel(index int, statementFirst bool) int {
	if !statementFirst && !engine.plan.closesBracket(index) && !engine.plan.isBlockKeyword(index) && engine.insideStatement() {
		statement := engine.plan.statements[engine.open[len(engine.open)-1]]
		engine.push(layoutEntry{kind: layoutContinuation, until: statement.end})
	}
	return engine.depth
}
