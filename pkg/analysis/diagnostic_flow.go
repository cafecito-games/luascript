package analysis

// flowOutcome says whether control leaves the end of a block.
type flowOutcome int

const (
	// flowFalls means control definitely reaches the end of the block:
	// nothing in it returns, breaks, jumps, raises or calls code the
	// analysis cannot see.
	flowFalls flowOutcome = iota
	// flowMaybe means some path may leave early, so neither conclusion is
	// supported.
	flowMaybe
	// flowExits means no path reaches the end of the block.
	flowExits
)

// blockOutcome classifies a block. Its recursion follows nested blocks,
// which the snapshot's depth limit bounds, and bodies of document functions
// called in statement position, each of which is classified once.
func (reporter *contractReporter) blockOutcome(block *Node) flowOutcome {
	if block == nil || block.kind != NodeBlock {
		return flowMaybe
	}
	outcome := flowFalls
	for _, statement := range block.children {
		switch reporter.statementOutcome(statement) {
		case flowExits:
			return flowExits
		case flowMaybe:
			outcome = flowMaybe
		}
	}
	return outcome
}

func (reporter *contractReporter) statementOutcome(statement *Node) flowOutcome {
	if statement.incomplete {
		return flowMaybe
	}
	outcome := reporter.structuralOutcome(statement)
	if outcome == flowFalls && reporter.evaluatesCallThatMayNotReturn(statement) {
		return flowMaybe
	}
	return outcome
}

// evaluatesCallThatMayNotReturn reports whether an expression the statement
// itself evaluates, such as an initializer, a condition or an argument,
// holds a call that is not known to come back. Nested blocks are classified
// on their own and function bodies run only when called.
func (reporter *contractReporter) evaluatesCallThatMayNotReturn(statement *Node) bool {
	return reporter.holdsCallThatMayNotReturn(statement, false)
}

// holdsCallThatMayNotReturn scans the expressions under root for a call
// that is not known to come back. It never enters the body of a nested
// function, and enters nested blocks only when asked to.
func (reporter *contractReporter) holdsCallThatMayNotReturn(root *Node, enterBlocks bool) bool {
	if root == nil {
		return true
	}
	pending := []*Node{root}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch node.kind {
		case NodeFunctionExpression, NodeFunctionStatement, NodeLocalFunctionStatement, NodeGlobalFunctionStatement:
			continue
		case NodeBlock:
			if node != root && !enterBlocks {
				continue
			}
		case NodeCallExpression, NodeMethodCallExpression:
			if reporter.callOutcome(node) != flowFalls {
				return true
			}
		}
		pending = append(pending, node.children...)
	}
	return false
}

func (reporter *contractReporter) structuralOutcome(statement *Node) flowOutcome {
	switch statement.kind {
	case NodeReturnStatement:
		return flowExits
	case NodeBreakStatement, NodeGotoStatement, NodeError:
		// Where a break or a jump lands is not followed, so whatever
		// encloses it stays undecided.
		return flowMaybe
	case NodeDoStatement:
		return reporter.blockOutcome(presentChild(statement, RoleBody))
	case NodeIfStatement:
		return reporter.conditionalOutcome(statement)
	case NodeWhileStatement, NodeRepeatStatement, NodeNumericForStatement, NodeGenericForStatement:
		// A loop may run its body any number of times, or forever when its
		// condition is constant.
		if isConstantCondition(statement) || reporter.blockOutcome(presentChild(statement, RoleBody)) != flowFalls {
			return flowMaybe
		}
		return flowFalls
	case NodeExpressionStatement:
		return reporter.callOutcome(statement.ChildWithRole(RoleExpression))
	}
	return flowFalls
}

func (reporter *contractReporter) conditionalOutcome(statement *Node) flowOutcome {
	exits, falls, clauses, hasElse := 0, 0, 0, false
	for _, clause := range statement.children {
		if clause.role != RoleClause {
			continue
		}
		clauses++
		hasElse = hasElse || clause.kind == NodeElseClause
		switch reporter.blockOutcome(presentChild(clause, RoleBody)) {
		case flowExits:
			exits++
		case flowFalls:
			falls++
		}
	}
	switch {
	case falls == clauses:
		return flowFalls
	case exits == clauses && hasElse:
		return flowExits
	}
	return flowMaybe
}

// isConstantCondition reports whether a while or repeat loop tests a
// literal, as "while true do" does.
func isConstantCondition(loop *Node) bool {
	condition := loop.ChildWithRole(RoleCondition)
	for condition != nil && condition.kind == NodeParenthesizedExpression {
		condition = condition.ChildWithRole(RoleExpression)
	}
	if condition == nil {
		return false
	}
	switch condition.kind {
	case NodeBooleanExpression, NodeNilExpression, NodeNumberExpression, NodeStringExpression:
		return true
	}
	return false
}

// callOutcome classifies a call in statement position. A call of the
// sandbox's error never comes back, nor does a call of a document function
// that itself never returns. An unknown callee could be either.
func (reporter *contractReporter) callOutcome(expression *Node) flowOutcome {
	if expression == nil {
		return flowMaybe
	}
	call, ok := reporter.view.CallOf(expression)
	if !ok || !call.Callee.Known() || call.Callee.declared.dynamicShape() {
		return flowMaybe
	}
	switch {
	case call.Function != nil:
		return reporter.functionCallOutcome(call.Function)
	case call.Member != nil && call.Member.kind == MemberBuiltin && call.Member.path == "error":
		return flowExits
	}
	return flowFalls
}

// functionCallOutcome classifies a call of a document function: it never
// comes back when the body cannot reach its end and holds no return, it
// comes back when nothing the function evaluates can raise, and otherwise
// it is undecided.
func (reporter *contractReporter) functionCallOutcome(function *Function) flowOutcome {
	if outcome, known := reporter.callOutcomes[function]; known {
		return outcome
	}
	// A function that is being classified, as in a recursive call, counts
	// as coming back until its own body shows otherwise.
	reporter.callOutcomes[function] = flowFalls
	outcome := flowMaybe
	if !function.node.incomplete {
		body := presentChild(function.node, RoleBody)
		switch {
		case len(function.returns) == 0 && reporter.blockOutcome(body) == flowExits:
			outcome = flowExits
		case !reporter.holdsCallThatMayNotReturn(body, true):
			outcome = flowFalls
		}
	}
	reporter.callOutcomes[function] = outcome
	return outcome
}
