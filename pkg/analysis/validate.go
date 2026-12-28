package analysis

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxSourceBytesCeiling  = 1<<31 - 1
	sourceBytesRangeReason = "must be between 0 and 2147483647; 0 keeps the host ceiling"
)

// ValidatedProfile is a profile that passed validation, paired with the live
// sandbox narrowed by its exclusions. It is immutable and safe for concurrent
// use; every accessor returns a copy.
type ValidatedProfile struct {
	profile Profile
	sandbox *Catalog
}

// ValidateProfile checks a profile against the version 1 contract and the live
// sandbox. On failure it returns a *ValidationError naming the path and reason
// of the first defect in a deterministic order, and no profile: a rejected
// profile never falls back to a broader one.
//
// The returned value holds a copy, so later changes to profile do not affect
// it. The profile must not be modified while ValidateProfile runs.
func ValidateProfile(profile Profile) (*ValidatedProfile, error) {
	return validateProfileAgainst(profile, LiveCatalog())
}

func validateProfileAgainst(profile Profile, live *Catalog) (*ValidatedProfile, error) {
	// Validation runs on the caller's value and bounds the work it does, so the
	// copy below only ever walks declarations already known to be finite.
	validation := &validator{document: profileDocument, profile: profile}
	if profile.Sandbox.Modules {
		live = live.withModules()
	}
	sandbox, err := validation.run(live)
	if err != nil {
		return nil, err
	}
	return &ValidatedProfile{profile: cloneProfile(profile), sandbox: sandbox}, nil
}

// Profile returns a copy of the validated declarations.
func (validated *ValidatedProfile) Profile() Profile {
	return cloneProfile(validated.profile)
}

// Sandbox returns the live sandbox without the profile's exclusions, and with
// require when the profile enables modules. Analysis
// must take sandbox membership from here rather than from the runtime.
func (validated *ValidatedProfile) Sandbox() *Catalog {
	return validated.sandbox
}

// ReservedGlobal reports whether analysis compiles with "global" reserved.
func (validated *ValidatedProfile) ReservedGlobal() bool {
	return validated.profile.Compile.ReservedGlobal
}

// MaxSourceBytes returns the source size limit to analyze with, given the
// host's own ceiling. The profile can lower the ceiling and never raises it.
func (validated *ValidatedProfile) MaxSourceBytes(hostCeiling int) int {
	limit := validated.profile.Compile.MaxSourceBytes
	if limit > 0 && limit < hostCeiling {
		return limit
	}
	return hostCeiling
}

// SymbolSetNames returns the declared symbol set names in sorted order.
func (validated *ValidatedProfile) SymbolSetNames() []string {
	return sortedNames(validated.profile.SymbolSets)
}

// SymbolSet returns a copy of the named symbol set.
func (validated *ValidatedProfile) SymbolSet(name string) (SymbolSet, bool) {
	set, ok := validated.profile.SymbolSets[name]
	if !ok {
		return SymbolSet{}, false
	}
	return cloneSymbolSet(set), true
}

// KeySetNames returns the declared key set names in sorted order.
func (validated *ValidatedProfile) KeySetNames() []string {
	return sortedNames(validated.profile.KeySets)
}

// KeySet returns the key set's fallback policy.
func (validated *ValidatedProfile) KeySet(name string) (KeySet, bool) {
	set, ok := validated.profile.KeySets[name]
	return set, ok
}

// GlobalNames returns the declared host global names in sorted order.
func (validated *ValidatedProfile) GlobalNames() []string {
	return sortedNames(validated.profile.Globals)
}

// Global returns a copy of the named host global.
func (validated *ValidatedProfile) Global(name string) (Global, bool) {
	global, ok := validated.profile.Globals[name]
	if !ok {
		return Global{}, false
	}
	return Global(cloneField(Field(global))), true
}

// TypeNames returns the declared object type names in sorted order.
func (validated *ValidatedProfile) TypeNames() []string {
	return sortedNames(validated.profile.Types)
}

// Type returns a copy of the named object type.
func (validated *ValidatedProfile) Type(name string) (TypeDefinition, bool) {
	definition, ok := validated.profile.Types[name]
	if !ok {
		return TypeDefinition{}, false
	}
	return cloneTypeDefinition(definition), true
}

// Chunk returns a copy of the entry contract, or false when the profile
// imposes none.
func (validated *ValidatedProfile) Chunk() (Chunk, bool) {
	if validated.profile.Chunk == nil {
		return Chunk{}, false
	}
	return cloneChunk(*validated.profile.Chunk), true
}

// EntryNames returns the declared module entry names in sorted order.
func (validated *ValidatedProfile) EntryNames() []string {
	if validated.profile.Chunk == nil {
		return nil
	}
	chunk := validated.profile.Chunk
	names := sortedNames(chunk.Entries)
	if len(chunk.EntryVariants) != 0 {
		for name := range chunk.EntryVariants {
			names = append(names, name)
		}
		slices.Sort(names)
	}
	return names
}

// ResolveFieldPath follows dot fields from the named root type and returns the
// name of the object type reached. An optional field is followed through to
// its element. It fails when the root is undeclared, a field is missing, or a
// field's type is not an object type.
//
// An empty fields list resolves to root itself. Because named types resolve by
// name, a path may revisit a recursive type any number of times.
func (validated *ValidatedProfile) ResolveFieldPath(root string, fields ...string) (string, error) {
	resolved, _, reason := resolveFieldPath(validated.profile.Types, root, fields)
	if reason != "" {
		return "", fmt.Errorf("analysis: resolving %s: %s", strings.Join(append([]string{root}, fields...), "."), reason)
	}
	return resolved, nil
}

// resolveFieldPath returns the type name reached, or the index of the segment
// that failed (-1 for the root) with the reason.
func resolveFieldPath(types map[string]TypeDefinition, root string, fields []string) (resolved string, failedSegment int, reason string) {
	current := root
	if _, ok := types[current]; !ok {
		return "", -1, "type " + strconv.Quote(root) + " is not declared"
	}
	for index, name := range fields {
		field, ok := types[current].Fields[name]
		if !ok {
			return "", index, "type " + strconv.Quote(current) + " has no field " + strconv.Quote(name)
		}
		expression := field.Type
		if expression.Kind() == TypeKindOptional {
			expression = *expression.Optional
		}
		if expression.Kind() != TypeKindNamed || IsPrimitiveType(expression.Name) {
			return "", index, "field " + strconv.Quote(name) + " of type " + strconv.Quote(current) + " has type " + expression.String() + ", which is not an object type"
		}
		current = expression.Name
	}
	return current, 0, ""
}

// validator applies the meaning rules shared by JSON input and Go
// declarations. It visits names in sorted order so the first defect reported
// does not depend on map iteration.
type validator struct {
	document string
	profile  Profile
	// typeExpressions counts the type expressions visited so far.
	typeExpressions int
}

func (validation *validator) fail(path, reason string) error {
	return &ValidationError{Document: validation.document, Path: path, Reason: reason}
}

func (validation *validator) run(live *Catalog) (*Catalog, error) {
	profile := validation.profile
	if profile.SchemaVersion != ProfileSchemaVersion {
		return nil, validation.fail(memberPath(rootPath, "schema_version"), unsupportedVersionReason(ProfileSchemaVersion))
	}
	if limit := profile.Compile.MaxSourceBytes; limit < 0 || limit > maxSourceBytesCeiling {
		return nil, validation.fail(memberPath(memberPath(rootPath, "compile"), "max_source_bytes"), sourceBytesRangeReason)
	}

	sandbox, err := validation.sandbox(live)
	if err != nil {
		return nil, err
	}

	setsPath := memberPath(rootPath, "symbol_sets")
	for _, name := range sortedNames(profile.SymbolSets) {
		path := memberPath(setsPath, name)
		if err := validation.identifier(name, path, "symbol set"); err != nil {
			return nil, err
		}
		set := profile.SymbolSets[name]
		if err := validation.symbols(set.Constants, memberPath(path, "constants"), nil); err != nil {
			return nil, err
		}
		if err := validation.gate(set.When, set.AnyOf, path); err != nil {
			return nil, err
		}
	}

	if err := validation.keySets(); err != nil {
		return nil, err
	}

	typesPath := memberPath(rootPath, "types")
	for _, name := range sortedNames(profile.Types) {
		path := memberPath(typesPath, name)
		if err := validation.identifier(name, path, "type"); err != nil {
			return nil, err
		}
		if IsPrimitiveType(name) {
			return nil, validation.fail(path, "type name conflicts with the primitive type "+strconv.Quote(name))
		}
	}

	globalsPath := memberPath(rootPath, "globals")
	for _, name := range sortedNames(profile.Globals) {
		path := memberPath(globalsPath, name)
		if err := validation.identifier(name, path, "global"); err != nil {
			return nil, err
		}
		if _, isLive := live.Lookup(name); isLive {
			if sandbox.IsExcluded(name) {
				return nil, validation.fail(path, "reintroduces the excluded builtin "+strconv.Quote(name))
			}
			return nil, validation.fail(path, "conflicts with the sandbox global "+strconv.Quote(name))
		}
		if err := validation.member(Field(profile.Globals[name]), path); err != nil {
			return nil, err
		}
	}

	// Type names were all collected above, so references between types,
	// including a type's reference to itself, resolve regardless of order.
	for _, name := range sortedNames(profile.Types) {
		if err := validation.typeDefinition(profile.Types[name], memberPath(typesPath, name)); err != nil {
			return nil, err
		}
	}

	if profile.Chunk != nil {
		if err := validation.chunk(*profile.Chunk, memberPath(rootPath, "chunk")); err != nil {
			return nil, err
		}
	}
	return sandbox, nil
}

func (validation *validator) sandbox(live *Catalog) (*Catalog, error) {
	path := memberPath(memberPath(rootPath, "sandbox"), "exclude")
	seen := make(map[string]struct{}, len(validation.profile.Sandbox.Exclude))
	for index, exclusion := range validation.profile.Sandbox.Exclude {
		exclusionPath := elementPath(path, index)
		if _, duplicate := seen[exclusion]; duplicate {
			return nil, validation.fail(exclusionPath, "duplicate exclusion "+strconv.Quote(exclusion))
		}
		seen[exclusion] = struct{}{}
		if validation.profile.Sandbox.Modules && exclusion == requireName {
			return nil, validation.fail(exclusionPath, "excludes \"require\", which sandbox.modules enables")
		}
		if reason := live.exclusionDefect(exclusion); reason != "" {
			return nil, validation.fail(exclusionPath, reason)
		}
	}
	sandbox, err := live.Exclude(validation.profile.Sandbox.Exclude...)
	if err != nil {
		return nil, validation.fail(path, err.Error())
	}
	return sandbox, nil
}

func (validation *validator) symbols(symbols []Symbol, path string, constants []Symbol) error {
	seen := make(map[string]struct{}, len(symbols))
	for index, symbol := range symbols {
		symbolPath := memberPath(elementPath(path, index), "name")
		if err := validation.identifier(symbol.Name, symbolPath, "symbol"); err != nil {
			return err
		}
		if _, duplicate := seen[symbol.Name]; duplicate {
			return validation.fail(symbolPath, "duplicate symbol "+strconv.Quote(symbol.Name))
		}
		seen[symbol.Name] = struct{}{}
		if slices.ContainsFunc(constants, func(constant Symbol) bool { return constant.Name == symbol.Name }) {
			return validation.fail(symbolPath, "collides with the profile constant "+strconv.Quote(symbol.Name))
		}
	}
	return nil
}

func (validation *validator) typeDefinition(definition TypeDefinition, path string) error {
	fieldsPath := memberPath(path, "fields")
	for _, name := range sortedNames(definition.Fields) {
		fieldPath := memberPath(fieldsPath, name)
		if err := validation.identifier(name, fieldPath, "field"); err != nil {
			return err
		}
		if err := validation.member(definition.Fields[name], fieldPath); err != nil {
			return err
		}
	}
	methodsPath := memberPath(path, "methods")
	for _, name := range sortedNames(definition.Methods) {
		methodPath := memberPath(methodsPath, name)
		if err := validation.identifier(name, methodPath, "method"); err != nil {
			return err
		}
		if _, conflict := definition.Fields[name]; conflict {
			return validation.fail(methodPath, "conflicts with the field "+strconv.Quote(name)+" of the same type")
		}
		method := definition.Methods[name]
		if err := validation.signature(method.Params, method.Returns, methodPath, 0, true); err != nil {
			return err
		}
		if err := validation.gate(method.When, method.AnyOf, methodPath); err != nil {
			return err
		}
		if err := validation.tags(method.Effects, memberPath(methodPath, "effects")); err != nil {
			return err
		}
	}
	return nil
}

func (validation *validator) member(field Field, path string) error {
	if err := validation.typeExpression(field.Type, memberPath(path, "type"), 0); err != nil {
		return err
	}
	if err := validation.gate(field.When, field.AnyOf, path); err != nil {
		return err
	}
	return validation.tags(field.Effects, memberPath(path, "effects"))
}

func (chunk Chunk) validateShape(path string) error {
	fail := func(field, reason string) error {
		return &ValidationError{Document: profileDocument, Path: memberPath(path, field), Reason: reason}
	}
	switch chunk.Returns {
	case ChunkReturnsModule:
		if chunk.Entry != nil {
			return fail("entry", "a module declares entries by name")
		}
	case ChunkReturnsFunction:
		if chunk.Entries != nil {
			return fail("entries", "a function declares a single entry")
		}
		if chunk.EntryVariants != nil {
			return fail("entry_variants", "a function declares a single entry")
		}
		if chunk.Entry == nil {
			return fail("entry", "a function requires an entry")
		}
	default:
		return fail("returns", "unsupported chunk shape "+strconv.Quote(chunk.Returns)+`; version 1 supports "module" and "function"`)
	}
	return nil
}

func (validation *validator) chunk(chunk Chunk, path string) error {
	if err := chunk.validateShape(path); err != nil {
		return err
	}
	if entry := chunk.Entry; entry != nil {
		entryPath := memberPath(path, "entry")
		if entry.When != nil {
			return validation.fail(memberPath(entryPath, "when"), "only module entries may be conditional")
		}
		if entry.AnyOf != nil {
			return validation.fail(memberPath(entryPath, "any_of"), "only module entries may be conditional")
		}
		if entry.Required {
			return validation.fail(memberPath(entryPath, "required"), "only module entries may specify required")
		}
		return validation.entry(*entry, entryPath)
	}
	entriesPath := memberPath(path, "entries")
	for _, name := range sortedNames(chunk.Entries) {
		entryPath := memberPath(entriesPath, name)
		if err := validation.identifier(name, entryPath, "entry"); err != nil {
			return err
		}
		if err := validation.entry(chunk.Entries[name], entryPath); err != nil {
			return err
		}
	}
	variantsPath := memberPath(path, "entry_variants")
	for _, name := range sortedNames(chunk.EntryVariants) {
		location := memberPath(variantsPath, name)
		if err := validation.identifier(name, location, "entry"); err != nil {
			return err
		}
		if _, exists := chunk.Entries[name]; exists {
			return validation.fail(location, "name already declared in entries")
		}
		if err := validation.variants(chunk.EntryVariants[name], location); err != nil {
			return err
		}
	}
	return nil
}

func (validation *validator) entry(entry Entry, path string) error {
	if err := validation.signature(entry.Params, entry.Returns, path, 0, false); err != nil {
		return err
	}
	if err := validation.gate(entry.When, entry.AnyOf, path); err != nil {
		return err
	}
	return validation.tags(entry.ForbidEffects, memberPath(path, "forbid_effects"))
}

func (validation *validator) signature(parameters []Parameter, results []Type, path string, depth int, allowKey bool) error {
	parametersPath := memberPath(path, "params")
	seen := make(map[string]struct{}, len(parameters))
	optionalSeen := false
	var key string
	var boundParameter, boundResult bool
	for index, parameter := range parameters {
		parameterPath := elementPath(parametersPath, index)
		namePath := memberPath(parameterPath, "name")
		if err := validation.identifier(parameter.Name, namePath, "parameter"); err != nil {
			return err
		}
		if _, duplicate := seen[parameter.Name]; duplicate {
			return validation.fail(namePath, "duplicate parameter "+strconv.Quote(parameter.Name))
		}
		seen[parameter.Name] = struct{}{}
		switch {
		case parameter.Variadic && parameter.Optional:
			return validation.fail(parameterPath, "a variadic parameter must not also be optional")
		case parameter.Variadic && index != len(parameters)-1:
			return validation.fail(memberPath(parameterPath, "variadic"), "only the final parameter may be variadic")
		case optionalSeen && !parameter.Optional && !parameter.Variadic:
			return validation.fail(parameterPath, "a required parameter must not follow an optional one")
		}
		optionalSeen = optionalSeen || parameter.Optional
		typePath := memberPath(parameterPath, "type")
		if parameter.Type.Kind() == TypeKindKey {
			if err := validation.countType(typePath, depth); err != nil {
				return err
			}
			if !allowKey || key != "" || parameter.Optional || parameter.Variadic {
				return validation.fail(typePath, "only functions and methods may bind one required, non-variadic key parameter")
			}
			if _, ok := validation.profile.KeySets[parameter.Type.Key]; !ok {
				return validation.fail(memberPath(typePath, "key"), "dangling key set reference "+strconv.Quote(parameter.Type.Key))
			}
			key = parameter.Name
			continue
		}
		if err := validation.signatureType(parameter.Type, typePath, depth, key); err != nil {
			return err
		}
		if parameter.Type.dependsOnKey() {
			if boundParameter || parameter.Optional || parameter.Variadic {
				return validation.fail(typePath, "only one required, non-variadic value parameter may depend on the key")
			}
			boundParameter = true
		}
	}
	resultsPath := memberPath(path, "returns")
	for index, result := range results {
		if err := validation.signatureType(result, elementPath(resultsPath, index), depth, key); err != nil {
			return err
		}
		if result.dependsOnKey() {
			if boundResult {
				return validation.fail(elementPath(resultsPath, index), "only one result may depend on the key")
			}
			boundResult = true
		}
	}
	return nil
}

func (validation *validator) countType(path string, depth int) error {
	if depth >= MaxNestingDepth {
		return validation.fail(path, "type nesting exceeds "+strconv.Itoa(MaxNestingDepth)+" levels")
	}
	validation.typeExpressions++
	if validation.typeExpressions > MaxTypeExpressions {
		return validation.fail(path, "declares more than "+strconv.Itoa(MaxTypeExpressions)+" type expressions")
	}
	return nil
}

// signatureType permits a direct value_of reference, optionally nullable,
// only after the named key parameter in this signature.
func (validation *validator) signatureType(expression Type, path string, depth int, key string) error {
	if expression.Kind() == TypeKindOptional && expression.Optional.Kind() == TypeKindValueOf {
		if err := validation.countType(path, depth); err != nil {
			return err
		}
		expression, path, depth = *expression.Optional, memberPath(path, "optional"), depth+1
	}
	if expression.Kind() != TypeKindValueOf {
		return validation.typeExpression(expression, path, depth)
	}
	if err := validation.countType(path, depth); err != nil {
		return err
	}
	if expression.ValueOf != key {
		return validation.fail(memberPath(path, "value_of"), "must name an earlier key parameter in the same signature")
	}
	return nil
}

func (validation *validator) typeExpression(expression Type, path string, depth int) error {
	if err := validation.countType(path, depth); err != nil {
		return err
	}
	switch expression.Kind() {
	case TypeKindDynamic:
		return nil
	case TypeKindKey:
		return validation.fail(memberPath(path, "key"), "only a required function or method parameter may select a key")
	case TypeKindValueOf:
		return validation.fail(memberPath(path, "value_of"), "only a parameter or result can depend on a key")
	case TypeKindNamed:
		if IsPrimitiveType(expression.Name) {
			return nil
		}
		if _, ok := validation.profile.Types[expression.Name]; !ok {
			return validation.fail(path, "dangling type reference "+strconv.Quote(expression.Name))
		}
		return nil
	case TypeKindSet:
		return validation.setReference(expression.Set, memberPath(path, "set"))
	case TypeKindSymbol:
		return validation.setReference(expression.Symbol, memberPath(path, "symbol"))
	case TypeKindLiteral:
		if !utf8.ValidString(*expression.Literal) {
			return validation.fail(memberPath(path, "literal"), "a literal must be a valid UTF-8 string")
		}
		return nil
	case TypeKindOptional:
		return validation.typeExpression(*expression.Optional, memberPath(path, "optional"), depth+1)
	case TypeKindList:
		return validation.typeExpression(*expression.List, memberPath(path, "list"), depth+1)
	case TypeKindUnion:
		unionPath := memberPath(path, "union")
		if len(expression.Union) < 2 {
			return validation.fail(unionPath, "a union must list at least two alternatives")
		}
		seen := make(map[string]struct{}, len(expression.Union))
		for index, alternative := range expression.Union {
			alternativePath := elementPath(unionPath, index)
			if err := validation.typeExpression(alternative, alternativePath, depth+1); err != nil {
				return err
			}
			rendered := alternative.String()
			if _, duplicate := seen[rendered]; duplicate {
				return validation.fail(alternativePath, "duplicate union alternative "+rendered)
			}
			seen[rendered] = struct{}{}
		}
		return nil
	case TypeKindFunction:
		return validation.signature(expression.Function.Params, expression.Function.Returns, memberPath(path, "function"), depth+1, true)
	default:
		return validation.fail(path, invalidTypeFormReason)
	}
}

func (validation *validator) setReference(name, path string) error {
	if _, ok := validation.profile.SymbolSets[name]; !ok {
		return validation.fail(path, "dangling symbol set reference "+strconv.Quote(name))
	}
	return nil
}

func (validation *validator) tags(tags []string, path string) error {
	seen := make(map[string]struct{}, len(tags))
	for index, tag := range tags {
		tagPath := elementPath(path, index)
		if tag == "" {
			return validation.fail(tagPath, "an effect tag must not be empty")
		}
		if _, duplicate := seen[tag]; duplicate {
			return validation.fail(tagPath, "duplicate effect tag "+strconv.Quote(tag))
		}
		seen[tag] = struct{}{}
	}
	return nil
}

// identifier requires a name a script can write after a dot or as a variable.
func (validation *validator) identifier(name, path, role string) error {
	if reason := identifierDefect(name, validation.profile.Compile.ReservedGlobal); reason != "" {
		return validation.fail(path, role+" name "+strconv.Quote(name)+" "+reason)
	}
	return nil
}

func identifierDefect(name string, reservedGlobal bool) string {
	if !isPlainKey(name) {
		return "is not a Lua identifier"
	}
	if _, keyword := luaKeywords[name]; keyword || (reservedGlobal && name == "global") {
		return "is a reserved Lua keyword"
	}
	return ""
}

var luaKeywords = map[string]struct{}{
	"and": {}, "break": {}, "do": {}, "else": {}, "elseif": {}, "end": {},
	"false": {}, "for": {}, "function": {}, "goto": {}, "if": {}, "in": {},
	"local": {}, "nil": {}, "not": {}, "or": {}, "repeat": {}, "return": {},
	"then": {}, "true": {}, "until": {}, "while": {},
}
