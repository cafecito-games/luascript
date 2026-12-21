package analysis

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
)

// Primitive type names. Every other type name refers to a named object type
// declared in the profile.
const (
	TypeNil     = "nil"
	TypeBoolean = "boolean"
	TypeInteger = "integer"
	TypeNumber  = "number"
	TypeString  = "string"
)

// IsPrimitiveType reports whether name is one of the primitive type names.
func IsPrimitiveType(name string) bool {
	switch name {
	case TypeNil, TypeBoolean, TypeInteger, TypeNumber, TypeString:
		return true
	}
	return false
}

// TypeKind identifies which form a Type takes.
type TypeKind int

const (
	// TypeKindInvalid marks a Type that sets no form or more than one.
	TypeKindInvalid TypeKind = iota
	// TypeKindNamed is a primitive or a named object type.
	TypeKindNamed
	// TypeKindSet is the namespace of a symbol set, such as the items global.
	TypeKindSet
	// TypeKindSymbol is an opaque member of a symbol set.
	TypeKindSymbol
	// TypeKindOptional is a value that may be nil.
	TypeKindOptional
	// TypeKindUnion is one of several alternatives.
	TypeKindUnion
	// TypeKindFunction is a function value called with a dot.
	TypeKindFunction
	// TypeKindList is a one-based list with a declared element type.
	TypeKindList
	// TypeKindLiteral is one exact Lua string value.
	TypeKindLiteral
	// TypeKindDynamic accepts any non-nil Lua value.
	TypeKindDynamic
	// TypeKindKey is a string parameter naming a key in a document.
	TypeKindKey
	// TypeKindValueOf depends on a key parameter in the same signature.
	TypeKindValueOf
)

// Type is a profile type expression. Exactly one field is set.
//
// In JSON a primitive or named type is a string and every other form is an
// object with a single key: {"set":"items"}, {"symbol":"items"}, {"literal":"ready"},
// {"optional":"Player"}, {"union":["integer","string"]}, {"list":"Player"},
// {"dynamic":true}, {"key":"private"}, {"value_of":"name"} or
// {"function":{"params":[],"returns":["boolean"]}}.
type Type struct {
	// Name is a primitive type name or the name of a declared object type.
	Name string
	// Set names the symbol set whose namespace this value is.
	Set string
	// Symbol names the symbol set this value is an opaque member of. A symbol
	// is distinct from a string and from members of every other set.
	Symbol string
	// Optional is the type of a value that may also be nil.
	Optional *Type
	// Union lists at least two distinct alternatives.
	Union []Type
	// Function is the signature of a function value.
	Function *Signature
	// List is the element type of a one-based list, which may be empty.
	List *Type
	// Literal holds an exact UTF-8 string, including the empty string.
	Literal *string
	// Dynamic admits any non-nil value. Wrap it in Optional to admit nil.
	Dynamic bool
	// Key names a key set for a required string parameter.
	Key string
	// ValueOf names the earlier key parameter that selects this type.
	ValueOf string
}

// NamedType returns the primitive or named object type called name.
func NamedType(name string) Type { return Type{Name: name} }

// SetType returns the namespace type of the symbol set called set.
func SetType(set string) Type { return Type{Set: set} }

// SymbolType returns the type of an opaque member of the symbol set called set.
func SymbolType(set string) Type { return Type{Symbol: set} }

// LiteralType returns the type of the exact Lua string value. Use UnionType
// with several literal types to declare a finite set of allowed strings.
func LiteralType(value string) Type { return Type{Literal: &value} }

// DynamicType accepts any non-nil Lua value. OptionalType(DynamicType())
// also accepts nil.
func DynamicType() Type { return Type{Dynamic: true} }

// KeyType declares a required string parameter selecting a key in set.
func KeyType(set string) Type { return Type{Key: set} }

// ValueOfType declares a parameter or result whose type the named key
// parameter selects. Use OptionalType around it to admit nil at this slot.
func ValueOfType(parameter string) Type { return Type{ValueOf: parameter} }

// OptionalType returns the type of a value that is either element or nil.
func OptionalType(element Type) Type { return Type{Optional: &element} }

// UnionType returns the type of a value that is one of alternatives.
func UnionType(alternatives ...Type) Type { return Type{Union: alternatives} }

// FunctionType returns the type of a function value with the given signature.
func FunctionType(signature Signature) Type { return Type{Function: &signature} }

// ListType returns the type of a one-based list of element values.
func ListType(element Type) Type { return Type{List: &element} }

// Kind reports which form the type takes, or TypeKindInvalid when it sets no
// form or more than one.
func (expression Type) Kind() TypeKind {
	kind := TypeKindInvalid
	forms := 0
	if expression.Name != "" {
		kind = TypeKindNamed
		forms++
	}
	if expression.Set != "" {
		kind = TypeKindSet
		forms++
	}
	if expression.Symbol != "" {
		kind = TypeKindSymbol
		forms++
	}
	if expression.Literal != nil {
		kind = TypeKindLiteral
		forms++
	}
	if expression.Dynamic {
		kind = TypeKindDynamic
		forms++
	}
	if expression.Key != "" {
		kind = TypeKindKey
		forms++
	}
	if expression.ValueOf != "" {
		kind = TypeKindValueOf
		forms++
	}
	if expression.Optional != nil {
		kind = TypeKindOptional
		forms++
	}
	if expression.Union != nil {
		kind = TypeKindUnion
		forms++
	}
	if expression.Function != nil {
		kind = TypeKindFunction
		forms++
	}
	if expression.List != nil {
		kind = TypeKindList
		forms++
	}
	if forms != 1 {
		return TypeKindInvalid
	}
	return kind
}

// String renders the type in a compact form for messages. Two valid types are
// the same type exactly when their renderings are equal.
func (expression Type) String() string {
	var builder strings.Builder
	expression.render(&builder, 0)
	return builder.String()
}

func (expression Type) render(builder *strings.Builder, depth int) {
	if depth > MaxNestingDepth {
		builder.WriteString("...")
		return
	}
	switch expression.Kind() {
	case TypeKindNamed:
		builder.WriteString(expression.Name)
	case TypeKindSet:
		builder.WriteString("set(" + strconv.Quote(expression.Set) + ")")
	case TypeKindSymbol:
		builder.WriteString("symbol(" + strconv.Quote(expression.Symbol) + ")")
	case TypeKindLiteral:
		luastrings.WriteQuoted(builder, *expression.Literal, '"')
	case TypeKindDynamic:
		builder.WriteString("dynamic()")
	case TypeKindKey:
		builder.WriteString("key(" + strconv.Quote(expression.Key) + ")")
	case TypeKindValueOf:
		builder.WriteString("value_of(" + strconv.Quote(expression.ValueOf) + ")")
	case TypeKindOptional:
		builder.WriteString("optional(")
		expression.Optional.render(builder, depth+1)
		builder.WriteString(")")
	case TypeKindUnion:
		builder.WriteString("union(")
		for index, alternative := range expression.Union {
			if index > 0 {
				builder.WriteString(", ")
			}
			alternative.render(builder, depth+1)
		}
		builder.WriteString(")")
	case TypeKindList:
		builder.WriteString("list(")
		expression.List.render(builder, depth+1)
		builder.WriteString(")")
	case TypeKindFunction:
		builder.WriteString("function(")
		for index, parameter := range expression.Function.Params {
			if index > 0 {
				builder.WriteString(", ")
			}
			builder.WriteString(parameter.Name)
			switch {
			case parameter.Variadic:
				builder.WriteString("...")
			case parameter.Optional:
				builder.WriteString("?")
			}
			builder.WriteString(": ")
			parameter.Type.render(builder, depth+1)
		}
		builder.WriteString(") -> (")
		for index, result := range expression.Function.Returns {
			if index > 0 {
				builder.WriteString(", ")
			}
			result.render(builder, depth+1)
		}
		builder.WriteString(")")
	default:
		builder.WriteString("<invalid>")
	}
}

// MarshalJSON encodes the type in its profile form. It fails for a Type that
// does not take exactly one form.
func (expression Type) MarshalJSON() ([]byte, error) {
	switch expression.Kind() {
	case TypeKindNamed:
		return json.Marshal(expression.Name)
	case TypeKindSet:
		return json.Marshal(map[string]string{"set": expression.Set})
	case TypeKindSymbol:
		return json.Marshal(map[string]string{"symbol": expression.Symbol})
	case TypeKindLiteral:
		return json.Marshal(map[string]string{"literal": *expression.Literal})
	case TypeKindDynamic:
		return json.Marshal(map[string]bool{"dynamic": true})
	case TypeKindKey:
		return json.Marshal(map[string]string{"key": expression.Key})
	case TypeKindValueOf:
		return json.Marshal(map[string]string{"value_of": expression.ValueOf})
	case TypeKindOptional:
		return json.Marshal(map[string]*Type{"optional": expression.Optional})
	case TypeKindUnion:
		return json.Marshal(map[string][]Type{"union": expression.Union})
	case TypeKindList:
		return json.Marshal(map[string]*Type{"list": expression.List})
	case TypeKindFunction:
		return json.Marshal(map[string]*Signature{"function": expression.Function})
	default:
		return nil, &ValidationError{Document: "type", Path: rootPath, Reason: invalidTypeFormReason}
	}
}

const typeForms = "set, symbol, literal, dynamic, key, value_of, optional, union, list or function"
const invalidTypeFormReason = "a type must set exactly one of a name, " + typeForms

// Signature is the ordered parameters and results of a function value.
type Signature struct {
	Params  []Parameter `json:"params"`
	Returns []Type      `json:"returns"`
}

// MarshalJSON always writes both lists, because an empty list is a statement
// about arity rather than an omission.
func (signature Signature) MarshalJSON() ([]byte, error) {
	type encoded Signature
	return json.Marshal(encoded{
		Params:  presentParameters(signature.Params),
		Returns: presentTypes(signature.Returns),
	})
}

// Parameter is one named, typed parameter of a method, function or entry.
//
// Optional marks a trailing argument the caller may omit; it is independent of
// whether the type admits nil. Variadic marks a final parameter that accepts
// any number of further arguments of its type.
type Parameter struct {
	Name     string `json:"name"`
	Type     Type   `json:"type"`
	Optional bool   `json:"optional,omitempty"`
	Variadic bool   `json:"variadic,omitempty"`
}

func presentParameters(parameters []Parameter) []Parameter {
	if parameters == nil {
		return []Parameter{}
	}
	return parameters
}

func presentTypes(types []Type) []Type {
	if types == nil {
		return []Type{}
	}
	return types
}

// cloneType copies a type so the copy shares no memory with the original.
// Callers copy only validated types, which are finite. The cut at
// MaxNestingDepth is a second guard against recursing forever on a cyclic Go
// value.
func cloneType(expression Type) Type {
	return cloneTypeAt(expression, 0)
}

func cloneTypeAt(expression Type, depth int) Type {
	if depth > MaxNestingDepth {
		return Type{}
	}
	clone := expression
	if expression.Literal != nil {
		clone.Literal = new(*expression.Literal)
	}
	if expression.Optional != nil {
		element := cloneTypeAt(*expression.Optional, depth+1)
		clone.Optional = &element
	}
	if expression.List != nil {
		element := cloneTypeAt(*expression.List, depth+1)
		clone.List = &element
	}
	if expression.Union != nil {
		clone.Union = cloneTypesAt(expression.Union, depth+1)
	}
	if expression.Function != nil {
		signature := Signature{
			Params:  cloneParametersAt(expression.Function.Params, depth+1),
			Returns: cloneTypesAt(expression.Function.Returns, depth+1),
		}
		clone.Function = &signature
	}
	return clone
}

func cloneTypes(types []Type) []Type {
	return cloneTypesAt(types, 0)
}

func cloneTypesAt(types []Type, depth int) []Type {
	if types == nil {
		return nil
	}
	clones := make([]Type, len(types))
	for index, expression := range types {
		clones[index] = cloneTypeAt(expression, depth)
	}
	return clones
}

func cloneParameters(parameters []Parameter) []Parameter {
	return cloneParametersAt(parameters, 0)
}

func cloneParametersAt(parameters []Parameter, depth int) []Parameter {
	if parameters == nil {
		return nil
	}
	clones := make([]Parameter, len(parameters))
	for index, parameter := range parameters {
		clones[index] = parameter
		clones[index].Type = cloneTypeAt(parameter.Type, depth)
	}
	return clones
}

func (reader decoder) typeExpression(node *jsonNode, path string) (Type, error) {
	if node.kind == jsonString {
		return Type{Name: node.text}, nil
	}
	if node.kind != jsonObject {
		return Type{}, reader.fail(path, "a type must be a type name or an object with a single key")
	}
	if len(node.members) != 1 {
		return Type{}, reader.fail(path, "a type object must have exactly one of "+typeForms)
	}
	member := node.members[0]
	valuePath := memberPath(path, member.key)
	switch member.key {
	case "set":
		name, err := reader.text(member.value, valuePath)
		return Type{Set: name}, err
	case "symbol":
		name, err := reader.text(member.value, valuePath)
		return Type{Symbol: name}, err
	case "literal":
		value, err := reader.text(member.value, valuePath)
		return LiteralType(value), err
	case "dynamic":
		if value, err := reader.boolean(member.value, valuePath); err != nil {
			return Type{}, err
		} else if !value {
			return Type{}, reader.fail(valuePath, "dynamic must be true")
		}
		return DynamicType(), nil
	case "key", "value_of":
		name, err := reader.text(member.value, valuePath)
		if err != nil {
			return Type{}, err
		}
		if name == "" {
			return Type{}, reader.fail(valuePath, "a reference must not be empty")
		}
		if member.key == "key" {
			return KeyType(name), nil
		}
		return ValueOfType(name), nil
	case "optional":
		element, err := reader.typeExpression(member.value, valuePath)
		if err != nil {
			return Type{}, err
		}
		return Type{Optional: &element}, nil
	case "list":
		element, err := reader.typeExpression(member.value, valuePath)
		if err != nil {
			return Type{}, err
		}
		return ListType(element), nil
	case "union":
		alternatives, err := reader.typeList(member.value, valuePath)
		if err != nil {
			return Type{}, err
		}
		return Type{Union: alternatives}, nil
	case "function":
		members, err := reader.object(member.value, valuePath, "params", "returns")
		if err != nil {
			return Type{}, err
		}
		signature, err := reader.signature(members, valuePath)
		if err != nil {
			return Type{}, err
		}
		return Type{Function: &signature}, nil
	default:
		return Type{}, reader.fail(valuePath, "unknown type form; expected "+typeForms)
	}
}

// typeList always returns a non-nil slice so that a decoded empty list stays
// distinguishable from an absent one.
func (reader decoder) typeList(node *jsonNode, path string) ([]Type, error) {
	if err := reader.expect(node, path, jsonArray); err != nil {
		return nil, err
	}
	types := make([]Type, 0, len(node.elements))
	for index, element := range node.elements {
		expression, err := reader.typeExpression(element, elementPath(path, index))
		if err != nil {
			return nil, err
		}
		types = append(types, expression)
	}
	return types, nil
}

func (reader decoder) signature(members map[string]*jsonNode, path string) (Signature, error) {
	var signature Signature
	if node, ok := members["params"]; ok {
		parameters, err := reader.parameters(node, memberPath(path, "params"))
		if err != nil {
			return Signature{}, err
		}
		signature.Params = parameters
	}
	if node, ok := members["returns"]; ok {
		results, err := reader.typeList(node, memberPath(path, "returns"))
		if err != nil {
			return Signature{}, err
		}
		signature.Returns = results
	}
	return signature, nil
}

func (reader decoder) parameters(node *jsonNode, path string) ([]Parameter, error) {
	if err := reader.expect(node, path, jsonArray); err != nil {
		return nil, err
	}
	parameters := make([]Parameter, 0, len(node.elements))
	for index, element := range node.elements {
		parameterPath := elementPath(path, index)
		members, err := reader.object(element, parameterPath, "name", "type", "optional", "variadic")
		if err != nil {
			return nil, err
		}
		var parameter Parameter
		if parameter.Name, err = reader.requiredText(members, parameterPath, "name"); err != nil {
			return nil, err
		}
		if parameter.Type, err = reader.requiredType(members, parameterPath); err != nil {
			return nil, err
		}
		if parameter.Optional, err = reader.optionalBoolean(members, parameterPath, "optional"); err != nil {
			return nil, err
		}
		if parameter.Variadic, err = reader.optionalBoolean(members, parameterPath, "variadic"); err != nil {
			return nil, err
		}
		parameters = append(parameters, parameter)
	}
	return parameters, nil
}

func (reader decoder) requiredText(members map[string]*jsonNode, parent, key string) (string, error) {
	node, ok := members[key]
	if !ok {
		return "", reader.fail(memberPath(parent, key), "required field is missing")
	}
	return reader.text(node, memberPath(parent, key))
}

func (reader decoder) requiredType(members map[string]*jsonNode, parent string) (Type, error) {
	node, ok := members["type"]
	if !ok {
		return Type{}, reader.fail(memberPath(parent, "type"), "required field is missing")
	}
	return reader.typeExpression(node, memberPath(parent, "type"))
}

// UnmarshalJSON decodes a type with the same strict rules as the profile
// reader. References are checked when the enclosing profile is validated.
func (expression *Type) UnmarshalJSON(data []byte) error {
	root, err := parseStrictJSON("type", data, MaxProfileBytes)
	if err != nil {
		return err
	}
	decoded, err := decoder{document: "type"}.typeExpression(root, rootPath)
	if err != nil {
		return err
	}
	*expression = decoded
	return nil
}
