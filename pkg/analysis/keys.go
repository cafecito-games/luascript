package analysis

import (
	"strconv"
	"unicode/utf8"
)

const (
	// MaxKeySets bounds the number of independently named key collections.
	MaxKeySets = 128
	// MaxDocumentKeys bounds the total number of keys in a document.
	MaxDocumentKeys = 1024
	// MaxKeyBytes bounds each key and key set name in UTF-8 bytes.
	MaxKeyBytes = 256
)

func (validation *validator) keySets() error {
	sets := validation.profile.KeySets
	root := memberPath(rootPath, "key_sets")
	if len(sets) > MaxKeySets {
		return validation.fail(root, "declares more than "+strconv.Itoa(MaxKeySets)+" key sets")
	}
	for _, name := range sortedNames(sets) {
		path := memberPath(root, name)
		if len(name) > MaxKeyBytes {
			return validation.fail(path, "key set name exceeds "+strconv.Itoa(MaxKeyBytes)+" bytes")
		}
		if err := validation.identifier(name, path, "key set"); err != nil {
			return err
		}
		switch sets[name].Fallback {
		case KeyFallbackClosed, KeyFallbackDynamic:
		default:
			return validation.fail(memberPath(path, "fallback"), `expected "closed" or "dynamic"`)
		}
	}
	return nil
}

func (validation *validator) keys(sets map[string]map[string]Type) (map[string][]string, error) {
	root := memberPath(rootPath, "keys")
	if len(sets) > MaxKeySets {
		return nil, validation.fail(root, "declares more than "+strconv.Itoa(MaxKeySets)+" key sets")
	}
	var count int
	names := make(map[string][]string, len(sets))
	for _, name := range sortedNames(sets) {
		path := memberPath(root, name)
		if _, ok := validation.profile.KeySets[name]; !ok {
			return nil, validation.fail(path, "undeclared key set "+strconv.Quote(name))
		}
		keys := sets[name]
		count += len(keys)
		if count > MaxDocumentKeys {
			return nil, validation.fail(path, "document declares more than "+strconv.Itoa(MaxDocumentKeys)+" keys")
		}
		names[name] = sortedNames(keys)
		for _, key := range names[name] {
			keyPath := memberPath(path, key)
			if len(key) > MaxKeyBytes || !utf8.ValidString(key) {
				return nil, validation.fail(keyPath, "a key must be valid UTF-8 of at most "+strconv.Itoa(MaxKeyBytes)+" bytes")
			}
			// Reserve one level for optional(value_of(...)).
			if err := validation.typeExpression(keys[key], keyPath, 1); err != nil {
				return nil, err
			}
			if acceptsNil(keys[key]) {
				return nil, validation.fail(keyPath, "key values must exclude nil; use optional on value_of to admit nil")
			}
		}
	}
	return names, nil
}

// keyType only runs for an exact Lua string. A computed key might name a
// declared value even in a set with dynamic fallback.
func (validated *ValidatedContext) keyType(set, key string) (Type, bool) {
	if declared, ok := validated.context.Keys[set][key]; ok {
		return declared, true
	}
	if validated.profile.profile.KeySets[set].Fallback == KeyFallbackDynamic {
		return DynamicType(), true
	}
	return Type{}, false
}

func (expression Type) dependsOnKey() bool {
	return expression.ValueOf != "" || expression.Optional != nil && expression.Optional.ValueOf != ""
}

// substituteKey replaces a value_of slot, preserving the nil policy of
// this particular parameter or result. Only one key can bind in a signature.
func (expression Type) substituteKey(value *Type) Type {
	if value == nil || !expression.dependsOnKey() {
		return expression
	}
	if expression.Optional != nil {
		return OptionalType(*value)
	}
	return *value
}
