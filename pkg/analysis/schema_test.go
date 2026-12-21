package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// schemaChecker evaluates the subset of JSON Schema 2020-12 the published
// schemas use. It fails on any keyword it does not implement, so a schema
// change cannot pass these tests by going unevaluated.
type schemaChecker struct {
	root map[string]any
}

func loadSchema(t *testing.T, data []byte) schemaChecker {
	t.Helper()
	_, err := parseStrictJSON("schema", data, MaxProfileBytes)
	require.NoError(t, err, "a published schema must itself be strict JSON")
	return schemaChecker{root: decodeLoose(t, data).(map[string]any)}
}

func decodeLoose(t *testing.T, data []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	require.NoError(t, decoder.Decode(&value))
	return value
}

func (checker schemaChecker) accepts(instance any) bool {
	return checker.check(checker.root, instance) == nil
}

func (checker schemaChecker) check(schema any, instance any) error {
	rules, ok := schema.(map[string]any)
	if !ok {
		return fmt.Errorf("unsupported schema value %v", schema)
	}
	for keyword, rule := range rules {
		if err := checker.keyword(rules, keyword, rule, instance); err != nil {
			return err
		}
	}
	return nil
}

func (checker schemaChecker) keyword(rules map[string]any, keyword string, rule, instance any) error {
	object, isObject := instance.(map[string]any)
	array, isArray := instance.([]any)
	text, isText := instance.(string)
	number, isNumber := instance.(json.Number)

	switch keyword {
	case "$schema", "$id", "$defs", "title", "description", "default":
		return nil
	case "$ref":
		name, found := strings.CutPrefix(rule.(string), "#/$defs/")
		if !found {
			return fmt.Errorf("unsupported reference %v", rule)
		}
		return checker.check(checker.root["$defs"].(map[string]any)[name], instance)
	case "type":
		names, many := rule.([]any)
		if !many {
			names = []any{rule}
		}
		for _, name := range names {
			if hasSchemaType(name.(string), instance) {
				return nil
			}
		}
		return fmt.Errorf("%v is not of type %v", instance, rule)
	case "const":
		if !looseEqual(rule, instance) {
			return fmt.Errorf("%v is not %v", instance, rule)
		}
	case "enum":
		for _, allowed := range rule.([]any) {
			if looseEqual(allowed, instance) {
				return nil
			}
		}
		return fmt.Errorf("%v is not one of %v", instance, rule)
	case "not":
		if checker.check(rule, instance) == nil {
			return fmt.Errorf("%v matches a forbidden schema", instance)
		}
	case "allOf":
		for _, branch := range rule.([]any) {
			if err := checker.check(branch, instance); err != nil {
				return err
			}
		}
	case "oneOf":
		matches := 0
		for _, branch := range rule.([]any) {
			if checker.check(branch, instance) == nil {
				matches++
			}
		}
		if matches != 1 {
			return fmt.Errorf("%v matches %d branches of oneOf", instance, matches)
		}
	case "pattern":
		if isText && !regexp.MustCompile(rule.(string)).MatchString(text) {
			return fmt.Errorf("%q does not match %v", text, rule)
		}
	case "minLength":
		if isText && len([]rune(text)) < schemaInteger(rule) {
			return fmt.Errorf("%q is too short", text)
		}
	case "minimum", "maximum":
		if !isNumber {
			return nil
		}
		value, _ := new(big.Float).SetString(number.String())
		bound, _ := new(big.Float).SetString(rule.(json.Number).String())
		if comparison := value.Cmp(bound); (keyword == "minimum" && comparison < 0) || (keyword == "maximum" && comparison > 0) {
			return fmt.Errorf("%v violates %s %v", number, keyword, rule)
		}
	case "minItems":
		if isArray && len(array) < schemaInteger(rule) {
			return fmt.Errorf("array has fewer than %v items", rule)
		}
	case "uniqueItems":
		if isArray && rule.(bool) {
			seen := make(map[string]struct{}, len(array))
			for _, element := range array {
				encoded, _ := json.Marshal(element)
				if _, duplicate := seen[string(encoded)]; duplicate {
					return fmt.Errorf("array repeats %s", encoded)
				}
				seen[string(encoded)] = struct{}{}
			}
		}
	case "items":
		for _, element := range array {
			if err := checker.check(rule, element); err != nil {
				return err
			}
		}
	case "required":
		for _, name := range rule.([]any) {
			if _, present := object[name.(string)]; isObject && !present {
				return fmt.Errorf("missing %v", name)
			}
		}
	case "minProperties":
		if isObject && len(object) < schemaInteger(rule) {
			return fmt.Errorf("object has fewer than %v properties", rule)
		}
	case "maxProperties":
		if isObject && len(object) > schemaInteger(rule) {
			return fmt.Errorf("object has more than %v properties", rule)
		}
	case "propertyNames":
		for name := range object {
			if err := checker.check(rule, name); err != nil {
				return err
			}
		}
	case "properties":
		for name, propertySchema := range rule.(map[string]any) {
			if value, present := object[name]; present {
				if err := checker.check(propertySchema, value); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
		}
	case "additionalProperties":
		declared, _ := rules["properties"].(map[string]any)
		for name, value := range object {
			if _, known := declared[name]; known {
				continue
			}
			if allowed, isBoolean := rule.(bool); isBoolean {
				if !allowed {
					return fmt.Errorf("unexpected property %q", name)
				}
				continue
			}
			if err := checker.check(rule, value); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	default:
		return fmt.Errorf("schema keyword %q is not implemented by this test", keyword)
	}
	return nil
}

func hasSchemaType(name string, instance any) bool {
	switch value := instance.(type) {
	case nil:
		return name == "null"
	case bool:
		return name == "boolean"
	case string:
		return name == "string"
	case []any:
		return name == "array"
	case map[string]any:
		return name == "object"
	case json.Number:
		if name == "number" {
			return true
		}
		parsed, ok := new(big.Float).SetString(value.String())
		return name == "integer" && ok && parsed.IsInt()
	}
	return false
}

func looseEqual(left, right any) bool {
	leftEncoded, _ := json.Marshal(left)
	rightEncoded, _ := json.Marshal(right)
	return bytes.Equal(leftEncoded, rightEncoded)
}

func schemaInteger(rule any) int {
	value, _ := rule.(json.Number).Int64()
	return int(value)
}

func TestSchemasAgreeWithTheValidatorOnTheCorpus(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		schema  []byte
		example string
	}{
		{kind: "profile", schema: ProfileSchema(), example: "profile.json"},
		{kind: "context", schema: DocumentContextSchema(), example: "context.json"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			checker := loadSchema(t, tc.schema)

			valid := append(corpusFiles(t, tc.kind, "valid"), filepath.Join("examples", tc.example))
			for _, file := range valid {
				require.NoError(t, checker.check(checker.root, decodeLoose(t, readFile(t, file))), file)
			}

			schemaRejections := 0
			for name, expectation := range invalidCorpus(t, tc.kind) {
				if !expectation.SchemaRejects {
					continue
				}
				schemaRejections++
				instance := decodeLoose(t, readFile(t, "testdata", tc.kind, "invalid", name))
				assert.False(t, checker.accepts(instance), "the schema must reject %s", name)
			}
			assert.NotZero(t, schemaRejections)
		})
	}
}

func TestSchemasNeverRejectWhatTheValidatorAccepts(t *testing.T) {
	checker := loadSchema(t, ProfileSchema())
	encoded, err := json.Marshal(DefaultProfile())
	require.NoError(t, err)
	assert.NoError(t, checker.check(checker.root, decodeLoose(t, encoded)))

	contextChecker := loadSchema(t, DocumentContextSchema())
	encoded, err = json.Marshal(EmptyDocumentContext())
	require.NoError(t, err)
	assert.NoError(t, contextChecker.check(contextChecker.root, decodeLoose(t, encoded)))
}

func TestSchemaAccessorsReturnCopies(t *testing.T) {
	first := ProfileSchema()
	first[0] = 'x'
	assert.NotEqual(t, first[0], ProfileSchema()[0])
	assert.Contains(t, string(ProfileSchema()), `"https://json-schema.org/draft/2020-12/schema"`)
	assert.Contains(t, string(DocumentContextSchema()), "document context, version 1")
}
