package analysis

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// ScalarKind identifies the kind of value a Scalar holds.
type ScalarKind int

const (
	// ScalarInvalid is the kind of the zero Scalar, which is not a value.
	ScalarInvalid ScalarKind = iota
	// ScalarString holds text.
	ScalarString
	// ScalarBoolean holds true or false.
	ScalarBoolean
	// ScalarInteger holds a 64-bit signed integer.
	ScalarInteger
)

func (kind ScalarKind) String() string {
	switch kind {
	case ScalarString:
		return "string"
	case ScalarBoolean:
		return "boolean"
	case ScalarInteger:
		return "integer"
	default:
		return "invalid"
	}
}

// Scalar is a string, boolean or integer used as a document condition or as a
// member of an "in" predicate. Values of different kinds are never equal.
type Scalar struct {
	Kind    ScalarKind
	Text    string
	Boolean bool
	Integer int64
}

// StringScalar returns the string condition value text.
func StringScalar(text string) Scalar { return Scalar{Kind: ScalarString, Text: text} }

// BooleanScalar returns the boolean condition value.
func BooleanScalar(value bool) Scalar { return Scalar{Kind: ScalarBoolean, Boolean: value} }

// IntegerScalar returns the integer condition value.
func IntegerScalar(value int64) Scalar { return Scalar{Kind: ScalarInteger, Integer: value} }

// normalized drops the fields that do not belong to the scalar's kind so that
// comparison and encoding only see the value itself.
func (scalar Scalar) normalized() Scalar {
	switch scalar.Kind {
	case ScalarString:
		return Scalar{Kind: ScalarString, Text: scalar.Text}
	case ScalarBoolean:
		return Scalar{Kind: ScalarBoolean, Boolean: scalar.Boolean}
	case ScalarInteger:
		return Scalar{Kind: ScalarInteger, Integer: scalar.Integer}
	default:
		return Scalar{}
	}
}

// Equal reports whether both scalars hold the same kind and value.
func (scalar Scalar) Equal(other Scalar) bool {
	return scalar.Kind != ScalarInvalid && scalar.normalized() == other.normalized()
}

// MarshalJSON encodes the scalar as a JSON string, boolean or integer.
func (scalar Scalar) MarshalJSON() ([]byte, error) {
	switch scalar.Kind {
	case ScalarString:
		return json.Marshal(scalar.Text)
	case ScalarBoolean:
		return json.Marshal(scalar.Boolean)
	case ScalarInteger:
		return []byte(strconv.FormatInt(scalar.Integer, 10)), nil
	default:
		return nil, &ValidationError{Document: "scalar", Path: rootPath, Reason: invalidScalarReason}
	}
}

const invalidScalarReason = "must be a string, boolean or integer"

func (reader decoder) scalar(node *jsonNode, path string) (Scalar, error) {
	switch node.kind {
	case jsonString:
		return StringScalar(node.text), nil
	case jsonBoolean:
		return BooleanScalar(node.boolean), nil
	case jsonNumber:
		value, err := reader.integer(node, path)
		if err != nil {
			return Scalar{}, err
		}
		return IntegerScalar(value), nil
	default:
		return Scalar{}, reader.fail(path, invalidScalarReason)
	}
}

// Predicate tests one active document condition. Exactly one of In and Min is
// set.
type Predicate struct {
	// In passes when the active value equals one member. The list is nonempty
	// and its members share one kind.
	In []Scalar `json:"in,omitempty"`
	// Min passes when the active value is an integer no smaller than Min.
	Min *int64 `json:"min,omitempty"`
}

// InPredicate returns a predicate that passes for any of members.
func InPredicate(members ...Scalar) Predicate { return Predicate{In: members} }

// MinPredicate returns a predicate that passes for integers of at least minimum.
func MinPredicate(minimum int64) Predicate { return Predicate{Min: &minimum} }

// Matches reports whether the active value satisfies the predicate. A missing
// value or one of the wrong kind never satisfies it.
func (predicate Predicate) Matches(active Scalar, present bool) bool {
	if !present {
		return false
	}
	if predicate.Min != nil {
		return predicate.In == nil && active.Kind == ScalarInteger && active.Integer >= *predicate.Min
	}
	return slices.ContainsFunc(predicate.In, active.Equal)
}

// When gates a global, member, entry or symbol set on document conditions.
// Every key must match; an empty or nil gate always passes.
type When map[string]Predicate

// Matches reports whether every predicate is satisfied by conditions.
func (gate When) Matches(conditions map[string]Scalar) bool {
	for key, predicate := range gate {
		active, present := conditions[key]
		if !predicate.Matches(active, present) {
			return false
		}
	}
	return true
}

// Unmet returns, in sorted order, the keys whose predicates conditions do not
// satisfy.
func (gate When) Unmet(conditions map[string]Scalar) []string {
	var unmet []string
	for _, key := range sortedNames(gate) {
		active, present := conditions[key]
		if !gate[key].Matches(active, present) {
			unmet = append(unmet, key)
		}
	}
	return unmet
}

func cloneWhen(gate When) When {
	if gate == nil {
		return nil
	}
	clone := make(When, len(gate))
	for key, predicate := range gate {
		copied := Predicate{In: slices.Clone(predicate.In)}
		if predicate.Min != nil {
			minimum := *predicate.Min
			copied.Min = &minimum
		}
		clone[key] = copied
	}
	return clone
}

// AnyOf gates a declaration on at least one matching When. Use either
// When or AnyOf on a declaration. AnyOf and each alternative must be nonempty.
type AnyOf []When

// Matches reports whether at least one alternative passes.
func (alternatives AnyOf) Matches(conditions map[string]Scalar) bool {
	for _, when := range alternatives {
		if when.Matches(conditions) {
			return true
		}
	}
	return false
}

// Failures returns every failing predicate in alternative order, then
// condition name order, or nil if any alternative passes.
func (alternatives AnyOf) Failures(conditions map[string]Scalar) []FailedCondition {
	if alternatives.Matches(conditions) {
		return nil
	}
	var failed []FailedCondition
	for index, when := range alternatives {
		group := when.Failures(conditions)
		for i := range group {
			group[i].Alternative = index + 1
		}
		failed = append(failed, group...)
	}
	return failed
}

func (reader decoder) gate(members map[string]*jsonNode, parent string) (When, AnyOf, error) {
	var when When
	var anyOf AnyOf
	var err error
	if node, ok := members["when"]; ok {
		when, err = reader.when(node, memberPath(parent, "when"))
		if err != nil {
			return nil, nil, err
		}
	}
	if node, ok := members["any_of"]; ok {
		anyOf, err = decodeList(reader, node, memberPath(parent, "any_of"), reader.when)
	}
	return when, anyOf, err
}

func (reader decoder) when(node *jsonNode, path string) (When, error) {
	if err := reader.expect(node, path, jsonObject); err != nil {
		return nil, err
	}
	gate := make(When, len(node.members))
	for _, member := range node.members {
		predicatePath := memberPath(path, member.key)
		fields, err := reader.object(member.value, predicatePath, "in", "min")
		if err != nil {
			return nil, err
		}
		var predicate Predicate
		if list, ok := fields["in"]; ok {
			listPath := memberPath(predicatePath, "in")
			if err := reader.expect(list, listPath, jsonArray); err != nil {
				return nil, err
			}
			predicate.In = make([]Scalar, 0, len(list.elements))
			for index, element := range list.elements {
				value, err := reader.scalar(element, elementPath(listPath, index))
				if err != nil {
					return nil, err
				}
				predicate.In = append(predicate.In, value)
			}
		}
		if bound, ok := fields["min"]; ok {
			minimum, err := reader.integer(bound, memberPath(predicatePath, "min"))
			if err != nil {
				return nil, err
			}
			predicate.Min = &minimum
		}
		gate[member.key] = predicate
	}
	return gate, nil
}

func (validation *validator) gate(when When, anyOf AnyOf, parent string) error {
	if anyOf == nil {
		return validation.when(when, memberPath(parent, "when"))
	}
	path := memberPath(parent, "any_of")
	if when != nil {
		return validation.fail(path, "cannot declare both when and any_of")
	}
	if len(anyOf) == 0 {
		return validation.fail(path, "must list at least one alternative")
	}
	for index, alternative := range anyOf {
		location := elementPath(path, index)
		if len(alternative) == 0 {
			return validation.fail(location, "must declare at least one condition")
		}
		if err := validation.when(alternative, location); err != nil {
			return err
		}
	}
	return nil
}

func (validation *validator) when(gate When, path string) error {
	for _, key := range sortedNames(gate) {
		predicatePath := memberPath(path, key)
		if key == "" {
			return validation.fail(predicatePath, "a condition name must not be empty")
		}
		predicate := gate[key]
		switch {
		case predicate.In != nil && predicate.Min != nil:
			return validation.fail(predicatePath, "a predicate must set exactly one of in or min, not both")
		case predicate.Min != nil:
			continue
		case predicate.In == nil:
			return validation.fail(predicatePath, "a predicate must set exactly one of in or min")
		case len(predicate.In) == 0:
			return validation.fail(memberPath(predicatePath, "in"), "must list at least one value")
		}
		for index, member := range predicate.In {
			memberLocation := elementPath(memberPath(predicatePath, "in"), index)
			if member.Kind != ScalarString && member.Kind != ScalarBoolean && member.Kind != ScalarInteger {
				return validation.fail(memberLocation, invalidScalarReason)
			}
			if member.Kind != predicate.In[0].Kind {
				return validation.fail(memberLocation, "is "+member.Kind.String()+" in a list of "+predicate.In[0].Kind.String()+" values; a list must hold one kind")
			}
		}
	}
	return nil
}

// FailedCondition is one predicate of a gate that the active conditions do
// not satisfy, with the active value it was tested against. It is what a
// diagnostic, a hover and a completion filter report about an unavailable
// declaration.
//
// In JSON it is flat: {"condition":"level","min":3,"actual":2} or
// {"condition":"kind","in":["npc"],"actual":"item"}. actual is omitted when
// the document sets no value for the condition.
type FailedCondition struct {
	// Alternative is the one-based index of an AnyOf branch, zero for When.
	Alternative int `json:"alternative,omitempty"`
	// Condition is the condition name the predicate tests.
	Condition string `json:"condition"`
	// In and Min are the predicate, exactly one of which is set.
	In  []Scalar `json:"in,omitempty"`
	Min *int64   `json:"min,omitempty"`
	// Actual is the active value, or nil when the document sets none.
	Actual *Scalar `json:"actual,omitempty"`
}

// Predicate returns a copy of the predicate that failed.
func (failed FailedCondition) Predicate() Predicate {
	predicate := Predicate{In: slices.Clone(failed.In)}
	if failed.Min != nil {
		minimum := *failed.Min
		predicate.Min = &minimum
	}
	return predicate
}

// String describes the failure for a message, such as
// `level is 2, requires at least 3`.
func (failed FailedCondition) String() string {
	actual := failed.Condition + " is not set"
	if failed.Actual != nil {
		actual = failed.Condition + " is " + failed.Actual.String()
	}
	if failed.Min != nil {
		return actual + ", requires at least " + strconv.FormatInt(*failed.Min, 10)
	}
	if len(failed.In) == 1 {
		return actual + ", requires " + failed.In[0].String()
	}
	required := make([]string, len(failed.In))
	for index, member := range failed.In {
		required[index] = member.String()
	}
	return actual + ", requires one of " + strings.Join(required, ", ")
}

// String renders the scalar as Lua source would write it: a quoted string,
// true or false, or a decimal integer.
func (scalar Scalar) String() string {
	switch scalar.Kind {
	case ScalarString:
		return strconv.Quote(scalar.Text)
	case ScalarBoolean:
		return strconv.FormatBool(scalar.Boolean)
	case ScalarInteger:
		return strconv.FormatInt(scalar.Integer, 10)
	default:
		return "<invalid>"
	}
}

// Failures returns, in sorted condition order, every predicate conditions do
// not satisfy together with the active value. It is empty exactly when
// Matches reports true, and lists the same conditions as Unmet.
func (gate When) Failures(conditions map[string]Scalar) []FailedCondition {
	var failures []FailedCondition
	for _, key := range gate.Unmet(conditions) {
		predicate := gate[key]
		failed := FailedCondition{Condition: key, In: slices.Clone(predicate.In)}
		if predicate.Min != nil {
			minimum := *predicate.Min
			failed.Min = &minimum
		}
		if active, present := conditions[key]; present {
			active = active.normalized()
			failed.Actual = &active
		}
		failures = append(failures, failed)
	}
	return failures
}

// failureReason keeps alternatives separate so a disjunction is never
// presented as if all its conditions had to hold together.
func failureReason(failed []FailedCondition) string {
	var groups []string
	for len(failed) > 0 {
		alternative := failed[0].Alternative
		var reasons []string
		for len(failed) > 0 && failed[0].Alternative == alternative {
			reasons = append(reasons, failed[0].String())
			failed = failed[1:]
		}
		group := strings.Join(reasons, "; ")
		if alternative != 0 {
			group = "(" + group + ")"
		}
		groups = append(groups, group)
	}
	return strings.Join(groups, " or ")
}
