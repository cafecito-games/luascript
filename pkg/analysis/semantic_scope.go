package analysis

import (
	"fmt"
	"slices"
	"sort"
)

// BindingKind identifies how a local name was declared.
type BindingKind int

const (
	// BindingLocal is a name declared by a local statement.
	BindingLocal BindingKind = iota + 1
	// BindingLocalFunction is the name of a local function statement.
	BindingLocalFunction
	// BindingParameter is a named function parameter.
	BindingParameter
	// BindingImplicitSelf is the self parameter of a function declared with
	// a colon. It has no declaring node.
	BindingImplicitSelf
	// BindingVarargParameter is the name given to a vararg parameter.
	BindingVarargParameter
	// BindingLoopVariable is a control variable of a for loop.
	BindingLoopVariable
)

var bindingKindNames = [...]string{
	BindingLocal:           "local",
	BindingLocalFunction:   "local-function",
	BindingParameter:       "parameter",
	BindingImplicitSelf:    "implicit-self",
	BindingVarargParameter: "vararg-parameter",
	BindingLoopVariable:    "loop-variable",
}

func (kind BindingKind) String() string {
	if kind <= 0 || int(kind) >= len(bindingKindNames) {
		return fmt.Sprintf("BindingKind(%d)", int(kind))
	}
	return bindingKindNames[kind]
}

// Binding is one declared local name: a local, a parameter, a loop variable
// or a local function. A name declared twice is two bindings. Bindings are
// immutable once the view is built.
type Binding struct {
	index           int
	name            string
	kind            BindingKind
	declaration     *Node
	attribute       string
	scope           *Scope
	function        *Function
	visibleFrom     int
	assignments     int
	closureAssigned bool
	captured        bool
	references      []*Node
	// value is the binding's value where it is declared.
	value Value
}

// Index returns the binding's position in declaration order, which is also
// its position in SemanticView.Bindings.
func (binding *Binding) Index() int {
	return binding.index
}

// Name returns the declared name.
func (binding *Binding) Name() string {
	return binding.name
}

// Kind reports how the name was declared.
func (binding *Binding) Kind() BindingKind {
	return binding.kind
}

// Declaration returns the name node that declares the binding. It is nil
// for an implicit self.
func (binding *Binding) Declaration() *Node {
	return binding.declaration
}

// Attribute returns the declared attribute, "const" or "close", or "".
func (binding *Binding) Attribute() string {
	return binding.attribute
}

// Scope returns the scope the binding is declared in.
func (binding *Binding) Scope() *Scope {
	return binding.scope
}

// Function returns the function whose activation holds the binding. A
// reference from any other function reads it as an upvalue.
func (binding *Binding) Function() *Function {
	return binding.function
}

// VisibleFrom returns the first byte offset at which the name is in scope.
// A local is in scope after its whole statement, so its own initializer
// still sees an outer name. It can exceed the source length for a
// declaration nothing follows.
func (binding *Binding) VisibleFrom() int {
	return binding.visibleFrom
}

// Reassigned reports whether anything assigns the binding after its
// declaration.
func (binding *Binding) Reassigned() bool {
	return binding.assignments > 0
}

// Captured reports whether a nested function refers to the binding.
func (binding *Binding) Captured() bool {
	return binding.captured
}

// References returns the name expressions that resolve to the binding, in
// source order, including assignment targets.
func (binding *Binding) References() []*Node {
	return slices.Clone(binding.references)
}

// volatile reports whether the binding can change at a point the flow
// analysis does not see, in which case every read of it is unknown.
func (binding *Binding) volatile() bool {
	return binding.closureAssigned || (binding.assignments > 0 && binding.function.hasGoto)
}

// Scope is one lexical scope: the chunk, a block or a function body, with
// the bindings declared directly in it. Scopes are immutable once the view
// is built.
type Scope struct {
	index    int
	parent   *Scope
	function *Function
	block    *Node
	start    int
	end      int
	bindings []*Binding
	// globals are the names the block declares global, in source order.
	globals  []globalDeclaration
	children []*Scope
}

// globalDeclaration is a name that a global statement or a global function
// statement declares. From visibleFrom to the end of the scope the name is
// the global, whatever local of that name an enclosing scope or an earlier
// statement of the same scope declares, until a later local declares it
// again.
type globalDeclaration struct {
	name        string
	visibleFrom int
}

// Index returns the scope's position in source order.
func (scope *Scope) Index() int {
	return scope.index
}

// Parent returns the enclosing scope, or nil for the chunk.
func (scope *Scope) Parent() *Scope {
	return scope.parent
}

// Function returns the function whose body the scope belongs to.
func (scope *Scope) Function() *Function {
	return scope.function
}

// Block returns the block node the scope covers.
func (scope *Scope) Block() *Node {
	return scope.block
}

// Extent returns the byte offsets a cursor can be at inside the scope. It
// runs from the end of the token that opens the block to the start of the
// token that follows it, so it includes the blank space around the
// statements and reaches the end of the source in an unterminated block.
// Unlike a node span, both ends are inside.
func (scope *Scope) Extent() Span {
	return Span{Start: scope.start, End: scope.end}
}

// Bindings returns the bindings declared directly in the scope, in
// declaration order.
func (scope *Scope) Bindings() []*Binding {
	return slices.Clone(scope.bindings)
}

// Children returns the scopes nested directly in the scope, in source order.
func (scope *Scope) Children() []*Scope {
	return slices.Clone(scope.children)
}

// Function is a function defined in the document, or the chunk itself.
// Functions are immutable once the view is built.
type Function struct {
	index  int
	node   *Node
	parent *Function
	scope  *Scope
	name   string
	// literalTarget is the name or place this function expression is stored
	// under, found while the resolver names it.
	literalTarget *Node
	parameters    []*Binding
	variadic      bool
	varargName    string
	hasGoto       bool
	returns       []*Node
	entries       []*EntryBinding
	results       []Value
	open          bool
}

// Index returns the function's position in source order. The chunk is 0.
func (function *Function) Index() int {
	return function.index
}

// IsChunk reports whether the function is the chunk itself.
func (function *Function) IsChunk() bool {
	return function.parent == nil
}

// Node returns the node that defines the function: a function statement, a
// local or global function statement, a function expression, or the chunk.
func (function *Function) Node() *Node {
	return function.node
}

// Parent returns the function the definition appears in, or nil for the
// chunk.
func (function *Function) Parent() *Function {
	return function.parent
}

// Scope returns the scope of the function body, or nil when the source
// lacks the body.
func (function *Function) Scope() *Scope {
	return function.scope
}

// Name returns a display name taken from the declaration, such as
// "npc.on_notice" or "helper", or "" for a function expression that is not
// directly given a name.
func (function *Function) Name() string {
	return function.name
}

// Parameters returns the parameter bindings in position order. A function
// declared with a colon has its implicit self first. A vararg parameter is
// not listed.
func (function *Function) Parameters() []*Binding {
	return slices.Clone(function.parameters)
}

// Variadic reports whether the function accepts extra arguments.
func (function *Function) Variadic() bool {
	return function.variadic
}

// Returns returns the return statements of the function itself, excluding
// those of nested functions, in source order.
func (function *Function) Returns() []*Node {
	return slices.Clone(function.returns)
}

// Entries returns, in sorted order, the names of the profile entries the
// function is bound to. A directly returned entry is named "return".
func (function *Function) Entries() []string {
	var names []string
	for _, entry := range function.entries {
		names = append(names, entry.Name)
	}
	return names
}

// Results returns what the function returns: the value at each result
// position merged over every return, and whether further results of unknown
// number may follow. An open function with no listed results supports no
// conclusion about its results, which is always the case for the chunk:
// SemanticView.Module describes what the chunk returns.
func (function *Function) Results() (values []Value, open bool) {
	return slices.Clone(function.results), function.open
}

// resolver builds the lexical structure of a view: scopes, bindings,
// functions and the binding each name expression refers to. Its work is
// linear in the syntax tree and its recursion follows blocks and function
// bodies only, which the snapshot's depth limit bounds.
type resolver struct {
	view     *SemanticView
	snapshot *SyntaxSnapshot
	// visible maps each name to the stack of bindings in scope, innermost
	// last. A nil entry is a global declaration, which hides the locals
	// below it.
	visible  map[string][]*Binding
	scope    *Scope
	function *Function
	// loops are the open loops of the current function, outermost first.
	loops []*Node
}

// presentChild returns the child with role, or nil when it is absent or
// stands in for missing syntax.
func presentChild(node *Node, role NodeRole) *Node {
	child := node.ChildWithRole(role)
	if child == nil || child.Missing() {
		return nil
	}
	return child
}

func (resolution *resolver) run() {
	root := resolution.snapshot.root
	chunk := &Function{node: root}
	resolution.view.functions = append(resolution.view.functions, chunk)
	resolution.view.functionByNode[root] = chunk
	resolution.function = chunk
	body := presentChild(root, RoleBody)
	scope := &Scope{function: chunk, block: body, start: 0, end: len(resolution.snapshot.source)}
	resolution.view.scopes = append(resolution.view.scopes, scope)
	chunk.scope = scope
	resolution.scope = scope
	if body != nil {
		resolution.statements(body)
	}
}

// openScope starts the scope of block. Its extent ends where the token
// after ending begins, where ending is the block itself or, for a repeat
// loop, the statement whose condition still belongs to the scope.
func (resolution *resolver) openScope(block, ending *Node) *Scope {
	tokens := resolution.snapshot.tokens
	start := 0
	if block.firstToken > 0 {
		start = tokens[block.firstToken-1].span.End
	}
	end := len(resolution.snapshot.source)
	if ending.endToken < resolution.snapshot.significantCount {
		end = tokens[ending.endToken].span.Start
	}
	scope := &Scope{
		index:    len(resolution.view.scopes),
		parent:   resolution.scope,
		function: resolution.function,
		block:    block,
		start:    start,
		end:      max(start, end),
	}
	resolution.view.scopes = append(resolution.view.scopes, scope)
	resolution.scope.children = append(resolution.scope.children, scope)
	resolution.scope = scope
	return scope
}

func (resolution *resolver) closeScope() {
	scope := resolution.scope
	for index := len(scope.bindings) - 1; index >= 0; index-- {
		name := scope.bindings[index].name
		stack := resolution.visible[name]
		resolution.visible[name] = stack[:len(stack)-1]
	}
	for _, declared := range scope.globals {
		stack := resolution.visible[declared.name]
		resolution.visible[declared.name] = stack[:len(stack)-1]
	}
	resolution.scope = scope.parent
}

// declareGlobal makes name the global from visibleFrom to the end of the
// current scope.
func (resolution *resolver) declareGlobal(name string, visibleFrom int) {
	resolution.view.scriptGlobals[name] = true
	resolution.scope.globals = append(resolution.scope.globals, globalDeclaration{name: name, visibleFrom: visibleFrom})
	resolution.visible[name] = append(resolution.visible[name], nil)
}

func (resolution *resolver) declare(declaration *Node, name string, kind BindingKind, visibleFrom int) *Binding {
	binding := &Binding{
		index:       len(resolution.view.bindings),
		name:        name,
		kind:        kind,
		declaration: declaration,
		scope:       resolution.scope,
		function:    resolution.function,
		visibleFrom: visibleFrom,
		value:       unsetValue,
	}
	if declaration != nil {
		if attribute := presentChild(declaration, RoleAttribute); attribute != nil {
			binding.attribute = attributeName(attribute)
		} else if attribute := presentChild(declaration.parent, RoleAttribute); attribute != nil && kind == BindingLocal {
			binding.attribute = attributeName(attribute)
		}
		resolution.view.bindingByNode[declaration] = binding
	}
	resolution.view.bindings = append(resolution.view.bindings, binding)
	resolution.scope.bindings = append(resolution.scope.bindings, binding)
	resolution.visible[name] = append(resolution.visible[name], binding)
	return binding
}

// identifierText returns the identifier of a name node. The node of a
// declared name also covers its attribute, as in "limit <const>", which is
// not part of the name.
func identifierText(name *Node) string {
	return name.snapshot.source[identifierSpan(name).Start:identifierSpan(name).End]
}

// identifierSpan returns the span of the identifier of a name node, without
// an attribute that follows it.
func identifierSpan(name *Node) Span {
	if name.token == noToken {
		return name.span
	}
	return name.snapshot.tokens[name.token].span
}

func attributeName(attribute *Node) string {
	if identifying, ok := attribute.Token(); ok {
		return identifying.Text
	}
	return ""
}

func (resolution *resolver) lookup(name string) *Binding {
	stack := resolution.visible[name]
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

func (resolution *resolver) reference(node *Node) *Binding {
	binding := resolution.lookup(node.Text())
	resolution.view.references[node] = binding
	if binding != nil {
		binding.references = append(binding.references, node)
		if binding.function != resolution.function {
			binding.captured = true
		}
	}
	return binding
}

// assign records an assignment to a variable named by a name expression.
func (resolution *resolver) assign(target *Node) {
	binding := resolution.reference(target)
	if binding == nil {
		resolution.view.scriptGlobals[target.Text()] = true
		return
	}
	binding.assignments++
	if binding.function != resolution.function {
		binding.closureAssigned = true
		return
	}
	for _, loop := range resolution.loops {
		assigned := resolution.view.loopAssigned[loop]
		if !slices.Contains(assigned, binding) {
			resolution.view.loopAssigned[loop] = append(assigned, binding)
		}
	}
}

// visibleAfter returns the offset from which the names a statement declares
// are in scope. An incomplete statement may still be growing, so its names
// stay out of scope until the next token.
func (resolution *resolver) visibleAfter(statement *Node) int {
	if !statement.incomplete {
		return statement.span.End + 1
	}
	if statement.endToken < resolution.snapshot.significantCount {
		return resolution.snapshot.tokens[statement.endToken].span.Start
	}
	return len(resolution.snapshot.source) + 1
}

func (resolution *resolver) statements(block *Node) {
	for _, statement := range block.children {
		resolution.statement(statement)
	}
}

func (resolution *resolver) block(block *Node) {
	if block == nil {
		return
	}
	resolution.openScope(block, block)
	resolution.statements(block)
	resolution.closeScope()
}

func (resolution *resolver) expressions(parent *Node, role NodeRole) {
	for _, child := range parent.children {
		if child.role == role {
			resolution.expression(child)
		}
	}
}

func (resolution *resolver) loop(statement *Node, body func()) {
	resolution.loops = append(resolution.loops, statement)
	body()
	resolution.loops = resolution.loops[:len(resolution.loops)-1]
}

func (resolution *resolver) loopBody(statement *Node, names bool) {
	body := presentChild(statement, RoleBody)
	if body == nil {
		return
	}
	resolution.loop(statement, func() {
		scope := resolution.openScope(body, body)
		if names {
			for _, child := range statement.children {
				if child.role == RoleName && child.kind == NodeName {
					resolution.declare(child, child.Text(), BindingLoopVariable, scope.start)
				}
			}
		}
		resolution.statements(body)
		resolution.closeScope()
	})
}

func (resolution *resolver) statement(statement *Node) {
	switch statement.kind {
	case NodeLocalStatement:
		resolution.expressions(statement, RoleValue)
		visibleFrom := resolution.visibleAfter(statement)
		for _, child := range statement.children {
			if child.role == RoleName && child.kind == NodeName {
				resolution.declare(child, identifierText(child), BindingLocal, visibleFrom)
			}
		}
	case NodeLocalFunctionStatement:
		name := ""
		if declaration := presentChild(statement, RoleName); declaration != nil {
			name = declaration.Text()
			resolution.declare(declaration, name, BindingLocalFunction, declaration.span.End)
		}
		resolution.functionBody(statement, name, nil, false)
	case NodeFunctionStatement:
		target := presentChild(statement, RoleTarget)
		// A colon makes the statement a method of its target even while
		// the method name is still missing, so the target is read and
		// never assigned.
		method := statement.ChildWithRole(RoleMethod)
		name := ""
		if target != nil {
			name = target.Text()
			if target.kind == NodeNameExpression && method == nil {
				resolution.assign(target)
			} else {
				resolution.expression(target)
			}
		}
		if method != nil {
			name += ":" + method.Text()
		}
		resolution.functionBody(statement, name, nil, method != nil)
	case NodeGlobalFunctionStatement:
		name := ""
		if declaration := presentChild(statement, RoleName); declaration != nil {
			name = declaration.Text()
			// The body already sees the name as the global.
			resolution.declareGlobal(name, declaration.span.End)
		}
		resolution.functionBody(statement, name, nil, false)
	case NodeGlobalStatement:
		// The values still read the names as they were before.
		resolution.expressions(statement, RoleValue)
		visibleFrom := resolution.visibleAfter(statement)
		for _, child := range statement.children {
			if child.role == RoleName && child.kind == NodeName {
				resolution.declareGlobal(identifierText(child), visibleFrom)
			}
		}
	case NodeAssignmentStatement:
		resolution.expressions(statement, RoleValue)
		for _, child := range statement.children {
			if child.role != RoleTarget {
				continue
			}
			if child.kind == NodeNameExpression {
				resolution.assign(child)
			} else {
				resolution.expression(child)
			}
		}
	case NodeExpressionStatement:
		resolution.expressions(statement, RoleExpression)
	case NodeDoStatement:
		resolution.block(presentChild(statement, RoleBody))
	case NodeWhileStatement:
		resolution.expressions(statement, RoleCondition)
		resolution.loopBody(statement, false)
	case NodeRepeatStatement:
		body := presentChild(statement, RoleBody)
		if body == nil {
			resolution.expressions(statement, RoleCondition)
			return
		}
		resolution.loop(statement, func() {
			resolution.openScope(body, statement)
			resolution.statements(body)
			resolution.expressions(statement, RoleCondition)
			resolution.closeScope()
		})
	case NodeIfStatement:
		for _, clause := range statement.children {
			if clause.role != RoleClause {
				continue
			}
			resolution.expressions(clause, RoleCondition)
			resolution.block(presentChild(clause, RoleBody))
		}
	case NodeNumericForStatement:
		resolution.expressions(statement, RoleStart)
		resolution.expressions(statement, RoleLimit)
		resolution.expressions(statement, RoleStep)
		resolution.loopBody(statement, true)
	case NodeGenericForStatement:
		resolution.expressions(statement, RoleValue)
		resolution.loopBody(statement, true)
	case NodeReturnStatement:
		resolution.expressions(statement, RoleValue)
		resolution.function.returns = append(resolution.function.returns, statement)
	case NodeGotoStatement:
		resolution.function.hasGoto = true
	}
}

// expression resolves the names in an expression. It walks with its own
// stack, because operator and suffix chains nest as deep as they are long,
// and recurses only into function bodies.
func (resolution *resolver) expression(root *Node) {
	pending := []*Node{root}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch node.kind {
		case NodeNameExpression:
			resolution.reference(node)
		case NodeFunctionExpression:
			target := literalTarget(node)
			resolution.functionBody(node, literalTargetName(target), target, false)
		default:
			for index := len(node.children) - 1; index >= 0; index-- {
				pending = append(pending, node.children[index])
			}
		}
	}
}

// literalTargetName names a function expression after the place it is
// directly stored in.
func literalTargetName(target *Node) string {
	switch {
	case target == nil:
		return ""
	case target.kind == NodeName:
		return identifierText(target)
	}
	return target.Text()
}

// literalTarget returns the node a function expression is directly stored
// under: the name of a table field, the declared name of a local or the
// assignment target at the same position. It returns nil when there is
// none.
func literalTarget(literal *Node) *Node {
	parent := literal.parent
	if parent == nil || literal.role != RoleValue {
		return nil
	}
	switch parent.kind {
	case NodeTableField:
		return presentChild(parent, RoleName)
	case NodeLocalStatement, NodeAssignmentStatement:
		role := RoleName
		if parent.kind == NodeAssignmentStatement {
			role = RoleTarget
		}
		position := 0
		for _, sibling := range parent.children {
			if sibling == literal {
				break
			}
			if sibling.role == RoleValue {
				position++
			}
		}
		for _, sibling := range parent.children {
			if sibling.role != role {
				continue
			}
			if position == 0 {
				if sibling.Missing() {
					return nil
				}
				return sibling
			}
			position--
		}
	}
	return nil
}

func (resolution *resolver) functionBody(node *Node, name string, target *Node, implicitSelf bool) {
	function := &Function{
		index:         len(resolution.view.functions),
		node:          node,
		parent:        resolution.function,
		name:          name,
		literalTarget: target,
	}
	resolution.view.functions = append(resolution.view.functions, function)
	resolution.view.functionByNode[node] = function
	body := presentChild(node, RoleBody)
	if body == nil {
		return
	}
	outerFunction, outerLoops := resolution.function, resolution.loops
	resolution.function, resolution.loops = function, nil
	scope := resolution.openScope(body, body)
	function.scope = scope
	if implicitSelf {
		function.parameters = append(function.parameters, resolution.declare(nil, "self", BindingImplicitSelf, scope.start))
	}
	if parameters := presentChild(node, RoleParameters); parameters != nil {
		for _, parameter := range parameters.children {
			switch parameter.kind {
			case NodeName:
				function.parameters = append(function.parameters,
					resolution.declare(parameter, parameter.Text(), BindingParameter, scope.start))
			case NodeVarargParameter:
				function.variadic = true
				if named := presentChild(parameter, RoleName); named != nil {
					function.varargName = named.Text()
					resolution.declare(named, function.varargName, BindingVarargParameter, scope.start)
				}
			}
		}
	}
	resolution.statements(body)
	resolution.closeScope()
	resolution.function, resolution.loops = outerFunction, outerLoops
}

// scopeAt returns the innermost scope whose extent holds offset.
func (view *SemanticView) scopeAt(offset int) *Scope {
	current := view.scopes[0]
	for {
		children := current.children
		next := sort.Search(len(children), func(candidate int) bool {
			return children[candidate].end >= offset
		})
		if next == len(children) || children[next].start > offset {
			return current
		}
		current = children[next]
	}
}
