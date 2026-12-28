package analysis

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// ValueKind identifies what the semantic view knows about a value.
type ValueKind int

const (
	// ValueUnknown is a value the analysis supports no conclusion about. It
	// is never evidence that an operation is safe or that a member is absent.
	ValueUnknown ValueKind = iota
	// ValueTyped is a value of a profile type: a primitive, a declared object
	// type, a symbol set namespace, a symbol, a literal, an optional,
	// a union, a list, a dynamic value or a function signature.
	ValueTyped
	// ValueBuiltin is a sandbox global or library member from the catalog.
	ValueBuiltin
	// ValueMethod is a host method read as a value, such as "bag.take" or
	// the callee of "bag:take()". Called with a dot it takes the receiver as
	// its first argument.
	ValueMethod
	// ValueFunction is a function defined in the document.
	ValueFunction
	// ValueTable is a table built by a constructor in the document.
	ValueTable

	// valueUnset marks a value no evidence has reached yet while inference
	// is still iterating. It is the identity of joinValues and never leaves
	// the package: every published value reports it as ValueUnknown.
	valueUnset
)

var valueKindNames = [...]string{
	ValueUnknown:  "unknown",
	ValueTyped:    "typed",
	ValueBuiltin:  "builtin",
	ValueMethod:   "method",
	ValueFunction: "function",
	ValueTable:    "table",
}

func (kind ValueKind) String() string {
	if kind < 0 || int(kind) >= len(valueKindNames) {
		return fmt.Sprintf("ValueKind(%d)", int(kind))
	}
	return valueKindNames[kind]
}

// Value is what the semantic view knows about the value of an expression or
// a binding. The zero Value is unknown. A Value is immutable and every
// accessor returns a copy.
type Value struct {
	kind     ValueKind
	declared Type
	// symbol is the member name of a symbol known exactly, such as "pelt"
	// for items.pelt.
	symbol string
	// literal refines a primitive string without changing its public type.
	literal *string
	// member is the host or sandbox declaration the value was read from.
	member   *Member
	function *Function
	table    *Table
	// paths are the document context field paths that reach the value, most
	// specific first. Only prefixes of a declared path are kept, which
	// bounds their number and length by the context.
	paths []string
}

var (
	unknownValue = Value{}
	unsetValue   = Value{kind: valueUnset}
	nilValue     = Value{kind: ValueTyped, declared: Type{Name: TypeNil}}
)

func primitiveValue(name string) Value {
	return Value{kind: ValueTyped, declared: Type{Name: name}}
}

// Kind reports what is known about the value.
func (value Value) Kind() ValueKind {
	if value.kind == valueUnset {
		return ValueUnknown
	}
	return value.kind
}

// Known reports whether the analysis supports any conclusion about the value.
func (value Value) Known() bool {
	return value.Kind() != ValueUnknown
}

// Type returns a copy of the profile type of a ValueTyped value.
func (value Value) Type() (Type, bool) {
	if value.kind != ValueTyped {
		return Type{}, false
	}
	return cloneType(value.declared), true
}

// ObjectType returns the name of the declared object type of a ValueTyped
// value, looking through an optional. It returns false for every other
// value, including primitives.
func (value Value) ObjectType() (string, bool) {
	if value.kind != ValueTyped {
		return "", false
	}
	name := objectTypeName(value.declared)
	return name, name != ""
}

// SymbolName returns the member name of a symbol value known exactly, such
// as "pelt" for items.pelt. It returns false for a symbol known only by its
// set.
func (value Value) SymbolName() (string, bool) {
	return value.symbol, value.symbol != ""
}

// StringLiteral returns the exact bytes of a known string. It follows
// aliases of source literals and single literal types declared by a host.
// A plain string or a choice between several strings has no exact value.
func (value Value) StringLiteral() (string, bool) {
	if value.literal != nil {
		return *value.literal, true
	}
	if value.declared.Literal != nil {
		return *value.declared.Literal, true
	}
	return "", false
}

// Member returns the host or sandbox declaration the value was read from, or
// nil. It survives local aliases, so the callee of "take(bag)" after
// "local take = bag.take" still names the method.
func (value Value) Member() *Member {
	return value.member
}

// Function returns the document function of a ValueFunction value, or nil.
func (value Value) Function() *Function {
	return value.function
}

// Table returns the document table of a ValueTable value, or nil.
func (value Value) Table() *Table {
	return value.table
}

// FieldPaths returns the document context field paths that reach the value,
// most specific first. A value read as ctx.params is reached by
// "Context.params" and by "Params". Only paths the context extends, or
// prefixes of them, are listed.
func (value Value) FieldPaths() []string {
	return slices.Clone(value.paths)
}

// String renders the value for messages and tests. Typed values render as
// their type, followed by ".name" for a symbol known exactly.
func (value Value) String() string {
	switch value.kind {
	case ValueTyped:
		if value.symbol != "" {
			return value.declared.String() + "." + value.symbol
		}
		return value.declared.String()
	case ValueBuiltin:
		return "builtin " + value.member.path
	case ValueMethod:
		return "method " + value.member.owner + ":" + value.member.name
	case ValueFunction:
		if value.function.name == "" {
			return "function"
		}
		return "function " + value.function.name
	case ValueTable:
		return "table"
	default:
		return "unknown"
	}
}

// objectTypeName returns the declared object type a type names, looking
// through an optional, or "" when it names none.
func objectTypeName(expression Type) string {
	if expression.Optional != nil {
		expression = *expression.Optional
	}
	if expression.Kind() != TypeKindNamed || IsPrimitiveType(expression.Name) {
		return ""
	}
	return expression.Name
}

// dynamicShape reports when a declared value could take any shape,
// including a function or module table supplied by the host.
func (expression Type) dynamicShape() bool {
	return expression.Dynamic || expression.Optional != nil && expression.Optional.dynamicShape() ||
		slices.ContainsFunc(expression.Union, Type.dynamicShape)
}

// isStringType includes unions in which every alternative is a string.
func isStringType(expression Type) bool {
	if expression.Union == nil {
		return expression.Name == TypeString || expression.Literal != nil
	}
	for _, alternative := range expression.Union {
		if !isStringType(alternative) {
			return false
		}
	}
	return true
}

// sameType reports whether two valid types are the same type.
func sameType(left, right Type) bool {
	leftKind, rightKind := left.Kind(), right.Kind()
	if leftKind != rightKind {
		return false
	}
	switch leftKind {
	case TypeKindNamed:
		return left.Name == right.Name
	case TypeKindSet:
		return left.Set == right.Set
	case TypeKindSymbol:
		return left.Symbol == right.Symbol
	case TypeKindList:
		return sameType(*left.List, *right.List)
	case TypeKindLiteral:
		return *left.Literal == *right.Literal
	default:
		return left.String() == right.String()
	}
}

func sameLiteral(left, right *string) bool {
	return left == right || left != nil && right != nil && *left == *right
}

func sameValue(left, right Value) bool {
	if left.kind != right.kind {
		return false
	}
	switch left.kind {
	case ValueTyped:
		return left.symbol == right.symbol && sameLiteral(left.literal, right.literal) && left.member == right.member &&
			slices.Equal(left.paths, right.paths) && sameType(left.declared, right.declared)
	case ValueBuiltin, ValueMethod:
		return left.member == right.member
	case ValueFunction:
		return left.function == right.function
	case ValueTable:
		return left.table == right.table
	default:
		return true
	}
}

// joinValues merges the evidence of two values that may both reach one
// place. Unset is the identity and unknown absorbs everything. Two typed
// values of one type keep the type and whatever else they agree on. Every
// other disagreement is unknown.
func joinValues(left, right Value) Value {
	switch {
	case left.kind == valueUnset:
		return right
	case right.kind == valueUnset:
		return left
	case left.kind == ValueUnknown || right.kind == ValueUnknown:
		return unknownValue
	case sameValue(left, right):
		return left
	case left.kind == ValueTyped && right.kind == ValueTyped && sameType(left.declared, right.declared):
		joined := Value{kind: ValueTyped, declared: left.declared}
		if left.symbol == right.symbol {
			joined.symbol = left.symbol
		}
		if sameLiteral(left.literal, right.literal) {
			joined.literal = left.literal
		}
		if left.member == right.member {
			joined.member = left.member
		}
		for _, path := range left.paths {
			if slices.Contains(right.paths, path) {
				joined.paths = append(joined.paths, path)
			}
		}
		return joined
	case left.kind == ValueTyped && right.kind == ValueTyped && isStringType(left.declared) && isStringType(right.declared):
		joined := primitiveValue(TypeString)
		if text, known := left.StringLiteral(); known {
			if other, ok := right.StringLiteral(); ok && text == other {
				joined.literal = &text
			}
		}
		return joined
	default:
		return unknownValue
	}
}

// published returns the value as a caller sees it, with unset as unknown.
func (value Value) published() Value {
	if value.kind == valueUnset {
		return unknownValue
	}
	return value
}

// MemberKind identifies the declaration a Member describes.
type MemberKind int

const (
	// MemberGlobal is a host global declared by the profile.
	MemberGlobal MemberKind = iota + 1
	// MemberField is a dot field of a declared object type.
	MemberField
	// MemberMethod is a colon method of a declared object type.
	MemberMethod
	// MemberContextField is a dot field the document context adds at a
	// field path.
	MemberContextField
	// MemberSymbol is a member of a symbol set.
	MemberSymbol
	// MemberBuiltin is a sandbox global or library member.
	MemberBuiltin
	// MemberTableField is a field of a table built in the document.
	MemberTableField
)

var memberKindNames = [...]string{
	MemberGlobal:       "global",
	MemberField:        "field",
	MemberMethod:       "method",
	MemberContextField: "context-field",
	MemberSymbol:       "symbol",
	MemberBuiltin:      "builtin",
	MemberTableField:   "table-field",
}

func (kind MemberKind) String() string {
	if kind <= 0 || int(kind) >= len(memberKindNames) {
		return fmt.Sprintf("MemberKind(%d)", int(kind))
	}
	return memberKindNames[kind]
}

// Member describes one declaration a script can reach: a host global, a
// field or method of an object type, a document context field, a symbol, a
// sandbox builtin or a field of a document table. It is immutable and every
// accessor returns a copy.
//
// Within one view the same declaration is always the same *Member, so
// members compare by pointer.
type Member struct {
	kind          MemberKind
	owner         string
	name          string
	path          string
	declared      Type
	signature     *Signature
	summary       string
	documentation string
	display       string
	detail        string
	gate          When
	anyOf         AnyOf
	available     bool
	effects       []string
}

// Kind reports which declaration the member describes.
func (member *Member) Kind() MemberKind {
	return member.kind
}

// Owner returns the object type of a field, method or context field, the
// set of a symbol and the library of a builtin member. It is empty for a
// global.
func (member *Member) Owner() string {
	return member.owner
}

// Name returns the member's own name.
func (member *Member) Name() string {
	return member.name
}

// Path returns the catalog path of a builtin, such as "math.floor", and the
// context field path a context field was declared at, such as
// "Context.params". It is empty for other kinds.
func (member *Member) Path() string {
	return member.path
}

// Type returns a copy of the declared type of a global, field or context
// field, and the symbol type of a symbol. It returns false for methods,
// builtins and table fields.
func (member *Member) Type() (Type, bool) {
	if member.declared.Kind() == TypeKindInvalid {
		return Type{}, false
	}
	return cloneType(member.declared), true
}

// Signature returns a copy of the parameters and results of a method, of a
// global or field whose type is a function, or of the builtin require. Other
// builtins have none. A method's parameters exclude
// the implicit self.
func (member *Member) Signature() (Signature, bool) {
	if member.signature == nil {
		return Signature{}, false
	}
	return cloneSignature(*member.signature), true
}

// Summary returns the declaration's one-line summary.
func (member *Member) Summary() string {
	return member.summary
}

// Documentation returns the declaration's Markdown documentation.
func (member *Member) Documentation() string {
	return member.documentation
}

// DisplaySignature returns the display text the declaration supplies, or
// "" when display text is to be derived from the typed data.
func (member *Member) DisplaySignature() string {
	return member.display
}

// Detail returns the display detail of a symbol or context field.
func (member *Member) Detail() string {
	return member.detail
}

// When returns a copy of the when map, if present. A symbol reports the
// gate of its set.
func (member *Member) When() When {
	return cloneWhen(member.gate)
}

// AnyOf returns a copy of the alternative gates, if present. A symbol
// reports the alternatives of its set.
func (member *Member) AnyOf() AnyOf {
	return cloneSlice(member.anyOf, cloneWhen)
}

// Available reports whether the gate passes under the document's active
// conditions. An unavailable member is still resolved, so that a use of it
// is reported as unavailable rather than as unknown.
func (member *Member) Available() bool {
	return member.available
}

// Effects returns a copy of the effect tags of calling the member.
func (member *Member) Effects() []string {
	return slices.Clone(member.effects)
}

func cloneSignature(signature Signature) Signature {
	return Signature{
		Params:  presentParameters(cloneParameters(signature.Params)),
		Returns: presentTypes(cloneTypes(signature.Returns)),
	}
}

// members builds and caches the Member of each declaration a view touches,
// which is what makes members comparable by pointer.
type memberTable struct {
	context *ValidatedContext
	profile *Profile
	catalog *Catalog
	// lock guards cache, which queries on a published view still fill.
	lock  sync.Mutex
	cache map[string]*Member
}

func newMemberTable(context *ValidatedContext) *memberTable {
	return &memberTable{
		context: context,
		profile: &context.profile.profile,
		catalog: context.profile.sandbox,
		cache:   make(map[string]*Member),
	}
}

func (table *memberTable) intern(key string, build func() *Member) *Member {
	table.lock.Lock()
	defer table.lock.Unlock()
	if member, ok := table.cache[key]; ok {
		return member
	}
	member := build()
	table.cache[key] = member
	return member
}

func functionSignature(expression Type) *Signature {
	if expression.Optional != nil {
		expression = *expression.Optional
	}
	return expression.Function
}

func (table *memberTable) global(name string) (*Member, bool) {
	declared, ok := table.profile.Globals[name]
	if !ok {
		return nil, false
	}
	return table.intern("global\x00"+name, func() *Member {
		return &Member{
			kind: MemberGlobal, name: name, declared: declared.Type,
			signature: functionSignature(declared.Type),
			summary:   declared.Summary, documentation: declared.Documentation, display: declared.Signature,
			gate: declared.When, anyOf: declared.AnyOf, effects: declared.Effects,
			available: table.context.available(declared.When, declared.AnyOf),
		}
	}), true
}

func (table *memberTable) field(owner, name string) (*Member, bool) {
	declared, ok := table.profile.Types[owner].Fields[name]
	if !ok {
		return nil, false
	}
	return table.intern("field\x00"+owner+"\x00"+name, func() *Member {
		return &Member{
			kind: MemberField, owner: owner, name: name, declared: declared.Type,
			signature: functionSignature(declared.Type),
			summary:   declared.Summary, documentation: declared.Documentation, display: declared.Signature,
			gate: declared.When, anyOf: declared.AnyOf, effects: declared.Effects,
			available: table.context.available(declared.When, declared.AnyOf),
		}
	}), true
}

func (table *memberTable) method(owner, name string) (*Member, bool) {
	declared, ok := table.profile.Types[owner].Methods[name]
	if !ok {
		return nil, false
	}
	return table.intern("method\x00"+owner+"\x00"+name, func() *Member {
		return &Member{
			kind: MemberMethod, owner: owner, name: name,
			signature: &Signature{Params: declared.Params, Returns: declared.Returns},
			summary:   declared.Summary, documentation: declared.Documentation, display: declared.Signature,
			gate: declared.When, anyOf: declared.AnyOf, effects: declared.Effects,
			available: table.context.available(declared.When, declared.AnyOf),
		}
	}), true
}

func (table *memberTable) contextField(path, name string) (*Member, bool) {
	declared, ok := table.context.context.Fields[path][name]
	if !ok {
		return nil, false
	}
	return table.intern("context\x00"+path+"\x00"+name, func() *Member {
		return &Member{
			kind: MemberContextField, owner: table.context.targets[path], name: name, path: path,
			declared: declared.Type, signature: functionSignature(declared.Type),
			detail: declared.Detail, available: true,
		}
	}), true
}

func (table *memberTable) symbol(set string, declared Symbol) *Member {
	return table.intern("symbol\x00"+set+"\x00"+declared.Name, func() *Member {
		setDeclaration := table.profile.SymbolSets[set]
		return &Member{
			kind: MemberSymbol, owner: set, name: declared.Name, declared: Type{Symbol: set},
			documentation: declared.Documentation, detail: declared.Detail,
			gate: setDeclaration.When, anyOf: setDeclaration.AnyOf,
			available: table.context.available(setDeclaration.When, setDeclaration.AnyOf),
		}
	})
}

// setMembers returns the members of a symbol set in declaration order:
// profile constants, then the document's symbols.
func (table *memberTable) setMembers(set string) []Symbol {
	declared := table.profile.SymbolSets[set]
	members := make([]Symbol, 0, len(declared.Constants)+len(table.context.context.Symbols[set]))
	members = append(members, declared.Constants...)
	return append(members, table.context.context.Symbols[set]...)
}

func (table *memberTable) builtin(path string) (*Member, bool) {
	entry, ok := table.catalog.entries[table.catalog.canonicalPath(path)]
	if !ok {
		return nil, false
	}
	return table.intern("builtin\x00"+entry.Path, func() *Member {
		return &Member{
			kind: MemberBuiltin, owner: entry.Library, name: entry.Name, path: entry.Path,
			signature: entry.signature,
			summary:   entry.Summary, display: entry.Declaration, available: true,
		}
	}), true
}

func (table *memberTable) tableField(owner *Table, name string) *Member {
	return table.intern("table\x00"+strconv.Itoa(owner.index)+"\x00"+name, func() *Member {
		return &Member{kind: MemberTableField, name: name, available: true}
	})
}

// decodeStringKey returns the value of a string literal that needs no
// escape processing. Literals with escapes and long strings are treated as
// dynamic keys.
func decodeStringKey(literal string) (string, bool) {
	if len(literal) < 2 {
		return "", false
	}
	quote := literal[0]
	if (quote != '"' && quote != '\'') || literal[len(literal)-1] != quote {
		return "", false
	}
	body := literal[1 : len(literal)-1]
	if strings.ContainsRune(body, '\\') {
		return "", false
	}
	return body, true
}
