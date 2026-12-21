package analysis

import (
	"strings"

	"github.com/cafecito-games/luascript/internal/token"
)

// syntaxParser builds the tolerant tree of a snapshot. It accepts exactly
// the language of the compiler's parser: it records a recovery if and only
// if that parser fails. Where the strict parser would fail it keeps what it
// has, marks the gap and carries on, under four rules that guarantee
// progress and keep neighboring statements intact:
//
//   - An absent required node becomes a zero-width NodeMissing and consumes
//     nothing.
//   - A construct whose opening keyword or bracket is absent is not given a
//     body, so the statements after it stay its siblings.
//   - A name on a later line that cannot continue the unfinished syntax
//     before it is left to the next statement: a method name that no
//     arguments follow, and a dotted name that "=" follows where an
//     expression is expected.
//   - A token that cannot start a statement is consumed into a NodeError up
//     to the next token that can.
type syntaxParser struct {
	snapshot *SyntaxSnapshot
	source   string
	tokens   []lexicalToken
	// position indexes the current token, which is never TokenInvalid text.
	position int
	// consumed is the index after the last consumed token.
	consumed int
	depth    int
	maxDepth int

	// invalidBefore[index] counts the TokenInvalid tokens before index. The
	// parser steps over them, so a node is marked by the ones it spans.
	invalidBefore []int

	recoveries    []Recovery
	missing       []*Node
	depthLimitHit bool
	// quietAt is the consumed index at which a missing-syntax recovery was
	// last recorded. Further ones at the same point are its consequences.
	quietAt int
}

func newSyntaxParser(snapshot *SyntaxSnapshot, recoveries []Recovery) *syntaxParser {
	parser := &syntaxParser{
		snapshot:   snapshot,
		source:     snapshot.source,
		tokens:     snapshot.tokens,
		maxDepth:   snapshot.options.MaxDepth,
		recoveries: recoveries,
		quietAt:    -1,
	}
	parser.invalidBefore = make([]int, len(parser.tokens)+1)
	for index, scanned := range parser.tokens {
		parser.invalidBefore[index+1] = parser.invalidBefore[index]
		if scanned.kind == TokenInvalid && scanned.lexical != token.EOF {
			parser.invalidBefore[index+1]++
		}
	}
	parser.skipInvalid()
	return parser
}

func (parser *syntaxParser) skipInvalid() {
	for parser.tokens[parser.position].kind == TokenInvalid && parser.tokens[parser.position].lexical != token.EOF {
		parser.position++
	}
}

func (parser *syntaxParser) current() token.Type {
	return parser.tokens[parser.position].lexical
}

// following returns the index of the token after index that the parser
// would stop at, stepping over TokenInvalid text.
func (parser *syntaxParser) following(index int) int {
	if parser.tokens[index].lexical == token.EOF {
		return index
	}
	index++
	for parser.tokens[index].kind == TokenInvalid && parser.tokens[index].lexical != token.EOF {
		index++
	}
	return index
}

func (parser *syntaxParser) peek() token.Type {
	return parser.tokens[parser.following(parser.position)].lexical
}

func (parser *syntaxParser) at(lexical token.Type) bool {
	return parser.current() == lexical
}

func (parser *syntaxParser) advance() {
	if parser.at(token.EOF) {
		return
	}
	parser.position++
	parser.consumed = parser.position
	parser.skipInvalid()
}

// insertionPoint is the offset directly after the last consumed token, where
// absent syntax belongs.
func (parser *syntaxParser) insertionPoint() int {
	if parser.consumed == 0 {
		return 0
	}
	return parser.tokens[parser.consumed-1].span.End
}

func (parser *syntaxParser) open(kind NodeKind) *Node {
	return &Node{snapshot: parser.snapshot, kind: kind, firstToken: parser.position, token: noToken}
}

// openAround starts a node that wraps an already parsed first child.
func (parser *syntaxParser) openAround(kind NodeKind, role NodeRole, first *Node) *Node {
	node := &Node{snapshot: parser.snapshot, kind: kind, firstToken: first.firstToken, token: noToken}
	parser.add(node, role, first)
	return node
}

func (parser *syntaxParser) add(parent *Node, role NodeRole, child *Node) {
	child.parent = parent
	child.role = role
	parent.children = append(parent.children, child)
	if child.incomplete {
		parent.incomplete = true
	}
}

func (parser *syntaxParser) close(node *Node) *Node {
	if len(node.children) > 0 {
		// A missing first child sits before any stray text that precedes the
		// node's own first token.
		node.firstToken = min(node.firstToken, node.children[0].firstToken)
	}
	if parser.consumed > node.firstToken {
		node.endToken = parser.consumed
		node.span = Span{Start: parser.tokens[node.firstToken].span.Start, End: parser.tokens[node.endToken-1].span.End}
	} else {
		node.firstToken = parser.consumed
		node.endToken = parser.consumed
		point := parser.insertionPoint()
		node.span = Span{Start: point, End: point}
	}
	if len(node.children) > 0 {
		node.span.Start = min(node.span.Start, node.children[0].span.Start)
	}
	if parser.invalidBefore[node.endToken] > parser.invalidBefore[node.firstToken] {
		node.incomplete = true
	}
	return node
}

// leaf consumes the current token as a node identified by that token.
func (parser *syntaxParser) leaf(kind NodeKind) *Node {
	node := parser.open(kind)
	node.token = parser.position
	if parser.tokens[parser.position].malformed {
		node.incomplete = true
	}
	parser.advance()
	return parser.close(node)
}

func (parser *syntaxParser) recordMissing(expected string) {
	if parser.quietAt == parser.consumed {
		return
	}
	parser.quietAt = parser.consumed
	point := parser.insertionPoint()
	parser.recoveries = append(parser.recoveries, Recovery{
		Kind:    RecoveryMissing,
		Span:    Span{Start: point, End: point},
		Message: "expected " + expected,
	})
}

func (parser *syntaxParser) recordUnexpected(span Span, message string) {
	parser.recoveries = append(parser.recoveries, Recovery{Kind: RecoveryUnexpected, Span: span, Message: message})
}

func (parser *syntaxParser) missingNode(expected string) *Node {
	parser.recordMissing(expected)
	node := parser.close(parser.open(NodeMissing))
	node.incomplete = true
	parser.missing = append(parser.missing, node)
	return node
}

// expect consumes the current token if it is lexical. Otherwise it records
// the gap on node and reports false.
func (parser *syntaxParser) expect(node *Node, lexical token.Type, expected string) bool {
	if parser.at(lexical) {
		parser.advance()
		return true
	}
	parser.recordMissing(expected)
	node.incomplete = true
	return false
}

// expectClose is expect for the token that closes node.
func (parser *syntaxParser) expectClose(node *Node, lexical token.Type, expected string) bool {
	if parser.expect(node, lexical, expected) {
		return true
	}
	node.unterminated = true
	return false
}

// enter opens one syntax level. Past the depth limit it reports false and
// the caller leaves the nested syntax unparsed.
func (parser *syntaxParser) enter() bool {
	if parser.depth >= parser.maxDepth {
		if !parser.depthLimitHit {
			parser.depthLimitHit = true
			point := parser.tokens[parser.position].span.Start
			parser.recoveries = append(parser.recoveries, Recovery{
				Kind:    RecoveryDepthLimit,
				Span:    Span{Start: point, End: point},
				Message: "too many syntax levels",
			})
		}
		return false
	}
	parser.depth++
	return true
}

func (parser *syntaxParser) leave() {
	parser.depth--
}

func (parser *syntaxParser) parseChunk() *Node {
	chunk := parser.open(NodeChunk)
	chunk.firstToken = 0
	parser.add(chunk, RoleBody, parser.parseBlock(true))
	chunk.endToken = len(parser.tokens) - 1
	chunk.span = Span{Start: 0, End: len(parser.source)}
	// An unfinished comment is rejected text that no token stands for.
	if count := len(parser.snapshot.comments); count > 0 && parser.snapshot.comments[count-1].Unterminated {
		chunk.incomplete = true
	}
	if parser.invalidBefore[chunk.endToken] > 0 {
		chunk.incomplete = true
	}
	return chunk
}

func endsBlock(lexical token.Type) bool {
	switch lexical {
	case token.EOF, token.KwEnd, token.KwElse, token.KwElseIf, token.KwUntil:
		return true
	}
	return false
}

func startsExpression(lexical token.Type) bool {
	switch lexical {
	case token.KwNil, token.KwTrue, token.KwFalse, token.NUMDEC, token.NUMHEX, token.STRING, token.LONGSTRING,
		token.SgEtc, token.SgOpenBrace, token.KwFunction, token.SgMinus, token.KwNot, token.SgHash, token.SgTilde,
		token.SgOpenBkt, token.IDENT:
		return true
	}
	return false
}

func startsStatement(lexical token.Type) bool {
	switch lexical {
	case token.SgSemicolon, token.KwBreak, token.KwGoto, token.KwDo, token.KwWhile, token.KwRepeat, token.KwIf,
		token.KwFor, token.KwFunction, token.KwLocal, token.KwGlobal, token.SgDoubleColon, token.KwReturn,
		token.IDENT, token.SgOpenBkt:
		return true
	}
	return false
}

func startsArguments(lexical token.Type) bool {
	switch lexical {
	case token.SgOpenBkt, token.SgOpenBrace, token.STRING, token.LONGSTRING:
		return true
	}
	return false
}

// parseBlock parses statements up to a token that ends the block. The chunk
// block has nothing to hand such a token to, so it keeps a stray one as an
// error statement and continues.
func (parser *syntaxParser) parseBlock(isChunk bool) *Node {
	block := parser.open(NodeBlock)
	if !parser.enter() {
		block.incomplete = true
		return parser.close(block)
	}
	defer parser.leave()
	returned := false
	for !parser.at(token.EOF) {
		if endsBlock(parser.current()) {
			if !isChunk {
				break
			}
			parser.add(block, RoleStatement, parser.parseError("expected <eof>"))
			continue
		}
		if returned {
			// A return statement must be the last of its block.
			parser.recordUnexpected(parser.tokens[parser.position].span, "expected the block to end after 'return'")
			block.incomplete = true
		}
		before := parser.consumed
		statement := parser.parseStatement()
		if parser.consumed == before {
			statement = parser.parseError("unexpected symbol")
		}
		parser.add(block, RoleStatement, statement)
		returned = statement.kind == NodeReturnStatement
	}
	return parser.close(block)
}

// parseError consumes the current token and the ones after it that start no
// statement.
func (parser *syntaxParser) parseError(message string) *Node {
	node := parser.open(NodeError)
	node.incomplete = true
	start := parser.tokens[parser.position].span.Start
	parser.advance()
	for !startsStatement(parser.current()) && !endsBlock(parser.current()) {
		parser.advance()
	}
	parser.close(node)
	parser.recordUnexpected(Span{Start: start, End: node.span.End}, message)
	return node
}

func (parser *syntaxParser) parseStatement() *Node {
	switch parser.current() {
	case token.SgSemicolon:
		node := parser.open(NodeEmptyStatement)
		parser.advance()
		return parser.close(node)
	case token.KwBreak:
		node := parser.open(NodeBreakStatement)
		parser.advance()
		return parser.close(node)
	case token.KwGoto:
		node := parser.open(NodeGotoStatement)
		parser.advance()
		parser.add(node, RoleLabel, parser.parseName())
		return parser.close(node)
	case token.SgDoubleColon:
		node := parser.open(NodeLabelStatement)
		parser.advance()
		parser.add(node, RoleLabel, parser.parseName())
		parser.expect(node, token.SgDoubleColon, "'::'")
		return parser.close(node)
	case token.KwDo:
		node := parser.open(NodeDoStatement)
		parser.advance()
		parser.parseBody(node)
		return parser.close(node)
	case token.KwWhile:
		node := parser.open(NodeWhileStatement)
		parser.advance()
		parser.add(node, RoleCondition, parser.parseExpression())
		parser.parseDoBody(node)
		return parser.close(node)
	case token.KwRepeat:
		node := parser.open(NodeRepeatStatement)
		parser.advance()
		parser.add(node, RoleBody, parser.parseBlock(false))
		if parser.expectClose(node, token.KwUntil, "'until'") {
			parser.add(node, RoleCondition, parser.parseExpression())
		}
		return parser.close(node)
	case token.KwIf:
		return parser.parseIf()
	case token.KwFor:
		return parser.parseFor()
	case token.KwFunction:
		return parser.parseFunctionStatement()
	case token.KwLocal:
		return parser.parseLocal()
	case token.KwGlobal:
		return parser.parseGlobal()
	case token.KwReturn:
		return parser.parseReturn()
	case token.IDENT:
		if parser.startsSoftGlobal() {
			return parser.parseGlobal()
		}
		return parser.parseExpressionStatement()
	case token.SgOpenBkt:
		return parser.parseExpressionStatement()
	}
	return parser.parseError("unexpected symbol")
}

// startsSoftGlobal reports whether the current identifier is an unreserved
// "global" that starts a declaration, which the token after it decides.
func (parser *syntaxParser) startsSoftGlobal() bool {
	span := parser.tokens[parser.position].span
	if parser.source[span.Start:span.End] != "global" {
		return false
	}
	switch parser.peek() {
	case token.IDENT, token.KwFunction, token.SgStar, token.SgLess:
		return true
	}
	return false
}

// parseBody parses a block closed by "end" into node.
func (parser *syntaxParser) parseBody(node *Node) {
	parser.add(node, RoleBody, parser.parseBlock(false))
	parser.expectClose(node, token.KwEnd, "'end'")
}

// parseDoBody parses "do" and the block it opens into node.
func (parser *syntaxParser) parseDoBody(node *Node) {
	if parser.expect(node, token.KwDo, "'do'") {
		parser.parseBody(node)
		return
	}
	node.unterminated = true
}

func (parser *syntaxParser) parseIf() *Node {
	node := parser.open(NodeIfStatement)
	parser.add(node, RoleClause, parser.parseConditionClause(NodeIfClause))
	for {
		switch parser.current() {
		case token.KwElseIf:
			parser.add(node, RoleClause, parser.parseConditionClause(NodeElseIfClause))
			continue
		case token.KwElse:
			clause := parser.open(NodeElseClause)
			parser.advance()
			parser.add(clause, RoleBody, parser.parseBlock(false))
			parser.add(node, RoleClause, parser.close(clause))
		}
		parser.expectClose(node, token.KwEnd, "'end'")
		return parser.close(node)
	}
}

// parseConditionClause parses "if" or "elseif", a condition, "then" and the
// block it opens.
func (parser *syntaxParser) parseConditionClause(kind NodeKind) *Node {
	clause := parser.open(kind)
	parser.advance()
	parser.add(clause, RoleCondition, parser.parseExpression())
	if parser.expect(clause, token.KwThen, "'then'") {
		parser.add(clause, RoleBody, parser.parseBlock(false))
	}
	return parser.close(clause)
}

func (parser *syntaxParser) parseFor() *Node {
	node := parser.open(NodeGenericForStatement)
	parser.advance()
	parser.add(node, RoleName, parser.parseName())
	if parser.at(token.SgAssign) {
		node.kind = NodeNumericForStatement
		parser.advance()
		parser.add(node, RoleStart, parser.parseExpression())
		if parser.expect(node, token.SgComma, "','") {
			parser.add(node, RoleLimit, parser.parseExpression())
		} else {
			parser.add(node, RoleLimit, parser.missingNode("','"))
		}
		if parser.at(token.SgComma) {
			parser.advance()
			parser.add(node, RoleStep, parser.parseExpression())
		}
		parser.parseDoBody(node)
		return parser.close(node)
	}
	names := 1
	for parser.at(token.SgComma) {
		parser.advance()
		parser.add(node, RoleName, parser.parseName())
		names++
	}
	expected := "'in'"
	if names == 1 {
		expected = "'=' or 'in'"
	}
	if parser.expect(node, token.KwIn, expected) {
		parser.parseExpressionList(node, RoleValue)
	}
	parser.parseDoBody(node)
	return parser.close(node)
}

func (parser *syntaxParser) parseFunctionStatement() *Node {
	node := parser.open(NodeFunctionStatement)
	parser.advance()
	var target *Node
	if parser.at(token.IDENT) {
		target = parser.leaf(NodeNameExpression)
	} else {
		target = parser.missingNode("name")
	}
	for parser.at(token.SgDot) {
		member := parser.openAround(NodeMemberExpression, RoleObject, target)
		parser.advance()
		parser.add(member, RoleName, parser.parseName())
		target = parser.close(member)
	}
	parser.add(node, RoleTarget, target)
	if parser.at(token.SgColon) {
		parser.advance()
		parser.add(node, RoleMethod, parser.parseName())
	}
	parser.parseFunctionBody(node)
	return parser.close(node)
}

// parseFunctionBody parses a parameter list and, when that list is closed,
// the block it opens into node.
func (parser *syntaxParser) parseFunctionBody(node *Node) {
	if !parser.at(token.SgOpenBkt) {
		parser.add(node, RoleParameters, parser.missingNode("'('"))
		return
	}
	parameters := parser.open(NodeParameterList)
	parser.advance()
	closed := true
	if !parser.at(token.SgCloseBkt) {
		closed = parser.parseParameters(parameters)
	}
	if closed {
		closed = parser.expectClose(parameters, token.SgCloseBkt, "')'")
	} else {
		parameters.unterminated = true
	}
	parser.add(node, RoleParameters, parser.close(parameters))
	if !closed {
		return
	}
	parser.parseBody(node)
}

// parseParameters parses a non-empty parameter list and reports whether it
// ended where a closing parenthesis may follow.
func (parser *syntaxParser) parseParameters(parameters *Node) bool {
	for {
		switch parser.current() {
		case token.IDENT:
			parser.add(parameters, RoleParameter, parser.leaf(NodeName))
			if !parser.at(token.SgComma) {
				return true
			}
			parser.advance()
		case token.SgEtc:
			vararg := parser.open(NodeVarargParameter)
			parser.advance()
			if parser.at(token.IDENT) {
				parser.add(vararg, RoleName, parser.leaf(NodeName))
			}
			parser.add(parameters, RoleParameter, parser.close(vararg))
			return true
		default:
			parser.add(parameters, RoleParameter, parser.missingNode("<name> or '...'"))
			return false
		}
	}
}

func (parser *syntaxParser) parseLocal() *Node {
	node := parser.open(NodeLocalStatement)
	parser.advance()
	if parser.at(token.KwFunction) {
		node.kind = NodeLocalFunctionStatement
		parser.advance()
		parser.add(node, RoleName, parser.parseName())
		parser.parseFunctionBody(node)
		return parser.close(node)
	}
	parser.parseDeclaration(node)
	return parser.close(node)
}

func (parser *syntaxParser) parseGlobal() *Node {
	node := parser.open(NodeGlobalStatement)
	parser.advance()
	if parser.at(token.KwFunction) {
		node.kind = NodeGlobalFunctionStatement
		parser.advance()
		parser.add(node, RoleName, parser.parseName())
		parser.parseFunctionBody(node)
		return parser.close(node)
	}
	parser.parseDeclaration(node)
	return parser.close(node)
}

// parseDeclaration parses "[attribute] name [attribute] {, name [attribute]}
// [= values]" into node. A global declaration may name "*" instead.
func (parser *syntaxParser) parseDeclaration(node *Node) {
	if attribute := parser.parseAttribute(); attribute != nil {
		parser.add(node, RoleAttribute, attribute)
	}
	if node.kind == NodeGlobalStatement && parser.at(token.SgStar) {
		node.kind = NodeGlobalWildcardStatement
		parser.advance()
		return
	}
	for {
		name := parser.parseName()
		if !name.Missing() {
			if attribute := parser.parseAttribute(); attribute != nil {
				// The attribute extends a name that is already closed.
				parser.add(name, RoleAttribute, attribute)
				parser.close(name)
			}
		}
		parser.add(node, RoleName, name)
		if !parser.at(token.SgComma) {
			break
		}
		parser.advance()
	}
	if parser.at(token.SgAssign) {
		parser.advance()
		parser.parseExpressionList(node, RoleValue)
	}
}

// parseAttribute parses "<name>" and returns nil when there is none.
func (parser *syntaxParser) parseAttribute() *Node {
	if !parser.at(token.SgLess) {
		return nil
	}
	node := parser.open(NodeAttribute)
	parser.advance()
	if !parser.at(token.IDENT) {
		parser.recordMissing("name")
		node.incomplete = true
		return parser.close(node)
	}
	node.token = parser.position
	span := parser.tokens[parser.position].span
	if name := parser.source[span.Start:span.End]; name != "const" && name != "close" {
		parser.recordUnexpected(span, "expected 'const' or 'close'")
		node.incomplete = true
	}
	parser.advance()
	parser.expect(node, token.SgGreater, "'>'")
	return parser.close(node)
}

func (parser *syntaxParser) parseReturn() *Node {
	node := parser.open(NodeReturnStatement)
	parser.advance()
	if parser.startsExpressionHere() {
		parser.parseExpressionList(node, RoleValue)
	}
	if parser.at(token.SgSemicolon) {
		parser.advance()
	}
	return parser.close(node)
}

func (parser *syntaxParser) parseExpressionStatement() *Node {
	expression := parser.parseSuffixed()
	if parser.at(token.SgAssign) || parser.at(token.SgComma) {
		return parser.parseAssignment(expression)
	}
	node := parser.openAround(NodeExpressionStatement, RoleExpression, expression)
	if expression.kind != NodeCallExpression && expression.kind != NodeMethodCallExpression {
		node.incomplete = true
		if expression.kind == NodeParenthesizedExpression {
			parser.recordUnexpected(expression.span, "unexpected symbol")
		} else {
			parser.recordMissing("'='")
		}
	}
	return parser.close(node)
}

func (parser *syntaxParser) parseAssignment(first *Node) *Node {
	node := parser.openAround(NodeAssignmentStatement, RoleTarget, first)
	parser.checkTarget(node, first)
	for parser.at(token.SgComma) {
		parser.advance()
		var target *Node
		if parser.at(token.IDENT) || parser.at(token.SgOpenBkt) {
			target = parser.parseSuffixed()
		} else {
			target = parser.missingNode("variable")
		}
		parser.add(node, RoleTarget, target)
		parser.checkTarget(node, target)
	}
	if parser.expect(node, token.SgAssign, "'='") {
		parser.parseExpressionList(node, RoleValue)
	}
	return parser.close(node)
}

// checkTarget records a target that is not assignable. The target stays in
// the tree, where its own syntax is still usable.
func (parser *syntaxParser) checkTarget(statement, target *Node) {
	switch target.kind {
	case NodeNameExpression, NodeMemberExpression, NodeIndexExpression, NodeMissing:
		return
	}
	statement.incomplete = true
	parser.recordUnexpected(target.span, "expected variable")
}

func (parser *syntaxParser) parseName() *Node {
	if parser.at(token.IDENT) {
		return parser.leaf(NodeName)
	}
	return parser.missingNode("name")
}

// parseExpressionList parses one or more comma-separated expressions into
// parent.
func (parser *syntaxParser) parseExpressionList(parent *Node, role NodeRole) {
	parser.add(parent, role, parser.parseExpression())
	for parser.at(token.SgComma) {
		parser.advance()
		parser.add(parent, role, parser.parseExpression())
	}
}

// binaryPrecedence returns the binding strength of a binary operator, or
// zero for any other token. The exponent operator is absent: it binds
// tighter than unary operators and is parsed with its operand.
func binaryPrecedence(lexical token.Type) int {
	switch lexical {
	case token.KwOr:
		return 1
	case token.KwAnd:
		return 2
	case token.SgLess, token.SgLessEqual, token.SgGreater, token.SgGreaterEqual, token.SgEqual, token.SgNotEqual:
		return 3
	case token.SgPipe:
		return 4
	case token.SgTilde:
		return 5
	case token.SgAmpersand:
		return 6
	case token.SgShiftLeft, token.SgShiftRight:
		return 7
	case token.SgConcat:
		return 8
	case token.SgPlus, token.SgMinus:
		return 9
	case token.SgStar, token.SgSlash, token.SgSlashSlash, token.SgPct:
		return 10
	}
	return 0
}

func (parser *syntaxParser) parseExpression() *Node {
	return parser.parseBinary(1)
}

// parseBinary parses an operand and the binary operators that bind at least
// as tightly as minimum. Left-associative chains loop and so cost no depth.
func (parser *syntaxParser) parseBinary(minimum int) *Node {
	if !parser.enter() {
		return parser.depthLimited()
	}
	defer parser.leave()
	left := parser.parseOperand()
	for {
		precedence := binaryPrecedence(parser.current())
		if precedence == 0 || precedence < minimum {
			return left
		}
		node := parser.openAround(NodeBinaryExpression, RoleLeft, left)
		node.token = parser.position
		rightAssociative := parser.at(token.SgConcat)
		parser.advance()
		if rightAssociative {
			parser.add(node, RoleRight, parser.parseBinary(precedence))
		} else {
			parser.add(node, RoleRight, parser.parseBinary(precedence+1))
		}
		left = parser.close(node)
	}
}

// depthLimited stands in for an expression nested past the depth limit.
func (parser *syntaxParser) depthLimited() *Node {
	node := parser.close(parser.open(NodeMissing))
	node.incomplete = true
	parser.missing = append(parser.missing, node)
	return node
}

// parseOperand parses an expression without binary operators other than the
// exponent, which binds tighter than the unary operators before it.
func (parser *syntaxParser) parseOperand() *Node {
	if !parser.enter() {
		return parser.depthLimited()
	}
	defer parser.leave()
	var operand *Node
	switch parser.current() {
	case token.KwNil:
		operand = parser.keyword(NodeNilExpression)
	case token.KwTrue, token.KwFalse:
		operand = parser.leaf(NodeBooleanExpression)
	case token.NUMDEC, token.NUMHEX:
		operand = parser.leaf(NodeNumberExpression)
	case token.STRING, token.LONGSTRING:
		operand = parser.leaf(NodeStringExpression)
	case token.SgEtc:
		operand = parser.keyword(NodeVarargExpression)
	case token.SgOpenBrace:
		operand = parser.parseTable()
	case token.KwFunction:
		operand = parser.open(NodeFunctionExpression)
		parser.advance()
		parser.parseFunctionBody(operand)
		parser.close(operand)
	case token.SgMinus, token.KwNot, token.SgHash, token.SgTilde:
		operand = parser.open(NodeUnaryExpression)
		operand.token = parser.position
		parser.advance()
		parser.add(operand, RoleOperand, parser.parseOperand())
		parser.close(operand)
	default:
		if parser.startsAssignment() {
			return parser.missingNode("expression")
		}
		operand = parser.parseSuffixed()
	}
	if parser.at(token.SgHat) {
		node := parser.openAround(NodeBinaryExpression, RoleLeft, operand)
		node.token = parser.position
		parser.advance()
		parser.add(node, RoleRight, parser.parseOperand())
		operand = parser.close(node)
	}
	return operand
}

// keyword consumes the current token as a node that needs no identifying
// token because its kind says everything.
func (parser *syntaxParser) keyword(kind NodeKind) *Node {
	node := parser.open(kind)
	parser.advance()
	return parser.close(node)
}

// parseSuffixed parses a name or parenthesized expression followed by any
// number of member accesses, indexes and calls.
func (parser *syntaxParser) parseSuffixed() *Node {
	var expression *Node
	switch parser.current() {
	case token.IDENT:
		expression = parser.leaf(NodeNameExpression)
	case token.SgOpenBkt:
		expression = parser.open(NodeParenthesizedExpression)
		parser.advance()
		parser.add(expression, RoleExpression, parser.parseExpression())
		parser.expectClose(expression, token.SgCloseBkt, "')'")
		parser.close(expression)
	default:
		return parser.missingNode("expression")
	}
	for {
		switch parser.current() {
		case token.SgDot:
			node := parser.openAround(NodeMemberExpression, RoleObject, expression)
			parser.advance()
			parser.add(node, RoleName, parser.parseName())
			expression = parser.close(node)
		case token.SgOpenSquareBkt:
			node := parser.openAround(NodeIndexExpression, RoleObject, expression)
			parser.advance()
			parser.add(node, RoleKey, parser.parseExpression())
			parser.expectClose(node, token.SgCloseSquareBkt, "']'")
			expression = parser.close(node)
		case token.SgColon:
			node := parser.openAround(NodeMethodCallExpression, RoleObject, expression)
			colon := parser.tokens[parser.position].span
			parser.advance()
			if parser.at(token.IDENT) && (startsArguments(parser.peek()) || !parser.breaksLineBefore(colon.End)) {
				parser.add(node, RoleName, parser.leaf(NodeName))
			} else {
				// A name on a later line that no arguments follow belongs to
				// the next statement, not to this unfinished method call.
				parser.add(node, RoleName, parser.missingNode("name"))
			}
			if startsArguments(parser.current()) {
				parser.add(node, RoleArguments, parser.parseArguments())
			} else {
				parser.add(node, RoleArguments, parser.missingNode("function arguments"))
			}
			expression = parser.close(node)
		case token.SgOpenBkt, token.SgOpenBrace, token.STRING, token.LONGSTRING:
			node := parser.openAround(NodeCallExpression, RoleCallee, expression)
			parser.add(node, RoleArguments, parser.parseArguments())
			expression = parser.close(node)
		default:
			return expression
		}
	}
}

// startsAssignment reports whether the current token begins, on a later line
// than the last consumed token, a dotted name that "=" follows. No expression
// can continue that way, so where one is expected the name is the target of
// the next statement and the expression is absent.
func (parser *syntaxParser) startsAssignment() bool {
	if !parser.at(token.IDENT) || !parser.breaksLineBefore(parser.insertionPoint()) {
		return false
	}
	index := parser.following(parser.position)
	for parser.tokens[index].lexical == token.SgDot {
		name := parser.following(index)
		if parser.tokens[name].lexical != token.IDENT {
			return false
		}
		index = parser.following(name)
	}
	return parser.tokens[index].lexical == token.SgAssign
}

// startsExpressionHere reports whether an optional expression begins at the
// current token.
func (parser *syntaxParser) startsExpressionHere() bool {
	return startsExpression(parser.current()) && !parser.startsAssignment()
}

// breaksLineBefore reports whether a line break separates offset from the
// current token.
func (parser *syntaxParser) breaksLineBefore(offset int) bool {
	return strings.ContainsAny(parser.source[offset:parser.tokens[parser.position].span.Start], "\r\n")
}

func (parser *syntaxParser) parseArguments() *Node {
	node := parser.open(NodeArgumentList)
	switch parser.current() {
	case token.SgOpenBrace:
		parser.add(node, RoleArgument, parser.parseTable())
	case token.STRING, token.LONGSTRING:
		parser.add(node, RoleArgument, parser.leaf(NodeStringExpression))
	default:
		parser.advance()
		if parser.at(token.SgCloseBkt) {
			parser.advance()
			break
		}
		if parser.startsExpressionHere() {
			parser.parseExpressionList(node, RoleArgument)
		}
		parser.expectClose(node, token.SgCloseBkt, "')'")
	}
	return parser.close(node)
}

func (parser *syntaxParser) parseTable() *Node {
	node := parser.open(NodeTableExpression)
	parser.advance()
	if !parser.enter() {
		node.incomplete = true
		return parser.close(node)
	}
	defer parser.leave()
	// A separator may end the list, so a field is only required first.
	for first := true; parser.startsField() || (first && !parser.at(token.SgCloseBrace) && !parser.at(token.EOF)); first = false {
		parser.add(node, RoleField, parser.parseField())
		if !parser.at(token.SgComma) && !parser.at(token.SgSemicolon) {
			break
		}
		parser.advance()
	}
	parser.expectClose(node, token.SgCloseBrace, "'}'")
	return parser.close(node)
}

func (parser *syntaxParser) startsField() bool {
	return parser.at(token.SgOpenSquareBkt) || startsExpression(parser.current())
}

func (parser *syntaxParser) parseField() *Node {
	field := parser.open(NodeTableField)
	switch {
	case parser.at(token.SgOpenSquareBkt):
		parser.advance()
		parser.add(field, RoleKey, parser.parseExpression())
		if parser.expect(field, token.SgCloseSquareBkt, "']'") && parser.expect(field, token.SgAssign, "'='") {
			parser.add(field, RoleValue, parser.parseExpression())
		}
	case parser.at(token.IDENT) && parser.peek() == token.SgAssign:
		parser.add(field, RoleName, parser.leaf(NodeName))
		parser.advance()
		parser.add(field, RoleValue, parser.parseExpression())
	default:
		parser.add(field, RoleValue, parser.parseExpression())
	}
	return parser.close(field)
}
