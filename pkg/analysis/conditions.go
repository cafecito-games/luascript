package analysis

import (
	"encoding/json"
	"slices"
	"strconv"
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
	return len(gate.Unmet(conditions)) == 0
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

func (reader decoder) when(members map[string]*jsonNode, parent string) (When, error) {
	node, ok := members["when"]
	if !ok {
		return nil, nil
	}
	path := memberPath(parent, "when")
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

func (validation *validator) when(gate When, parent string) error {
	path := memberPath(parent, "when")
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
