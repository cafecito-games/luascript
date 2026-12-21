package analysis

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"unicode/utf8"
)

const (
	// MaxProfileBytes bounds the encoded size of a profile accepted by the
	// JSON readers. Larger input is rejected, never truncated.
	MaxProfileBytes = 4 << 20
	// MaxDocumentContextBytes bounds the encoded size of a document context
	// accepted by the JSON readers. Larger input is rejected, never truncated.
	MaxDocumentContextBytes = 1 << 20
	// MaxNestingDepth bounds how deeply objects and arrays may nest in a
	// profile or document context, and how deeply type expressions may nest
	// in Go declarations.
	MaxNestingDepth = 64
	// MaxTypeExpressions bounds how many type expressions, counting nested
	// ones, a single profile or document context may declare. JSON input
	// within the byte limits cannot reach it; it stops Go declarations that
	// share or cycle through type values from expanding without bound.
	MaxTypeExpressions = 1 << 20
)

type jsonKind int

const (
	jsonNull jsonKind = iota
	jsonBoolean
	jsonNumber
	jsonString
	jsonArray
	jsonObject
)

func (kind jsonKind) String() string {
	switch kind {
	case jsonNull:
		return "null"
	case jsonBoolean:
		return "a boolean"
	case jsonNumber:
		return "a number"
	case jsonString:
		return "a string"
	case jsonArray:
		return "an array"
	default:
		return "an object"
	}
}

type jsonMember struct {
	key   string
	value *jsonNode
}

// jsonNode is a parsed JSON value that keeps object members in source order,
// so decoding reports defects deterministically.
type jsonNode struct {
	kind     jsonKind
	text     string
	boolean  bool
	elements []*jsonNode
	members  []jsonMember
}

// parseStrictJSON parses exactly one JSON document. Unlike encoding/json it
// rejects duplicate object keys, invalid UTF-8, trailing content, oversized
// input and excessive nesting instead of resolving them silently.
func parseStrictJSON(document string, data []byte, maxBytes int) (*jsonNode, error) {
	if len(data) > maxBytes {
		return nil, &ValidationError{
			Document: document,
			Path:     rootPath,
			Reason:   fmt.Sprintf("document is %d bytes, exceeding the %d byte limit", len(data), maxBytes),
		}
	}
	if !utf8.Valid(data) {
		return nil, &ValidationError{Document: document, Path: rootPath, Reason: "document is not valid UTF-8"}
	}

	var raw json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&raw); err != nil {
		reason := "malformed JSON: " + err.Error()
		if errors.Is(err, io.EOF) {
			reason = "document is empty"
		}
		return nil, &ValidationError{Document: document, Path: rootPath, Reason: reason}
	}
	if len(bytes.TrimLeft(data[decoder.InputOffset():], " \t\r\n")) != 0 {
		return nil, &ValidationError{
			Document: document,
			Path:     rootPath,
			Reason:   fmt.Sprintf("trailing content after the JSON document at byte offset %d", decoder.InputOffset()),
		}
	}

	parser := strictParser{document: document, decoder: json.NewDecoder(bytes.NewReader(raw))}
	parser.decoder.UseNumber()
	return parser.value(rootPath, 0)
}

type strictParser struct {
	document string
	decoder  *json.Decoder
}

func (parser *strictParser) fail(path, reason string) error {
	return &ValidationError{Document: parser.document, Path: path, Reason: reason}
}

func (parser *strictParser) value(path string, depth int) (*jsonNode, error) {
	token, err := parser.decoder.Token()
	if err != nil {
		return nil, parser.fail(path, "malformed JSON: "+err.Error())
	}
	switch token := token.(type) {
	case nil:
		return &jsonNode{kind: jsonNull}, nil
	case bool:
		return &jsonNode{kind: jsonBoolean, boolean: token}, nil
	case json.Number:
		return &jsonNode{kind: jsonNumber, text: token.String()}, nil
	case string:
		return &jsonNode{kind: jsonString, text: token}, nil
	case json.Delim:
		if depth >= MaxNestingDepth {
			return nil, parser.fail(path, "nesting exceeds "+strconv.Itoa(MaxNestingDepth)+" levels")
		}
		if token == '[' {
			return parser.array(path, depth)
		}
		return parser.object(path, depth)
	default:
		return nil, parser.fail(path, "malformed JSON")
	}
}

func (parser *strictParser) array(path string, depth int) (*jsonNode, error) {
	node := &jsonNode{kind: jsonArray}
	for parser.decoder.More() {
		element, err := parser.value(elementPath(path, len(node.elements)), depth+1)
		if err != nil {
			return nil, err
		}
		node.elements = append(node.elements, element)
	}
	if _, err := parser.decoder.Token(); err != nil {
		return nil, parser.fail(path, "malformed JSON: "+err.Error())
	}
	return node, nil
}

func (parser *strictParser) object(path string, depth int) (*jsonNode, error) {
	node := &jsonNode{kind: jsonObject}
	seen := make(map[string]struct{})
	for parser.decoder.More() {
		token, err := parser.decoder.Token()
		if err != nil {
			return nil, parser.fail(path, "malformed JSON: "+err.Error())
		}
		key, ok := token.(string)
		if !ok {
			return nil, parser.fail(path, "malformed JSON")
		}
		keyPath := memberPath(path, key)
		if _, duplicate := seen[key]; duplicate {
			return nil, parser.fail(keyPath, "duplicate key")
		}
		seen[key] = struct{}{}
		value, err := parser.value(keyPath, depth+1)
		if err != nil {
			return nil, err
		}
		node.members = append(node.members, jsonMember{key: key, value: value})
	}
	if _, err := parser.decoder.Token(); err != nil {
		return nil, parser.fail(path, "malformed JSON: "+err.Error())
	}
	return node, nil
}

// readBounded reads at most maxBytes from reader and rejects longer input
// explicitly rather than analyzing a truncated prefix.
func readBounded(document string, reader io.Reader, maxBytes int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, int64(maxBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: reading input: %w", document, err)
	}
	if len(data) > maxBytes {
		return nil, &ValidationError{
			Document: document,
			Path:     rootPath,
			Reason:   fmt.Sprintf("document exceeds the %d byte limit", maxBytes),
		}
	}
	return data, nil
}

// decoder maps a parsed JSON tree onto the profile and context models. It
// checks shape only; meaning is checked by validation so that JSON input and
// Go declarations pass through the same rules.
type decoder struct {
	document string
}

func (reader decoder) fail(path, reason string) error {
	return &ValidationError{Document: reader.document, Path: path, Reason: reason}
}

func (reader decoder) expect(node *jsonNode, path string, kind jsonKind) error {
	if node.kind != kind {
		return reader.fail(path, "must be "+kind.String()+", not "+node.kind.String())
	}
	return nil
}

// object returns the members of an object node after rejecting any key outside
// allowed, so a field this reader does not understand is never ignored.
func (reader decoder) object(node *jsonNode, path string, allowed ...string) (map[string]*jsonNode, error) {
	if err := reader.expect(node, path, jsonObject); err != nil {
		return nil, err
	}
	members := make(map[string]*jsonNode, len(node.members))
	for _, member := range node.members {
		if !slices.Contains(allowed, member.key) {
			return nil, reader.fail(memberPath(path, member.key), "unknown field")
		}
		members[member.key] = member.value
	}
	return members, nil
}

func (reader decoder) text(node *jsonNode, path string) (string, error) {
	if err := reader.expect(node, path, jsonString); err != nil {
		return "", err
	}
	return node.text, nil
}

func (reader decoder) optionalText(members map[string]*jsonNode, parent, key string) (string, error) {
	node, ok := members[key]
	if !ok {
		return "", nil
	}
	return reader.text(node, memberPath(parent, key))
}

func (reader decoder) boolean(node *jsonNode, path string) (bool, error) {
	if err := reader.expect(node, path, jsonBoolean); err != nil {
		return false, err
	}
	return node.boolean, nil
}

func (reader decoder) optionalBoolean(members map[string]*jsonNode, parent, key string) (bool, error) {
	node, ok := members[key]
	if !ok {
		return false, nil
	}
	return reader.boolean(node, memberPath(parent, key))
}

// integer accepts only an integer literal. A fraction or exponent is rejected
// even when its value is whole, so every accepted document has one spelling.
func (reader decoder) integer(node *jsonNode, path string) (int64, error) {
	if err := reader.expect(node, path, jsonNumber); err != nil {
		return 0, err
	}
	value, err := strconv.ParseInt(node.text, 10, 64)
	if err != nil {
		return 0, reader.fail(path, "must be an integer literal within the 64-bit signed range")
	}
	return value, nil
}

func (reader decoder) textList(node *jsonNode, path string) ([]string, error) {
	if err := reader.expect(node, path, jsonArray); err != nil {
		return nil, err
	}
	values := make([]string, 0, len(node.elements))
	for index, element := range node.elements {
		value, err := reader.text(element, elementPath(path, index))
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (reader decoder) optionalTextList(members map[string]*jsonNode, parent, key string) ([]string, error) {
	node, ok := members[key]
	if !ok {
		return nil, nil
	}
	return reader.textList(node, memberPath(parent, key))
}

// schemaVersion is checked before any other field so that a document written
// for a later schema reports its version rather than its first unknown field.
func (reader decoder) schemaVersion(root *jsonNode, supported int) error {
	if err := reader.expect(root, rootPath, jsonObject); err != nil {
		return err
	}
	path := memberPath(rootPath, "schema_version")
	for _, member := range root.members {
		if member.key != "schema_version" {
			continue
		}
		if member.value.kind == jsonNumber {
			if version, err := strconv.ParseInt(member.value.text, 10, 64); err == nil && version == int64(supported) {
				return nil
			}
		}
		return reader.fail(path, unsupportedVersionReason(supported))
	}
	return reader.fail(path, "missing; "+unsupportedVersionReason(supported))
}

func unsupportedVersionReason(supported int) string {
	return "unsupported schema version; this reader supports the integer " + strconv.Itoa(supported)
}
