package analysis

import (
	"maps"
	"slices"
	"strings"
)

// results is the ordered values an expression list or a call yields. tail
// is the value at every position past values: nil when the list is known to
// end, unknown when more may follow, and unset while nothing is known yet.
type results struct {
	values []Value
	tail   Value
}

var (
	noResults      = results{tail: nilValue}
	unknownResults = results{tail: unknownValue}
	unsetResults   = results{tail: unsetValue}
)

func (list results) at(index int) Value {
	if index < len(list.values) {
		return list.values[index]
	}
	return list.tail
}

// MemberStatus reports how a member access resolved.
type MemberStatus int

const (
	// MemberUnknown means the analysis supports no conclusion: the receiver
	// is unknown or ambiguous, the name is absent, or the receiver accepts
	// members the analysis cannot enumerate.
	MemberUnknown MemberStatus = iota
	// MemberResolved means the name is a declared member of the receiver.
	// The member may still be unavailable under the active conditions.
	MemberResolved
	// MemberNotFound means the receiver is known, its members are all
	// declared, and the name is none of them.
	MemberNotFound
	// MemberExcluded means the name is a sandbox builtin the profile
	// excludes.
	MemberExcluded
)

var memberStatusNames = [...]string{
	MemberUnknown:  "unknown",
	MemberResolved: "resolved",
	MemberNotFound: "not-found",
	MemberExcluded: "excluded",
}

func (status MemberStatus) String() string {
	if status < 0 || int(status) >= len(memberStatusNames) {
		return "MemberStatus(?)"
	}
	return memberStatusNames[status]
}

type memberRecord struct {
	receiver   Value
	name       string
	nameNode   *Node
	status     MemberStatus
	member     *Member
	excludedBy string
}

type callRecord struct {
	method          bool
	callee          Value
	receiver        Value
	member          *Member
	function        *Function
	signature       *Signature
	keyType         *Type
	computedKey     bool
	parameterOffset int
	results         results
}

type tableField struct {
	definitions []*Node
	definers    []*Function
	// effective holds, per definition, the offset where the statement that
	// makes it ends. A read before that in the defining function runs
	// before the field is set.
	effective   []int
	values      []Value
	conditional bool
	// early records that a function reading the field can run before the
	// field is set, so only the defining function's own later reads are
	// known.
	early bool
}

// Table is a table built by one constructor in the document. A constructor
// that runs more than once still is one Table. Tables are immutable once
// the view is built.
type Table struct {
	index    int
	node     *Node
	function *Function
	fields   map[string]*tableField
	// dynamic records a write through a key the analysis cannot name, after
	// which no field of the table is known.
	dynamic bool
	// targeted records that a function statement declares a field on the
	// table, even one whose name is still missing.
	targeted bool
	// bound records that the table is the value of a chunk-level local.
	bound bool
	// escaped records that the table reached code the analysis cannot see.
	escaped bool
	// untrusted records that inference ran out of budget, so no field value
	// is reported.
	untrusted bool
}

// TableField is one statically named field of a document table.
type TableField struct {
	Name string
	// Definitions are the nodes that define the field, in source order: a
	// function statement, an assignment target or a constructor field.
	Definitions []*Node
	// Value is the field's value when exactly one unconditional definition
	// supplies it and nothing else can have changed the table. Otherwise it
	// is unknown.
	Value Value
}

// Node returns the table constructor.
func (table *Table) Node() *Node {
	return table.node
}

// FieldNames returns the statically named fields in sorted order.
func (table *Table) FieldNames() []string {
	return sortedNames(table.fields)
}

// Field returns the named field, or false when no definition names it.
func (table *Table) Field(name string) (TableField, bool) {
	field, ok := table.fields[name]
	if !ok {
		return TableField{}, false
	}
	result := TableField{Name: name, Definitions: sourceOrdered(field.definitions)}
	if table.settled(field) {
		result.Value = field.values[0].published()
	}
	return result, true
}

// sourceOrdered returns a copy of nodes sorted by position. Definitions are
// recorded in the order the analysis reaches them, which a multiple
// assignment reverses.
func sourceOrdered(nodes []*Node) []*Node {
	ordered := slices.Clone(nodes)
	slices.SortStableFunc(ordered, func(left, right *Node) int {
		return left.span.Start - right.span.Start
	})
	return ordered
}

// Open reports whether the table can hold fields or values the analysis
// does not see: it was written through a computed key or reached code
// outside the document's known flow.
func (table *Table) Open() bool {
	return table.dynamic || table.escaped
}

// settled reports whether field has one definition that always runs and
// nothing else can have changed it.
func (table *Table) settled(field *tableField) bool {
	return !table.dynamic && !table.escaped && !table.untrusted && len(field.definitions) == 1 && !field.conditional
}

// definedAt tests when the sole definition of a settled field takes effect.
func (field *tableField) definedAt(function *Function, offset int) bool {
	if field.definers[0] == function {
		return offset >= field.effective[0]
	}
	return !field.early
}

// inference computes values. It walks every function body once per pass in
// source order, reading and raising three kinds of summary that persist
// across passes: the value each parameter receives from its callers, the
// results each function returns and the definitions of each table field.
// Summaries only ever move from unset to a value to unknown, so the passes
// reach a fixed point; SemanticOptions bounds them regardless.
type inference struct {
	view          *SemanticView
	profile       *Profile
	catalog       *Catalog
	members       *memberTable
	moduleEntries []EntryBinding

	steps     int
	maxSteps  int
	exhausted bool
	// interprocedural is false in the fallback pass that follows an
	// exhausted pass budget, where no summary is trusted.
	interprocedural bool
	changed         bool
	// undefinedFieldsUnknown makes a read of a table field nothing defines
	// unknown. It starts false so that a definition later in the source
	// can still supply the value, and is set once the summaries first
	// settle, when no definition can appear any more.
	undefinedFieldsUnknown bool
	readUndefinedField     bool

	parameterCells   map[*Binding]Value
	resultCells      map[*Function]results
	seeds            map[*Binding]Value
	escapedFunctions map[*Function]bool
	// fieldReads holds, per function, the table fields it or anything it
	// calls reads, which is what a call ahead of a field's definition
	// would see unset.
	fieldReads map[*Function]map[*tableField]struct{}
	tables     map[*Node]*Table
	// tableOrder lists the tables in the order their constructors were
	// first evaluated, which is fixed for a given source.
	tableOrder []*Table

	values   map[*Node]Value
	expanded map[*Node]results
	accesses map[*Node]memberRecord
	calls    map[*Node]*callRecord
	declared map[*Binding]Value

	function         *Function
	environment      map[*Binding]Value
	conditionalDepth int
	// order is the scratch stack expression evaluation orders nodes on.
	order []*Node
}

func (state *inference) step(count int) {
	state.steps += count
	if state.steps > state.maxSteps {
		state.exhausted = true
	}
}

func (state *inference) beginPass() {
	state.changed = false
	state.readUndefinedField = false
	state.values = make(map[*Node]Value, len(state.values))
	state.expanded = make(map[*Node]results, len(state.expanded))
	state.accesses = make(map[*Node]memberRecord, len(state.accesses))
	state.calls = make(map[*Node]*callRecord, len(state.calls))
	state.declared = make(map[*Binding]Value, len(state.declared))
}

func (state *inference) pass() {
	state.beginPass()
	state.analyzeFunction(state.view.functions[0])
}

// escape records that a document function or table reached a place the
// analysis cannot follow. Callers of an escaped function and writers of an
// escaped table are unknown, so its parameters and fields are too. It uses
// a worklist because tables can hold each other to any depth.
func (state *inference) escape(value Value) {
	if value.kind != ValueFunction && value.kind != ValueTable {
		return
	}
	pending := []Value{value}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch current.kind {
		case ValueFunction:
			if state.escapedFunctions[current.function] {
				continue
			}
			state.escapedFunctions[current.function] = true
			state.changed = true
			// Code out of sight can call the function at any time.
			for _, field := range state.sortedReads(current.function) {
				pending = state.markEarly(field, pending)
			}
			pending = append(pending, state.resultCells[current.function].values...)
		case ValueTable:
			if current.table.escaped {
				continue
			}
			current.table.escaped = true
			state.changed = true
			for _, name := range sortedNames(current.table.fields) {
				pending = append(pending, current.table.fields[name].values...)
			}
		}
	}
}

// sortedReads returns the fields a function reads in a fixed order.
func (state *inference) sortedReads(function *Function) []*tableField {
	fields := slices.Collect(maps.Keys(state.fieldReads[function]))
	slices.SortFunc(fields, func(left, right *tableField) int {
		return left.definitions[0].span.Start - right.definitions[0].span.Start
	})
	return fields
}

// markEarly records that a reader of field can run before its definition.
// Readers then see unknown, so what the field holds joins pending to
// escape.
func (state *inference) markEarly(field *tableField, pending []Value) []Value {
	if field.early {
		return pending
	}
	field.early = true
	state.changed = true
	return append(pending, field.values...)
}

// recordRead notes that function reads field, directly or through a call.
func (state *inference) recordRead(function *Function, field *tableField) {
	reads := state.fieldReads[function]
	if reads == nil {
		reads = make(map[*tableField]struct{})
		state.fieldReads[function] = reads
	}
	if _, known := reads[field]; known {
		return
	}
	reads[field] = struct{}{}
	state.changed = true
	if state.escapedFunctions[function] {
		for _, value := range state.markEarly(field, nil) {
			state.escape(value)
		}
	}
}

// recordCall notes that the current function calls callee at call. The
// caller reads whatever the callee reads, and a field the caller itself
// defines only after the call is read early.
func (state *inference) recordCall(callee *Function, call *Node) {
	reads := state.fieldReads[callee]
	state.step(len(reads))
	for _, field := range state.sortedReads(callee) {
		state.recordRead(state.function, field)
		if field.definers[0] == state.function && call.span.Start < field.effective[0] {
			for _, value := range state.markEarly(field, nil) {
				state.escape(value)
			}
		}
	}
}

// join merges two values that reach one place. When the merge loses a
// function or table the analysis can no longer see who uses it, so it
// escapes.
func (state *inference) join(left, right Value) Value {
	joined := joinValues(left, right)
	if joined.kind == ValueUnknown {
		state.escape(left)
		state.escape(right)
	}
	return joined
}

func (state *inference) joinParameter(parameter *Binding, value Value) {
	current, ok := state.parameterCells[parameter]
	if !ok {
		current = unsetValue
	}
	joined := state.join(current, value)
	if !ok || !sameValue(current, joined) {
		state.parameterCells[parameter] = joined
		if !sameValue(current, joined) {
			state.changed = true
		}
	}
}

func (state *inference) joinResults(function *Function, list results) {
	current, ok := state.resultCells[function]
	if !ok {
		current = unsetResults
	}
	count := max(len(current.values), len(list.values))
	joined := results{values: make([]Value, count)}
	different := false
	for index := range count {
		joined.values[index] = state.join(current.at(index), list.at(index))
		if !sameValue(current.at(index), joined.values[index]) {
			different = true
		}
	}
	joined.tail = state.join(current.tail, list.tail)
	if !sameValue(current.tail, joined.tail) || len(current.values) != count {
		different = true
	}
	if state.escapedFunctions[function] {
		for _, value := range joined.values {
			state.escape(value)
		}
	}
	if !ok || different {
		state.resultCells[function] = joined
		if different {
			state.changed = true
		}
	}
}

func (state *inference) parameterValue(parameter *Binding) Value {
	if parameter.kind == BindingVarargParameter || !state.interprocedural {
		return unknownValue
	}
	cell, ok := state.parameterCells[parameter]
	if !ok {
		cell = unsetValue
	}
	// A profile entry declares what the host passes, so its types hold even
	// for a function that also reaches code the analysis cannot see.
	if seed, seeded := state.seeds[parameter]; seeded {
		return joinValues(seed, cell)
	}
	if state.escapedFunctions[parameter.function] {
		return unknownValue
	}
	return cell
}

func (state *inference) functionResults(function *Function) results {
	if !state.interprocedural {
		return unknownResults
	}
	cell, ok := state.resultCells[function]
	if !ok {
		return unsetResults
	}
	return cell
}

func (state *inference) analyzeFunction(function *Function) {
	body := presentChild(function.node, RoleBody)
	if body == nil || function.scope == nil {
		state.joinResults(function, unknownResults)
		return
	}
	outerFunction, outerEnvironment, outerDepth := state.function, state.environment, state.conditionalDepth
	state.function, state.environment, state.conditionalDepth = function, make(map[*Binding]Value), 0
	for _, binding := range function.scope.bindings {
		switch binding.kind {
		case BindingParameter, BindingImplicitSelf, BindingVarargParameter:
			state.declare(binding, state.parameterValue(binding))
		}
	}
	exits := state.block(body)
	switch {
	case function.IsChunk():
		// resolveChunk reads the return statements themselves.
	case function.node.incomplete || function.hasGoto:
		state.joinResults(function, unknownResults)
	case !exits:
		state.joinResults(function, noResults)
	}
	state.function, state.environment, state.conditionalDepth = outerFunction, outerEnvironment, outerDepth
}

func (state *inference) declare(binding *Binding, value Value) {
	state.declared[binding] = value
	state.store(binding, value)
}

// store sets the value of a binding of the current function. A binding
// that is ever reassigned can be read where the flow analysis has lost
// track of it, so a function or table stored in one escapes.
func (state *inference) store(binding *Binding, value Value) {
	if binding.assignments > 0 {
		state.escape(value)
	}
	if binding.function == state.function {
		state.environment[binding] = value
	}
}

func (state *inference) read(binding *Binding) Value {
	if binding.function != state.function {
		// An upvalue is known only when nothing ever reassigns it, because
		// the closure can run at any later time.
		if binding.assignments > 0 {
			return unknownValue
		}
		if value, ok := state.declared[binding]; ok {
			return value
		}
		return unsetValue
	}
	if binding.volatile() {
		return unknownValue
	}
	if value, ok := state.environment[binding]; ok {
		return value
	}
	return unsetValue
}

// block analyzes the statements of a block and reports whether control
// never reaches the end of it.
func (state *inference) block(block *Node) bool {
	exits := false
	for _, statement := range block.children {
		if state.exhausted {
			return false
		}
		state.step(1)
		if state.statement(statement) {
			exits = true
		}
	}
	return exits
}

func (state *inference) branch(body *Node) (environment map[*Binding]Value, exits bool) {
	outer := state.environment
	state.step(len(outer))
	state.environment = maps.Clone(outer)
	state.conditionalDepth++
	if body != nil {
		exits = state.block(body)
	}
	state.conditionalDepth--
	environment = state.environment
	state.environment = outer
	return environment, exits
}

func (state *inference) evaluateRole(parent *Node, role NodeRole) {
	for _, child := range parent.children {
		if child.role == role {
			state.evaluate(child)
		}
	}
}

func (state *inference) statement(statement *Node) bool {
	switch statement.kind {
	case NodeLocalStatement:
		list := state.evaluateList(statement, RoleValue)
		position := 0
		for _, child := range statement.children {
			if child.role != RoleName {
				continue
			}
			if binding := state.view.bindingByNode[child]; binding != nil {
				value := list.at(position)
				state.markBound(binding, value)
				state.declare(binding, value)
			}
			position++
		}
	case NodeLocalFunctionStatement:
		function := state.view.functionByNode[statement]
		if declaration := presentChild(statement, RoleName); declaration != nil {
			state.declare(state.view.bindingByNode[declaration], Value{kind: ValueFunction, function: function})
		}
		state.analyzeFunction(function)
	case NodeFunctionStatement:
		state.functionStatement(statement)
	case NodeGlobalFunctionStatement:
		function := state.view.functionByNode[statement]
		state.analyzeFunction(function)
		state.escape(Value{kind: ValueFunction, function: function})
	case NodeGlobalStatement:
		list := state.evaluateList(statement, RoleValue)
		for _, value := range list.values {
			state.escape(value)
		}
	case NodeAssignmentStatement:
		state.assignment(statement)
	case NodeExpressionStatement:
		state.evaluateRole(statement, RoleExpression)
	case NodeDoStatement:
		if body := presentChild(statement, RoleBody); body != nil {
			return state.block(body)
		}
	case NodeWhileStatement:
		state.havoc(statement)
		state.evaluateRole(statement, RoleCondition)
		state.branch(presentChild(statement, RoleBody))
	case NodeRepeatStatement:
		state.havoc(statement)
		outer := state.environment
		state.step(len(outer))
		state.environment = maps.Clone(outer)
		state.conditionalDepth++
		if body := presentChild(statement, RoleBody); body != nil {
			state.block(body)
		}
		state.evaluateRole(statement, RoleCondition)
		state.conditionalDepth--
		state.environment = outer
	case NodeIfStatement:
		return state.conditional(statement)
	case NodeNumericForStatement:
		state.numericFor(statement)
	case NodeGenericForStatement:
		list := state.evaluateList(statement, RoleValue)
		// The loop calls the iterator with arguments the analysis does not
		// model.
		for _, value := range list.values {
			state.escape(value)
		}
		state.loopBody(statement, unknownValue)
	case NodeReturnStatement:
		state.returnStatement(statement)
		return true
	case NodeBreakStatement, NodeGotoStatement:
		return true
	}
	return false
}

// markBound notes a table stored directly in a chunk-level local, which is
// what makes it a candidate module while the chunk has no return yet.
func (state *inference) markBound(binding *Binding, value Value) {
	if value.kind == ValueTable && binding.function.IsChunk() {
		value.table.bound = true
	}
}

// havoc forgets every binding a loop assigns, because the loop body may
// have run any number of times wherever the loop is entered or left.
func (state *inference) havoc(loop *Node) {
	for _, binding := range state.view.loopAssigned[loop] {
		state.environment[binding] = unknownValue
	}
}

func (state *inference) loopBody(statement *Node, variable Value) {
	state.havoc(statement)
	outer := state.environment
	state.step(len(outer))
	state.environment = maps.Clone(outer)
	state.conditionalDepth++
	for _, child := range statement.children {
		if child.role == RoleName {
			if binding := state.view.bindingByNode[child]; binding != nil {
				state.declare(binding, variable)
			}
		}
	}
	if body := presentChild(statement, RoleBody); body != nil {
		state.block(body)
	}
	state.conditionalDepth--
	state.environment = outer
}

func (state *inference) numericFor(statement *Node) {
	variable := primitiveValue(TypeInteger)
	for _, role := range []NodeRole{RoleStart, RoleLimit, RoleStep} {
		child := statement.ChildWithRole(role)
		if child == nil {
			continue
		}
		value := state.evaluate(child)
		if role == RoleLimit {
			continue
		}
		switch name := primitiveName(value); {
		case variable.kind == ValueUnknown || name == TypeInteger:
		case name == TypeNumber:
			if variable.kind == ValueTyped {
				variable = primitiveValue(TypeNumber)
			}
		case value.kind == valueUnset:
			variable = unsetValue
		default:
			variable = unknownValue
		}
	}
	state.loopBody(statement, variable)
}

func (state *inference) conditional(statement *Node) bool {
	before := state.environment
	var outcomes []map[*Binding]Value
	hasElse := false
	for _, clause := range statement.children {
		if clause.role != RoleClause {
			continue
		}
		if clause.kind == NodeElseClause {
			hasElse = true
		}
		state.evaluateRole(clause, RoleCondition)
		environment, exits := state.branch(presentChild(clause, RoleBody))
		if !exits {
			outcomes = append(outcomes, environment)
		}
	}
	if !hasElse {
		outcomes = append(outcomes, before)
	}
	if len(outcomes) == 0 {
		return true
	}
	state.step(len(before) * len(outcomes))
	for binding := range before {
		merged := unsetValue
		for index, outcome := range outcomes {
			value, ok := outcome[binding]
			if !ok {
				value = unsetValue
			}
			if index == 0 {
				merged = value
				continue
			}
			merged = joinValues(merged, value)
		}
		before[binding] = merged
	}
	return false
}

func (state *inference) returnStatement(statement *Node) {
	list := state.evaluateList(statement, RoleValue)
	if !state.function.IsChunk() {
		state.joinResults(state.function, list)
		return
	}
	// The host calls the first result through the entry contract.
	// resolveChunk escapes candidates if the target proves ambiguous.
	for index, value := range list.values {
		if chunk := state.profile.Chunk; index == 0 && chunk != nil {
			if chunk.Returns == ChunkReturnsModule && value.kind == ValueTable ||
				chunk.Returns == ChunkReturnsFunction && value.kind == ValueFunction {
				continue
			}
		}
		state.escape(value)
	}
}

func (state *inference) assignment(statement *Node) {
	list := state.evaluateList(statement, RoleValue)
	// Lua evaluates every target before it stores anything, then stores
	// from the last target to the first, so a name assigned twice keeps
	// the value of its first position.
	var targets []*Node
	for _, target := range statement.children {
		if target.role != RoleTarget {
			continue
		}
		if target.kind != NodeNameExpression {
			state.evaluate(target)
		}
		targets = append(targets, target)
	}
	for position, target := range slices.Backward(targets) {
		value := list.at(position)
		switch target.kind {
		case NodeNameExpression:
			state.values[target] = value
			if binding := state.view.references[target]; binding != nil {
				state.markBound(binding, value)
				state.store(binding, value)
			} else {
				state.escape(value)
			}
		case NodeMemberExpression, NodeIndexExpression:
			state.defineThrough(target, value)
		default:
			state.escape(value)
		}
	}
}

// defineThrough records value as a field of the table a member or index
// target names, or lets it escape when the target is anything else.
func (state *inference) defineThrough(target *Node, value Value) {
	object := target.ChildWithRole(RoleObject)
	if object == nil {
		state.escape(value)
		return
	}
	receiver := state.values[object]
	if receiver.kind != ValueTable {
		if receiver.kind != valueUnset {
			state.escape(value)
		}
		return
	}
	if name, ok := staticMemberName(target); ok {
		state.defineField(receiver.table, name, target, target.parent.span.End, value)
		return
	}
	state.openTable(receiver.table)
	state.escape(value)
}

// staticMemberName returns the member name a member expression or an index
// expression with a plain string literal key names.
func staticMemberName(access *Node) (string, bool) {
	switch access.kind {
	case NodeMemberExpression:
		if name := presentChild(access, RoleName); name != nil {
			return name.Text(), true
		}
	case NodeIndexExpression:
		if key := presentChild(access, RoleKey); key != nil {
			return stringKeyName(key)
		}
	}
	return "", false
}

func (state *inference) openTable(table *Table) {
	if table.dynamic {
		return
	}
	table.dynamic = true
	state.changed = true
	for _, name := range sortedNames(table.fields) {
		for _, value := range table.fields[name].values {
			state.escape(value)
		}
	}
}

func (state *inference) defineField(table *Table, name string, definition *Node, effective int, value Value) {
	field := table.fields[name]
	if field == nil {
		field = &tableField{}
		table.fields[name] = field
		state.changed = true
	}
	index := slices.Index(field.definitions, definition)
	if index < 0 {
		index = len(field.definitions)
		field.definitions = append(field.definitions, definition)
		field.definers = append(field.definers, state.function)
		field.effective = append(field.effective, effective)
		field.values = append(field.values, unsetValue)
		state.changed = true
	}
	joined := joinValues(field.values[index], value)
	if !sameValue(field.values[index], joined) {
		field.values[index] = joined
		state.changed = true
	}
	if (state.conditionalDepth > 0 || state.function != table.function) && !field.conditional {
		field.conditional = true
		state.changed = true
	}
	// A field no read can pin to one definition is read as unknown, so
	// whatever it holds is used out of the analysis's sight.
	if !table.settled(field) {
		for _, stored := range field.values {
			state.escape(stored)
		}
		state.escape(value)
	}
}

func (state *inference) readField(table *Table, name string, reader *Node) Value {
	if !state.interprocedural || table.dynamic || table.escaped {
		return unknownValue
	}
	field := table.fields[name]
	if field == nil {
		state.readUndefinedField = true
		if state.undefinedFieldsUnknown {
			return unknownValue
		}
		return unsetValue
	}
	if !table.settled(field) {
		return unknownValue
	}
	state.recordRead(state.function, field)
	// In the function that defines the field, a read ahead of the
	// definition runs before it. Any other function is known to read the
	// definition only while no call can reach it sooner.
	if !field.definedAt(state.function, reader.span.Start) {
		return unknownValue
	}
	return field.values[0]
}

func (state *inference) functionStatement(statement *Node) {
	function := state.view.functionByNode[statement]
	value := Value{kind: ValueFunction, function: function}
	state.analyzeFunction(function)
	target := presentChild(statement, RoleTarget)
	if target == nil {
		state.escape(value)
		return
	}
	method := statement.ChildWithRole(RoleMethod)
	if method == nil && target.kind == NodeNameExpression {
		state.values[target] = value
		if binding := state.view.references[target]; binding != nil {
			state.store(binding, value)
		} else {
			state.escape(value)
		}
		return
	}
	state.evaluate(target)
	owner, name, named := target, "", false
	if method != nil {
		// A method whose name is still missing targets the table without
		// defining a field.
		if !method.Missing() {
			name, named = method.Text(), true
		}
	} else {
		owner = target.ChildWithRole(RoleObject)
		name, named = staticMemberName(target)
	}
	if owner == nil {
		state.escape(value)
		return
	}
	receiver := state.values[owner]
	if receiver.kind != ValueTable {
		if receiver.kind != valueUnset {
			state.escape(value)
		}
		return
	}
	if !receiver.table.targeted {
		receiver.table.targeted = true
		state.changed = true
	}
	if named {
		state.defineField(receiver.table, name, statement, statement.span.End, value)
	}
}

// evaluateList evaluates the children of parent with role as an expression
// list: every expression gives one value, except that a final call or
// vararg gives all of its values.
func (state *inference) evaluateList(parent *Node, role NodeRole) results {
	state.evaluateRole(parent, role)
	return state.evaluatedList(parent, role)
}

// evaluate computes the value of an expression and of everything below it.
// It orders the nodes on a stack instead of recursing, so a chain of any
// length costs no call depth. Only function expressions recurse, into their
// bodies, which the snapshot's depth limit bounds.
func (state *inference) evaluate(root *Node) Value {
	if state.exhausted {
		return unknownValue
	}
	start := len(state.order)
	state.order = append(state.order, root)
	for cursor := start; cursor < len(state.order); cursor++ {
		node := state.order[cursor]
		if node.kind != NodeFunctionExpression {
			state.order = append(state.order, node.children...)
		}
	}
	end := len(state.order)
	state.step(end - start)
	for cursor := end - 1; cursor >= start && !state.exhausted; cursor-- {
		node := state.order[cursor]
		if node.kind.IsExpression() || node.kind == NodeMissing {
			state.values[node] = state.evaluateNode(node)
		}
	}
	state.order = state.order[:start]
	if state.exhausted {
		return unknownValue
	}
	return state.values[root]
}

func (state *inference) evaluateNode(node *Node) Value {
	switch node.kind {
	case NodeNilExpression:
		return nilValue
	case NodeBooleanExpression:
		return primitiveValue(TypeBoolean)
	case NodeNumberExpression:
		return numberLiteralValue(node)
	case NodeStringExpression:
		value := primitiveValue(TypeString)
		value.literal = node.snapshot.tokens[node.token].decoded
		return value
	case NodeVarargExpression:
		state.expanded[node] = unknownResults
		return unknownValue
	case NodeFunctionExpression:
		function := state.view.functionByNode[node]
		state.analyzeFunction(function)
		return Value{kind: ValueFunction, function: function}
	case NodeTableExpression:
		return state.tableConstructor(node)
	case NodeUnaryExpression:
		return unaryValue(operatorText(node), state.childValue(node, RoleOperand))
	case NodeBinaryExpression:
		return state.binaryValue(node)
	case NodeParenthesizedExpression:
		return state.childValue(node, RoleExpression)
	case NodeNameExpression:
		if binding := state.view.references[node]; binding != nil {
			return state.read(binding)
		}
		return state.view.globalValue(node.Text())
	case NodeMemberExpression, NodeIndexExpression:
		return state.memberAccess(node)
	case NodeCallExpression, NodeMethodCallExpression:
		return state.call(node)
	}
	return unknownValue
}

func operatorText(node *Node) string {
	if node.token == noToken {
		return ""
	}
	span := node.snapshot.tokens[node.token].span
	return node.snapshot.source[span.Start:span.End]
}

func (state *inference) childValue(node *Node, role NodeRole) Value {
	child := node.ChildWithRole(role)
	if child == nil {
		return unknownValue
	}
	return state.values[child]
}

func numberLiteralValue(node *Node) Value {
	if node.incomplete {
		return unknownValue
	}
	text := node.Text()
	fractional := ".eE"
	if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
		fractional = ".pP"
	}
	if strings.ContainsAny(text, fractional) {
		return primitiveValue(TypeNumber)
	}
	return primitiveValue(TypeInteger)
}

// primitiveName returns the primitive type name of a value typed as one,
// or "".
func primitiveName(value Value) string {
	if value.kind != ValueTyped {
		return ""
	}
	if isStringType(value.declared) {
		return TypeString
	}
	if !IsPrimitiveType(value.declared.Name) {
		return ""
	}
	return value.declared.Name
}

func isNumeric(name string) bool {
	return name == TypeInteger || name == TypeNumber
}

func unaryValue(operator string, operand Value) Value {
	if operator == "not" {
		return primitiveValue(TypeBoolean)
	}
	if operand.kind == valueUnset {
		return unsetValue
	}
	name := primitiveName(operand)
	switch operator {
	case "-":
		if isNumeric(name) {
			return primitiveValue(name)
		}
	case "~":
		if name == TypeInteger {
			return primitiveValue(TypeInteger)
		}
	case "#":
		if name == TypeString || operand.kind == ValueTable ||
			(operand.kind == ValueTyped && operand.declared.Kind() == TypeKindList) {
			return primitiveValue(TypeInteger)
		}
	}
	return unknownValue
}

func (state *inference) binaryValue(node *Node) Value {
	left, right := state.childValue(node, RoleLeft), state.childValue(node, RoleRight)
	operator := operatorText(node)
	switch operator {
	case "==", "~=", "<", "<=", ">", ">=":
		return primitiveValue(TypeBoolean)
	case "and", "or":
		return state.join(left, right)
	}
	if left.kind == valueUnset || right.kind == valueUnset {
		return unsetValue
	}
	leftName, rightName := primitiveName(left), primitiveName(right)
	bothIntegers := leftName == TypeInteger && rightName == TypeInteger
	bothNumeric := isNumeric(leftName) && isNumeric(rightName)
	switch operator {
	case "+", "-", "*", "//", "%":
		if bothIntegers {
			return primitiveValue(TypeInteger)
		}
		if bothNumeric {
			return primitiveValue(TypeNumber)
		}
	case "/", "^":
		if bothNumeric {
			return primitiveValue(TypeNumber)
		}
	case "&", "|", "~", "<<", ">>":
		if bothIntegers {
			return primitiveValue(TypeInteger)
		}
	case "..":
		if (isNumeric(leftName) || leftName == TypeString) && (isNumeric(rightName) || rightName == TypeString) {
			return primitiveValue(TypeString)
		}
	}
	return unknownValue
}

func (state *inference) tableConstructor(node *Node) Value {
	table := state.tables[node]
	if table == nil {
		table = &Table{index: len(state.tableOrder), node: node, function: state.function, fields: make(map[string]*tableField)}
		state.tables[node] = table
		state.tableOrder = append(state.tableOrder, table)
	}
	for _, field := range node.children {
		if field.kind != NodeTableField {
			continue
		}
		value := state.childValue(field, RoleValue)
		if name := presentChild(field, RoleName); name != nil {
			state.constructorField(table, name.Text(), field, value)
			continue
		}
		if key := field.ChildWithRole(RoleKey); key != nil {
			if name, ok := stringKeyName(key); ok {
				state.constructorField(table, name, field, value)
				continue
			}
			state.openTable(table)
		}
		// A positional or computed entry is read back only through keys
		// the analysis does not follow.
		state.escape(value)
		if child := field.ChildWithRole(RoleValue); child != nil {
			for _, expandedValue := range state.expanded[child].values {
				state.escape(expandedValue)
			}
		}
	}
	return Value{kind: ValueTable, table: table}
}

// stringKeyName returns the field a plain string literal key names.
func stringKeyName(key *Node) (string, bool) {
	if key.kind != NodeStringExpression || key.incomplete {
		return "", false
	}
	return decodeStringKey(key.Text())
}

// constructorField defines a named constructor field. The constructor runs
// the definition whenever it builds the table, so nesting in a branch or a
// function does not make it conditional.
func (state *inference) constructorField(table *Table, name string, field *Node, value Value) {
	depth, function := state.conditionalDepth, state.function
	state.conditionalDepth, state.function = 0, table.function
	state.defineField(table, name, field, table.node.span.End, value)
	state.conditionalDepth, state.function = depth, function
}

func (state *inference) memberAccess(node *Node) Value {
	receiver := state.childValue(node, RoleObject)
	name, ok := staticMemberName(node)
	if !ok {
		if node.kind == NodeMemberExpression {
			state.accesses[node] = memberRecord{receiver: receiver}
		} else {
			if receiver.kind == valueUnset {
				return unsetValue
			}
			if receiver.kind == ValueTyped {
				return state.listIndex(receiver.declared, state.childValue(node, RoleKey))
			}
			// A computed key can read any field, so whatever the table
			// holds is used where the analysis cannot follow.
			state.escape(receiver)
		}
		return unknownValue
	}
	nameNode := node.ChildWithRole(RoleName)
	if nameNode == nil {
		nameNode = node.ChildWithRole(RoleKey)
	}
	value, record := state.lookupMember(receiver, name, node)
	record.nameNode = nameNode
	state.accesses[node] = record
	return value
}

func (state *inference) listIndex(list Type, index Value) Value {
	for list.Optional != nil {
		list = *list.Optional
	}
	if list.Kind() != TypeKindList {
		return unknownValue
	}
	if index.kind == valueUnset {
		return unsetValue
	}
	if primitiveName(index) != TypeInteger {
		return unknownValue
	}
	// Even a positive integer may be out of bounds. Keep the element
	// type for member queries without assuming any index is populated.
	element := *list.List
	for element.Optional != nil {
		element = *element.Optional
	}
	if element.Name == TypeNil {
		return nilValue
	}
	return state.typedRoot(OptionalType(element))
}

func (state *inference) typedRoot(declared Type) Value {
	value := Value{kind: ValueTyped, declared: declared}
	if name := objectTypeName(declared); name != "" && state.view.usefulPaths[name] {
		value.paths = []string{name}
	}
	return value
}

func (state *inference) typedField(declared Type, member *Member, receiver Value, name string) Value {
	value := Value{kind: ValueTyped, declared: declared, member: member}
	for _, path := range receiver.paths {
		if extended := path + "." + name; state.view.usefulPaths[extended] {
			value.paths = append(value.paths, extended)
		}
	}
	if root := objectTypeName(declared); root != "" && state.view.usefulPaths[root] {
		value.paths = append(value.paths, root)
	}
	return value
}

// lookupMember resolves name on receiver. reader is the node doing the
// read, which matters for fields of document tables.
func (state *inference) lookupMember(receiver Value, name string, reader *Node) (Value, memberRecord) {
	record := memberRecord{receiver: receiver, name: name}
	resolved := func(value Value, member *Member) (Value, memberRecord) {
		record.status, record.member = MemberResolved, member
		return value, record
	}
	switch receiver.kind {
	case valueUnset:
		return unsetValue, record
	case ValueTable:
		value := state.readField(receiver.table, name, reader)
		if value.kind == ValueUnknown || value.kind == valueUnset {
			return value, record
		}
		return resolved(value, state.members.tableField(receiver.table, name))
	case ValueBuiltin:
		return state.builtinMember(receiver, name, record)
	case ValueTyped:
	default:
		return unknownValue, record
	}
	declared := receiver.declared
	if declared.Optional != nil {
		declared = *declared.Optional
	}
	if isStringType(declared) {
		return state.libraryMember("string", name, record)
	}
	switch declared.Kind() {
	case TypeKindSet:
		value := Value{kind: ValueTyped, declared: Type{Symbol: declared.Set}}
		for _, symbol := range state.members.setMembers(declared.Set) {
			if symbol.Name == name {
				member := state.members.symbol(declared.Set, symbol)
				value.symbol, value.member = name, member
				return resolved(value, member)
			}
		}
		record.status = MemberNotFound
		return value, record
	case TypeKindNamed:
	default:
		return unknownValue, record
	}
	if IsPrimitiveType(declared.Name) {
		record.status = MemberNotFound
		return unknownValue, record
	}
	if member, ok := state.members.field(declared.Name, name); ok {
		return resolved(state.typedField(member.declared, member, receiver, name), member)
	}
	if member, ok := state.members.method(declared.Name, name); ok {
		return resolved(Value{kind: ValueMethod, member: member}, member)
	}
	for _, path := range receiver.paths {
		if member, ok := state.members.contextField(path, name); ok {
			value := state.typedRoot(member.declared)
			value.member = member
			return resolved(value, member)
		}
	}
	record.status = MemberNotFound
	return unknownValue, record
}

func (state *inference) builtinMember(receiver Value, name string, record memberRecord) (Value, memberRecord) {
	switch state.catalog.entries[receiver.member.path].Kind {
	case CatalogLibrary:
		return state.libraryMember(receiver.member.path, name, record)
	case CatalogEnvironment:
		kind, member, excludedBy := state.view.resolveGlobal(name)
		switch kind {
		case ReferenceHostGlobal, ReferenceBuiltin:
			record.status, record.member = MemberResolved, member
			return state.view.globalValue(name), record
		case ReferenceExcluded:
			record.status, record.excludedBy = MemberExcluded, excludedBy
		}
	}
	return unknownValue, record
}

func (state *inference) libraryMember(library, name string, record memberRecord) (Value, memberRecord) {
	path := library + "." + name
	if member, ok := state.members.builtin(path); ok {
		record.status, record.member = MemberResolved, member
		return Value{kind: ValueBuiltin, member: member}, record
	}
	if excludedBy, excluded := state.catalog.ExcludedBy(path); excluded {
		record.status, record.excludedBy = MemberExcluded, excludedBy
		return unknownValue, record
	}
	record.status = MemberNotFound
	return unknownValue, record
}

func (state *inference) call(node *Node) Value {
	record := &callRecord{method: node.kind == NodeMethodCallExpression}
	if record.method {
		record.receiver = state.childValue(node, RoleObject)
		if nameNode := presentChild(node, RoleName); nameNode != nil {
			callee, access := state.lookupMember(record.receiver, nameNode.Text(), node)
			access.nameNode = nameNode
			state.accesses[node] = access
			record.callee = callee
		} else {
			// With the method name still missing there is no callee to
			// draw a conclusion from, not even that the arguments escape.
			state.accesses[node] = memberRecord{receiver: record.receiver}
			record.results = unknownResults
			state.calls[node] = record
			state.expanded[node] = record.results
			return unknownValue
		}
	} else {
		record.callee = state.childValue(node, RoleCallee)
	}
	arguments := results{tail: unknownValue}
	if list := presentChild(node, RoleArguments); list != nil {
		arguments = state.evaluatedList(list, RoleArgument)
	}
	record.results = state.apply(record, arguments, node)
	state.calls[node] = record
	state.expanded[node] = record.results
	return record.results.at(0)
}

// evaluatedList assembles the expression list of already evaluated children.
func (state *inference) evaluatedList(parent *Node, role NodeRole) results {
	list := results{tail: nilValue}
	if parent.incomplete {
		list.tail = unknownValue
	}
	var last *Node
	for _, child := range parent.children {
		if child.role != role {
			continue
		}
		list.values = append(list.values, state.values[child])
		last = child
	}
	if last == nil {
		return list
	}
	if expansion, ok := state.expanded[last]; ok {
		list.values = append(list.values[:len(list.values)-1], expansion.values...)
		if list.tail.kind != ValueUnknown {
			list.tail = expansion.tail
		}
	}
	return list
}

func (state *inference) escapeAll(list results) {
	for _, value := range list.values {
		state.escape(value)
	}
}

// bindKey examines only the written arguments and the implicit receiver.
// The key parameter is required, so missing arguments provide no binding.
// Preserve unset across passes so a later call can supply an exact key.
func (state *inference) bindKey(record *callRecord, arguments results) Value {
	if len(state.profile.KeySets) == 0 {
		return unknownValue
	}
	for position, parameter := range record.signature.Params {
		index := position - record.parameterOffset
		if index >= len(arguments.values) {
			if arguments.tail.kind == valueUnset {
				return unsetValue
			}
			break
		}
		if parameter.Type.Key == "" {
			continue
		}
		argument := record.receiver
		if index >= 0 {
			argument = arguments.values[index]
		}
		if argument.kind == valueUnset {
			return unsetValue
		}
		if key, known := argument.StringLiteral(); known {
			if value, ok := state.view.context.keyType(parameter.Type.Key, key); ok {
				record.keyType = &value
			}
		} else if assignability(argument, NamedType(TypeString)) != verdictMismatch {
			record.computedKey = true
		}
		break
	}
	return unknownValue
}

func (state *inference) typedResults(record *callRecord, arguments results) results {
	state.escapeAll(arguments)
	unresolved := state.bindKey(record, arguments)
	declared := record.signature.Returns
	list := results{values: make([]Value, len(declared)), tail: nilValue}
	for index, result := range declared {
		if record.keyType == nil && result.dependsOnKey() {
			list.values[index] = unresolved
		} else {
			list.values[index] = state.typedRoot(result.substituteKey(record.keyType))
		}
	}
	return list
}

// apply resolves what a call invokes, feeds its arguments to the callee
// when that is a document function, and returns the call's results.
func (state *inference) apply(record *callRecord, arguments results, call *Node) results {
	callee := record.callee
	switch callee.kind {
	case valueUnset:
		return unsetResults
	case ValueFunction:
		function := callee.function
		record.function = function
		state.recordCall(function, call)
		offset := 0
		if record.method {
			offset = 1
			if len(function.parameters) > 0 {
				state.joinParameter(function.parameters[0], record.receiver)
			} else {
				state.escape(record.receiver)
			}
		}
		for position := offset; position < len(function.parameters); position++ {
			state.joinParameter(function.parameters[position], arguments.at(position-offset))
		}
		for position := max(len(function.parameters)-offset, 0); position < len(arguments.values); position++ {
			state.escape(arguments.values[position])
		}
		return state.functionResults(function)
	case ValueMethod:
		record.member = callee.member
		record.signature = callee.member.signature
		if !record.method {
			record.parameterOffset = -1
		}
		return state.typedResults(record, arguments)
	case ValueTyped:
		if signature := functionSignature(callee.declared); signature != nil {
			record.member = callee.member
			record.signature = signature
			if record.method {
				record.parameterOffset = 1
			}
			return state.typedResults(record, arguments)
		}
	case ValueBuiltin:
		record.member = callee.member
		if signature := callee.member.signature; signature != nil {
			record.signature = signature
			if record.method {
				record.parameterOffset = 1
			}
			return state.typedResults(record, arguments)
		}
	}
	state.escapeAll(arguments)
	if record.method {
		state.escape(record.receiver)
	}
	return unknownResults
}
