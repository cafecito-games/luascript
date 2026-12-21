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
	switch statement.kind {
	case NodeFunctionStatement, NodeLocalFunctionStatement, NodeGlobalFunctionStatement:
		return false
	}
	pending := []*Node{statement}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch node.kind {
		case NodeBlock, NodeFunctionExpression:
			continue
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
	if !ok || !call.Callee.Known() {
		return flowMaybe
	}
	switch {
	case call.Function != nil:
		if reporter.functionNeverReturns(call.Function) {
			return flowExits
		}
	case call.Member != nil && call.Member.kind == MemberBuiltin && call.Member.path == "error":
		return flowExits
	}
	return flowFalls
}

func (reporter *contractReporter) functionNeverReturns(function *Function) bool {
	if never, known := reporter.neverReturns[function]; known {
		return never
	}
	// A function that is being classified, as in a recursive call, counts
	// as returning until its own body proves otherwise.
	reporter.neverReturns[function] = false
	never := len(function.returns) == 0 && !function.node.incomplete &&
		reporter.blockOutcome(presentChild(function.node, RoleBody)) == flowExits
	reporter.neverReturns[function] = never
	return never
}
