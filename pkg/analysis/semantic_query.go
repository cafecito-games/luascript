package analysis

import (
	"fmt"
	"sort"
)

// ScopeAt returns the innermost scope a cursor at the byte offset is in, or
// nil when offset is outside the source.
func (view *SemanticView) ScopeAt(offset int) *Scope {
	if offset < 0 || offset > len(view.snapshot.source) {
		return nil
	}
	return view.scopeAt(offset)
}

// FunctionAt returns the function whose body a cursor at the byte offset is
// in, or nil when offset is outside the source.
func (view *SemanticView) FunctionAt(offset int) *Function {
	scope := view.ScopeAt(offset)
	if scope == nil {
		return nil
	}
	return scope.function
}

// VisibleBinding is a binding in scope at a position.
type VisibleBinding struct {
	Binding *Binding
	// Upvalue reports that the binding belongs to an enclosing function.
	Upvalue bool
}

// VisibleAt returns the bindings in scope for a cursor at the byte offset,
// nearest first: the innermost scope before the scopes around it, and a
// later declaration before an earlier one. A shadowed binding is omitted,
// and so is one whose name a global declaration in effect at the offset
// hides. It returns nil when offset is outside the source.
func (view *SemanticView) VisibleAt(offset int) []VisibleBinding {
	innermost := view.ScopeAt(offset)
	if innermost == nil {
		return nil
	}
	var visible []VisibleBinding
	seen := make(map[string]bool)
	for scope := innermost; scope != nil; scope = scope.parent {
		// A name is the global from its latest global declaration in
		// effect, unless the scope declares a local of that name after it.
		var declaredGlobal map[string]int
		for _, declared := range scope.globals {
			if declared.visibleFrom > offset {
				continue
			}
			if declaredGlobal == nil {
				declaredGlobal = make(map[string]int)
			}
			declaredGlobal[declared.name] = declared.visibleFrom
		}
		for index := len(scope.bindings) - 1; index >= 0; index-- {
			binding := scope.bindings[index]
			if binding.visibleFrom > offset || seen[binding.name] {
				continue
			}
			if from, hidden := declaredGlobal[binding.name]; hidden && from > binding.visibleFrom {
				continue
			}
			seen[binding.name] = true
			visible = append(visible, VisibleBinding{Binding: binding, Upvalue: binding.function != innermost.function})
		}
		for name := range declaredGlobal {
			seen[name] = true
		}
	}
	return visible
}

// ExpectationKind identifies where an expected type comes from.
type ExpectationKind int

const (
	// ExpectedArgument is the declared type of the parameter an argument is
	// passed to.
	ExpectedArgument ExpectationKind = iota + 1
	// ExpectedComparison is the type of the other side of "==" or "~=".
	ExpectedComparison
	// ExpectedReturn is the declared result type of the profile entry the
	// enclosing function is bound to.
	ExpectedReturn
)

var expectationKindNames = [...]string{
	ExpectedArgument:   "argument",
	ExpectedComparison: "comparison",
	ExpectedReturn:     "return",
}

func (kind ExpectationKind) String() string {
	if kind <= 0 || int(kind) >= len(expectationKindNames) {
		return fmt.Sprintf("ExpectationKind(%d)", int(kind))
	}
	return expectationKindNames[kind]
}

// Expectation is the type an expression position expects.
type Expectation struct {
	Kind ExpectationKind
	// Type is a copy of the expected type.
	Type Type
	// Node is the call, the comparison or the return statement the
	// expectation comes from.
	Node *Node
	// Index is the zero-based argument or return position. It is 0 for a
	// comparison.
	Index int
	// Parameter is the declared name of the parameter of an argument
	// expectation, or "self" for the receiver of a method called with a
	// dot.
	Parameter string
}

// Expected returns the type the position of an expression expects: a
// declared parameter type for an argument, the type of the other operand
// for either side of an equality, or a declared entry result type for a
// returned value. Parentheses around the expression are looked through. It
// returns false when the position expects nothing the analysis can name.
func (view *SemanticView) Expected(expression *Node) (Expectation, bool) {
	if expression == nil {
		return Expectation{}, false
	}
	for expression.parent != nil && expression.parent.kind == NodeParenthesizedExpression {
		expression = expression.parent
	}
	parent := expression.parent
	if parent == nil {
		return Expectation{}, false
	}
	switch {
	case parent.kind == NodeArgumentList && expression.role == RoleArgument:
		return view.expectedArgument(parent.parent, positionWithRole(parent, expression))
	case parent.kind == NodeReturnStatement && expression.role == RoleValue:
		return view.expectedReturn(parent, positionWithRole(parent, expression))
	case parent.kind == NodeBinaryExpression && isEquality(parent):
		other := RoleLeft
		if expression.role == RoleLeft {
			other = RoleRight
		}
		return view.expectedComparison(parent, parent.ChildWithRole(other))
	}
	return Expectation{}, false
}

func positionWithRole(parent, child *Node) int {
	position := 0
	for _, sibling := range parent.children {
		if sibling == child {
			break
		}
		if sibling.role == child.role {
			position++
		}
	}
	return position
}

func isEquality(binary *Node) bool {
	operator := operatorText(binary)
	return operator == "==" || operator == "~="
}

func (view *SemanticView) expectedArgument(call *Node, index int) (Expectation, bool) {
	record := view.calls[call]
	if record == nil || record.signature == nil {
		return Expectation{}, false
	}
	expectation := Expectation{Kind: ExpectedArgument, Node: call, Index: index}
	position := index + record.parameterOffset
	parameters := record.signature.Params
	switch {
	case position == -1 && record.member != nil && record.member.kind == MemberMethod:
		expectation.Type = Type{Name: record.member.owner}
		expectation.Parameter = "self"
		return expectation, true
	case position < 0:
		return Expectation{}, false
	case position >= len(parameters):
		if len(parameters) == 0 || !parameters[len(parameters)-1].Variadic {
			return Expectation{}, false
		}
		position = len(parameters) - 1
	}
	expression := parameters[position].Type
	keyType := record.keyType
	if record.computedKey {
		// The value type is unknown, but the nil policy is independent
		// of the key. An invalid key, in contrast, gets no further errors.
		keyType = new(DynamicType())
	}
	if expression.dependsOnKey() && keyType == nil {
		return Expectation{}, false
	}
	expectation.Type = cloneType(expression.substituteKey(keyType))
	expectation.Parameter = parameters[position].Name
	return expectation, true
}

func (view *SemanticView) expectedReturn(statement *Node, index int) (Expectation, bool) {
	function := view.scopeAt(statement.span.Start).function
	var expected Type
	found := false
	for _, binding := range function.entries {
		if !binding.hasContract(view.members.profile.Chunk) {
			continue
		}
		declared := binding.Entry.Returns
		if index >= len(declared) {
			return Expectation{}, false
		}
		if found && !sameType(expected, declared[index]) {
			return Expectation{}, false
		}
		expected = declared[index]
		found = true
	}
	if !found {
		return Expectation{}, false
	}
	return Expectation{Kind: ExpectedReturn, Type: cloneType(expected), Node: statement, Index: index}, true
}

func (view *SemanticView) expectedComparison(comparison, other *Node) (Expectation, bool) {
	if other == nil {
		return Expectation{}, false
	}
	expected, ok := view.ValueOf(other).Type()
	if !ok {
		return Expectation{}, false
	}
	return Expectation{Kind: ExpectedComparison, Type: expected, Node: comparison}, true
}

// expectedLiterals lists string choices once each, in declaration order
// for literal types and sorted order for document keys.
// A nested union or optional can name the same choice more than once.
func (view *SemanticView) expectedLiterals(expected Type) []string {
	if expected.Key != "" {
		return view.context.keyNames[expected.Key]
	}
	var choices []string
	seen := make(map[string]bool)
	var collect func(Type)
	collect = func(expression Type) {
		switch {
		case expression.Literal != nil:
			text := *expression.Literal
			if !seen[text] {
				seen[text] = true
				choices = append(choices, text)
			}
		case expression.Optional != nil:
			collect(*expression.Optional)
		default:
			for _, alternative := range expression.Union {
				collect(alternative)
			}
		}
	}
	collect(expected)
	return choices
}

func (view *SemanticView) literalExpectation(index int) (Expectation, []string) {
	expectation, ok := view.Expected(view.tokenOwner(index))
	if !ok {
		return Expectation{}, nil
	}
	return expectation, view.expectedLiterals(expectation.Type)
}

// tokenOwner returns the innermost node that covers the token at index.
func (view *SemanticView) tokenOwner(index int) *Node {
	return view.snapshot.root.tokenOwner(index)
}

// tokenBefore returns the index of the last token that ends at or before
// offset.
func (view *SemanticView) tokenBefore(offset int) (int, bool) {
	tokens := view.snapshot.tokens[:view.snapshot.significantCount]
	index := sort.Search(len(tokens), func(candidate int) bool {
		return tokens[candidate].span.End > offset
	})
	return index - 1, index > 0
}

// countCommas counts the commas a node owns up to and including the token
// at last. Commas inside its children, strings and comments are not its
// own.
func (view *SemanticView) countCommas(node *Node, last int) int {
	count := 0
	for index, owned := range node.OwnTokens() {
		if index > last {
			break
		}
		if owned.Kind == TokenPunctuation && owned.Text == "," {
			count++
		}
	}
	return count
}

// ExpectedAt returns the type expected at a cursor: of the expression the
// cursor is typing, or of the expression that would start there. So it
// answers after "bag:take(", after "option == " and after "return ", and
// inside a partly typed "items.pe" or after "items.". It returns false
// inside a comment or number, inside a string without declared literal
// choices, and wherever Expected would.
func (view *SemanticView) ExpectedAt(offset int) (Expectation, bool) {
	snapshot := view.snapshot
	if offset < 0 || offset > len(snapshot.source) {
		return Expectation{}, false
	}
	if _, inside := snapshot.CommentAt(offset); inside {
		return Expectation{}, false
	}
	touching, touches := snapshot.TokenAt(offset)
	if touches && snapshot.tokens[touching].span.Start == offset {
		touches = false
	}
	if !touches {
		touching, touches = snapshot.TokenEndingAt(offset)
	}
	if touches {
		switch lexical := snapshot.tokens[touching]; lexical.kind {
		case TokenString:
			expectation, choices := view.literalExpectation(touching)
			if len(choices) > 0 {
				return expectation, true
			}
			return Expectation{}, false
		case TokenIdentifier:
			owner := view.tokenOwner(touching)
			switch {
			case owner.kind == NodeNameExpression:
				return view.Expected(owner)
			case owner.kind == NodeName && owner.role == RoleName && owner.parent.kind == NodeMemberExpression:
				return view.Expected(owner.parent)
			}
			return Expectation{}, false
		case TokenPunctuation:
			if lexical.span.End != offset {
				return Expectation{}, false
			}
		default:
			return Expectation{}, false
		}
	}
	if missing := snapshot.NodeAt(offset); missing.Missing() {
		if missing.role == RoleName && missing.parent.kind == NodeMemberExpression {
			return view.Expected(missing.parent)
		}
		if expectation, expected := view.Expected(missing); expected {
			return expectation, true
		}
	}
	previous, ok := view.tokenBefore(offset)
	if !ok {
		return Expectation{}, false
	}
	text := snapshot.source[snapshot.tokens[previous].span.Start:snapshot.tokens[previous].span.End]
	owner := view.tokenOwner(previous)
	if owner.kind == NodeParenthesizedExpression && text == "(" {
		return view.Expected(owner)
	}
	switch owner.kind {
	case NodeArgumentList:
		if text == "(" || text == "," {
			return view.expectedArgument(owner.parent, view.countCommas(owner, previous))
		}
	case NodeReturnStatement:
		if text == "return" || text == "," {
			return view.expectedReturn(owner, view.countCommas(owner, previous))
		}
	case NodeBinaryExpression:
		if owner.token == previous && isEquality(owner) {
			return view.expectedComparison(owner, owner.ChildWithRole(RoleLeft))
		}
	case NodeError:
		// An equality with nothing after it in statement position is
		// recovered as the left operand followed by a stray operator.
		if owner.firstToken != previous || (text != "==" && text != "~=") {
			break
		}
		block := owner.parent
		position := 0
		for position < len(block.children) && block.children[position] != owner {
			position++
		}
		if position == 0 || block.children[position-1].kind != NodeExpressionStatement {
			break
		}
		return view.expectedComparison(owner, block.children[position-1].ChildWithRole(RoleExpression))
	}
	return Expectation{}, false
}

// CallAt returns the innermost call whose parenthesized argument list a
// cursor at the byte offset is inside, with the zero-based index of the
// argument the cursor is at. Only commas of that argument list count, so
// commas in strings, comments and nested expressions do not. The index
// excludes an implicit self: Call.ParameterOffset maps it to a parameter.
// A cursor in a function body nested in an argument is not inside the
// call.
func (view *SemanticView) CallAt(offset int) (call Call, argument int, ok bool) {
	snapshot := view.snapshot
	if offset < 0 || offset > len(snapshot.source) {
		return Call{}, 0, false
	}
	previous, found := view.tokenBefore(offset)
	if !found {
		return Call{}, 0, false
	}
	function := view.scopeAt(offset).function
	for node := view.tokenOwner(previous); node != nil && node.kind != NodeBlock; node = node.parent {
		if node.kind != NodeArgumentList || node.parent == nil || !view.insideArguments(node, offset) {
			continue
		}
		if view.scopeAt(node.span.Start).function != function {
			return Call{}, 0, false
		}
		call, ok = view.CallOf(node.parent)
		if !ok {
			return Call{}, 0, false
		}
		return call, view.countCommas(node, previous), true
	}
	return Call{}, 0, false
}

// insideArguments reports whether a cursor at offset is between the
// parentheses of an argument list. An unterminated list reaches to the
// next token.
func (view *SemanticView) insideArguments(list *Node, offset int) bool {
	snapshot := view.snapshot
	if list.firstToken >= list.endToken {
		return false
	}
	opening := snapshot.tokens[list.firstToken].span
	if snapshot.source[opening.Start:opening.End] != "(" || offset < opening.End {
		return false
	}
	if list.unterminated {
		end := len(snapshot.source)
		if list.endToken < snapshot.significantCount {
			end = snapshot.tokens[list.endToken].span.Start
		}
		return offset <= end
	}
	return offset <= snapshot.tokens[list.endToken-1].span.Start
}
