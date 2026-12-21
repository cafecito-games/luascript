package analysis

import (
	"fmt"
	"iter"
	"sort"
)

// NodeKind identifies the syntax a node represents. Each kind lists its
// children as role: kind, in source order. A trailing "?" marks an optional
// child and "*" a repeated one. Wherever the grammar requires a child that
// the source lacks, a NodeMissing child takes its role.
type NodeKind int

const (
	// NodeMissing stands in for required syntax that is absent. It is
	// zero-width and sits directly after the token that precedes it.
	NodeMissing NodeKind = iota + 1
	// NodeError holds tokens that start no statement. Role RoleStatement.
	NodeError

	// NodeChunk is the root. body: NodeBlock.
	NodeChunk
	// NodeBlock is a statement sequence and a lexical scope. statement*.
	NodeBlock

	// NodeEmptyStatement is a lone ";".
	NodeEmptyStatement
	// NodeLocalStatement declares locals. attribute: NodeAttribute?,
	// name: NodeName*, value: expression*. A name's own attribute is a child
	// of that name.
	NodeLocalStatement
	// NodeGlobalStatement declares globals. attribute: NodeAttribute?,
	// name: NodeName*, value: expression*.
	NodeGlobalStatement
	// NodeGlobalWildcardStatement is "global *". attribute: NodeAttribute?.
	NodeGlobalWildcardStatement
	// NodeAssignmentStatement assigns. target: expression*, value: expression*.
	NodeAssignmentStatement
	// NodeExpressionStatement is an expression in statement position.
	// expression: expression. Only a call is valid Lua; any other expression
	// is kept so that an unfinished statement such as "ctx.player." stays
	// usable.
	NodeExpressionStatement
	// NodeDoStatement is "do ... end". body: NodeBlock.
	NodeDoStatement
	// NodeWhileStatement is a while loop. condition: expression,
	// body: NodeBlock.
	NodeWhileStatement
	// NodeRepeatStatement is a repeat loop. body: NodeBlock,
	// condition: expression. The condition is in the scope of the body.
	NodeRepeatStatement
	// NodeIfStatement is a conditional. clause: NodeIfClause,
	// clause: NodeElseIfClause*, clause: NodeElseClause?.
	NodeIfStatement
	// NodeIfClause is "if condition then body". condition: expression,
	// body: NodeBlock.
	NodeIfClause
	// NodeElseIfClause is "elseif condition then body". condition:
	// expression, body: NodeBlock.
	NodeElseIfClause
	// NodeElseClause is "else body". body: NodeBlock.
	NodeElseClause
	// NodeNumericForStatement is "for name = start, limit, step do". name:
	// NodeName, start: expression, limit: expression, step: expression?,
	// body: NodeBlock.
	NodeNumericForStatement
	// NodeGenericForStatement is "for names in values do". name: NodeName*,
	// value: expression*, body: NodeBlock.
	NodeGenericForStatement
	// NodeFunctionStatement is "function target:method(...) ... end".
	// target: NodeNameExpression or NodeMemberExpression, method: NodeName?,
	// parameters: NodeParameterList, body: NodeBlock.
	NodeFunctionStatement
	// NodeLocalFunctionStatement is "local function name(...) ... end".
	// name: NodeName, parameters: NodeParameterList, body: NodeBlock.
	NodeLocalFunctionStatement
	// NodeGlobalFunctionStatement is "global function name(...) ... end".
	// name: NodeName, parameters: NodeParameterList, body: NodeBlock.
	NodeGlobalFunctionStatement
	// NodeReturnStatement returns values. value: expression*.
	NodeReturnStatement
	// NodeBreakStatement is "break".
	NodeBreakStatement
	// NodeGotoStatement is "goto label". label: NodeName.
	NodeGotoStatement
	// NodeLabelStatement is "::label::". label: NodeName.
	NodeLabelStatement

	// NodeName is an identifier that is not a variable reference: a declared
	// name, a parameter, a member or method name, a table field name or a
	// label. Token is the identifier. A declared name may hold one
	// attribute: NodeAttribute.
	NodeName
	// NodeAttribute is "<const>" or "<close>". Token is the attribute name.
	NodeAttribute
	// NodeParameterList is a parenthesized parameter list.
	// parameter: NodeName*, parameter: NodeVarargParameter?.
	NodeParameterList
	// NodeVarargParameter is "..." in a parameter list. name: NodeName?.
	NodeVarargParameter
	// NodeArgumentList holds call arguments: a parenthesized list, a table
	// constructor or a string. argument: expression*.
	NodeArgumentList
	// NodeTableField is one table constructor entry. It is "[key] = value"
	// with key: expression, "name = value" with name: NodeName, or a
	// positional value. value: expression.
	NodeTableField

	// NodeNilExpression is "nil".
	NodeNilExpression
	// NodeBooleanExpression is "true" or "false". Token is the keyword.
	NodeBooleanExpression
	// NodeNumberExpression is a numeric literal. Token is the literal.
	NodeNumberExpression
	// NodeStringExpression is a string literal. Token is the literal.
	NodeStringExpression
	// NodeVarargExpression is "..." in an expression.
	NodeVarargExpression
	// NodeFunctionExpression is "function(...) ... end".
	// parameters: NodeParameterList, body: NodeBlock.
	NodeFunctionExpression
	// NodeTableExpression is a table constructor. field: NodeTableField*.
	NodeTableExpression
	// NodeUnaryExpression applies a prefix operator. Token is the operator.
	// operand: expression.
	NodeUnaryExpression
	// NodeBinaryExpression applies an infix operator. Token is the operator.
	// left: expression, right: expression. A chain of left-associative
	// operators nests on the left.
	NodeBinaryExpression
	// NodeParenthesizedExpression is "(expression)". expression: expression.
	NodeParenthesizedExpression
	// NodeNameExpression is a variable reference. Token is the identifier.
	NodeNameExpression
	// NodeMemberExpression is "object.name". object: expression,
	// name: NodeName.
	NodeMemberExpression
	// NodeIndexExpression is "object[key]". object: expression,
	// key: expression.
	NodeIndexExpression
	// NodeCallExpression is "callee arguments". callee: expression,
	// arguments: NodeArgumentList.
	NodeCallExpression
	// NodeMethodCallExpression is "object:name arguments". object:
	// expression, name: NodeName, arguments: NodeArgumentList.
	NodeMethodCallExpression
)

var nodeKindNames = [...]string{
	NodeMissing:                 "Missing",
	NodeError:                   "Error",
	NodeChunk:                   "Chunk",
	NodeBlock:                   "Block",
	NodeEmptyStatement:          "EmptyStatement",
	NodeLocalStatement:          "LocalStatement",
	NodeGlobalStatement:         "GlobalStatement",
	NodeGlobalWildcardStatement: "GlobalWildcardStatement",
	NodeAssignmentStatement:     "AssignmentStatement",
	NodeExpressionStatement:     "ExpressionStatement",
	NodeDoStatement:             "DoStatement",
	NodeWhileStatement:          "WhileStatement",
	NodeRepeatStatement:         "RepeatStatement",
	NodeIfStatement:             "IfStatement",
	NodeIfClause:                "IfClause",
	NodeElseIfClause:            "ElseIfClause",
	NodeElseClause:              "ElseClause",
	NodeNumericForStatement:     "NumericForStatement",
	NodeGenericForStatement:     "GenericForStatement",
	NodeFunctionStatement:       "FunctionStatement",
	NodeLocalFunctionStatement:  "LocalFunctionStatement",
	NodeGlobalFunctionStatement: "GlobalFunctionStatement",
	NodeReturnStatement:         "ReturnStatement",
	NodeBreakStatement:          "BreakStatement",
	NodeGotoStatement:           "GotoStatement",
	NodeLabelStatement:          "LabelStatement",
	NodeName:                    "Name",
	NodeAttribute:               "Attribute",
	NodeParameterList:           "ParameterList",
	NodeVarargParameter:         "VarargParameter",
	NodeArgumentList:            "ArgumentList",
	NodeTableField:              "TableField",
	NodeNilExpression:           "NilExpression",
	NodeBooleanExpression:       "BooleanExpression",
	NodeNumberExpression:        "NumberExpression",
	NodeStringExpression:        "StringExpression",
	NodeVarargExpression:        "VarargExpression",
	NodeFunctionExpression:      "FunctionExpression",
	NodeTableExpression:         "TableExpression",
	NodeUnaryExpression:         "UnaryExpression",
	NodeBinaryExpression:        "BinaryExpression",
	NodeParenthesizedExpression: "ParenthesizedExpression",
	NodeNameExpression:          "NameExpression",
	NodeMemberExpression:        "MemberExpression",
	NodeIndexExpression:         "IndexExpression",
	NodeCallExpression:          "CallExpression",
	NodeMethodCallExpression:    "MethodCallExpression",
}

func (kind NodeKind) String() string {
	if kind <= 0 || int(kind) >= len(nodeKindNames) {
		return fmt.Sprintf("NodeKind(%d)", int(kind))
	}
	return nodeKindNames[kind]
}

// IsStatement reports whether kind is a statement, including NodeError.
func (kind NodeKind) IsStatement() bool {
	switch kind {
	case NodeIfClause, NodeElseIfClause, NodeElseClause:
		return false
	}
	return kind == NodeError || (kind >= NodeEmptyStatement && kind <= NodeLabelStatement)
}

// IsExpression reports whether kind is an expression.
func (kind NodeKind) IsExpression() bool {
	return kind >= NodeNilExpression && kind <= NodeMethodCallExpression
}

// NodeRole names the part a node plays in its parent.
type NodeRole int

// The roles a child can play. Each NodeKind documents the roles of its
// children.
const (
	// RoleNone is the role of the root.
	RoleNone NodeRole = iota
	RoleStatement
	RoleBody
	RoleClause
	RoleCondition
	RoleName
	RoleAttribute
	RoleValue
	RoleTarget
	RoleMethod
	RoleLabel
	RoleParameters
	RoleParameter
	RoleArguments
	RoleArgument
	RoleField
	RoleKey
	RoleObject
	RoleCallee
	RoleOperand
	RoleLeft
	RoleRight
	RoleExpression
	RoleStart
	RoleLimit
	RoleStep
)

var nodeRoleNames = [...]string{
	RoleNone:       "none",
	RoleStatement:  "statement",
	RoleBody:       "body",
	RoleClause:     "clause",
	RoleCondition:  "condition",
	RoleName:       "name",
	RoleAttribute:  "attribute",
	RoleValue:      "value",
	RoleTarget:     "target",
	RoleMethod:     "method",
	RoleLabel:      "label",
	RoleParameters: "parameters",
	RoleParameter:  "parameter",
	RoleArguments:  "arguments",
	RoleArgument:   "argument",
	RoleField:      "field",
	RoleKey:        "key",
	RoleObject:     "object",
	RoleCallee:     "callee",
	RoleOperand:    "operand",
	RoleLeft:       "left",
	RoleRight:      "right",
	RoleExpression: "expression",
	RoleStart:      "start",
	RoleLimit:      "limit",
	RoleStep:       "step",
}

func (role NodeRole) String() string {
	if role < 0 || int(role) >= len(nodeRoleNames) {
		return fmt.Sprintf("NodeRole(%d)", int(role))
	}
	return nodeRoleNames[role]
}

const noToken = -1

// Node is one immutable node of a syntax snapshot. Nodes are reached from
// SyntaxSnapshot.Root. A long chain of operators or suffixes nests as deep
// as it is long, so prefer Walk or a loop over recursion when descending.
type Node struct {
	snapshot     *SyntaxSnapshot
	parent       *Node
	children     []*Node
	kind         NodeKind
	role         NodeRole
	span         Span
	firstToken   int
	endToken     int
	token        int
	incomplete   bool
	unterminated bool
}

// Kind returns the syntax the node represents.
func (node *Node) Kind() NodeKind {
	return node.kind
}

// Role returns the part the node plays in its parent.
func (node *Node) Role() NodeRole {
	return node.role
}

// Span returns the node's byte range, from its first token to its last. A
// node without tokens is zero-width at the end of the token before it.
func (node *Node) Span() Span {
	return node.span
}

// Text returns the node's source text.
func (node *Node) Text() string {
	return node.snapshot.source[node.span.Start:node.span.End]
}

// Parent returns the enclosing node, or nil for the root.
func (node *Node) Parent() *Node {
	return node.parent
}

// Missing reports whether the node stands in for absent syntax.
func (node *Node) Missing() bool {
	return node.kind == NodeMissing
}

// Incomplete reports whether the node or anything below it is missing,
// malformed, unterminated, unexpected or cut off by the depth limit.
// Conclusions that need the whole construct, such as an argument count, are
// unsupported for an incomplete node.
func (node *Node) Incomplete() bool {
	return node.incomplete
}

// Unterminated reports whether the node lacks its own closing token: the
// "end" or "until" of a block statement or function, or the closing bracket
// of a parenthesized expression, index, table, argument or parameter list.
func (node *Node) Unterminated() bool {
	return node.unterminated
}

// Token returns the token that identifies the node: the identifier of a
// name, the literal of a literal expression or the operator of a unary or
// binary expression. Other kinds have none.
func (node *Node) Token() (Token, bool) {
	if node.token == noToken {
		return Token{}, false
	}
	return node.snapshot.publicToken(node.token), true
}

// TokenRange returns the half-open range of token indexes the node covers,
// including the tokens of its descendants. It is empty for a node without
// tokens.
func (node *Node) TokenRange() (first, end int) {
	return node.firstToken, node.endToken
}

// Tokens returns the tokens the node covers with their indexes, including
// the tokens of its descendants.
func (node *Node) Tokens() iter.Seq2[int, Token] {
	return node.snapshot.tokenRange(node.firstToken, node.endToken)
}

// OwnTokens returns the tokens the node covers that belong to none of its
// children, such as the parentheses and commas of an argument list.
func (node *Node) OwnTokens() iter.Seq2[int, Token] {
	return func(yield func(int, Token) bool) {
		index := node.firstToken
		for _, child := range node.children {
			for ; index < child.firstToken; index++ {
				if !yield(index, node.snapshot.publicToken(index)) {
					return
				}
			}
			index = max(index, child.endToken)
		}
		for ; index < node.endToken; index++ {
			if !yield(index, node.snapshot.publicToken(index)) {
				return
			}
		}
	}
}

// ChildCount returns the number of children.
func (node *Node) ChildCount() int {
	return len(node.children)
}

// Child returns the child at index, which must be in [0, ChildCount()).
func (node *Node) Child(index int) *Node {
	return node.children[index]
}

// Children returns the children in source order.
func (node *Node) Children() iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		for _, child := range node.children {
			if !yield(child) {
				return
			}
		}
	}
}

// ChildWithRole returns the first child with role, or nil when there is none.
func (node *Node) ChildWithRole(role NodeRole) *Node {
	for _, child := range node.children {
		if child.role == role {
			return child
		}
	}
	return nil
}

// ChildrenWithRole returns the children with role in source order.
func (node *Node) ChildrenWithRole(role NodeRole) iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		for _, child := range node.children {
			if child.role == role && !yield(child) {
				return
			}
		}
	}
}

// Walk returns the node and all of its descendants in source order, parents
// before children. It does not recurse, so it is safe on long operator
// chains.
func (node *Node) Walk() iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		pending := []*Node{node}
		for len(pending) > 0 {
			current := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if !yield(current) {
				return
			}
			for index := len(current.children) - 1; index >= 0; index-- {
				pending = append(pending, current.children[index])
			}
		}
	}
}

// tokenOwner returns the innermost node that covers the token at index.
// Start at the previous owner when visiting tokens in order. Climbing
// back to the first common ancestor avoids descending a long chain of
// operators or suffixes from the root for every token.
func (node *Node) tokenOwner(index int) *Node {
	for index < node.firstToken || index >= node.endToken {
		node = node.parent
	}
	for {
		children := node.children
		next := sort.Search(len(children), func(candidate int) bool {
			return children[candidate].endToken > index
		})
		if next == len(children) || children[next].firstToken > index {
			return node
		}
		node = children[next]
	}
}
