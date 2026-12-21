package analysis

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// DefaultMaxInferencePasses is the default bound on how many times
	// inference walks the document while values settle.
	DefaultMaxInferencePasses = 32
	// DefaultMaxInferenceSteps is the default bound on the total work of
	// inference, counted in syntax nodes evaluated and bindings copied at
	// branches.
	DefaultMaxInferenceSteps = 4_000_000
	// DefaultMaxEffectSteps is the default bound on the work of effect
	// propagation, counted in functions reached, tagged calls examined and
	// calls followed, summed over the entries that forbid an effect.
	DefaultMaxEffectSteps = 1_000_000
)

var (
	// ErrInvalidSemanticInput reports a missing syntax snapshot or context.
	ErrInvalidSemanticInput = errors.New("invalid semantic input")
	// ErrInvalidSemanticOptions reports semantic options with a negative
	// limit.
	ErrInvalidSemanticOptions = errors.New("invalid semantic options")
	// ErrSyntaxProfileMismatch reports a syntax snapshot that was not built
	// with the compile options of the profile it is analyzed against.
	ErrSyntaxProfileMismatch = errors.New("syntax snapshot does not match the profile")
)

// SemanticOptions bounds the work of Analyze.
type SemanticOptions struct {
	// MaxPasses bounds the passes inference makes over the document. Zero
	// uses DefaultMaxInferencePasses.
	MaxPasses int
	// MaxSteps bounds the total work of inference. Zero uses
	// DefaultMaxInferenceSteps.
	MaxSteps int
	// MaxEffectSteps bounds the work of propagating effects from the
	// entries that forbid them. Zero uses DefaultMaxEffectSteps.
	MaxEffectSteps int
}

func (options SemanticOptions) withDefaults() (SemanticOptions, error) {
	if options.MaxPasses < 0 {
		return options, fmt.Errorf("%w: MaxPasses must not be negative", ErrInvalidSemanticOptions)
	}
	if options.MaxSteps < 0 {
		return options, fmt.Errorf("%w: MaxSteps must not be negative", ErrInvalidSemanticOptions)
	}
	if options.MaxEffectSteps < 0 {
		return options, fmt.Errorf("%w: MaxEffectSteps must not be negative", ErrInvalidSemanticOptions)
	}
	if options.MaxPasses == 0 {
		options.MaxPasses = DefaultMaxInferencePasses
	}
	if options.MaxSteps == 0 {
		options.MaxSteps = DefaultMaxInferenceSteps
	}
	if options.MaxEffectSteps == 0 {
		options.MaxEffectSteps = DefaultMaxEffectSteps
	}
	return options, nil
}

// SemanticLimit names a budget a semantic view can exhaust.
type SemanticLimit string

const (
	// LimitSyntaxDepth is SyntaxOptions.MaxDepth. Syntax nested deeper was
	// left unparsed, so nothing is known about it.
	LimitSyntaxDepth SemanticLimit = "syntax-depth"
	// LimitInferencePasses is SemanticOptions.MaxPasses. Values did not
	// settle, so the view keeps only what one pass proves without relying
	// on callers, results of document functions or fields of document
	// tables.
	LimitInferencePasses SemanticLimit = "inference-passes"
	// LimitInferenceSteps is SemanticOptions.MaxSteps. Inference stopped
	// part way, so the view reports every value as unknown.
	LimitInferenceSteps SemanticLimit = "inference-steps"
	// LimitEffectSteps is SemanticOptions.MaxEffectSteps. Effect propagation
	// stopped part way. Every forbidden effect found until then is proven
	// and kept; further ones, and further functions an entry restricts, may
	// be missing.
	LimitEffectSteps SemanticLimit = "effect-steps"
)

// LimitExceeded reports one exhausted budget and its active maximum.
type LimitExceeded struct {
	Limit   SemanticLimit
	Maximum int
}

// SemanticView is the immutable, read-only semantic model of one syntax
// snapshot under one validated context: lexical scopes and bindings, the
// value of every expression, resolved members and calls, the module and its
// entries, the entries whose effect policy governs each function, and the
// type expected at a position.
//
// A view is safe for concurrent use and shares no mutable state with any
// other view. Two views built from identical inputs answer every query
// identically. Nodes passed to a view must come from its own snapshot.
//
// A view never guesses. Where the evidence is missing or ambiguous a value
// is unknown, which is never proof that code is safe or that a name is
// absent.
type SemanticView struct {
	snapshot *SyntaxSnapshot
	context  *ValidatedContext
	options  SemanticOptions
	members  *memberTable
	// usefulPaths holds every context field path and every prefix of one.
	usefulPaths map[string]bool

	bindings       []*Binding
	scopes         []*Scope
	functions      []*Function
	tables         []*Table
	bindingByNode  map[*Node]*Binding
	functionByNode map[*Node]*Function
	// references maps each name expression to its binding, or to nil for a
	// name that is not a local.
	references    map[*Node]*Binding
	scriptGlobals map[string]bool
	loopAssigned  map[*Node][]*Binding

	values   map[*Node]Value
	expanded map[*Node]results
	accesses map[*Node]memberRecord
	calls    map[*Node]*callRecord
	module   Module
	entries  []EntryBinding
	effects  effectPropagation
	limits   []LimitExceeded
}

// Analyze builds the semantic view of a syntax snapshot under a validated
// context. Incomplete or invalid Lua is not a failure: the view covers
// whatever the snapshot recovered.
//
// It fails without a view when the snapshot or context is nil, when the
// options are invalid, when the snapshot was not parsed with the profile's
// reserved_global option (ErrSyntaxProfileMismatch), or when the source is
// larger than the profile's max_source_bytes (*SourceTooLargeError).
//
// The work is bounded. Scopes and bindings take time linear in the source.
// Inference and effect propagation are bounded by options, and an exhausted
// budget is reported by Limits while the affected values fall back to
// unknown.
func Analyze(snapshot *SyntaxSnapshot, context *ValidatedContext, options SemanticOptions) (*SemanticView, error) {
	if snapshot == nil {
		return nil, fmt.Errorf("%w: the syntax snapshot is nil", ErrInvalidSemanticInput)
	}
	if context == nil {
		return nil, fmt.Errorf("%w: the context is nil", ErrInvalidSemanticInput)
	}
	options, err := options.withDefaults()
	if err != nil {
		return nil, err
	}
	profile := context.profile
	if snapshot.options.ReservedGlobal != profile.ReservedGlobal() {
		return nil, fmt.Errorf("%w: the snapshot was parsed with ReservedGlobal %t and the profile compiles with reserved_global %t",
			ErrSyntaxProfileMismatch, snapshot.options.ReservedGlobal, profile.ReservedGlobal())
	}
	if limit := profile.MaxSourceBytes(snapshot.options.MaxSourceBytes); len(snapshot.source) > limit {
		return nil, &SourceTooLargeError{Limit: limit, Actual: len(snapshot.source)}
	}

	view := &SemanticView{
		snapshot:       snapshot,
		context:        context,
		options:        options,
		members:        newMemberTable(context),
		usefulPaths:    make(map[string]bool),
		bindingByNode:  make(map[*Node]*Binding),
		functionByNode: make(map[*Node]*Function),
		references:     make(map[*Node]*Binding),
		scriptGlobals:  make(map[string]bool),
		loopAssigned:   make(map[*Node][]*Binding),
	}
	for path := range context.context.Fields {
		view.usefulPaths[path] = true
		for index, character := range path {
			if character == '.' {
				view.usefulPaths[path[:index]] = true
			}
		}
	}
	(&resolver{view: view, snapshot: snapshot, visible: make(map[string][]*Binding)}).run()
	if snapshot.depthLimitHit {
		view.limits = append(view.limits, LimitExceeded{Limit: LimitSyntaxDepth, Maximum: snapshot.options.MaxDepth})
	}
	view.infer()
	view.propagateEffects()
	return view, nil
}

// infer runs inference passes until the summaries settle or a budget runs
// out, then publishes the last pass.
func (view *SemanticView) infer() {
	state := &inference{
		view:             view,
		profile:          &view.context.profile.profile,
		catalog:          view.context.profile.sandbox,
		members:          view.members,
		moduleEntries:    view.context.moduleEntries(),
		maxSteps:         view.options.MaxSteps,
		interprocedural:  true,
		parameterCells:   make(map[*Binding]Value),
		resultCells:      make(map[*Function]results),
		seeds:            make(map[*Binding]Value),
		escapedFunctions: make(map[*Function]bool),
		fieldReads:       make(map[*Function]map[*tableField]struct{}),
		tables:           make(map[*Node]*Table),
	}
	settled := false
	for pass := 0; pass < view.options.MaxPasses && !state.exhausted; pass++ {
		state.pass()
		if state.exhausted {
			break
		}
		state.resolveChunk()
		if state.changed {
			continue
		}
		if state.readUndefinedField && !state.undefinedFieldsUnknown {
			state.undefinedFieldsUnknown = true
			continue
		}
		settled = true
		break
	}
	if !settled && !state.exhausted {
		// Summaries that did not settle may claim more than the document
		// supports, so one more pass runs without any of them.
		view.limits = append(view.limits, LimitExceeded{Limit: LimitInferencePasses, Maximum: view.options.MaxPasses})
		state.interprocedural = false
		clear(state.seeds)
		state.pass()
		if !state.exhausted {
			state.resolveChunk()
		}
	}
	for _, binding := range view.bindings {
		binding.value = unknownValue
	}
	for _, function := range view.functions {
		function.results, function.open = nil, true
	}
	if state.exhausted {
		view.limits = append(view.limits, LimitExceeded{Limit: LimitInferenceSteps, Maximum: view.options.MaxSteps})
		view.module = Module{}
		view.entries = nil
		return
	}
	view.values, view.expanded, view.accesses, view.calls = state.values, state.expanded, state.accesses, state.calls
	view.tables = state.tableOrder
	for binding, value := range state.declared {
		binding.value = value.published()
	}
	for index := range view.entries {
		entry := &view.entries[index]
		if entry.Function != nil {
			entry.Function.entries = append(entry.Function.entries, entry)
		}
	}
	if !state.interprocedural {
		for _, table := range view.tables {
			table.untrusted = true
		}
		return
	}
	for function, cell := range state.resultCells {
		function.results = make([]Value, len(cell.values))
		for index, value := range cell.values {
			function.results[index] = value.published()
		}
		function.open = cell.tail.kind != ValueTyped
	}
}

// Syntax returns the snapshot the view was built from.
func (view *SemanticView) Syntax() *SyntaxSnapshot {
	return view.snapshot
}

// Context returns the validated context the view was built under.
func (view *SemanticView) Context() *ValidatedContext {
	return view.context
}

// Options returns the options the view was built with, with defaults
// resolved.
func (view *SemanticView) Options() SemanticOptions {
	return view.options
}

// Limits returns the budgets the analysis exhausted, in the order syntax
// depth, inference passes, inference steps, effect steps. It is empty for a
// complete analysis.
func (view *SemanticView) Limits() []LimitExceeded {
	return slices.Clone(view.limits)
}

// Complete reports whether the analysis exhausted no budget. It says
// nothing about whether the source itself is complete.
func (view *SemanticView) Complete() bool {
	return len(view.limits) == 0
}

// Bindings returns every binding in declaration order.
func (view *SemanticView) Bindings() []*Binding {
	return slices.Clone(view.bindings)
}

// Scopes returns every scope in source order. The first is the chunk.
func (view *SemanticView) Scopes() []*Scope {
	return slices.Clone(view.scopes)
}

// Functions returns every function in source order. The first is the chunk.
func (view *SemanticView) Functions() []*Function {
	return slices.Clone(view.functions)
}

// Tables returns every document table whose constructor the analysis
// reached, in a fixed order.
func (view *SemanticView) Tables() []*Table {
	return slices.Clone(view.tables)
}

// BindingOf returns the binding a name node declares, or nil when the node
// declares none.
func (view *SemanticView) BindingOf(declaration *Node) *Binding {
	return view.bindingByNode[declaration]
}

// BindingValue returns the value a binding has where it is declared: the
// initializer of a local, the inferred type of a parameter. A binding that
// is Reassigned can hold other values later; ValueOf on a reference gives
// the value at that reference.
func (view *SemanticView) BindingValue(binding *Binding) Value {
	if binding == nil {
		return unknownValue
	}
	return binding.value
}

// FunctionOf returns the function a node defines, or nil. The node is a
// function statement, a local or global function statement, a function
// expression or the chunk.
func (view *SemanticView) FunctionOf(definition *Node) *Function {
	return view.functionByNode[definition]
}

// ValueOf returns the value of an expression node where it is evaluated.
// A call gives its first result. Any other node is unknown.
func (view *SemanticView) ValueOf(expression *Node) Value {
	return view.values[expression].published()
}

// ResultsOf returns every value an expression yields where a list expands
// it: all results of a call, otherwise its single value. open reports that
// further values of unknown number may follow.
func (view *SemanticView) ResultsOf(expression *Node) (values []Value, open bool) {
	if expression == nil || !expression.kind.IsExpression() {
		return nil, true
	}
	list, ok := view.expanded[expression]
	if !ok {
		return []Value{view.ValueOf(expression)}, false
	}
	return publishedValues(list.values), list.tail.kind != ValueTyped
}

func publishedValues(values []Value) []Value {
	published := make([]Value, len(values))
	for index, value := range values {
		published[index] = value.published()
	}
	return published
}

// ReferenceKind reports what a name expression refers to.
type ReferenceKind int

const (
	// ReferenceUnknown is a name that is not a local, a host global, a
	// sandbox builtin or a global the document itself assigns.
	ReferenceUnknown ReferenceKind = iota
	// ReferenceLocal is a binding of the function the reference is in.
	ReferenceLocal
	// ReferenceUpvalue is a binding of an enclosing function.
	ReferenceUpvalue
	// ReferenceHostGlobal is a global the profile declares.
	ReferenceHostGlobal
	// ReferenceBuiltin is a global of the profile's sandbox.
	ReferenceBuiltin
	// ReferenceExcluded is a live builtin the profile excludes.
	ReferenceExcluded
	// ReferenceScriptGlobal is a global the document declares or assigns
	// somewhere. Its value is unknown.
	ReferenceScriptGlobal
)

var referenceKindNames = [...]string{
	ReferenceUnknown:      "unknown",
	ReferenceLocal:        "local",
	ReferenceUpvalue:      "upvalue",
	ReferenceHostGlobal:   "host-global",
	ReferenceBuiltin:      "builtin",
	ReferenceExcluded:     "excluded",
	ReferenceScriptGlobal: "script-global",
}

func (kind ReferenceKind) String() string {
	if kind < 0 || int(kind) >= len(referenceKindNames) {
		return fmt.Sprintf("ReferenceKind(%d)", int(kind))
	}
	return referenceKindNames[kind]
}

// Reference is what a name expression resolves to.
type Reference struct {
	Kind ReferenceKind
	Name string
	// Binding is set for a local or an upvalue.
	Binding *Binding
	// Member is set for a host global or a builtin.
	Member *Member
	// ExcludedBy is the profile exclusion that removed an excluded builtin.
	ExcludedBy string
	// Value is the value at the reference. For an assignment target it is
	// the value being assigned.
	Value Value
}

// resolveGlobal classifies a name that is not a local. A profile global
// wins over a builtin of the same name.
func (view *SemanticView) resolveGlobal(name string) (kind ReferenceKind, member *Member, excludedBy string) {
	if member, ok := view.members.global(name); ok {
		return ReferenceHostGlobal, member, ""
	}
	if member, ok := view.members.builtin(name); ok {
		return ReferenceBuiltin, member, ""
	}
	if exclusion, excluded := view.members.catalog.ExcludedBy(name); excluded {
		return ReferenceExcluded, nil, exclusion
	}
	if view.scriptGlobals[name] {
		return ReferenceScriptGlobal, nil, ""
	}
	return ReferenceUnknown, nil, ""
}

func (view *SemanticView) globalValue(name string) Value {
	kind, member, _ := view.resolveGlobal(name)
	switch kind {
	case ReferenceHostGlobal:
		value := Value{kind: ValueTyped, declared: member.declared, member: member}
		if root := objectTypeName(member.declared); root != "" && view.usefulPaths[root] {
			value.paths = []string{root}
		}
		return value
	case ReferenceBuiltin:
		return Value{kind: ValueBuiltin, member: member}
	}
	return unknownValue
}

// ReferenceOf returns what a name expression refers to. It returns false
// for any other node.
func (view *SemanticView) ReferenceOf(name *Node) (Reference, bool) {
	binding, ok := view.references[name]
	if !ok {
		return Reference{}, false
	}
	reference := Reference{Name: name.Text(), Binding: binding, Value: view.ValueOf(name)}
	if binding != nil {
		reference.Kind = ReferenceLocal
		if binding.function != view.scopeAt(name.span.Start).function {
			reference.Kind = ReferenceUpvalue
		}
		return reference, true
	}
	reference.Kind, reference.Member, reference.ExcludedBy = view.resolveGlobal(reference.Name)
	return reference, true
}

// MemberAccess is how one member access resolved: "object.name",
// "object:name(...)" or "object["name"]" with a plain string literal.
type MemberAccess struct {
	// Node is the member, method call or index expression.
	Node *Node
	// NameNode is the node holding the name, or nil when the source lacks
	// it, as in "ctx.player." before the member is typed.
	NameNode *Node
	Name     string
	// Receiver is the value the member is read from.
	Receiver Value
	Status   MemberStatus
	// Member is the declaration, set when Status is MemberResolved.
	Member *Member
	// ExcludedBy is the profile exclusion, set when Status is
	// MemberExcluded.
	ExcludedBy string
	// Value is the value of the access itself. For a method call that is
	// the method, not the call's result.
	Value Value
}

// MemberOf returns how a member access resolved. It returns false for a
// node that is not a member access, including an index with a computed key.
func (view *SemanticView) MemberOf(access *Node) (MemberAccess, bool) {
	record, ok := view.accesses[access]
	if !ok {
		return MemberAccess{}, false
	}
	result := MemberAccess{
		Node: access, NameNode: record.nameNode, Name: record.name,
		Receiver: record.receiver.published(), Status: record.status,
		Member: record.member, ExcludedBy: record.excludedBy,
	}
	if call, isCall := view.calls[access]; isCall && access.kind == NodeMethodCallExpression {
		result.Value = call.callee.published()
	} else {
		result.Value = view.ValueOf(access)
	}
	return result, true
}

// Call is how one call resolved.
type Call struct {
	// Node is the call or method call expression.
	Node *Node
	// Method reports a colon call, which passes Receiver as the first
	// argument.
	Method bool
	// Callee is the value called. For a colon call it is the member looked
	// up on Receiver.
	Callee Value
	// Receiver is the object of a colon call.
	Receiver Value
	// Member is the host or sandbox declaration invoked, through any local
	// alias, or nil.
	Member *Member
	// Function is the document function invoked, or nil.
	Function *Function
	// Signature is a copy of the declared parameters and results, or nil
	// when the callee declares none. A method's parameters exclude self.
	// A known key substitutes its type into dependent parameters and results.
	Signature *Signature
	// ParameterOffset maps written arguments to Signature.Params: argument
	// i is parameter i+ParameterOffset. It is -1 when a method is called
	// with a dot, so the first argument is self, and 1 when a function
	// valued field is called with a colon.
	ParameterOffset int
	// Results are the values the call yields, and ResultsOpen reports that
	// further values of unknown number may follow.
	Results     []Value
	ResultsOpen bool
}

// CallOf returns how a call or method call expression resolved. It returns
// false for any other node.
func (view *SemanticView) CallOf(call *Node) (Call, bool) {
	record, ok := view.calls[call]
	if !ok {
		return Call{}, false
	}
	result := Call{
		Node: call, Method: record.method,
		Callee: record.callee.published(), Receiver: record.receiver.published(),
		Member: record.member, Function: record.function,
		ParameterOffset: record.parameterOffset,
		Results:         publishedValues(record.results.values),
		ResultsOpen:     record.results.tail.kind != ValueTyped,
	}
	if record.signature != nil {
		signature := cloneSignature(*record.signature)
		if record.keyType != nil {
			value := cloneType(*record.keyType)
			for index, parameter := range signature.Params {
				signature.Params[index].Type = parameter.Type.substituteKey(&value)
			}
			for index, result := range signature.Returns {
				signature.Returns[index] = result.substituteKey(&value)
			}
		}
		result.Signature = &signature
	}
	return result, true
}

// Members returns the members a value offers, for enumeration. Fields,
// methods and document fields of an object type, members of a library and
// fields of a document table are sorted by name. Symbols of a set keep
// their declaration order: profile constants, then document symbols.
// Unavailable members are listed with Available false. Excluded builtins
// are not listed. A value with no enumerable members gives nil.
func (view *SemanticView) Members(value Value) []*Member {
	switch value.kind {
	case ValueTable:
		names := value.table.FieldNames()
		members := make([]*Member, len(names))
		for index, name := range names {
			members[index] = view.members.tableField(value.table, name)
		}
		return members
	case ValueBuiltin:
		return view.libraryMembers(value.member.path)
	case ValueTyped:
	default:
		return nil
	}
	declared := value.declared
	if declared.Optional != nil {
		declared = *declared.Optional
	}
	if isStringType(declared) {
		return view.libraryMembers("string")
	}
	switch declared.Kind() {
	case TypeKindSet:
		symbols := view.members.setMembers(declared.Set)
		members := make([]*Member, len(symbols))
		for index, symbol := range symbols {
			members[index] = view.members.symbol(declared.Set, symbol)
		}
		return members
	case TypeKindNamed:
	default:
		return nil
	}
	definition, ok := view.members.profile.Types[declared.Name]
	if !ok {
		return nil
	}
	var members []*Member
	for name := range definition.Fields {
		member, _ := view.members.field(declared.Name, name)
		members = append(members, member)
	}
	for name := range definition.Methods {
		member, _ := view.members.method(declared.Name, name)
		members = append(members, member)
	}
	seen := make(map[string]bool)
	for _, path := range value.paths {
		for name := range view.context.context.Fields[path] {
			if seen[name] {
				continue
			}
			seen[name] = true
			member, _ := view.members.contextField(path, name)
			members = append(members, member)
		}
	}
	slices.SortFunc(members, func(left, right *Member) int {
		return strings.Compare(left.name, right.name)
	})
	return members
}

func (view *SemanticView) libraryMembers(library string) []*Member {
	names, ok := view.members.catalog.members[library]
	if !ok {
		return nil
	}
	members := make([]*Member, 0, len(names))
	for _, name := range names {
		if member, found := view.members.builtin(library + "." + name); found {
			members = append(members, member)
		}
	}
	return members
}
