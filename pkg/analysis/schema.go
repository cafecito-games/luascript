package analysis

import _ "embed"

//go:embed schemas/profile.v1.schema.json
var profileSchema []byte

//go:embed schemas/document-context.v1.schema.json
var documentContextSchema []byte

// ProfileSchema returns the JSON Schema (draft 2020-12) for profile version 1.
//
// The schema describes shape. Rules that depend on other declarations or on
// the live sandbox, such as dangling references and unknown exclusions, are
// enforced only by ValidateProfile.
func ProfileSchema() []byte {
	return append([]byte(nil), profileSchema...)
}

// DocumentContextSchema returns the JSON Schema (draft 2020-12) for document
// context version 1. Rules that depend on the profile are enforced only by
// ValidatedProfile.ValidateContext.
func DocumentContextSchema() []byte {
	return append([]byte(nil), documentContextSchema...)
}
