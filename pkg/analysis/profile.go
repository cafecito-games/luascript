package analysis

import (
	"encoding/json"
	"io"
	"maps"
	"slices"
)

// ProfileSchemaVersion is the profile schema version this package reads and
// writes. It is independent of the LuaScript release.
const ProfileSchemaVersion = 1

const (
	// ChunkReturnsModule declares a returned table with named entry fields.
	ChunkReturnsModule = "module"
	// ChunkReturnsFunction declares a single function returned directly.
	ChunkReturnsFunction = "function"
)

// SupportedProfileVersions lists the profile schema versions the readers accept.
func SupportedProfileVersions() []int { return []int{ProfileSchemaVersion} }

// Profile declares the host API a script is analyzed against. It is static for
// a server session and is supplied either as a Go value or as JSON.
//
// A Profile is plain data. Pass it to ValidateProfile to obtain the validated,
// immutable form that analysis consumes. Omitted sections declare nothing.
type Profile struct {
	SchemaVersion int                       `json:"schema_version"`
	Compile       ProfileCompile            `json:"compile"`
	Sandbox       ProfileSandbox            `json:"sandbox,omitzero"`
	SymbolSets    map[string]SymbolSet      `json:"symbol_sets,omitempty"`
	KeySets       map[string]KeySet         `json:"key_sets,omitempty"`
	Globals       map[string]Global         `json:"globals,omitempty"`
	Types         map[string]TypeDefinition `json:"types,omitempty"`
	// Chunk is the entry contract. A nil Chunk imposes none.
	Chunk *Chunk `json:"chunk,omitempty"`
}

// ProfileCompile selects the compile options used for diagnostics.
type ProfileCompile struct {
	// ReservedGlobal treats Lua 5.5 "global" as a reserved keyword.
	ReservedGlobal bool `json:"reserved_global"`
	// MaxSourceBytes lowers the host's source size ceiling when positive. Zero
	// keeps the host ceiling. It can never raise the ceiling.
	MaxSourceBytes int `json:"max_source_bytes,omitempty"`
}

// ProfileSandbox describes how the host's sandbox differs from the live one,
// for analysis. The runtime is unaffected: hosts enable modules and enforce
// restrictions themselves.
type ProfileSandbox struct {
	// Modules states that the host sets VMOptions.ModuleLoader, so scripts
	// can call require. Profile.Globals cannot then declare require, nor can
	// Exclude remove it.
	Modules bool `json:"modules,omitempty"`
	// Exclude lists live globals ("coroutine") and library members
	// ("math.random") to remove from every editor query.
	Exclude []string `json:"exclude,omitempty"`
}

// IsZero reports whether the sandbox section changes nothing, in which case it
// is omitted from the encoded profile.
func (sandbox ProfileSandbox) IsZero() bool {
	return !sandbox.Modules && len(sandbox.Exclude) == 0
}

// SymbolSet declares a namespace of opaque symbols. Constants are members
// every document sees; each document context lists the rest.
type SymbolSet struct {
	Constants []Symbol `json:"constants,omitempty"`
	When      When     `json:"when,omitempty"`
	AnyOf     AnyOf    `json:"any_of,omitempty"`
}

// KeySet declares a collection of string keys. DocumentContext.Keys maps
// each declared key to its non-nil value type.
type KeySet struct {
	// Fallback must be KeyFallbackClosed or KeyFallbackDynamic.
	Fallback string `json:"fallback"`
}

const (
	// KeyFallbackClosed rejects an undeclared key.
	KeyFallbackClosed = "closed"
	// KeyFallbackDynamic admits undeclared keys with DynamicType values.
	KeyFallbackDynamic = "dynamic"
)

// Symbol is one member of a symbol set.
type Symbol struct {
	Name string `json:"name"`
	// Detail is a short display label such as a title.
	Detail string `json:"detail,omitempty"`
	// Documentation is Markdown.
	Documentation string `json:"documentation,omitempty"`
}

// Global declares a host global variable.
type Global struct {
	Type Type `json:"type"`
	// Summary is one line of plain text.
	Summary string `json:"summary,omitempty"`
	// Documentation is Markdown.
	Documentation string `json:"documentation,omitempty"`
	// Signature overrides the display text otherwise derived from Type.
	Signature string `json:"signature,omitempty"`
	When      When   `json:"when,omitempty"`
	AnyOf     AnyOf  `json:"any_of,omitempty"`
	// Effects tags a function-valued global with the effects of calling it.
	Effects []string `json:"effects,omitempty"`
}

// TypeDefinition declares a named object type. A field and a method of one
// type never share a name.
type TypeDefinition struct {
	// Fields are read with a dot.
	Fields map[string]Field `json:"fields,omitempty"`
	// Methods are called with a colon and implicitly receive self.
	Methods map[string]Method `json:"methods,omitempty"`
}

// Field declares a dot field of a named type. A function-valued field is
// called with a dot and receives no implicit self.
type Field struct {
	Type          Type     `json:"type"`
	Summary       string   `json:"summary,omitempty"`
	Documentation string   `json:"documentation,omitempty"`
	Signature     string   `json:"signature,omitempty"`
	When          When     `json:"when,omitempty"`
	AnyOf         AnyOf    `json:"any_of,omitempty"`
	Effects       []string `json:"effects,omitempty"`
}

// Method declares a colon method of a named type. Params excludes the
// implicit self. Empty Returns means the method returns no values.
type Method struct {
	Params        []Parameter `json:"params"`
	Returns       []Type      `json:"returns"`
	Summary       string      `json:"summary,omitempty"`
	Documentation string      `json:"documentation,omitempty"`
	Signature     string      `json:"signature,omitempty"`
	When          When        `json:"when,omitempty"`
	AnyOf         AnyOf       `json:"any_of,omitempty"`
	Effects       []string    `json:"effects,omitempty"`
}

// MarshalJSON always writes params and returns, because an empty list is a
// statement about arity rather than an omission.
func (method Method) MarshalJSON() ([]byte, error) {
	type encoded Method
	normalized := encoded(method)
	normalized.Params = presentParameters(method.Params)
	normalized.Returns = presentTypes(method.Returns)
	return json.Marshal(normalized)
}

// Chunk declares what a chunk returns and the entries the host may call.
type Chunk struct {
	// Returns is ChunkReturnsModule or ChunkReturnsFunction.
	Returns string `json:"returns"`
	// Entries is only for a module.
	Entries map[string]Entry `json:"entries,omitempty"`
	// EntryVariants declares disjoint alternatives for a module entry.
	// A name can occur in only one of Entries and EntryVariants.
	EntryVariants map[string][]Entry `json:"entry_variants,omitempty"`
	// Entry is required for a directly returned function. Only Params,
	// Returns and ForbidEffects apply.
	Entry *Entry `json:"entry,omitempty"`
}

// Entry declares a function the host calls. Parameter
// types bind by position, whatever the script names its parameters.
type Entry struct {
	Params  []Parameter `json:"params"`
	Returns []Type      `json:"returns"`
	When    When        `json:"when,omitempty"`
	AnyOf   AnyOf       `json:"any_of,omitempty"`
	// Required reports a missing entry when it is available. Entries are
	// optional by default.
	Required bool `json:"required,omitempty"`
	// ForbidEffects lists effect tags that must not be reachable from the entry.
	ForbidEffects []string `json:"forbid_effects,omitempty"`
}

// MarshalJSON always writes params and returns, because an empty list is a
// statement about arity rather than an omission.
func (entry Entry) MarshalJSON() ([]byte, error) {
	type encoded Entry
	normalized := encoded(entry)
	normalized.Params = presentParameters(entry.Params)
	normalized.Returns = presentTypes(entry.Returns)
	return json.Marshal(normalized)
}

// DefaultProfile returns the profile used when a host supplies none: the live
// sandbox, default compile options and no host declarations.
func DefaultProfile() Profile {
	return Profile{SchemaVersion: ProfileSchemaVersion}
}

// ParseProfile strictly decodes one JSON profile. It rejects unsupported
// versions, unknown fields, duplicate keys, trailing content, invalid UTF-8,
// input over MaxProfileBytes and nesting over MaxNestingDepth, each with a
// *ValidationError naming the path and reason.
//
// ParseProfile checks shape only. Call ValidateProfile, or use LoadProfile, to
// check meaning and obtain a profile that analysis accepts.
func ParseProfile(data []byte) (Profile, error) {
	root, err := parseStrictJSON(profileDocument, data, MaxProfileBytes)
	if err != nil {
		return Profile{}, err
	}
	return decoder{document: profileDocument}.profile(root)
}

// LoadProfile parses and validates one JSON profile.
func LoadProfile(data []byte) (*ValidatedProfile, error) {
	profile, err := ParseProfile(data)
	if err != nil {
		return nil, err
	}
	return ValidateProfile(profile)
}

// ReadProfile reads one JSON profile of at most MaxProfileBytes from reader,
// then parses and validates it.
func ReadProfile(reader io.Reader) (*ValidatedProfile, error) {
	data, err := readBounded(profileDocument, reader, MaxProfileBytes)
	if err != nil {
		return nil, err
	}
	return LoadProfile(data)
}

// UnmarshalJSON decodes with the strict rules of ParseProfile, so a profile
// embedded in a larger document is never read leniently.
func (profile *Profile) UnmarshalJSON(data []byte) error {
	decoded, err := ParseProfile(data)
	if err != nil {
		return err
	}
	*profile = decoded
	return nil
}

const profileDocument = "profile"

func cloneProfile(profile Profile) Profile {
	clone := profile
	clone.Sandbox.Exclude = slices.Clone(profile.Sandbox.Exclude)
	clone.KeySets = maps.Clone(profile.KeySets)
	clone.SymbolSets = cloneMap(profile.SymbolSets, cloneSymbolSet)
	clone.Globals = cloneMap(profile.Globals, func(global Global) Global {
		return Global(cloneField(Field(global)))
	})
	clone.Types = cloneMap(profile.Types, cloneTypeDefinition)
	if profile.Chunk != nil {
		chunk := cloneChunk(*profile.Chunk)
		clone.Chunk = &chunk
	}
	return clone
}

func cloneSymbolSet(set SymbolSet) SymbolSet {
	set.Constants = slices.Clone(set.Constants)
	set.When = cloneWhen(set.When)
	set.AnyOf = cloneSlice(set.AnyOf, cloneWhen)
	return set
}

func cloneTypeDefinition(definition TypeDefinition) TypeDefinition {
	return TypeDefinition{
		Fields:  cloneMap(definition.Fields, cloneField),
		Methods: cloneMap(definition.Methods, cloneMethod),
	}
}

func cloneField(field Field) Field {
	field.Type = cloneType(field.Type)
	field.When = cloneWhen(field.When)
	field.AnyOf = cloneSlice(field.AnyOf, cloneWhen)
	field.Effects = slices.Clone(field.Effects)
	return field
}

func cloneMethod(method Method) Method {
	method.Params = cloneParameters(method.Params)
	method.Returns = cloneTypes(method.Returns)
	method.When = cloneWhen(method.When)
	method.AnyOf = cloneSlice(method.AnyOf, cloneWhen)
	method.Effects = slices.Clone(method.Effects)
	return method
}

func cloneChunk(chunk Chunk) Chunk {
	chunk.Entries = cloneMap(chunk.Entries, cloneEntry)
	chunk.EntryVariants = cloneMap(chunk.EntryVariants, func(entries []Entry) []Entry {
		return cloneSlice(entries, cloneEntry)
	})
	if chunk.Entry != nil {
		entry := cloneEntry(*chunk.Entry)
		chunk.Entry = &entry
	}
	return chunk
}

func cloneEntry(entry Entry) Entry {
	entry.Params = cloneParameters(entry.Params)
	entry.Returns = cloneTypes(entry.Returns)
	entry.When = cloneWhen(entry.When)
	entry.AnyOf = cloneSlice(entry.AnyOf, cloneWhen)
	entry.ForbidEffects = slices.Clone(entry.ForbidEffects)
	return entry
}

func cloneSlice[V any](values []V, cloneValue func(V) V) []V {
	clone := slices.Clone(values)
	for i, v := range values {
		clone[i] = cloneValue(v)
	}
	return clone
}

func cloneMap[V any](values map[string]V, cloneValue func(V) V) map[string]V {
	if values == nil {
		return nil
	}
	clone := make(map[string]V, len(values))
	for name, value := range values {
		clone[name] = cloneValue(value)
	}
	return clone
}

func sortedNames[V any](values map[string]V) []string {
	return slices.Sorted(maps.Keys(values))
}

func (reader decoder) profile(root *jsonNode) (Profile, error) {
	if err := reader.schemaVersion(root, ProfileSchemaVersion); err != nil {
		return Profile{}, err
	}
	members, err := reader.object(root, rootPath,
		"schema_version", "compile", "sandbox", "symbol_sets", "key_sets", "globals", "types", "chunk")
	if err != nil {
		return Profile{}, err
	}
	profile := Profile{SchemaVersion: ProfileSchemaVersion}

	if node, ok := members["compile"]; ok {
		path := memberPath(rootPath, "compile")
		fields, err := reader.object(node, path, "reserved_global", "max_source_bytes")
		if err != nil {
			return Profile{}, err
		}
		if profile.Compile.ReservedGlobal, err = reader.optionalBoolean(fields, path, "reserved_global"); err != nil {
			return Profile{}, err
		}
		if limit, ok := fields["max_source_bytes"]; ok {
			limitPath := memberPath(path, "max_source_bytes")
			value, err := reader.integer(limit, limitPath)
			if err != nil {
				return Profile{}, err
			}
			if value < 0 || value > maxSourceBytesCeiling {
				return Profile{}, reader.fail(limitPath, sourceBytesRangeReason)
			}
			profile.Compile.MaxSourceBytes = int(value)
		}
	}

	if node, ok := members["sandbox"]; ok {
		path := memberPath(rootPath, "sandbox")
		fields, err := reader.object(node, path, "modules", "exclude")
		if err != nil {
			return Profile{}, err
		}
		if profile.Sandbox.Modules, err = reader.optionalBoolean(fields, path, "modules"); err != nil {
			return Profile{}, err
		}
		if profile.Sandbox.Exclude, err = reader.optionalTextList(fields, path, "exclude"); err != nil {
			return Profile{}, err
		}
	}

	if profile.SymbolSets, err = decodeMap(reader, members, rootPath, "symbol_sets", reader.symbolSet); err != nil {
		return Profile{}, err
	}
	if profile.KeySets, err = decodeMap(reader, members, rootPath, "key_sets", reader.keySet); err != nil {
		return Profile{}, err
	}
	if profile.Globals, err = decodeMap(reader, members, rootPath, "globals", reader.global); err != nil {
		return Profile{}, err
	}
	if profile.Types, err = decodeMap(reader, members, rootPath, "types", reader.typeDefinition); err != nil {
		return Profile{}, err
	}

	if node, ok := members["chunk"]; ok {
		path := memberPath(rootPath, "chunk")
		fields, err := reader.object(node, path, "returns", "entries", "entry", "entry_variants")
		if err != nil {
			return Profile{}, err
		}
		var chunk Chunk
		if chunk.Returns, err = reader.requiredText(fields, path, "returns"); err != nil {
			return Profile{}, err
		}
		if chunk.Entries, err = decodeMap(reader, fields, path, "entries", reader.entry); err != nil {
			return Profile{}, err
		}
		if chunk.EntryVariants, err = decodeMap(reader, fields, path, "entry_variants", reader.entryVariants); err != nil {
			return Profile{}, err
		}
		if node, ok := fields["entry"]; ok {
			entryPath := memberPath(path, "entry")
			members, err := reader.object(node, entryPath, "params", "returns", "forbid_effects")
			if err != nil {
				return Profile{}, err
			}
			entry, err := reader.entryFields(members, entryPath)
			if err != nil {
				return Profile{}, err
			}
			chunk.Entry = &entry
		}
		if err := chunk.validateShape(path); err != nil {
			return Profile{}, err
		}
		profile.Chunk = &chunk
	}
	return profile, nil
}

// decodeMap decodes an optional object whose keys are declared names. An absent
// object decodes to a nil map.
func decodeMap[V any](reader decoder, members map[string]*jsonNode, parent, key string, decodeValue func(*jsonNode, string) (V, error)) (map[string]V, error) {
	node, ok := members[key]
	if !ok {
		return nil, nil
	}
	path := memberPath(parent, key)
	if err := reader.expect(node, path, jsonObject); err != nil {
		return nil, err
	}
	values := make(map[string]V, len(node.members))
	for _, member := range node.members {
		value, err := decodeValue(member.value, memberPath(path, member.key))
		if err != nil {
			return nil, err
		}
		values[member.key] = value
	}
	return values, nil
}

func decodeList[V any](reader decoder, node *jsonNode, path string, decodeValue func(*jsonNode, string) (V, error)) ([]V, error) {
	if err := reader.expect(node, path, jsonArray); err != nil {
		return nil, err
	}
	values := make([]V, len(node.elements))
	for index, element := range node.elements {
		value, err := decodeValue(element, elementPath(path, index))
		if err != nil {
			return nil, err
		}
		values[index] = value
	}
	return values, nil
}

func (reader decoder) entryVariants(node *jsonNode, path string) ([]Entry, error) {
	return decodeList(reader, node, path, reader.entry)
}

func (reader decoder) keySet(node *jsonNode, path string) (KeySet, error) {
	members, err := reader.object(node, path, "fallback")
	if err != nil {
		return KeySet{}, err
	}
	fallback, err := reader.requiredText(members, path, "fallback")
	return KeySet{Fallback: fallback}, err
}

func (reader decoder) symbolSet(node *jsonNode, path string) (SymbolSet, error) {
	members, err := reader.object(node, path, "constants", "when", "any_of")
	if err != nil {
		return SymbolSet{}, err
	}
	var set SymbolSet
	if constants, ok := members["constants"]; ok {
		if set.Constants, err = reader.symbols(constants, memberPath(path, "constants")); err != nil {
			return SymbolSet{}, err
		}
	}
	if set.When, set.AnyOf, err = reader.gate(members, path); err != nil {
		return SymbolSet{}, err
	}
	return set, nil
}

func (reader decoder) symbols(node *jsonNode, path string) ([]Symbol, error) {
	if err := reader.expect(node, path, jsonArray); err != nil {
		return nil, err
	}
	symbols := make([]Symbol, 0, len(node.elements))
	for index, element := range node.elements {
		symbolPath := elementPath(path, index)
		members, err := reader.object(element, symbolPath, "name", "detail", "documentation")
		if err != nil {
			return nil, err
		}
		var symbol Symbol
		if symbol.Name, err = reader.requiredText(members, symbolPath, "name"); err != nil {
			return nil, err
		}
		if symbol.Detail, err = reader.optionalText(members, symbolPath, "detail"); err != nil {
			return nil, err
		}
		if symbol.Documentation, err = reader.optionalText(members, symbolPath, "documentation"); err != nil {
			return nil, err
		}
		symbols = append(symbols, symbol)
	}
	return symbols, nil
}

// memberDetails are the descriptive fields shared by globals, fields and methods.
type memberDetails struct {
	summary       string
	documentation string
	signature     string
	when          When
	anyOf         AnyOf
	effects       []string
}

var memberDetailKeys = []string{"summary", "documentation", "signature", "when", "any_of", "effects"}

func (reader decoder) memberDetails(members map[string]*jsonNode, path string) (memberDetails, error) {
	var details memberDetails
	var err error
	if details.summary, err = reader.optionalText(members, path, "summary"); err != nil {
		return memberDetails{}, err
	}
	if details.documentation, err = reader.optionalText(members, path, "documentation"); err != nil {
		return memberDetails{}, err
	}
	if details.signature, err = reader.optionalText(members, path, "signature"); err != nil {
		return memberDetails{}, err
	}
	if details.when, details.anyOf, err = reader.gate(members, path); err != nil {
		return memberDetails{}, err
	}
	if details.effects, err = reader.optionalTextList(members, path, "effects"); err != nil {
		return memberDetails{}, err
	}
	return details, nil
}

func (reader decoder) field(node *jsonNode, path string) (Field, error) {
	members, err := reader.object(node, path, append([]string{"type"}, memberDetailKeys...)...)
	if err != nil {
		return Field{}, err
	}
	expression, err := reader.requiredType(members, path)
	if err != nil {
		return Field{}, err
	}
	details, err := reader.memberDetails(members, path)
	if err != nil {
		return Field{}, err
	}
	return Field{
		Type:          expression,
		Summary:       details.summary,
		Documentation: details.documentation,
		Signature:     details.signature,
		When:          details.when,
		AnyOf:         details.anyOf,
		Effects:       details.effects,
	}, nil
}

func (reader decoder) global(node *jsonNode, path string) (Global, error) {
	field, err := reader.field(node, path)
	if err != nil {
		return Global{}, err
	}
	return Global(field), nil
}

func (reader decoder) typeDefinition(node *jsonNode, path string) (TypeDefinition, error) {
	members, err := reader.object(node, path, "fields", "methods")
	if err != nil {
		return TypeDefinition{}, err
	}
	var definition TypeDefinition
	if definition.Fields, err = decodeMap(reader, members, path, "fields", reader.field); err != nil {
		return TypeDefinition{}, err
	}
	if definition.Methods, err = decodeMap(reader, members, path, "methods", reader.method); err != nil {
		return TypeDefinition{}, err
	}
	return definition, nil
}

func (reader decoder) method(node *jsonNode, path string) (Method, error) {
	members, err := reader.object(node, path, append([]string{"params", "returns"}, memberDetailKeys...)...)
	if err != nil {
		return Method{}, err
	}
	signature, err := reader.signature(members, path)
	if err != nil {
		return Method{}, err
	}
	details, err := reader.memberDetails(members, path)
	if err != nil {
		return Method{}, err
	}
	return Method{
		Params:        signature.Params,
		Returns:       signature.Returns,
		Summary:       details.summary,
		Documentation: details.documentation,
		Signature:     details.signature,
		When:          details.when,
		AnyOf:         details.anyOf,
		Effects:       details.effects,
	}, nil
}

func (reader decoder) entry(node *jsonNode, path string) (Entry, error) {
	members, err := reader.object(node, path, "params", "returns", "when", "any_of", "required", "forbid_effects")
	if err != nil {
		return Entry{}, err
	}
	return reader.entryFields(members, path)
}

func (reader decoder) entryFields(members map[string]*jsonNode, path string) (Entry, error) {
	signature, err := reader.signature(members, path)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{Params: signature.Params, Returns: signature.Returns}
	if entry.When, entry.AnyOf, err = reader.gate(members, path); err != nil {
		return Entry{}, err
	}
	if entry.Required, err = reader.optionalBoolean(members, path, "required"); err != nil {
		return Entry{}, err
	}
	if entry.ForbidEffects, err = reader.optionalTextList(members, path, "forbid_effects"); err != nil {
		return Entry{}, err
	}
	return entry, nil
}
