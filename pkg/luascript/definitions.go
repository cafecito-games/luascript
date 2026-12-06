package luascript

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefinitionsOptions configures LuaLS (---@meta) output emitted by RenderDefinitions.
type DefinitionsOptions struct {
	// MetaName sets the optional module name emitted on the leading
	// ---@meta directive (for example "_" to emit "---@meta _").
	// When empty, bare "---@meta" is emitted.
	MetaName string
	// Header overrides the default comment lines emitted after ---@meta.
	// Lines without a leading "--" are prefixed with "-- ".
	Header []string
	// ClassPrefix is prepended to generated LuaLS class and alias names.
	// Dotted prefixes (including a trailing dot such as "MyHost.") are allowed.
	// Explicit ClassName overrides are emitted verbatim.
	ClassPrefix string
	// OmitMetaHeader suppresses the leading ---@meta directive and header
	// comments so the output can be appended to another meta file.
	OmitMetaHeader bool
}

// HostSurface describes host-injected Lua globals, functions, enums, and handle
// types to render as LuaLS (---@meta) type definitions.
type HostSurface struct {
	Fields    []SurfaceField    `json:"fields,omitempty"`
	Functions []SurfaceFunction `json:"functions,omitempty"`
	Enums     []SurfaceEnum     `json:"enums,omitempty"`
	Handles   []SurfaceHandle   `json:"handles,omitempty"`
}

// SurfaceEnum describes a string literal union rendered as a LuaLS ---@alias.
type SurfaceEnum struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Values      []string `json:"values"`
}

// SurfaceHandle describes an opaque host HandleType or non-global injected
// object rendered as a LuaLS class.
// When HandleType is provided in Go, its declared name (when Name is empty) and
// method set are merged automatically. Explicit Methods entries enrich those
// methods with typed signatures (including an implicit self parameter) and fail
// closed if they name a method absent from HandleType.
// Functions declares plain function-typed members (invoked with "." rather than
// ":") without an implicit self parameter; dotted names nest under Fields on
// the same handle.
type SurfaceHandle struct {
	Name        string            `json:"name,omitempty"`
	ClassName   string            `json:"class_name,omitempty"`
	Description string            `json:"description,omitempty"`
	IndexType   string            `json:"index_type,omitempty"`
	Fields      []SurfaceField    `json:"fields,omitempty"`
	Methods     []SurfaceFunction `json:"methods,omitempty"`
	Functions   []SurfaceFunction `json:"functions,omitempty"`
	HandleType  *HandleType       `json:"-"`
}

// SurfaceField describes a host global variable or nested record field.
// When Fields is non-empty on a non-list field, the field receives its own
// LuaLS class emitted before its enclosing class or global declaration.
// When ElementFields is non-empty (or Fields is non-empty on a list<table>
// field), an element class is emitted and the field types as `<ElementClass>[]`.
type SurfaceField struct {
	Name          string         `json:"name"`
	Type          string         `json:"type,omitempty"`
	Description   string         `json:"description,omitempty"`
	Optional      bool           `json:"optional,omitempty"`
	ClassName     string         `json:"class_name,omitempty"`
	Fields        []SurfaceField `json:"fields,omitempty"`
	ElementFields []SurfaceField `json:"element_fields,omitempty"`
}

// SurfaceFunction describes a host global function, dotted record method
// (such as "blackboard.custom.get"), or handle method.
type SurfaceFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Params      []SurfaceParam  `json:"params,omitempty"`
	Returns     []SurfaceReturn `json:"returns,omitempty"`
}

// SurfaceParam describes a single parameter of a host function or handle method.
// Optional marks an argument that may be omitted at the call site (rendered as
// `name?: T`). Nullable marks an argument that accepts nil (rendered with
// `| nil`); when both Optional and Nullable are true, both `?` and `| nil` are
// emitted.
type SurfaceParam struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
	Nullable    bool   `json:"nullable,omitempty"`
	Variadic    bool   `json:"variadic,omitempty"`
}

// SurfaceReturn describes a single return value of a host function or handle method.
// When Fields or ElementFields is non-empty, a dedicated LuaLS class is emitted
// before the referencing function or class.
type SurfaceReturn struct {
	Name          string         `json:"name,omitempty"`
	Type          string         `json:"type,omitempty"`
	Description   string         `json:"description,omitempty"`
	Nullable      bool           `json:"nullable,omitempty"`
	ClassName     string         `json:"class_name,omitempty"`
	Fields        []SurfaceField `json:"fields,omitempty"`
	ElementFields []SurfaceField `json:"element_fields,omitempty"`
}

// RenderDefinitions renders a deterministic LuaLS (---@meta) definition file
// describing the supplied HostSurface.
func RenderDefinitions(surface HostSurface, options DefinitionsOptions) ([]byte, error) {
	renderer := &definitionRenderer{
		options:     options,
		symbolTypes: make(map[string]string),
		claimedName: make(map[string]string),
		rootFields:  make(map[string]*recordNode),
		rootFuncs:   make(map[string]*functionSpec),
		handles:     make(map[string]*handleSpec),
		enums:       make(map[string]*enumSpec),
	}
	if err := renderer.build(surface); err != nil {
		return nil, err
	}
	return renderer.render()
}

type definitionRenderer struct {
	options     DefinitionsOptions
	symbolTypes map[string]string
	claimedName map[string]string
	rootFields  map[string]*recordNode
	rootFuncs   map[string]*functionSpec
	handles     map[string]*handleSpec
	enums       map[string]*enumSpec
}

type enumSpec struct {
	name        string
	aliasName   string
	description string
	values      []string
}

type handleSpec struct {
	name            string
	className       string
	description     string
	indexType       string
	hasStringIndex  bool
	hasIntegerIndex bool
	fields          map[string]*recordNode
	methods         map[string]*functionSpec
}

type recordNode struct {
	name          string
	typeExpr      string
	description   string
	optional      bool
	className     string
	isListElement bool
	children      map[string]*recordNode
	methods       map[string]*functionSpec
}

type functionSpec struct {
	name        string
	description string
	params      []SurfaceParam
	returns     []SurfaceReturn
	untyped     bool
	omitSelf    bool
}

type emittedClass struct {
	name        string
	description string
	fields      []emittedField
}

type emittedField struct {
	name        string
	isIndexer   bool
	optional    bool
	typeExpr    string
	description string
}

func (renderer *definitionRenderer) build(surface HostSurface) error {
	if renderer.options.MetaName != "" {
		if err := validateMetaName(renderer.options.MetaName); err != nil {
			return fmt.Errorf("luascript: invalid meta name %q: %w", renderer.options.MetaName, err)
		}
	}
	if renderer.options.ClassPrefix != "" {
		if err := validateClassPrefix(renderer.options.ClassPrefix); err != nil {
			return fmt.Errorf("luascript: invalid class prefix %q: %w", renderer.options.ClassPrefix, err)
		}
	}
	if err := renderer.registerEnums(surface.Enums); err != nil {
		return err
	}
	if err := renderer.registerHandles(surface.Handles); err != nil {
		return err
	}
	if err := renderer.registerRootFields(surface.Fields); err != nil {
		return err
	}
	if err := renderer.registerFunctions(surface.Functions); err != nil {
		return err
	}
	return renderer.validateShadowingConflicts()
}

func (renderer *definitionRenderer) claimTypeName(name, source string) error {
	if err := validateLuaTypeName(name); err != nil {
		return fmt.Errorf("luascript: invalid class or alias name %q (%s): %w", name, source, err)
	}
	if existing, exists := renderer.claimedName[name]; exists {
		return fmt.Errorf("luascript: duplicate LuaLS type name %q (used by %s and %s)", name, existing, source)
	}
	renderer.claimedName[name] = source
	return nil
}

func (renderer *definitionRenderer) uniqueInferredTypeName(base string) string {
	if _, exists := renderer.claimedName[base]; !exists {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := base + strconv.Itoa(suffix)
		if _, exists := renderer.claimedName[candidate]; !exists {
			return candidate
		}
	}
}

func (renderer *definitionRenderer) registerEnums(enums []SurfaceEnum) error {
	for _, item := range enums {
		if err := validateLuaTypeName(item.Name); err != nil {
			return fmt.Errorf("luascript: invalid enum name %q: %w", item.Name, err)
		}
		if _, exists := renderer.enums[item.Name]; exists {
			return fmt.Errorf("luascript: duplicate enum %q", item.Name)
		}
		if len(item.Values) == 0 {
			return fmt.Errorf("luascript: enum %q must declare at least one value", item.Name)
		}
		values := deduplicateSorted(item.Values)
		aliasName := renderer.options.ClassPrefix + toPascalCaseDotted(item.Name)
		if err := renderer.claimTypeName(aliasName, "enum "+item.Name); err != nil {
			return err
		}
		renderer.enums[item.Name] = &enumSpec{
			name:        item.Name,
			aliasName:   aliasName,
			description: item.Description,
			values:      values,
		}
		renderer.symbolTypes[item.Name] = aliasName
	}
	return nil
}

func (renderer *definitionRenderer) registerHandles(handles []SurfaceHandle) error {
	for _, item := range handles {
		name := item.Name
		if item.HandleType != nil {
			handleTypeName := item.HandleType.Name()
			if handleTypeName == "" {
				return errors.New("luascript: handle type name must not be empty")
			}
			if name == "" {
				name = handleTypeName
			} else if name != handleTypeName {
				return fmt.Errorf("luascript: handle name %q does not match HandleType %q", name, handleTypeName)
			}
		}
		if name == "" {
			return errors.New("luascript: handle name must not be empty")
		}
		if err := validateLuaTypeName(name); err != nil {
			return fmt.Errorf("luascript: invalid handle name %q: %w", name, err)
		}
		if _, exists := renderer.handles[name]; exists {
			return fmt.Errorf("luascript: duplicate handle %q", name)
		}
		className := item.ClassName
		if className == "" {
			className = renderer.options.ClassPrefix + toPascalCaseDotted(name)
		}
		if err := renderer.claimTypeName(className, "handle "+name); err != nil {
			return err
		}

		if err := validateTypeExpression(item.IndexType); err != nil {
			return fmt.Errorf("luascript: handle %q index_type: %w", name, err)
		}

		fields, err := buildRecordChildren(item.Fields, "handle "+name)
		if err != nil {
			return err
		}

		var runtimeMethods map[string]struct{}
		if item.HandleType != nil {
			runtimeMethods = make(map[string]struct{}, len(item.HandleType.methods))
			for _, runtimeMethod := range item.HandleType.methods {
				runtimeMethods[runtimeMethod.name] = struct{}{}
			}
		}

		methods := make(map[string]*functionSpec, len(item.Methods)+len(item.Functions))
		for _, method := range item.Methods {
			if item.HandleType != nil {
				if _, ok := runtimeMethods[method.Name]; !ok {
					return fmt.Errorf("luascript: method %q does not exist on handle type %q", method.Name, name)
				}
				if err := validateFunctionParamsAndReturns(method); err != nil {
					return fmt.Errorf("luascript: handle %q method %q: %w", name, method.Name, err)
				}
			} else {
				if strings.Contains(method.Name, ".") {
					return fmt.Errorf("luascript: handle %q method %q must not be dotted", name, method.Name)
				}
				if err := validateFunctionSignature(method, false); err != nil {
					return fmt.Errorf("luascript: handle %q method %q: %w", name, method.Name, err)
				}
			}
			if _, exists := methods[method.Name]; exists {
				return fmt.Errorf("luascript: handle %q has duplicate method %q", name, method.Name)
			}
			methods[method.Name] = &functionSpec{
				name:        method.Name,
				description: method.Description,
				params:      method.Params,
				returns:     method.Returns,
			}
		}

		for _, fn := range item.Functions {
			if strings.TrimSpace(fn.Name) == "" {
				return fmt.Errorf("luascript: handle %q: function name must not be empty", name)
			}
			parts := strings.Split(fn.Name, ".")
			if len(parts) == 1 {
				if item.HandleType != nil {
					if _, ok := runtimeMethods[fn.Name]; ok {
						if err := validateFunctionParamsAndReturns(fn); err != nil {
							return fmt.Errorf("luascript: handle %q function %q: %w", name, fn.Name, err)
						}
						if _, exists := methods[fn.Name]; exists {
							return fmt.Errorf("luascript: handle %q has duplicate function %q", name, fn.Name)
						}
						methods[fn.Name] = &functionSpec{
							name:        fn.Name,
							description: fn.Description,
							params:      fn.Params,
							returns:     fn.Returns,
							omitSelf:    true,
						}
						continue
					}
				}
				if err := validateFunctionSignature(fn, false); err != nil {
					return fmt.Errorf("luascript: handle %q function %q: %w", name, fn.Name, err)
				}
				if _, exists := methods[fn.Name]; exists {
					return fmt.Errorf("luascript: handle %q has duplicate function %q", name, fn.Name)
				}
				methods[fn.Name] = &functionSpec{
					name:        fn.Name,
					description: fn.Description,
					params:      fn.Params,
					returns:     fn.Returns,
					omitSelf:    true,
				}
				continue
			}
			if item.HandleType != nil {
				if _, isRuntime := runtimeMethods[fn.Name]; isRuntime {
					if !hasRecordParentPath(fields, parts) {
						if err := validateFunctionParamsAndReturns(fn); err != nil {
							return fmt.Errorf("luascript: handle %q function %q: %w", name, fn.Name, err)
						}
						if _, exists := methods[fn.Name]; exists {
							return fmt.Errorf("luascript: handle %q has duplicate function %q", name, fn.Name)
						}
						methods[fn.Name] = &functionSpec{
							name:        fn.Name,
							description: fn.Description,
							params:      fn.Params,
							returns:     fn.Returns,
							omitSelf:    true,
						}
						continue
					}
				}
			}
			if err := attachDottedFunction(fields, parts, fn, false); err != nil {
				return fmt.Errorf("luascript: handle %q: %w", name, err)
			}
		}

		var hasStringIndex, hasIntegerIndex bool
		if item.HandleType != nil {
			hasStringIndex = item.HandleType.index != nil
			hasIntegerIndex = item.HandleType.indexInt != nil
			for _, runtimeMethod := range item.HandleType.methods {
				if _, ok := methods[runtimeMethod.name]; !ok {
					methods[runtimeMethod.name] = &functionSpec{
						name:    runtimeMethod.name,
						untyped: true,
					}
				}
			}
		}

		renderer.handles[name] = &handleSpec{
			name:            name,
			className:       className,
			description:     item.Description,
			indexType:       item.IndexType,
			hasStringIndex:  hasStringIndex,
			hasIntegerIndex: hasIntegerIndex,
			fields:          fields,
			methods:         methods,
		}
		renderer.symbolTypes[name] = className
	}
	return nil
}

func (renderer *definitionRenderer) registerRootFields(fields []SurfaceField) error {
	for _, field := range fields {
		if err := validateLuaIdentifier(field.Name, true); err != nil {
			return fmt.Errorf("luascript: invalid global field name %q: %w", field.Name, err)
		}
		if _, exists := renderer.rootFields[field.Name]; exists {
			return fmt.Errorf("luascript: duplicate global field %q", field.Name)
		}
		node, err := buildRecordNode(field, field.Name)
		if err != nil {
			return err
		}
		renderer.rootFields[field.Name] = node
	}
	return nil
}

func buildRecordChildren(fields []SurfaceField, scope string) (map[string]*recordNode, error) {
	children := make(map[string]*recordNode, len(fields))
	for _, field := range fields {
		if err := validateLuaIdentifier(field.Name, false); err != nil {
			return nil, fmt.Errorf("luascript: invalid field name %q in %s: %w", field.Name, scope, err)
		}
		if _, exists := children[field.Name]; exists {
			return nil, fmt.Errorf("luascript: duplicate field %q in %s", field.Name, scope)
		}
		node, err := buildRecordNode(field, scope+"."+field.Name)
		if err != nil {
			return nil, err
		}
		children[field.Name] = node
	}
	return children, nil
}

func buildRecordNode(field SurfaceField, path string) (*recordNode, error) {
	if err := validateTypeExpression(field.Type); err != nil {
		return nil, fmt.Errorf("luascript: field %q type: %w", path, err)
	}
	if len(field.Fields) > 0 && len(field.ElementFields) > 0 {
		return nil, fmt.Errorf("luascript: field %q cannot specify both fields and element_fields", path)
	}
	node := &recordNode{
		name:        field.Name,
		typeExpr:    strings.TrimSpace(field.Type),
		description: field.Description,
		optional:    field.Optional,
		className:   strings.TrimSpace(field.ClassName),
		children:    make(map[string]*recordNode),
		methods:     make(map[string]*functionSpec),
	}
	switch {
	case len(field.ElementFields) > 0:
		if node.typeExpr == "" {
			node.typeExpr = "list<table>"
		} else if !isListOfTableType(node.typeExpr) {
			return nil, fmt.Errorf("luascript: field %q specifies element_fields but type %q is not a list of tables", path, node.typeExpr)
		}
		node.isListElement = true
		children, err := buildRecordChildren(field.ElementFields, path)
		if err != nil {
			return nil, err
		}
		node.children = children
	case len(field.Fields) > 0:
		if node.typeExpr != "" && !isListOfTableType(node.typeExpr) && !containsTableType(node.typeExpr) {
			return nil, fmt.Errorf("luascript: field %q specifies fields but type %q is not a table or list of tables", path, node.typeExpr)
		}
		node.isListElement = isListOfTableType(node.typeExpr)
		children, err := buildRecordChildren(field.Fields, path)
		if err != nil {
			return nil, err
		}
		node.children = children
	}
	return node, nil
}

func (node *recordNode) hasStructure() bool {
	return len(node.children) > 0 || len(node.methods) > 0
}

func (node *recordNode) hasNestedMethods() bool {
	if len(node.methods) > 0 {
		return true
	}
	for _, child := range node.children {
		if child.hasNestedMethods() {
			return true
		}
	}
	return false
}

func (node *recordNode) canHostMethods() bool {
	if node.isListElement {
		return false
	}
	if len(node.children) > 0 || len(node.methods) > 0 {
		return true
	}
	if node.typeExpr == "" {
		return true
	}
	members := splitTopLevel(node.typeExpr, '|')
	for _, member := range members {
		trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(member), "?"))
		switch strings.ToLower(trimmed) {
		case "table", "object", "record":
			return true
		}
	}
	return false
}

func (renderer *definitionRenderer) registerFunctions(functions []SurfaceFunction) error {
	for _, fn := range functions {
		if strings.TrimSpace(fn.Name) == "" {
			return errors.New("luascript: function name must not be empty")
		}
		parts := strings.Split(fn.Name, ".")
		if len(parts) == 1 {
			if err := validateFunctionSignature(fn, true); err != nil {
				return fmt.Errorf("luascript: function %q: %w", fn.Name, err)
			}
			if _, exists := renderer.rootFuncs[fn.Name]; exists {
				return fmt.Errorf("luascript: duplicate function %q", fn.Name)
			}
			renderer.rootFuncs[fn.Name] = &functionSpec{
				name:        fn.Name,
				description: fn.Description,
				params:      fn.Params,
				returns:     fn.Returns,
			}
			continue
		}

		if err := attachDottedFunction(renderer.rootFields, parts, fn, true); err != nil {
			return fmt.Errorf("luascript: %w", err)
		}
	}
	return nil
}

func hasRecordParentPath(roots map[string]*recordNode, parts []string) bool {
	if len(parts) < 2 {
		return false
	}
	current, exists := roots[parts[0]]
	if !exists || !current.canHostMethods() {
		return false
	}
	for index := 1; index < len(parts)-1; index++ {
		next, ok := current.children[parts[index]]
		if !ok || !next.canHostMethods() {
			return false
		}
		current = next
	}
	return true
}

func attachDottedFunction(roots map[string]*recordNode, parts []string, fn SurfaceFunction, rejectFirstKeyword bool) error {
	for index, segment := range parts {
		rejectKeyword := rejectFirstKeyword && index == 0
		if err := validateLuaIdentifier(segment, rejectKeyword); err != nil {
			return fmt.Errorf("invalid function name %q: segment %q: %w", fn.Name, segment, err)
		}
	}
	if err := validateFunctionParamsAndReturns(fn); err != nil {
		return fmt.Errorf("function %q: %w", fn.Name, err)
	}

	current, exists := roots[parts[0]]
	if !exists {
		return fmt.Errorf("function %q: parent field %q does not exist", fn.Name, parts[0])
	}
	if !current.canHostMethods() {
		return fmt.Errorf("function %q: parent field %q is not a record", fn.Name, parts[0])
	}
	for index := 1; index < len(parts)-1; index++ {
		segment := parts[index]
		next, ok := current.children[segment]
		if !ok {
			return fmt.Errorf("function %q: parent field %q does not exist", fn.Name, strings.Join(parts[:index+1], "."))
		}
		if !next.canHostMethods() {
			return fmt.Errorf("function %q: parent field %q is not a record", fn.Name, strings.Join(parts[:index+1], "."))
		}
		current = next
	}

	methodName := parts[len(parts)-1]
	if _, exists := current.methods[methodName]; exists {
		return fmt.Errorf("duplicate function %q", fn.Name)
	}
	current.methods[methodName] = &functionSpec{
		name:        methodName,
		description: fn.Description,
		params:      fn.Params,
		returns:     fn.Returns,
	}
	return nil
}

func (renderer *definitionRenderer) validateShadowingConflicts() error {
	for _, handleName := range sortedMapKeys(renderer.handles) {
		handleItem := renderer.handles[handleName]
		for _, fieldName := range sortedMapKeys(handleItem.fields) {
			node := handleItem.fields[fieldName]
			if _, shadowed := handleItem.methods[fieldName]; shadowed {
				if node.hasNestedMethods() {
					return fmt.Errorf("luascript: handle %q: function %q cannot shadow field %q that hosts nested functions", handleName, fieldName, fieldName)
				}
				continue
			}
			if err := validateNodeShadowingConflicts(node, handleName+"."+fieldName); err != nil {
				return err
			}
		}
	}
	for _, globalName := range sortedMapKeys(renderer.rootFields) {
		node := renderer.rootFields[globalName]
		if _, shadowed := renderer.rootFuncs[globalName]; shadowed {
			if node.hasNestedMethods() {
				return fmt.Errorf("luascript: function %q cannot shadow field %q that hosts nested functions", globalName, globalName)
			}
			continue
		}
		if err := validateNodeShadowingConflicts(node, globalName); err != nil {
			return err
		}
	}
	return nil
}

func validateNodeShadowingConflicts(node *recordNode, path string) error {
	for _, childName := range sortedMapKeys(node.children) {
		child := node.children[childName]
		childPath := path + "." + childName
		if _, shadowed := node.methods[childName]; shadowed {
			if child.hasNestedMethods() {
				return fmt.Errorf("luascript: function %q cannot shadow field %q that hosts nested functions", childPath, childPath)
			}
			continue
		}
		if err := validateNodeShadowingConflicts(child, childPath); err != nil {
			return err
		}
	}
	return nil
}

func validateFunctionSignature(fn SurfaceFunction, rejectKeywordName bool) error {
	if err := validateLuaIdentifier(fn.Name, rejectKeywordName); err != nil {
		return err
	}
	return validateFunctionParamsAndReturns(fn)
}

func validateFunctionParamsAndReturns(fn SurfaceFunction) error {
	seenParams := make(map[string]struct{}, len(fn.Params))
	for index, param := range fn.Params {
		if err := validateTypeExpression(param.Type); err != nil {
			return fmt.Errorf("parameter #%d type: %w", index+1, err)
		}
		if param.Variadic {
			if index != len(fn.Params)-1 {
				return errors.New("variadic parameter must be the last parameter")
			}
			continue
		}
		if err := validateLuaIdentifier(param.Name, true); err != nil {
			return fmt.Errorf("parameter #%d (%q): %w", index+1, param.Name, err)
		}
		if _, duplicate := seenParams[param.Name]; duplicate {
			return fmt.Errorf("duplicate parameter %q", param.Name)
		}
		seenParams[param.Name] = struct{}{}
	}
	for index, ret := range fn.Returns {
		if err := validateTypeExpression(ret.Type); err != nil {
			return fmt.Errorf("return #%d type: %w", index+1, err)
		}
		if ret.Name != "" {
			if err := validateLuaIdentifier(ret.Name, false); err != nil {
				return fmt.Errorf("return #%d name %q: %w", index+1, ret.Name, err)
			}
		}
		if len(ret.Fields) > 0 && len(ret.ElementFields) > 0 {
			return fmt.Errorf("return #%d cannot specify both fields and element_fields", index+1)
		}
		if len(ret.ElementFields) > 0 && ret.Type != "" && !isListOfTableType(ret.Type) {
			return fmt.Errorf("return #%d specifies element_fields but type %q is not a list of tables", index+1, ret.Type)
		}
		if len(ret.Fields) > 0 && ret.Type != "" && !isListOfTableType(ret.Type) && !containsTableType(ret.Type) {
			return fmt.Errorf("return #%d specifies fields but type %q is not a table or list of tables", index+1, ret.Type)
		}
	}
	return nil
}

func (renderer *definitionRenderer) render() ([]byte, error) {
	var builder bytes.Buffer
	if !renderer.options.OmitMetaHeader {
		if renderer.options.MetaName != "" {
			fmt.Fprintf(&builder, "---@meta %s\n\n", renderer.options.MetaName)
		} else {
			builder.WriteString("---@meta\n\n")
		}
		if len(renderer.options.Header) > 0 {
			for _, rawLine := range renderer.options.Header {
				normalized := strings.ReplaceAll(rawLine, "\r\n", "\n")
				normalized = strings.ReplaceAll(normalized, "\r", "\n")
				for line := range strings.SplitSeq(normalized, "\n") {
					if strings.HasPrefix(line, "--") {
						builder.WriteString(line)
					} else if line == "" {
						builder.WriteString("--")
					} else {
						builder.WriteString("-- ")
						builder.WriteString(line)
					}
					builder.WriteByte('\n')
				}
			}
		} else {
			builder.WriteString("-- Generated by luascript.\n")
			builder.WriteString("-- LuaLS type definitions for host-injected globals.\n")
		}
	}

	writeSectionGap := func() {
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
	}

	// 1. Enums
	for _, enumName := range sortedMapKeys(renderer.enums) {
		enumItem := renderer.enums[enumName]
		writeSectionGap()
		writeDocComment(&builder, enumItem.description)
		fmt.Fprintf(&builder, "---@alias %s\n", enumItem.aliasName)
		for _, value := range enumItem.values {
			fmt.Fprintf(&builder, "---| %s\n", quoteLuaString(value))
		}
	}

	// 2. Handles (with any supporting nested/return classes emitted before each handle)
	for _, handleName := range sortedMapKeys(renderer.handles) {
		handleItem := renderer.handles[handleName]
		var supporting []emittedClass
		handleClass, err := renderer.buildHandleClass(handleItem, &supporting)
		if err != nil {
			return nil, err
		}
		for _, classDef := range supporting {
			writeSectionGap()
			writeClass(&builder, classDef)
		}
		writeSectionGap()
		writeClass(&builder, handleClass)
	}

	// 3. Global fields (record classes emitted before enclosing classes and globals)
	for _, globalName := range sortedMapKeys(renderer.rootFields) {
		if _, shadowed := renderer.rootFuncs[globalName]; shadowed {
			continue
		}
		node := renderer.rootFields[globalName]
		var supporting []emittedClass
		typeExpr, optional, isRecord, err := renderer.resolveFieldType(node, renderer.options.ClassPrefix, &supporting)
		if err != nil {
			return nil, err
		}
		for _, classDef := range supporting {
			writeSectionGap()
			writeClass(&builder, classDef)
		}
		writeSectionGap()
		writeDocComment(&builder, node.description)
		if optional && !hasNilUnionMember(typeExpr) {
			typeExpr = typeExpr + " | nil"
		}
		fmt.Fprintf(&builder, "---@type %s\n", typeExpr)
		if isRecord {
			fmt.Fprintf(&builder, "%s = {}\n", globalName)
		} else {
			fmt.Fprintf(&builder, "%s = nil\n", globalName)
		}
	}

	// 4. Global functions (structured return classes emitted before each function)
	for _, funcName := range sortedMapKeys(renderer.rootFuncs) {
		fn := renderer.rootFuncs[funcName]
		var supporting []emittedClass
		returnTypes, err := renderer.resolveReturns(fn.returns, renderer.options.ClassPrefix+toPascalCaseForPrefix(renderer.options.ClassPrefix, funcName), &supporting)
		if err != nil {
			return nil, err
		}
		for _, classDef := range supporting {
			writeSectionGap()
			writeClass(&builder, classDef)
		}
		writeSectionGap()
		writeDocComment(&builder, fn.description)
		var paramDecl []string
		for _, param := range fn.params {
			if param.Variadic {
				paramType, optional := renderer.mapParamType(param.Type, param.Optional, param.Nullable)
				namePart := "..."
				if optional {
					namePart += "?"
				}
				fmt.Fprintf(&builder, "---@param %s %s", namePart, paramType)
				writeInlineComment(&builder, param.Description)
				builder.WriteByte('\n')
				paramDecl = append(paramDecl, "...")
				continue
			}
			paramType, optional := renderer.mapParamType(param.Type, param.Optional, param.Nullable)
			namePart := param.Name
			if optional {
				namePart += "?"
			}
			fmt.Fprintf(&builder, "---@param %s %s", namePart, paramType)
			writeInlineComment(&builder, param.Description)
			builder.WriteByte('\n')
			paramDecl = append(paramDecl, param.Name)
		}
		for index, returnType := range returnTypes {
			fmt.Fprintf(&builder, "---@return %s", returnType)
			if fn.returns[index].Name != "" {
				builder.WriteByte(' ')
				builder.WriteString(fn.returns[index].Name)
			}
			writeInlineComment(&builder, fn.returns[index].Description)
			builder.WriteByte('\n')
		}
		fmt.Fprintf(&builder, "function %s(%s) end\n", fn.name, strings.Join(paramDecl, ", "))
	}

	return builder.Bytes(), nil
}

func (renderer *definitionRenderer) buildHandleClass(handleItem *handleSpec, supporting *[]emittedClass) (emittedClass, error) {
	fields, err := renderer.buildClassMembers(handleItem.className, handleItem.fields, handleItem.methods, handleItem.className, supporting)
	if err != nil {
		return emittedClass{}, err
	}
	if handleItem.hasStringIndex && len(handleItem.fields) == 0 {
		fields = append(fields, emittedField{
			name:      "[string]",
			isIndexer: true,
			typeExpr:  "any",
		})
	}
	if handleItem.indexType != "" || handleItem.hasIntegerIndex {
		indexType := "any"
		if handleItem.indexType != "" {
			indexType = renderer.mapType(handleItem.indexType, "", false)
		}
		fields = append(fields, emittedField{
			name:      "[integer]",
			isIndexer: true,
			typeExpr:  indexType,
		})
	}
	return emittedClass{
		name:        handleItem.className,
		description: handleItem.description,
		fields:      fields,
	}, nil
}

func (renderer *definitionRenderer) buildRecordClass(className, description string, children map[string]*recordNode, methods map[string]*functionSpec, supporting *[]emittedClass) (emittedClass, error) {
	fields, err := renderer.buildClassMembers(className, children, methods, "", supporting)
	if err != nil {
		return emittedClass{}, err
	}
	return emittedClass{
		name:        className,
		description: description,
		fields:      fields,
	}, nil
}

func (renderer *definitionRenderer) buildClassMembers(
	ownerClassName string,
	children map[string]*recordNode,
	methods map[string]*functionSpec,
	selfType string,
	supporting *[]emittedClass,
) ([]emittedField, error) {
	memberNames := make(map[string]struct{}, len(children)+len(methods))
	for name := range children {
		memberNames[name] = struct{}{}
	}
	for name := range methods {
		memberNames[name] = struct{}{}
	}
	sortedNames := sortedMapKeys(memberNames)

	result := make([]emittedField, 0, len(sortedNames))
	for _, memberName := range sortedNames {
		if method, isMethod := methods[memberName]; isMethod {
			signature, err := renderer.formatMethodSignature(method, ownerClassName, selfType, supporting)
			if err != nil {
				return nil, err
			}
			result = append(result, emittedField{
				name:        memberName,
				typeExpr:    signature,
				description: method.description,
			})
			continue
		}
		child := children[memberName]
		typeExpr, optional, _, err := renderer.resolveFieldType(child, ownerClassName, supporting)
		if err != nil {
			return nil, err
		}
		result = append(result, emittedField{
			name:        memberName,
			optional:    optional,
			typeExpr:    typeExpr,
			description: child.description,
		})
	}
	return result, nil
}

func (renderer *definitionRenderer) resolveFieldType(node *recordNode, parentPrefix string, supporting *[]emittedClass) (typeExpr string, optional bool, isRecord bool, err error) {
	if node.hasStructure() {
		className := node.className
		if className == "" {
			className = parentPrefix + toPascalCaseForPrefix(parentPrefix, node.name)
			if node.isListElement {
				className += "Item"
			}
			className = renderer.uniqueInferredTypeName(className)
		}
		if err := renderer.claimTypeName(className, "field "+node.name); err != nil {
			return "", false, false, err
		}
		classDef, err := renderer.buildRecordClass(className, node.description, node.children, node.methods, supporting)
		if err != nil {
			return "", false, false, err
		}
		*supporting = append(*supporting, classDef)

		if node.isListElement {
			mapped, isOptional := renderer.mapFieldType(node.typeExpr, className, node.optional)
			return mapped, isOptional, false, nil
		}
		if node.typeExpr == "" {
			return className, node.optional, true, nil
		}
		mapped, isOptional := renderer.mapFieldType(node.typeExpr, className, node.optional)
		return mapped, isOptional, true, nil
	}

	rawType := node.typeExpr
	if rawType == "" {
		rawType = "any"
	}
	mapped, isOptional := renderer.mapFieldType(rawType, "", node.optional)
	return mapped, isOptional, false, nil
}

func (renderer *definitionRenderer) formatMethodSignature(fn *functionSpec, ownerClassName, selfType string, supporting *[]emittedClass) (string, error) {
	effectiveSelfType := selfType
	if fn.omitSelf {
		effectiveSelfType = ""
	}
	if fn.untyped {
		if effectiveSelfType != "" {
			return fmt.Sprintf("fun(self: %s, ...: any): ...", effectiveSelfType), nil
		}
		return "fun(...: any): ...", nil
	}

	returnTypes, err := renderer.resolveReturns(fn.returns, ownerClassName+toPascalCase(fn.name), supporting)
	if err != nil {
		return "", err
	}

	var params []string
	if effectiveSelfType != "" && (len(fn.params) == 0 || fn.params[0].Name != "self") {
		params = append(params, fmt.Sprintf("self: %s", effectiveSelfType))
	}
	for _, param := range fn.params {
		if param.Variadic {
			paramType, optional := renderer.mapParamType(param.Type, param.Optional, param.Nullable)
			if optional {
				params = append(params, fmt.Sprintf("...?: %s", paramType))
			} else {
				params = append(params, fmt.Sprintf("...: %s", paramType))
			}
			continue
		}
		paramType, optional := renderer.mapParamType(param.Type, param.Optional, param.Nullable)
		if optional {
			params = append(params, fmt.Sprintf("%s?: %s", param.Name, paramType))
		} else {
			params = append(params, fmt.Sprintf("%s: %s", param.Name, paramType))
		}
	}

	signature := fmt.Sprintf("fun(%s)", strings.Join(params, ", "))
	if len(returnTypes) > 0 {
		joinedReturns := strings.Join(returnTypes, ", ")
		if strings.HasPrefix(returnTypes[0], "(") && !hasMatchingEnclosingDelimiters(joinedReturns, '(', ')') {
			joinedReturns = "(" + joinedReturns + ")"
		}
		signature += ": " + joinedReturns
	}
	return signature, nil
}

func (renderer *definitionRenderer) resolveReturns(returns []SurfaceReturn, namePrefix string, supporting *[]emittedClass) ([]string, error) {
	result := make([]string, 0, len(returns))
	for index, ret := range returns {
		typeExpr, err := renderer.resolveSingleReturn(ret, index, len(returns), namePrefix, supporting)
		if err != nil {
			return nil, err
		}
		result = append(result, typeExpr)
	}
	return result, nil
}

func (renderer *definitionRenderer) resolveSingleReturn(ret SurfaceReturn, index, total int, namePrefix string, supporting *[]emittedClass) (string, error) {
	rawType := strings.TrimSpace(ret.Type)
	var inlineFields []SurfaceField
	isListElement := false

	switch {
	case len(ret.ElementFields) > 0:
		inlineFields = ret.ElementFields
		isListElement = true
		if rawType == "" {
			rawType = "list<table>"
		}
	case len(ret.Fields) > 0:
		inlineFields = ret.Fields
		isListElement = isListOfTableType(rawType)
	}

	replaceTable := ""
	if len(inlineFields) > 0 {
		className := strings.TrimSpace(ret.ClassName)
		inferred := className == ""
		if inferred {
			suffix := "Result"
			if isListElement {
				suffix = "Item"
			}
			if ret.Name != "" {
				className = namePrefix + toPascalCase(ret.Name)
			} else if total > 1 {
				className = namePrefix + suffix + strconv.Itoa(index+1)
			} else {
				className = namePrefix + suffix
			}
			className = renderer.uniqueInferredTypeName(className)
		}
		if err := renderer.claimTypeName(className, "return "+namePrefix); err != nil {
			return "", err
		}
		children, err := buildRecordChildren(inlineFields, className)
		if err != nil {
			return "", err
		}
		classDef, err := renderer.buildRecordClass(className, ret.Description, children, nil, supporting)
		if err != nil {
			return "", err
		}
		*supporting = append(*supporting, classDef)
		replaceTable = className
	}

	if len(inlineFields) > 0 && rawType == "" {
		if ret.Nullable {
			return replaceTable + " | nil", nil
		}
		return replaceTable, nil
	}
	if rawType == "" {
		rawType = "any"
	}
	if ret.Nullable {
		rawType += " | nil"
	}
	return renderer.mapType(rawType, replaceTable, false), nil
}

func (renderer *definitionRenderer) mapParamType(rawType string, optional, nullable bool) (string, bool) {
	trimmed := strings.TrimSpace(rawType)
	if trimmed == "" {
		if nullable {
			return "any | nil", optional
		}
		return "any", optional
	}
	members := renderer.expandUnionMembers(trimmed, "")
	if nullable && !slices.Contains(members, "nil") {
		members = append(members, "nil")
	}
	if optional && !nullable {
		members = dropNilIfNonEmpty(members)
	}
	return joinUnionMembers(members), optional
}

func (renderer *definitionRenderer) mapFieldType(rawType, replaceTable string, optional bool) (string, bool) {
	members := renderer.expandUnionMembers(rawType, replaceTable)
	hasNil := slices.Contains(members, "nil")
	isOptional := optional || hasNil
	if isOptional {
		members = dropNilIfNonEmpty(members)
	}
	return joinUnionMembers(members), isOptional
}

func (renderer *definitionRenderer) mapType(rawType, replaceTable string, dropNil bool) string {
	if strings.TrimSpace(rawType) == "" {
		return "any"
	}
	members := renderer.expandUnionMembers(rawType, replaceTable)
	if dropNil {
		members = dropNilIfNonEmpty(members)
	}
	return joinUnionMembers(members)
}

func joinUnionMembers(members []string) string {
	if len(members) <= 1 {
		return strings.Join(members, " | ")
	}
	formatted := make([]string, len(members))
	for index, member := range members {
		if strings.HasPrefix(member, "fun(") {
			formatted[index] = "(" + member + ")"
		} else {
			formatted[index] = member
		}
	}
	return strings.Join(formatted, " | ")
}

func (renderer *definitionRenderer) expandUnionMembers(rawType, replaceTable string) []string {
	parts := splitTopLevel(rawType, '|')
	var result []string
	seen := make(map[string]struct{}, len(parts))
	addUnique := func(member string) {
		if member == "" {
			return
		}
		if _, exists := seen[member]; exists {
			return
		}
		seen[member] = struct{}{}
		result = append(result, member)
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		nullable := false
		if strings.HasSuffix(part, "?") && !isQuotedLiteral(part) {
			nullable = true
			part = strings.TrimSpace(strings.TrimSuffix(part, "?"))
		}
		mapped := renderer.mapSingleType(part, replaceTable)
		for _, sub := range splitTopLevel(mapped, '|') {
			addUnique(strings.TrimSpace(sub))
		}
		if nullable {
			addUnique("nil")
		}
	}
	if len(result) == 0 {
		return []string{"any"}
	}
	return result
}

func (renderer *definitionRenderer) mapSingleType(rawType, replaceTable string) string {
	trimmed := strings.TrimSpace(rawType)
	if trimmed == "" {
		return "any"
	}
	if isQuotedLiteral(trimmed) {
		if strings.HasPrefix(trimmed, "'") && strings.HasSuffix(trimmed, "'") && len(trimmed) >= 2 {
			return quoteLuaString(trimmed[1 : len(trimmed)-1])
		}
		return trimmed
	}
	if strings.HasPrefix(trimmed, "fun(") {
		return trimmed
	}

	// Unwrap matching outer parentheses.
	if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") && hasMatchingEnclosingDelimiters(trimmed, '(', ')') {
		inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
		return renderer.mapType(inner, replaceTable, false)
	}

	// list<T> or array<T>
	if inner, ok := unwrapGeneric(trimmed, "list"); ok {
		return formatArrayType(renderer.mapType(inner, replaceTable, false))
	}
	if inner, ok := unwrapGeneric(trimmed, "array"); ok {
		return formatArrayType(renderer.mapType(inner, replaceTable, false))
	}

	// Go slice []T
	if strings.HasPrefix(trimmed, "[]") {
		inner := strings.TrimSpace(trimmed[2:])
		return formatArrayType(renderer.mapType(inner, replaceTable, false))
	}

	// LuaLS T[]
	if strings.HasSuffix(trimmed, "[]") {
		inner := strings.TrimSpace(trimmed[:len(trimmed)-2])
		return formatArrayType(renderer.mapType(inner, replaceTable, false))
	}

	// map<K, V> or table<K, V>
	if inner, ok := unwrapGeneric(trimmed, "map"); ok {
		return renderer.mapTableGeneric(inner, replaceTable)
	}
	if inner, ok := unwrapGeneric(trimmed, "table"); ok {
		return renderer.mapTableGeneric(inner, replaceTable)
	}

	// Go map[K]V
	if strings.HasPrefix(trimmed, "map[") {
		if keyType, valueType, ok := splitGoMapType(trimmed); ok {
			mappedKey := renderer.mapType(keyType, "", false)
			mappedValue := renderer.mapType(valueType, replaceTable, false)
			return fmt.Sprintf("table<%s, %s>", mappedKey, mappedValue)
		}
	}

	// When substituting an inline record/element class, table/object/record
	// takes precedence over any user-declared enum or handle of the same name.
	if replaceTable != "" {
		switch strings.ToLower(trimmed) {
		case "table", "object", "record":
			return replaceTable
		}
	}

	// Declared enum or handle reference.
	if resolved, ok := renderer.symbolTypes[trimmed]; ok {
		return resolved
	}

	switch strings.ToLower(trimmed) {
	case "nil", "null", "void":
		return "nil"
	case "bool", "boolean":
		return "boolean"
	case "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"byte", "rune", "integer":
		return "integer"
	case "float32", "float64", "float", "number":
		return "number"
	case "string":
		return "string"
	case "table", "object", "record":
		if replaceTable != "" {
			return replaceTable
		}
		return "table"
	case "any", "interface{}", "unknown", "value":
		return "any"
	case "func", "function":
		return "function"
	case "thread", "coroutine":
		return "thread"
	case "userdata", "handle":
		return "userdata"
	default:
		return trimmed
	}
}

func (renderer *definitionRenderer) mapTableGeneric(inner, replaceTable string) string {
	parts := splitTopLevel(inner, ',')
	if len(parts) != 2 {
		return "table"
	}
	mappedKey := renderer.mapType(parts[0], "", false)
	mappedValue := renderer.mapType(parts[1], replaceTable, false)
	return fmt.Sprintf("table<%s, %s>", mappedKey, mappedValue)
}

func formatArrayType(elementType string) string {
	if len(splitTopLevel(elementType, '|')) > 1 || strings.HasPrefix(elementType, "fun(") {
		return "(" + elementType + ")[]"
	}
	return elementType + "[]"
}

func containsTableType(rawType string) bool {
	for _, member := range splitTopLevel(rawType, '|') {
		trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(member), "?"))
		switch strings.ToLower(trimmed) {
		case "table", "object", "record":
			return true
		}
	}
	return false
}

func isListOfTableType(rawType string) bool {
	if strings.TrimSpace(rawType) == "" {
		return false
	}
	for _, member := range splitTopLevel(rawType, '|') {
		trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(member), "?"))
		var inner string
		switch {
		case strings.HasPrefix(trimmed, "[]"):
			inner = strings.TrimSpace(trimmed[2:])
		case strings.HasSuffix(trimmed, "[]"):
			inner = strings.TrimSpace(trimmed[:len(trimmed)-2])
		default:
			var ok bool
			if inner, ok = unwrapGeneric(trimmed, "list"); !ok {
				inner, ok = unwrapGeneric(trimmed, "array")
			}
			if !ok {
				continue
			}
		}
		for _, elem := range splitTopLevel(inner, '|') {
			elem = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(elem), "?"))
			switch strings.ToLower(elem) {
			case "table", "object", "record":
				return true
			}
		}
	}
	return false
}

func unwrapGeneric(rawType, prefix string) (string, bool) {
	if len(rawType) <= len(prefix)+2 {
		return "", false
	}
	if !strings.EqualFold(rawType[:len(prefix)], prefix) {
		return "", false
	}
	rest := rawType[len(prefix):]
	if !strings.HasPrefix(rest, "<") || !strings.HasSuffix(rest, ">") {
		return "", false
	}
	if !hasMatchingEnclosingDelimiters(rest, '<', '>') {
		return "", false
	}
	return strings.TrimSpace(rest[1 : len(rest)-1]), true
}

func splitGoMapType(rawType string) (keyType, valueType string, ok bool) {
	if !strings.HasPrefix(rawType, "map[") {
		return "", "", false
	}
	depth := 0
	for index := 3; index < len(rawType); index++ {
		switch rawType[index] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				keyType = strings.TrimSpace(rawType[4:index])
				valueType = strings.TrimSpace(rawType[index+1:])
				return keyType, valueType, keyType != "" && valueType != ""
			}
		}
	}
	return "", "", false
}

func hasMatchingEnclosingDelimiters(text string, openChar, closeChar byte) bool {
	if len(text) < 2 || text[0] != openChar || text[len(text)-1] != closeChar {
		return false
	}
	depth := 0
	var quote byte
	for index := 0; index < len(text); index++ {
		ch := text[index]
		if quote != 0 {
			if ch == '\\' && index+1 < len(text) {
				index++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '[' {
			if endIndex, ok := longStringClosingIndex(text, index); ok {
				index = endIndex
				continue
			}
		}
		switch ch {
		case openChar:
			depth++
		case closeChar:
			depth--
			if depth == 0 && index < len(text)-1 {
				return false
			}
		}
	}
	return depth == 0
}

func splitTopLevel(text string, separator byte) []string {
	var parts []string
	start := 0
	angleDepth := 0
	parenDepth := 0
	bracketDepth := 0
	braceDepth := 0
	var quote byte
	for index := 0; index < len(text); index++ {
		ch := text[index]
		if quote != 0 {
			if ch == '\\' && index+1 < len(text) {
				index++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '[' {
			if endIndex, ok := longStringClosingIndex(text, index); ok {
				index = endIndex
				continue
			}
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '<':
			angleDepth++
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		default:
			if ch == separator && angleDepth == 0 && parenDepth == 0 && bracketDepth == 0 && braceDepth == 0 {
				parts = append(parts, text[start:index])
				start = index + 1
			}
		}
	}
	parts = append(parts, text[start:])
	return parts
}

func longStringClosingIndex(text string, start int) (int, bool) {
	if start >= len(text) || text[start] != '[' {
		return 0, false
	}
	if start > 0 && isASCIIIdentChar(text[start-1]) {
		return 0, false
	}
	equals := 0
	index := start + 1
	for index < len(text) && text[index] == '=' {
		equals++
		index++
	}
	if index >= len(text) || text[index] != '[' {
		return 0, false
	}
	closing := "]" + strings.Repeat("=", equals) + "]"
	found := strings.Index(text[index+1:], closing)
	if found < 0 {
		return 0, false
	}
	return index + 1 + found + len(closing) - 1, true
}

func isASCIIIdentChar(ch byte) bool {
	return (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func isQuotedLiteral(text string) bool {
	if len(text) < 2 {
		return false
	}
	return (text[0] == '"' && text[len(text)-1] == '"') || (text[0] == '\'' && text[len(text)-1] == '\'')
}

func dropNilIfNonEmpty(members []string) []string {
	filtered := make([]string, 0, len(members))
	for _, member := range members {
		if member != "nil" {
			filtered = append(filtered, member)
		}
	}
	if len(filtered) == 0 {
		return []string{"nil"}
	}
	return filtered
}

func hasNilUnionMember(typeExpr string) bool {
	for _, member := range splitTopLevel(typeExpr, '|') {
		if strings.TrimSpace(member) == "nil" {
			return true
		}
	}
	return false
}

func writeClass(builder *bytes.Buffer, classDef emittedClass) {
	writeDocComment(builder, classDef.description)
	fmt.Fprintf(builder, "---@class %s\n", classDef.name)
	for _, field := range classDef.fields {
		name := field.name
		if !field.isIndexer && validateLuaIdentifier(name, false) != nil {
			name = "[" + quoteLuaString(name) + "]"
		}
		if field.optional {
			name += "?"
		}
		fmt.Fprintf(builder, "---@field %s %s", name, field.typeExpr)
		writeFieldDescription(builder, field.description)
		builder.WriteByte('\n')
	}
}

func writeDocComment(builder *bytes.Buffer, description string) {
	if strings.TrimSpace(description) == "" {
		return
	}
	normalized := strings.ReplaceAll(description, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for line := range strings.SplitSeq(normalized, "\n") {
		if line == "" {
			builder.WriteString("---\n")
		} else {
			builder.WriteString("---")
			builder.WriteString(line)
			builder.WriteByte('\n')
		}
	}
}

func writeFieldDescription(builder *bytes.Buffer, description string) {
	cleaned := singleLineDescription(description)
	if cleaned == "" {
		return
	}
	builder.WriteString(" # ")
	builder.WriteString(cleaned)
}

func writeInlineComment(builder *bytes.Buffer, description string) {
	cleaned := singleLineDescription(description)
	if cleaned == "" {
		return
	}
	builder.WriteByte(' ')
	builder.WriteString(cleaned)
}

func singleLineDescription(description string) string {
	trimmed := strings.TrimSpace(description)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "\r\n", " ")
	trimmed = strings.ReplaceAll(trimmed, "\n", " ")
	trimmed = strings.ReplaceAll(trimmed, "\r", " ")
	return trimmed
}

func validateTypeExpression(typeExpr string) error {
	if strings.ContainsAny(typeExpr, "\r\n") {
		return errors.New("type expression must not contain newlines")
	}
	return nil
}

func toPascalCase(identifier string) string {
	var builder strings.Builder
	capitalizeNext := true
	for _, r := range identifier {
		candidate := r
		if capitalizeNext {
			candidate = unicode.ToUpper(r)
		}
		isLetter := (candidate >= 'A' && candidate <= 'Z') || (candidate >= 'a' && candidate <= 'z')
		isDigit := candidate >= '0' && candidate <= '9'
		if !isLetter && !isDigit {
			capitalizeNext = true
			continue
		}
		builder.WriteRune(candidate)
		capitalizeNext = false
	}
	return builder.String()
}

func quoteLuaString(value string) string {
	var builder strings.Builder
	builder.Grow(len(value) + 2)
	builder.WriteByte('"')
	for index := 0; index < len(value); {
		r, width := utf8.DecodeRuneInString(value[index:])
		if r == utf8.RuneError && width == 1 {
			fmt.Fprintf(&builder, `\x%02x`, value[index])
			index++
			continue
		}
		index += width
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '"':
			builder.WriteString(`\"`)
		case '\a':
			builder.WriteString(`\a`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case '\v':
			builder.WriteString(`\v`)
		default:
			if r >= 0x20 && r <= 0x7e {
				builder.WriteRune(r)
			} else if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&builder, `\x%02x`, r)
			} else {
				fmt.Fprintf(&builder, `\u{%x}`, r)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

var luaKeywords = map[string]struct{}{
	"and":      {},
	"break":    {},
	"do":       {},
	"else":     {},
	"elseif":   {},
	"end":      {},
	"false":    {},
	"for":      {},
	"function": {},
	"goto":     {},
	"if":       {},
	"in":       {},
	"local":    {},
	"nil":      {},
	"not":      {},
	"or":       {},
	"repeat":   {},
	"return":   {},
	"then":     {},
	"true":     {},
	"until":    {},
	"while":    {},
}

func toPascalCaseSegment(segment string) string {
	converted := toPascalCase(segment)
	if converted == "" {
		return segment
	}
	if converted[0] >= '0' && converted[0] <= '9' {
		return "_" + converted
	}
	return converted
}

func toPascalCaseForPrefix(prefix, identifier string) string {
	if prefix == "" || strings.HasSuffix(prefix, ".") {
		return toPascalCaseSegment(identifier)
	}
	return toPascalCase(identifier)
}

func toPascalCaseDotted(identifier string) string {
	if !strings.Contains(identifier, ".") {
		return toPascalCaseSegment(identifier)
	}
	segments := strings.Split(identifier, ".")
	for index, segment := range segments {
		segments[index] = toPascalCaseSegment(segment)
	}
	return strings.Join(segments, ".")
}

func validateMetaName(name string) error {
	for _, r := range name {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return errors.New("meta name must not contain whitespace or control characters")
		}
	}
	return nil
}

func validateClassPrefix(prefix string) error {
	trimmed := strings.TrimSuffix(prefix, ".")
	if trimmed == "" {
		return errors.New("prefix must contain an identifier before trailing dot")
	}
	return validateLuaTypeName(trimmed)
}

func validateLuaTypeName(name string) error {
	if name == "" {
		return errors.New("identifier must not be empty")
	}
	for segment := range strings.SplitSeq(name, ".") {
		if segment == "" {
			return errors.New("must not contain leading, trailing, or consecutive dots")
		}
		if err := validateLuaIdentifier(segment, false); err != nil {
			return err
		}
	}
	return nil
}

func validateLuaIdentifier(name string, rejectKeyword bool) error {
	if name == "" {
		return errors.New("identifier must not be empty")
	}
	for index, r := range name {
		if index == 0 {
			if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && r != '_' {
				return errors.New("must start with an ASCII letter or underscore")
			}
			continue
		}
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return errors.New("must contain only ASCII letters, digits, or underscores")
		}
	}
	if rejectKeyword {
		if _, isKeyword := luaKeywords[name]; isKeyword {
			return fmt.Errorf("%q is a reserved Lua keyword", name)
		}
	}
	return nil
}

func deduplicateSorted(values []string) []string {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

func sortedMapKeys[K cmp.Ordered, V any](values map[K]V) []K {
	keys := make([]K, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
