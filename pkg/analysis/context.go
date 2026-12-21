package analysis

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
)

// DocumentContextSchemaVersion is the document context schema version this
// package reads and writes.
const DocumentContextSchemaVersion = 1

// SupportedDocumentContextVersions lists the document context schema versions
// the readers accept.
func SupportedDocumentContextVersions() []int { return []int{DocumentContextSchemaVersion} }

// DocumentContext is the per-document state an editor supplies alongside a
// profile. Each context replaces the previous one whole; an omitted collection
// is empty.
//
// A DocumentContext is plain data. Pass it to ValidatedProfile.ValidateContext
// to check it against the profile.
type DocumentContext struct {
	SchemaVersion int `json:"schema_version"`
	// Conditions are the active values that when gates test.
	Conditions map[string]Scalar `json:"conditions,omitempty"`
	// Symbols lists each set's members for this document, in declaration
	// order. The profile's constants are members as well and are not repeated.
	Symbols map[string][]Symbol `json:"symbols,omitempty"`
	// Keys maps each key set to the exact strings and non-nil value types
	// declared in this document. Keys need not be Lua identifiers.
	Keys map[string]map[string]Type `json:"keys,omitempty"`
	// Fields adds dot fields for this document only. Each key is a declared
	// type name followed by a dot path of its fields, such as "Context.params",
	// and each value maps the added field names to their declarations.
	Fields map[string]map[string]ContextField `json:"fields,omitempty"`
}

// ContextField is a dot field a document context adds to a field path.
type ContextField struct {
	Type Type `json:"type"`
	// Detail is display metadata such as a value range. It carries no meaning
	// for analysis.
	Detail string `json:"detail,omitempty"`
}

// EmptyDocumentContext returns the context used when an editor supplies none.
func EmptyDocumentContext() DocumentContext {
	return DocumentContext{SchemaVersion: DocumentContextSchemaVersion}
}

// ParseDocumentContext strictly decodes one JSON document context, with the
// same rejections as ParseProfile and a limit of MaxDocumentContextBytes.
//
// It checks shape only. A context has meaning only against a profile: call
// ValidatedProfile.ValidateContext, or use ValidatedProfile.LoadContext.
func ParseDocumentContext(data []byte) (DocumentContext, error) {
	root, err := parseStrictJSON(contextDocument, data, MaxDocumentContextBytes)
	if err != nil {
		return DocumentContext{}, err
	}
	return decoder{document: contextDocument}.documentContext(root)
}

// UnmarshalJSON decodes with the strict rules of ParseDocumentContext.
func (context *DocumentContext) UnmarshalJSON(data []byte) error {
	decoded, err := ParseDocumentContext(data)
	if err != nil {
		return err
	}
	*context = decoded
	return nil
}

// Equal reports whether both contexts declare the same thing, treating nil and
// empty collections alike. A server uses it to ignore an identical push.
func (context DocumentContext) Equal(other DocumentContext) bool {
	left, leftErr := json.Marshal(context)
	right, rightErr := json.Marshal(other)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

const contextDocument = "context"

func cloneDocumentContext(context DocumentContext) DocumentContext {
	clone := DocumentContext{SchemaVersion: context.SchemaVersion}
	clone.Conditions = cloneMap(context.Conditions, Scalar.normalized)
	clone.Symbols = cloneMap(context.Symbols, slices.Clone[[]Symbol])
	clone.Keys = cloneMap(context.Keys, func(keys map[string]Type) map[string]Type {
		return cloneMap(keys, cloneType)
	})
	clone.Fields = cloneMap(context.Fields, func(fields map[string]ContextField) map[string]ContextField {
		return cloneMap(fields, func(field ContextField) ContextField {
			field.Type = cloneType(field.Type)
			return field
		})
	})
	return clone
}

func (reader decoder) documentContext(root *jsonNode) (DocumentContext, error) {
	if err := reader.schemaVersion(root, DocumentContextSchemaVersion); err != nil {
		return DocumentContext{}, err
	}
	members, err := reader.object(root, rootPath, "schema_version", "conditions", "symbols", "keys", "fields")
	if err != nil {
		return DocumentContext{}, err
	}
	context := DocumentContext{SchemaVersion: DocumentContextSchemaVersion}
	if context.Conditions, err = decodeMap(reader, members, rootPath, "conditions", reader.scalar); err != nil {
		return DocumentContext{}, err
	}
	if context.Symbols, err = decodeMap(reader, members, rootPath, "symbols", reader.symbols); err != nil {
		return DocumentContext{}, err
	}
	if context.Keys, err = decodeMap(reader, members, rootPath, "keys", reader.keys); err != nil {
		return DocumentContext{}, err
	}
	context.Fields, err = decodeMap(reader, members, rootPath, "fields", func(node *jsonNode, path string) (map[string]ContextField, error) {
		if err := reader.expect(node, path, jsonObject); err != nil {
			return nil, err
		}
		fields := make(map[string]ContextField, len(node.members))
		for _, member := range node.members {
			fieldPath := memberPath(path, member.key)
			fieldMembers, err := reader.object(member.value, fieldPath, "type", "detail")
			if err != nil {
				return nil, err
			}
			var field ContextField
			if field.Type, err = reader.requiredType(fieldMembers, fieldPath); err != nil {
				return nil, err
			}
			if field.Detail, err = reader.optionalText(fieldMembers, fieldPath, "detail"); err != nil {
				return nil, err
			}
			fields[member.key] = field
		}
		return fields, nil
	})
	if err != nil {
		return DocumentContext{}, err
	}
	return context, nil
}

func (reader decoder) keys(node *jsonNode, path string) (map[string]Type, error) {
	if err := reader.expect(node, path, jsonObject); err != nil {
		return nil, err
	}
	keys := make(map[string]Type, len(node.members))
	for _, member := range node.members {
		value, err := reader.typeExpression(member.value, memberPath(path, member.key))
		if err != nil {
			return nil, err
		}
		keys[member.key] = value
	}
	return keys, nil
}

// ValidatedContext is a document context that passed validation against one
// profile. It is immutable and safe for concurrent use; every accessor returns
// a copy.
type ValidatedContext struct {
	profile *ValidatedProfile
	context DocumentContext
	// targets maps each field path to the object type it resolves to.
	targets map[string]string
	// keyNames caches the sorted choices for completion and typo suggestions.
	keyNames map[string][]string
}

// ValidateContext checks a document context against the profile. On failure it
// returns a *ValidationError naming the path and reason of the first defect in
// a deterministic order, and no context, so a caller keeps whatever context it
// held before.
func (validated *ValidatedProfile) ValidateContext(context DocumentContext) (*ValidatedContext, error) {
	validation := &validator{document: contextDocument, profile: validated.profile}
	if context.SchemaVersion != DocumentContextSchemaVersion {
		return nil, validation.fail(memberPath(rootPath, "schema_version"), unsupportedVersionReason(DocumentContextSchemaVersion))
	}

	conditionsPath := memberPath(rootPath, "conditions")
	for _, key := range sortedNames(context.Conditions) {
		path := memberPath(conditionsPath, key)
		if key == "" {
			return nil, validation.fail(path, "a condition name must not be empty")
		}
		if context.Conditions[key].Kind == ScalarInvalid {
			return nil, validation.fail(path, invalidScalarReason)
		}
	}

	symbolsPath := memberPath(rootPath, "symbols")
	for _, name := range sortedNames(context.Symbols) {
		path := memberPath(symbolsPath, name)
		set, declared := validated.profile.SymbolSets[name]
		if !declared {
			return nil, validation.fail(path, "undeclared symbol set "+strconv.Quote(name))
		}
		if err := validation.symbols(context.Symbols[name], path, set.Constants); err != nil {
			return nil, err
		}
	}

	keyNames, err := validation.keys(context.Keys)
	if err != nil {
		return nil, err
	}

	targets := make(map[string]string, len(context.Fields))
	fieldsPath := memberPath(rootPath, "fields")
	for _, key := range sortedNames(context.Fields) {
		path := memberPath(fieldsPath, key)
		segments := strings.Split(key, ".")
		for _, segment := range segments {
			if !isPlainKey(segment) {
				return nil, validation.fail(path, "invalid field path "+strconv.Quote(key)+"; expected a type name followed by dot-separated field names")
			}
		}
		target, _, reason := resolveFieldPath(validated.profile.Types, segments[0], segments[1:])
		if reason != "" {
			return nil, validation.fail(path, "unresolved field path "+strconv.Quote(key)+": "+reason)
		}
		targets[key] = target
		definition := validated.profile.Types[target]
		for _, name := range sortedNames(context.Fields[key]) {
			fieldPath := memberPath(path, name)
			if err := validation.identifier(name, fieldPath, "field"); err != nil {
				return nil, err
			}
			if _, collision := definition.Fields[name]; collision {
				return nil, validation.fail(fieldPath, "collides with the profile field "+strconv.Quote(name)+" of type "+strconv.Quote(target))
			}
			if _, collision := definition.Methods[name]; collision {
				return nil, validation.fail(fieldPath, "collides with the profile method "+strconv.Quote(name)+" of type "+strconv.Quote(target))
			}
			if err := validation.typeExpression(context.Fields[key][name].Type, memberPath(fieldPath, "type"), 0); err != nil {
				return nil, err
			}
		}
	}
	// Copying after validation keeps the copy bounded: every type it walks has
	// already passed the nesting and size limits.
	return &ValidatedContext{profile: validated, context: cloneDocumentContext(context), targets: targets, keyNames: keyNames}, nil
}

// LoadContext parses and validates one JSON document context.
func (validated *ValidatedProfile) LoadContext(data []byte) (*ValidatedContext, error) {
	context, err := ParseDocumentContext(data)
	if err != nil {
		return nil, err
	}
	return validated.ValidateContext(context)
}

// ReadContext reads one JSON document context of at most
// MaxDocumentContextBytes from reader, then parses and validates it.
func (validated *ValidatedProfile) ReadContext(reader io.Reader) (*ValidatedContext, error) {
	data, err := readBounded(contextDocument, reader, MaxDocumentContextBytes)
	if err != nil {
		return nil, err
	}
	return validated.LoadContext(data)
}

// Profile returns the profile the context was validated against.
func (validated *ValidatedContext) Profile() *ValidatedProfile {
	return validated.profile
}

// Context returns a copy of the validated declarations.
func (validated *ValidatedContext) Context() DocumentContext {
	return cloneDocumentContext(validated.context)
}

// Equal reports whether both contexts were validated against the same profile
// and declare the same thing.
func (validated *ValidatedContext) Equal(other *ValidatedContext) bool {
	return other != nil && validated.profile == other.profile && validated.context.Equal(other.context)
}

// Conditions returns a copy of the active condition values.
func (validated *ValidatedContext) Conditions() map[string]Scalar {
	return cloneMap(validated.context.Conditions, Scalar.normalized)
}

// Available reports whether a gate passes under the active conditions.
func (validated *ValidatedContext) Available(gate When) bool {
	return gate.Matches(validated.context.Conditions)
}

// FailedConditions returns the predicates of a gate that the active
// conditions do not satisfy, in sorted condition order, each with the active
// value. It is empty exactly when Available reports true.
func (validated *ValidatedContext) FailedConditions(gate When) []FailedCondition {
	return gate.Failures(validated.context.Conditions)
}

func (validated *ValidatedContext) available(when When, anyOf AnyOf) bool {
	if anyOf != nil {
		return anyOf.Matches(validated.context.Conditions)
	}
	return validated.Available(when)
}

func (validated *ValidatedContext) failures(when When, anyOf AnyOf) []FailedCondition {
	if anyOf != nil {
		return anyOf.Failures(validated.context.Conditions)
	}
	return validated.FailedConditions(when)
}

// SetMembers returns every member of a symbol set for this document: the
// profile's constants followed by the document's symbols, each in declaration
// order. It returns false when the profile declares no such set.
func (validated *ValidatedContext) SetMembers(set string) ([]Symbol, bool) {
	declared, ok := validated.profile.profile.SymbolSets[set]
	if !ok {
		return nil, false
	}
	members := make([]Symbol, 0, len(declared.Constants)+len(validated.context.Symbols[set]))
	members = append(members, declared.Constants...)
	return append(members, validated.context.Symbols[set]...), true
}

// Keys returns a copy of the explicitly declared key types for set. It
// returns false when the profile declares no such set.
func (validated *ValidatedContext) Keys(set string) (map[string]Type, bool) {
	_, declared := validated.profile.profile.KeySets[set]
	return cloneMap(validated.context.Keys[set], cloneType), declared
}

// FieldPaths returns the field paths this document extends, in sorted order.
func (validated *ValidatedContext) FieldPaths() []string {
	return sortedNames(validated.context.Fields)
}

// Fields returns a copy of the fields this document adds at a field path such
// as "Context.params", with the name of the object type the path resolves to.
// It returns false when the document does not extend that path.
func (validated *ValidatedContext) Fields(path string) (fields map[string]ContextField, target string, ok bool) {
	declared, ok := validated.context.Fields[path]
	if !ok {
		return nil, "", false
	}
	return cloneDocumentContext(DocumentContext{Fields: map[string]map[string]ContextField{path: declared}}).Fields[path],
		validated.targets[path], true
}
