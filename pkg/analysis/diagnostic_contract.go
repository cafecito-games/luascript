package analysis

import (
	"fmt"
	"strconv"
)

// contractReporter collects the findings of one view against its host
// contract. Every finding rests on a status the view proved. Where the view
// answers unknown, or the syntax a conclusion needs is incomplete, nothing
// is reported, which is what keeps one mistake from cascading.
type contractReporter struct {
	view        *SemanticView
	diagnostics []Diagnostic
	// callOutcomes caches, per document function, whether a call of it
	// comes back.
	callOutcomes map[*Function]flowOutcome
}

// environmentName is the upvalue every chunk holds its global table in. The
// compiler declares it, so a script can name it without a declaration.
const environmentName = "_ENV"

func (view *SemanticView) contractDiagnostics() []Diagnostic {
	reporter := &contractReporter{view: view, callOutcomes: make(map[*Function]flowOutcome)}
	for node := range view.snapshot.root.Walk() {
		switch node.kind {
		case NodeNameExpression:
			reporter.reference(node)
		case NodeMemberExpression, NodeIndexExpression:
			reporter.member(node)
		case NodeCallExpression:
			reporter.call(node)
		case NodeMethodCallExpression:
			reporter.member(node)
			reporter.call(node)
		case NodeBinaryExpression:
			if isEquality(node) {
				reporter.comparison(node)
			}
		}
	}
	reporter.chunk()
	return reporter.diagnostics
}

func (reporter *contractReporter) report(span Span, code DiagnosticCode, message string, data any) {
	reporter.diagnostics = append(reporter.diagnostics,
		newDiagnostic(reporter.view.snapshot.sourceMap, span, code, message, data))
}

func withSuggestion(message, suggestion string) string {
	if suggestion == "" {
		return message
	}
	return message + "; did you mean " + strconv.Quote(suggestion) + "?"
}

func (reporter *contractReporter) reference(name *Node) {
	view := reporter.view
	reference, ok := view.ReferenceOf(name)
	if !ok || reference.Name == "" || name.incomplete {
		return
	}
	switch reference.Kind {
	case ReferenceUnknown:
		if reference.Name == environmentName {
			return
		}
		suggestion, _ := SuggestName(reference.Name, view.globalCandidates(name.span.Start))
		reporter.report(name.span, CodeUnknownGlobal,
			withSuggestion("unknown global "+strconv.Quote(reference.Name), suggestion),
			UnknownGlobalData{Name: reference.Name, Suggestion: suggestion})
	case ReferenceExcluded:
		reporter.excluded(name.span, reference.Name, reference.Name, reference.ExcludedBy)
	case ReferenceHostGlobal:
		reporter.gated(name.span, reference.Name, reference.Member)
	}
}

// globalCandidates lists the names a bare identifier at offset could have
// meant: the bindings in scope, the available host globals and the
// profile's sandbox globals.
func (view *SemanticView) globalCandidates(offset int) []string {
	var candidates []string
	for _, visible := range view.VisibleAt(offset) {
		candidates = append(candidates, visible.Binding.name)
	}
	for _, name := range sortedNames(view.members.profile.Globals) {
		if member, ok := view.members.global(name); ok && member.available {
			candidates = append(candidates, name)
		}
	}
	return append(candidates, view.members.catalog.globals...)
}

func (reporter *contractReporter) excluded(span Span, name, path, exclusion string) {
	path = reporter.view.members.catalog.canonicalPath(path)
	message := strconv.Quote(path) + " is excluded from the sandbox by this profile"
	if exclusion != path {
		message += " (exclusion " + strconv.Quote(exclusion) + ")"
	}
	reporter.report(span, CodeUnavailable, message, UnavailableData{Name: name, Excluded: path, Exclusion: exclusion})
}

// gated reports a use of a declaration whose gate fails.
func (reporter *contractReporter) gated(span Span, name string, member *Member) {
	if member == nil || member.available {
		return
	}
	reporter.unavailable(span, name, member.gate, member.anyOf)
}

func (reporter *contractReporter) unavailable(span Span, name string, when When, anyOf AnyOf) {
	failed := reporter.view.context.failures(when, anyOf)
	reporter.report(span, CodeUnavailable,
		strconv.Quote(name)+" is unavailable here: "+failureReason(failed),
		UnavailableData{Name: name, Failed: failed})
}

func (reporter *contractReporter) member(access *Node) {
	view := reporter.view
	resolved, ok := view.MemberOf(access)
	if !ok || resolved.NameNode == nil || resolved.NameNode.incomplete || resolved.Name == "" {
		return
	}
	span := resolved.NameNode.span
	switch resolved.Status {
	case MemberResolved:
		reporter.gated(span, resolved.Name, resolved.Member)
	case MemberExcluded:
		reporter.excluded(span, resolved.Name, view.memberPath(resolved.Receiver, resolved.Name), resolved.ExcludedBy)
	case MemberNotFound:
		suggestion, _ := SuggestName(resolved.Name, view.memberCandidates(resolved.Receiver))
		if set, isSet := setOf(resolved.Receiver); isSet {
			reporter.report(span, CodeUnknownSymbol,
				withSuggestion(strconv.Quote(resolved.Name)+" is not a symbol of set "+strconv.Quote(set), suggestion),
				UnknownSymbolData{Set: set, Name: resolved.Name, Suggestion: suggestion})
			return
		}
		receiver := receiverName(resolved.Receiver)
		reporter.report(span, CodeUnknownMember,
			withSuggestion(strconv.Quote(resolved.Name)+" is not a member of "+receiver, suggestion),
			UnknownMemberData{Name: resolved.Name, Receiver: receiver, Suggestion: suggestion})
	}
}

// setOf returns the symbol set whose namespace a value is.
func setOf(value Value) (string, bool) {
	if value.kind != ValueTyped {
		return "", false
	}
	declared := value.declared
	if declared.Optional != nil {
		declared = *declared.Optional
	}
	return declared.Set, declared.Kind() == TypeKindSet
}

// receiverName names what a member was looked up on: an object or primitive
// type, or the path of a sandbox library.
func receiverName(receiver Value) string {
	switch receiver.kind {
	case ValueBuiltin:
		return receiver.member.path
	case ValueTyped:
		declared := receiver.declared
		if declared.Optional != nil {
			declared = *declared.Optional
		}
		return declared.String()
	}
	return describeValue(receiver)
}

// memberPath returns the catalog path a member read on receiver names.
func (view *SemanticView) memberPath(receiver Value, name string) string {
	if receiver.kind == ValueBuiltin && view.members.catalog.entries[receiver.member.path].Kind == CatalogLibrary {
		return receiver.member.path + "." + name
	}
	if receiver.kind == ValueTyped {
		return TypeString + "." + name
	}
	return name
}

// memberCandidates lists the available members of a receiver that can be
// written in place of a misspelled name.
func (view *SemanticView) memberCandidates(receiver Value) []string {
	var candidates []string
	for _, member := range view.Members(receiver) {
		if member.available && isIdentifierName(member.name) {
			candidates = append(candidates, member.name)
		}
	}
	return candidates
}

// describeValue renders a value as diagnostics name it: a profile type, or
// "function", "table" or "unknown".
func describeValue(value Value) string {
	switch value.kind {
	case ValueTyped:
		return value.declared.String()
	case ValueFunction, ValueMethod:
		return "function"
	case ValueTable:
		return "table"
	case ValueBuiltin:
		return "builtin " + value.member.path
	}
	return "unknown"
}

// describeMismatch reports a known string by value only when the contract
// constrains it by value. A fix can replace a literal inside parentheses,
// but must never rewrite an alias or a call to the suggested string.
func (view *SemanticView) describeMismatch(node *Node, value Value, expected Type) (span Span, actual, suggestion string) {
	text, known := value.StringLiteral()
	if !known {
		return node.span, describeValue(value), ""
	}
	choices := view.expectedLiterals(expected)
	if len(choices) == 0 && expected.Key == "" {
		return node.span, describeValue(value), ""
	}
	actual = LiteralType(text).String()
	for node.kind == NodeParenthesizedExpression {
		node = node.ChildWithRole(RoleExpression)
	}
	if node.kind == NodeStringExpression {
		matches := RankNames(text, choices)
		if len(matches) == 1 || len(matches) > 1 && matches[0].Distance < matches[1].Distance {
			suggestion = matches[0].Name
		}
	}
	return node.span, actual, suggestion
}

// comparison checks a string written in the document, including a known
// alias, against the literal choices declared for the opposite operand.
func (reporter *contractReporter) comparison(node *Node) {
	if node.incomplete {
		return
	}
	left, right := node.ChildWithRole(RoleLeft), node.ChildWithRole(RoleRight)
	value, other := reporter.view.ValueOf(left), reporter.view.ValueOf(right)
	if value.literal == nil {
		left, value, other = right, other, value
	}
	if value.literal == nil || other.kind != ValueTyped || len(reporter.view.expectedLiterals(other.declared)) == 0 ||
		assignability(value, other.declared) != verdictMismatch {
		return
	}
	span, actual, suggestion := reporter.view.describeMismatch(left, value, other.declared)
	expected := other.declared.String()
	message := fmt.Sprintf("comparison expects %s, got %s", expected, actual)
	reporter.report(span, CodeComparisonType, withSuggestion(message, suggestion),
		ComparisonTypeData{Expected: expected, Actual: actual, Suggestion: suggestion})
}

func describeValues(values []Value, open bool) []string {
	described := make([]string, 0, len(values)+1)
	for _, value := range values {
		described = append(described, describeValue(value))
	}
	if open {
		described = append(described, "...")
	}
	return described
}

func describeTypes(types []Type) []string {
	described := make([]string, len(types))
	for index, declared := range types {
		described[index] = declared.String()
	}
	return described
}

// calleeName names the declaration a call invokes, such as "Bag:take".
func calleeName(member *Member) string {
	if member == nil {
		return "function"
	}
	switch member.kind {
	case MemberMethod:
		return member.owner + ":" + member.name
	case MemberField, MemberContextField:
		return member.owner + "." + member.name
	}
	return member.name
}

func pluralArguments(count int) string {
	if count == 1 {
		return "1 argument"
	}
	return strconv.Itoa(count) + " arguments"
}

func (expected ArgumentCount) String() string {
	switch {
	case expected.Max == nil:
		return "at least " + pluralArguments(expected.Min)
	case *expected.Max == expected.Min:
		return pluralArguments(expected.Min)
	}
	return strconv.Itoa(expected.Min) + " to " + pluralArguments(*expected.Max)
}

// call checks the arguments of a call against a declared signature. Calls
// of document functions and of sandbox builtins other than require declare
// none.
func (reporter *contractReporter) call(node *Node) {
	view := reporter.view
	call, ok := view.CallOf(node)
	if !ok || call.Signature == nil {
		return
	}
	list := presentChild(node, RoleArguments)
	if list == nil {
		return
	}
	var arguments []*Node
	for _, child := range list.children {
		if child.role == RoleArgument {
			arguments = append(arguments, child)
		}
	}
	parameters, offset := call.Signature.Params, call.ParameterOffset
	callee := calleeName(call.Member)

	// A final call or vararg passes every value it yields.
	written := len(arguments)
	var expansion []Value
	expansionOpen, expands := false, false
	if written > 0 {
		last := arguments[written-1]
		if _, expands = view.expanded[last]; expands {
			expansion, expansionOpen = view.ResultsOf(last)
		}
	}
	if !list.incomplete {
		actual := written
		if expands {
			actual = written - 1 + len(expansion)
		}
		reporter.argumentCount(list, arguments, parameters, offset, actual, expansionOpen, callee)
	}

	// Each value passed is checked against its parameter. The values a final
	// call expands to are all reported on that call.
	for index, argument := range arguments {
		if argument.incomplete {
			continue
		}
		values := []Value{view.ValueOf(argument)}
		if expands && index == written-1 {
			values = expansion
		}
		for extra, value := range values {
			position := index + extra
			expectation, expected := view.expectedArgument(node, position)
			if !expected || !view.argumentMismatch(value, expectation.Type) {
				continue
			}
			parameter := strconv.Quote(expectation.Parameter)
			span, actual, suggestion := view.describeMismatch(argument, value, expectation.Type)
			message := fmt.Sprintf("argument %d (%s) of %s must be %s, got %s", position+1, parameter, callee, expectation.Type, actual)
			reporter.report(span, CodeArgumentType, withSuggestion(message, suggestion),
				ArgumentTypeData{
					Expected: expectation.Type.String(), Actual: actual, Suggestion: suggestion,
					Argument: position, Parameter: expectation.Parameter, Callee: callee,
				})
		}
	}
}

func (view *SemanticView) argumentMismatch(value Value, expected Type) bool {
	if expected.Key != "" {
		if key, known := value.StringLiteral(); known {
			_, accepted := view.context.keyType(expected.Key, key)
			return !accepted
		}
		expected = NamedType(TypeString)
	}
	return assignability(value, expected) == verdictMismatch
}

func (reporter *contractReporter) argumentCount(list *Node, arguments []*Node, parameters []Parameter, offset, actual int, open bool, callee string) {
	required, variadic := 0, false
	for _, parameter := range parameters {
		switch {
		case parameter.Variadic:
			variadic = true
		case !parameter.Optional:
			required++
		}
	}
	// offset shifts written arguments onto parameters: a method called with
	// a dot writes its self, a function field called with a colon does not
	// write its first parameter.
	passed := actual + offset
	tooMany := !variadic && passed > len(parameters)
	tooFew := !open && passed < required
	if !tooMany && !tooFew {
		return
	}
	expected := ArgumentCount{Min: max(required-offset, 0)}
	if !variadic {
		maximum := max(len(parameters)-offset, 0)
		expected.Max = &maximum
	}
	span := list.span
	if tooMany && len(arguments) > 0 {
		first := min(max(len(parameters)-offset, 0), len(arguments)-1)
		span = Span{Start: arguments[first].span.Start, End: arguments[len(arguments)-1].span.End}
	}
	reporter.report(span, CodeArgumentCount,
		fmt.Sprintf("%s takes %s, got %d", callee, expected, actual),
		ArgumentCountData{Expected: expected, Actual: actual, Callee: callee})
}

// definitionNameSpan returns the span of the field name in a node that
// defines a table field: a function statement, an assignment target or a
// constructor field.
func definitionNameSpan(definition *Node) Span {
	named := definition
	if definition.kind == NodeFunctionStatement {
		if method := presentChild(definition, RoleMethod); method != nil {
			return method.span
		}
		if target := presentChild(definition, RoleTarget); target != nil {
			named = target
		}
	}
	for _, role := range [...]NodeRole{RoleName, RoleKey} {
		if name := presentChild(named, role); name != nil {
			return name.span
		}
	}
	return named.span
}

// chunk checks the chunk against the profile's entry contract.
func (reporter *contractReporter) chunk() {
	view := reporter.view
	if view.members.profile.Chunk == nil || len(view.functions) == 0 {
		return
	}
	module := view.module
	chunk := view.functions[0]
	for _, statement := range chunk.returns {
		if statement.incomplete {
			continue
		}
		first := presentChild(statement, RoleValue)
		if first == nil {
			if !reporter.stillBeingWritten(statement) {
				reporter.chunkShape(statement.span, "nil")
			}
			continue
		}
		value := view.ValueOf(first)
		if view.members.profile.Chunk.Returns == ChunkReturnsFunction {
			if view.definitelyNotFunction(value) {
				reporter.chunkShape(first.span, describeValue(value))
			}
		} else if module.Status == ModuleNotTable && value.Known() && !value.declared.dynamicShape() && value.kind != ValueTable {
			reporter.chunkShape(first.span, describeValue(value))
		}
	}
	if view.snapshot.Complete() && reporter.blockOutcome(presentChild(chunk.node, RoleBody)) == flowFalls {
		end := len(view.snapshot.source)
		reporter.chunkShape(Span{Start: end, End: end}, "nil")
	}
	for _, entry := range view.entries {
		quoted := strconv.Quote(entry.Name)
		if !entry.Available {
			for _, definition := range entry.Definitions {
				reporter.unavailable(definitionNameSpan(definition), entry.Name, entry.Entry.When, entry.Entry.AnyOf)
			}
			continue
		}
		switch entry.Status {
		case EntryMissing:
			if !entry.Entry.Required || module.Status != ModuleResolved {
				continue
			}
			if returned := presentChild(module.Returns[0], RoleValue); returned != nil {
				reporter.report(returned.span, CodeMissingEntry,
					"the module does not define the required entry "+quoted,
					MissingEntryData{Entry: entry.Name})
			}
		case EntryNotFunction:
			actual := describeValue(module.Table.fields[entry.Name].values[0].published())
			reporter.report(definitionNameSpan(entry.Definitions[0]), CodeChunkShape,
				"entry "+quoted+" must be a function, got "+actual,
				ChunkShapeData{Expected: "function", Actual: actual, Entry: entry.Name})
		case EntryBound:
			reporter.entryReturns(entry)
		}
	}
}

// stillBeingWritten reports whether a return statement is the last thing
// in a source that does not parse. Its value list is then most likely
// unfinished rather than empty, and the compiler's error already covers the
// document.
func (reporter *contractReporter) stillBeingWritten(statement *Node) bool {
	snapshot := reporter.view.snapshot
	return statement.endToken == snapshot.significantCount && !snapshot.Complete()
}

func (view *SemanticView) definitelyNotFunction(value Value) bool {
	if value.kind == ValueBuiltin {
		return view.members.catalog.entries[value.member.path].Kind != CatalogFunction
	}
	return assignability(value, Type{Function: &Signature{}}) == verdictMismatch
}

func (reporter *contractReporter) chunkShape(span Span, actual string) {
	expected := reporter.view.members.profile.Chunk.Returns
	description := "its module table"
	if expected == ChunkReturnsFunction {
		description = "a function"
	}
	reporter.report(span, CodeChunkShape,
		"the chunk must return "+description+", got "+actual,
		ChunkShapeData{Expected: expected, Actual: actual})
}

func acceptsNil(declared Type) bool {
	return typeAssignability(Type{Name: TypeNil}, declared) == verdictCompatible
}

func pluralValues(count int) string {
	if count == 1 {
		return "1 value"
	}
	return strconv.Itoa(count) + " values"
}

// entryReturns checks what a function bound to an entry returns against the
// results the entry declares.
func (reporter *contractReporter) entryReturns(entry EntryBinding) {
	view := reporter.view
	function, declared := entry.Function, entry.Entry.Returns
	expected := describeTypes(declared)
	quoted := strconv.Quote(entry.Name)
	// Results a return leaves out are nil.
	nilSuffices := func(from int) bool {
		for position := from; position < len(declared); position++ {
			if !acceptsNil(declared[position]) {
				return false
			}
		}
		return true
	}
	for _, statement := range function.returns {
		if statement.incomplete || reporter.stillBeingWritten(statement) {
			continue
		}
		var nodes []*Node
		for _, child := range statement.children {
			if child.role == RoleValue {
				nodes = append(nodes, child)
			}
		}
		var values []Value
		open := false
		for index, node := range nodes {
			if _, expands := view.expanded[node]; expands && index == len(nodes)-1 {
				var expansion []Value
				expansion, open = view.ResultsOf(node)
				values = append(values, expansion...)
				continue
			}
			values = append(values, view.ValueOf(node))
		}
		if len(values) > len(declared) || (!open && !nilSuffices(len(values))) {
			reporter.report(statement.span, CodeReturnType,
				fmt.Sprintf("entry %s returns %s, got %d", quoted, pluralValues(len(declared)), len(values)),
				ReturnTypeData{Entry: entry.Name, Expected: expected, Actual: describeValues(values, open)})
			continue
		}
		for position, value := range values {
			if assignability(value, declared[position]) != verdictMismatch {
				continue
			}
			index := position
			span, actual, suggestion := view.describeMismatch(nodes[min(position, len(nodes)-1)], value, declared[position])
			results := describeValues(values, open)
			results[position] = actual
			message := fmt.Sprintf("result %d of entry %s must be %s, got %s", position+1, quoted, declared[position], actual)
			reporter.report(span, CodeReturnType, withSuggestion(message, suggestion),
				ReturnTypeData{Entry: entry.Name, Expected: expected, Actual: results, Index: &index, Suggestion: suggestion})
		}
	}
	node := function.node
	if node.incomplete || node.unterminated || nilSuffices(0) {
		return
	}
	if reporter.blockOutcome(presentChild(node, RoleBody)) != flowFalls {
		return
	}
	reporter.report(view.snapshot.tokens[node.endToken-1].span, CodeReturnType,
		fmt.Sprintf("entry %s returns %s, but this function ends without returning", quoted, pluralValues(len(declared))),
		ReturnTypeData{Entry: entry.Name, Expected: expected, Actual: []string{}})
}

// verdict is the outcome of checking a value against a declared type.
type verdict int

const (
	// verdictUnknown means the evidence proves neither outcome, so nothing
	// is reported.
	verdictUnknown verdict = iota
	verdictCompatible
	// verdictMismatch means no value the expression can have is accepted.
	verdictMismatch
)

// assignability reports whether a value is accepted where expected is
// declared. It answers mismatch only for a proven violation.
func assignability(value Value, expected Type) verdict {
	switch value.kind {
	case ValueTyped:
		if value.literal != nil {
			return typeAssignability(Type{Literal: value.literal}, expected)
		}
		return typeAssignability(value.declared, expected)
	case ValueFunction, ValueMethod, ValueTable:
		return documentValueAssignability(value.kind == ValueTable, expected)
	}
	return verdictUnknown
}

// documentValueAssignability checks a function or a table of the document.
// Neither is a primitive, a symbol or a symbol set. Whether one can stand
// in for a host object is the host's business, so that stays unknown.
func documentValueAssignability(isTable bool, expected Type) verdict {
	switch expected.Kind() {
	case TypeKindDynamic:
		return verdictCompatible
	case TypeKindOptional:
		return documentValueAssignability(isTable, *expected.Optional)
	case TypeKindUnion:
		result := verdictMismatch
		for _, alternative := range expected.Union {
			switch documentValueAssignability(isTable, alternative) {
			case verdictCompatible:
				return verdictCompatible
			case verdictUnknown:
				result = verdictUnknown
			}
		}
		return result
	case TypeKindFunction:
		if isTable {
			return verdictMismatch
		}
		return verdictCompatible
	case TypeKindNamed:
		if IsPrimitiveType(expected.Name) {
			return verdictMismatch
		}
		return verdictUnknown
	case TypeKindList:
		if isTable {
			// Its positional elements and sequence shape are unknown.
			return verdictUnknown
		}
		return verdictMismatch
	case TypeKindSet, TypeKindSymbol, TypeKindLiteral:
		return verdictMismatch
	}
	return verdictUnknown
}

// typeAssignability reports whether a value of type actual is accepted
// where expected is declared. Validation bounds the nesting of both types,
// which bounds the recursion.
func typeAssignability(actual, expected Type) verdict {
	switch {
	case actual.Kind() == TypeKindUnion:
		compatible, mismatched := 0, 0
		for _, alternative := range actual.Union {
			switch typeAssignability(alternative, expected) {
			case verdictCompatible:
				compatible++
			case verdictMismatch:
				mismatched++
			}
		}
		switch len(actual.Union) {
		case compatible:
			return verdictCompatible
		case mismatched:
			return verdictMismatch
		}
		return verdictUnknown
	case expected.Kind() == TypeKindOptional:
		if actual.Name == TypeNil {
			return verdictCompatible
		}
		if actual.Kind() == TypeKindOptional {
			// Both sides admit nil, so an element that is rejected proves
			// nothing about the value.
			if typeAssignability(*actual.Optional, *expected.Optional) == verdictCompatible {
				return verdictCompatible
			}
			return verdictUnknown
		}
		return typeAssignability(actual, *expected.Optional)
	case expected.Kind() == TypeKindUnion:
		result := verdictMismatch
		for _, alternative := range expected.Union {
			switch typeAssignability(actual, alternative) {
			case verdictCompatible:
				return verdictCompatible
			case verdictUnknown:
				result = verdictUnknown
			}
		}
		return result
	case actual.Kind() == TypeKindOptional:
		// The value may be nil, which expected does not accept, or its
		// element. Only an element that is rejected too proves a mismatch.
		if expected.Name != TypeNil && typeAssignability(*actual.Optional, expected) == verdictMismatch {
			return verdictMismatch
		}
		return verdictUnknown
	case expected.Dynamic:
		if actual.Name == TypeNil {
			return verdictMismatch
		}
		return verdictCompatible
	case actual.Dynamic:
		if expected.Name == TypeNil {
			return verdictMismatch
		}
		return verdictUnknown
	case actual.Kind() == TypeKindLiteral:
		if expected.Name == TypeString || expected.Literal != nil && *actual.Literal == *expected.Literal {
			return verdictCompatible
		}
		return verdictMismatch
	case actual.Name == TypeString && expected.Kind() == TypeKindLiteral:
		return verdictUnknown
	}
	if actual.Kind() != expected.Kind() {
		return verdictMismatch
	}
	switch actual.Kind() {
	case TypeKindNamed:
		switch {
		case actual.Name == expected.Name, actual.Name == TypeInteger && expected.Name == TypeNumber:
			return verdictCompatible
		case actual.Name == TypeNumber && expected.Name == TypeInteger:
			// A float with an integral value converts, and the analysis
			// does not track values.
			return verdictUnknown
		}
		return verdictMismatch
	case TypeKindSet:
		if actual.Set == expected.Set {
			return verdictCompatible
		}
		return verdictMismatch
	case TypeKindSymbol:
		if actual.Symbol == expected.Symbol {
			return verdictCompatible
		}
		return verdictMismatch
	case TypeKindFunction:
		return verdictCompatible
	case TypeKindList:
		return typeAssignability(*actual.List, *expected.List)
	}
	return verdictUnknown
}
