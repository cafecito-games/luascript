package analysis

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

const hostSurfaceDocument = "host surface"

// ProfileFromHostSurface converts the declarations of a [luascript.HostSurface]
// that version 1 can represent exactly into a fresh profile. It is an explicit,
// opt-in bridge for hosts that already describe their API for the LuaLS
// renderer. A typed [Profile] authored directly remains the authoritative
// interface, and the only one that can state symbol sets, availability
// conditions, effects, compile options, sandbox exclusions and entry contracts.
// None of those are inferred here.
//
// The convertible subset is:
//
//   - A global field becomes a global of its type. A global function becomes a
//     global of function type.
//   - A handle becomes an object type named by the handle name. Its fields
//     become fields, its Methods become colon methods with an implicit self,
//     and its Functions become function-typed fields called with a dot.
//   - A type is written as exactly one of the primitive names nil, boolean,
//     integer, number or string, or the name of a handle of the same surface.
//     Handles may refer to each other and to themselves in any order.
//   - An optional field, a nullable parameter and a nullable return wrap their
//     type in an optional type. An optional parameter may be omitted by the
//     caller, independently of whether it is nullable. Returns keep their
//     order.
//   - The description of a field or function becomes its documentation.
//
// Everything else is rejected rather than approximated: an empty type, any,
// table, lists, maps, unions, literals, function type strings, a trailing "?",
// aliases such as int or bool, enums, inline record fields, dotted function
// names, index types, class name overrides, and descriptions or return names
// that a profile has nowhere to keep. A handle that carries a live
// [luascript.HandleType] must declare, under Methods or Functions, exactly the
// methods the live type registers. No type is ever widened and no declaration
// is ever dropped.
//
// On failure the result is the zero Profile and a *ValidationError whose
// Document is "host surface" and whose Path locates the offending value in the
// surface, using its JSON field names and "handle_type" for the live handle
// type: for example $.handles[1].methods[0].params[2].type. Handle names are
// checked first, then fields, functions, handle members and enums in input
// order, so the same surface always reports the same first defect. The
// assembled profile is validated before it is returned. A defect that only
// that validation can see, such as exceeding [MaxTypeExpressions], is reported
// against the profile instead.
//
// The surface is only read: no callback is invoked, and the returned profile
// shares no memory with it. Callers that enrich the profile must pass the
// result to [ValidateProfile] again, which is also how they obtain the
// [ValidatedProfile] that analysis consumes.
func ProfileFromHostSurface(surface luascript.HostSurface) (Profile, error) {
	conversion := &surfaceConversion{
		live:    LiveCatalog(),
		handles: make(map[string]struct{}, len(surface.Handles)),
		enums:   make(map[string]struct{}, len(surface.Enums)),
	}
	profile, err := conversion.run(surface)
	if err != nil {
		return Profile{}, err
	}
	if _, err := ValidateProfile(profile); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

// surfaceConversion holds the names a type string may refer to. They are all
// registered before any reference is resolved, which is what lets handles
// refer forward and to themselves.
type surfaceConversion struct {
	live    *Catalog
	handles map[string]struct{}
	enums   map[string]struct{}
}

func (conversion *surfaceConversion) fail(path, reason string) error {
	return &ValidationError{Document: hostSurfaceDocument, Path: path, Reason: reason}
}

func (conversion *surfaceConversion) run(surface luascript.HostSurface) (Profile, error) {
	handlesPath := memberPath(rootPath, "handles")
	handleNames := make([]string, len(surface.Handles))
	for index, handle := range surface.Handles {
		name, err := conversion.handleName(handle, elementPath(handlesPath, index))
		if err != nil {
			return Profile{}, err
		}
		handleNames[index] = name
		conversion.handles[name] = struct{}{}
	}
	for _, enum := range surface.Enums {
		conversion.enums[enum.Name] = struct{}{}
	}

	profile := Profile{SchemaVersion: ProfileSchemaVersion}

	fieldsPath := memberPath(rootPath, "fields")
	for index, field := range surface.Fields {
		path := elementPath(fieldsPath, index)
		if err := conversion.globalName(field.Name, path, profile.Globals); err != nil {
			return Profile{}, err
		}
		converted, err := conversion.field(field, path)
		if err != nil {
			return Profile{}, err
		}
		profile.Globals = withEntry(profile.Globals, field.Name, Global(converted))
	}

	functionsPath := memberPath(rootPath, "functions")
	for index, function := range surface.Functions {
		path := elementPath(functionsPath, index)
		if err := conversion.undotted(function.Name, path); err != nil {
			return Profile{}, err
		}
		if err := conversion.globalName(function.Name, path, profile.Globals); err != nil {
			return Profile{}, err
		}
		signature, err := conversion.signature(function, path, false)
		if err != nil {
			return Profile{}, err
		}
		profile.Globals = withEntry(profile.Globals, function.Name, Global{
			Type:          FunctionType(signature),
			Documentation: function.Description,
		})
	}

	for index, handle := range surface.Handles {
		definition, err := conversion.handle(handle, handleNames[index], elementPath(handlesPath, index))
		if err != nil {
			return Profile{}, err
		}
		profile.Types = withEntry(profile.Types, handleNames[index], definition)
	}

	// A reference to an enum is reported where it is written. Only a surface
	// whose enums nothing refers to reaches this point.
	if len(surface.Enums) > 0 {
		return Profile{}, conversion.fail(elementPath(memberPath(rootPath, "enums"), 0),
			"a string enum has no version 1 counterpart and is never converted to a symbol set; remove it or author the profile directly")
	}
	return profile, nil
}

func withEntry[V any](values map[string]V, name string, value V) map[string]V {
	if values == nil {
		values = make(map[string]V)
	}
	values[name] = value
	return values
}

// handleName decides the type name a handle declares without looking at its
// members, so that every name is known before any reference is resolved.
func (conversion *surfaceConversion) handleName(handle luascript.SurfaceHandle, path string) (string, error) {
	namePath := memberPath(path, "name")
	name := handle.Name
	if handle.HandleType != nil {
		liveName := handle.HandleType.Name()
		if name != "" && name != liveName {
			return "", conversion.fail(namePath, "handle name "+strconv.Quote(name)+" does not match the live handle type "+strconv.Quote(liveName))
		}
		if name == "" {
			// The live type supplies the name, so a defect in it is the live
			// type's rather than that of the field the host left empty.
			namePath = memberPath(path, "handle_type")
		}
		name = liveName
	}
	if name == "" {
		return "", conversion.fail(namePath, "a handle must be named to become a profile type")
	}
	if reason := identifierDefect(name, false); reason != "" {
		return "", conversion.fail(namePath, "type name "+strconv.Quote(name)+" "+reason)
	}
	if IsPrimitiveType(name) {
		return "", conversion.fail(namePath, "type name conflicts with the primitive type "+strconv.Quote(name))
	}
	if _, duplicate := conversion.handles[name]; duplicate {
		return "", conversion.fail(namePath, "duplicate type "+strconv.Quote(name))
	}
	if handle.ClassName != "" && handle.ClassName != name {
		return "", conversion.fail(memberPath(path, "class_name"),
			"class name "+strconv.Quote(handle.ClassName)+" renames the LuaLS class only; a profile type is named by its handle name "+strconv.Quote(name))
	}
	return name, nil
}

func (conversion *surfaceConversion) globalName(name, path string, declared map[string]Global) error {
	namePath := memberPath(path, "name")
	if reason := identifierDefect(name, false); reason != "" {
		return conversion.fail(namePath, "global name "+strconv.Quote(name)+" "+reason)
	}
	if _, isLive := conversion.live.Lookup(name); isLive {
		return conversion.fail(namePath, "conflicts with the sandbox global "+strconv.Quote(name))
	}
	if _, duplicate := declared[name]; duplicate {
		return conversion.fail(namePath, "duplicate global "+strconv.Quote(name))
	}
	return nil
}

// undotted rejects the dotted names the LuaLS renderer attaches to inline
// records, which a profile can only express as members of a named type.
func (conversion *surfaceConversion) undotted(name, path string) error {
	if strings.Contains(name, ".") {
		return conversion.fail(memberPath(path, "name"),
			"dotted function name "+strconv.Quote(name)+" attaches to an inline record; declare the function on a named handle and give the parent field that handle's type")
	}
	return nil
}

func (conversion *surfaceConversion) field(field luascript.SurfaceField, path string) (Field, error) {
	if field.ClassName != "" {
		return Field{}, conversion.fail(memberPath(path, "class_name"), inlineRecordReason)
	}
	if len(field.Fields) > 0 {
		return Field{}, conversion.fail(memberPath(path, "fields"), inlineRecordReason)
	}
	if len(field.ElementFields) > 0 {
		return Field{}, conversion.fail(memberPath(path, "element_fields"), listReason)
	}
	expression, err := conversion.typeReference(field.Type, memberPath(path, "type"))
	if err != nil {
		return Field{}, err
	}
	if field.Optional {
		expression = OptionalType(expression)
	}
	return Field{Type: expression, Documentation: field.Description}, nil
}

func (conversion *surfaceConversion) handle(handle luascript.SurfaceHandle, name, path string) (TypeDefinition, error) {
	if handle.Description != "" {
		return TypeDefinition{}, conversion.fail(memberPath(path, "description"),
			"a profile type carries no documentation; remove the description or author the profile directly")
	}
	if handle.IndexType != "" {
		return TypeDefinition{}, conversion.fail(memberPath(path, "index_type"),
			"host surface handle indexing is unsupported by conversion; declare each field by name")
	}

	var definition TypeDefinition
	fieldsPath := memberPath(path, "fields")
	for index, field := range handle.Fields {
		fieldPath := elementPath(fieldsPath, index)
		if err := conversion.fieldName(field.Name, fieldPath, definition); err != nil {
			return TypeDefinition{}, err
		}
		converted, err := conversion.field(field, fieldPath)
		if err != nil {
			return TypeDefinition{}, err
		}
		definition.Fields = withEntry(definition.Fields, field.Name, converted)
	}

	var liveMethods []string
	if handle.HandleType != nil {
		liveMethods = handle.HandleType.MethodNames()
	}

	methodsPath := memberPath(path, "methods")
	for index, method := range handle.Methods {
		methodPath := elementPath(methodsPath, index)
		namePath := memberPath(methodPath, "name")
		if reason := identifierDefect(method.Name, false); reason != "" {
			return TypeDefinition{}, conversion.fail(namePath, "method name "+strconv.Quote(method.Name)+" "+reason)
		}
		if _, duplicate := definition.Methods[method.Name]; duplicate {
			return TypeDefinition{}, conversion.fail(namePath, "duplicate method "+strconv.Quote(method.Name))
		}
		if _, conflict := definition.Fields[method.Name]; conflict {
			return TypeDefinition{}, conversion.fail(namePath, "conflicts with the field "+strconv.Quote(method.Name)+" of the same type")
		}
		if handle.HandleType != nil && !slices.Contains(liveMethods, method.Name) {
			return TypeDefinition{}, conversion.fail(namePath, strconv.Quote(method.Name)+" is not a method of the live handle type "+strconv.Quote(name))
		}
		signature, err := conversion.signature(method, methodPath, true)
		if err != nil {
			return TypeDefinition{}, err
		}
		definition.Methods = withEntry(definition.Methods, method.Name, Method{
			Params:        signature.Params,
			Returns:       signature.Returns,
			Documentation: method.Description,
		})
	}

	functionsPath := memberPath(path, "functions")
	functions := make(map[string]struct{}, len(handle.Functions))
	for index, function := range handle.Functions {
		functionPath := elementPath(functionsPath, index)
		if err := conversion.undotted(function.Name, functionPath); err != nil {
			return TypeDefinition{}, err
		}
		if err := conversion.fieldName(function.Name, functionPath, definition); err != nil {
			return TypeDefinition{}, err
		}
		// A dot function the live type does not register could only come from
		// an index callback, which is not visible here and so cannot be verified.
		if handle.HandleType != nil && !slices.Contains(liveMethods, function.Name) {
			return TypeDefinition{}, conversion.fail(memberPath(functionPath, "name"), strconv.Quote(function.Name)+" is not a method of the live handle type "+strconv.Quote(name))
		}
		functions[function.Name] = struct{}{}
		signature, err := conversion.signature(function, functionPath, false)
		if err != nil {
			return TypeDefinition{}, err
		}
		definition.Fields = withEntry(definition.Fields, function.Name, Field{
			Type:          FunctionType(signature),
			Documentation: function.Description,
		})
	}

	// Rendering gives an undeclared live method an untyped signature. A
	// profile has no untyped form, so the method would otherwise vanish.
	for _, liveMethod := range liveMethods {
		_, isMethod := definition.Methods[liveMethod]
		_, isFunction := functions[liveMethod]
		if !isMethod && !isFunction {
			return TypeDefinition{}, conversion.fail(memberPath(path, "handle_type"),
				"live method "+strconv.Quote(liveMethod)+" has no typed declaration; declare it under methods or functions")
		}
	}
	return definition, nil
}

// fieldName checks a name that becomes a dot field of definition.
func (conversion *surfaceConversion) fieldName(name, path string, definition TypeDefinition) error {
	namePath := memberPath(path, "name")
	if reason := identifierDefect(name, false); reason != "" {
		return conversion.fail(namePath, "field name "+strconv.Quote(name)+" "+reason)
	}
	if _, duplicate := definition.Fields[name]; duplicate {
		return conversion.fail(namePath, "duplicate field "+strconv.Quote(name))
	}
	if _, conflict := definition.Methods[name]; conflict {
		return conversion.fail(namePath, "conflicts with the method "+strconv.Quote(name)+" of the same type")
	}
	return nil
}

func (conversion *surfaceConversion) signature(function luascript.SurfaceFunction, path string, implicitReceiver bool) (Signature, error) {
	var signature Signature
	parametersPath := memberPath(path, "params")
	seen := make(map[string]struct{}, len(function.Params))
	optionalSeen := false
	for index, parameter := range function.Params {
		parameterPath := elementPath(parametersPath, index)
		namePath := memberPath(parameterPath, "name")
		if parameter.Variadic && parameter.Name == "" {
			return Signature{}, conversion.fail(namePath, "a variadic parameter needs a name in a profile; the LuaLS renderer ignores it")
		}
		if reason := identifierDefect(parameter.Name, false); reason != "" {
			return Signature{}, conversion.fail(namePath, "parameter name "+strconv.Quote(parameter.Name)+" "+reason)
		}
		if implicitReceiver && parameter.Name == "self" {
			return Signature{}, conversion.fail(namePath, "a method receives self implicitly; remove the explicit self parameter or declare a dot function under functions")
		}
		if _, duplicate := seen[parameter.Name]; duplicate {
			return Signature{}, conversion.fail(namePath, "duplicate parameter "+strconv.Quote(parameter.Name))
		}
		seen[parameter.Name] = struct{}{}
		switch {
		case parameter.Variadic && parameter.Optional:
			return Signature{}, conversion.fail(parameterPath, "a variadic parameter must not also be optional")
		case parameter.Variadic && index != len(function.Params)-1:
			return Signature{}, conversion.fail(memberPath(parameterPath, "variadic"), "only the final parameter may be variadic")
		case optionalSeen && !parameter.Optional && !parameter.Variadic:
			return Signature{}, conversion.fail(parameterPath, "a required parameter must not follow an optional one")
		}
		optionalSeen = optionalSeen || parameter.Optional
		if parameter.Description != "" {
			return Signature{}, conversion.fail(memberPath(parameterPath, "description"),
				"a profile parameter carries no documentation; move it into the function description")
		}
		expression, err := conversion.typeReference(parameter.Type, memberPath(parameterPath, "type"))
		if err != nil {
			return Signature{}, err
		}
		if parameter.Nullable {
			expression = OptionalType(expression)
		}
		signature.Params = append(signature.Params, Parameter{
			Name:     parameter.Name,
			Type:     expression,
			Optional: parameter.Optional,
			Variadic: parameter.Variadic,
		})
	}

	resultsPath := memberPath(path, "returns")
	for index, result := range function.Returns {
		resultPath := elementPath(resultsPath, index)
		switch {
		case result.Name != "":
			return Signature{}, conversion.fail(memberPath(resultPath, "name"),
				"a profile return is a type without a name; remove the name")
		case result.Description != "":
			return Signature{}, conversion.fail(memberPath(resultPath, "description"),
				"a profile return carries no documentation; move it into the function description")
		case result.ClassName != "":
			return Signature{}, conversion.fail(memberPath(resultPath, "class_name"), inlineRecordReason)
		case len(result.Fields) > 0:
			return Signature{}, conversion.fail(memberPath(resultPath, "fields"), inlineRecordReason)
		case len(result.ElementFields) > 0:
			return Signature{}, conversion.fail(memberPath(resultPath, "element_fields"), listReason)
		}
		expression, err := conversion.typeReference(result.Type, memberPath(resultPath, "type"))
		if err != nil {
			return Signature{}, err
		}
		if result.Nullable {
			expression = OptionalType(expression)
		}
		signature.Returns = append(signature.Returns, expression)
	}
	return signature, nil
}

const (
	inlineRecordReason = "an inline record has no named profile type; declare it as a handle and refer to that handle by name"
	listReason         = "host surface lists are unsupported by conversion; declare the list in the profile"
	mapReason          = "a map has no version 1 counterpart"
)

// typeReference accepts a type string only when it is exactly a primitive
// name or a declared handle name. It never parses a type expression: the
// checks after the two exact matches only choose which reason to report.
func (conversion *surfaceConversion) typeReference(text, path string) (Type, error) {
	if IsPrimitiveType(text) {
		return NamedType(text), nil
	}
	if _, declared := conversion.handles[text]; declared {
		return NamedType(text), nil
	}
	return Type{}, conversion.fail(path, conversion.unsupportedTypeReason(text))
}

func (conversion *surfaceConversion) unsupportedTypeReason(text string) string {
	quoted := strconv.Quote(text)
	trimmed := strings.TrimSpace(text)
	lowered := strings.ToLower(trimmed)
	if trimmed == "" {
		return "a type is required; an untyped declaration is never widened to any"
	}
	if _, isEnum := conversion.enums[trimmed]; isEnum {
		return "type " + quoted + " refers to a string enum, which has no version 1 counterpart and is never converted to a symbol set"
	}
	if canonical, ok := primitiveAliases[lowered]; ok {
		return "type " + quoted + " is not an exact primitive name; write " + strconv.Quote(canonical)
	}
	switch {
	case trimmed != text:
		return "type " + quoted + " has surrounding whitespace; write the exact name"
	case strings.ContainsAny(trimmed, `"'`):
		return "type " + quoted + " is a literal, which has no version 1 counterpart"
	case strings.HasPrefix(lowered, "fun("), lowered == "function", lowered == "func":
		return "type " + quoted + " is a function type string; declare the function with typed params and returns instead"
	case strings.Contains(trimmed, "|"):
		return "type " + quoted + " is a union, which is not converted; use the nullable flag for nil or author the profile directly"
	case strings.HasSuffix(trimmed, "?"):
		return "type " + quoted + " marks nil with \"?\"; use the optional or nullable flag with the exact type name"
	case strings.HasPrefix(trimmed, "[]"), strings.HasSuffix(trimmed, "[]"),
		strings.HasPrefix(lowered, "list<"), strings.HasPrefix(lowered, "array<"):
		return "type " + quoted + ": " + listReason
	case strings.HasPrefix(lowered, "map<"), strings.HasPrefix(lowered, "map["), strings.HasPrefix(lowered, "table<"):
		return "type " + quoted + ": " + mapReason
	}
	switch lowered {
	case "any", "interface{}", "unknown", "value":
		return "type " + quoted + " accepts every value; a profile has no any type and nothing is widened to one"
	case "table", "object", "record", "userdata", "handle", "thread", "coroutine":
		return "type " + quoted + " is not a typed profile value; declare a handle and refer to it by name"
	}
	return "unresolved type reference " + quoted + "; expected nil, boolean, integer, number, string or the name of a declared handle"
}

// primitiveAliases maps the spellings the LuaLS renderer normalizes to the
// primitive a host most likely meant. They are suggested, never applied.
var primitiveAliases = map[string]string{
	"null": TypeNil, "void": TypeNil, "nil": TypeNil,
	"bool": TypeBoolean, "boolean": TypeBoolean,
	"int": TypeInteger, "int8": TypeInteger, "int16": TypeInteger, "int32": TypeInteger, "int64": TypeInteger,
	"uint": TypeInteger, "uint8": TypeInteger, "uint16": TypeInteger, "uint32": TypeInteger, "uint64": TypeInteger,
	"uintptr": TypeInteger, "byte": TypeInteger, "rune": TypeInteger, "integer": TypeInteger,
	"float": TypeNumber, "float32": TypeNumber, "float64": TypeNumber, "number": TypeNumber,
	"string": TypeString,
}
