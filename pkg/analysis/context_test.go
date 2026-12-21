package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExampleContextEncodesBackToTheSameDocument(t *testing.T) {
	source := readFile(t, "examples", "context.json")
	validated, err := exampleProfile(t).LoadContext(source)
	require.NoError(t, err)

	encoded, err := json.Marshal(validated.Context())
	require.NoError(t, err)
	assert.JSONEq(t, string(source), string(encoded))
}

func TestContextExposesDocumentState(t *testing.T) {
	profile := exampleProfile(t)
	validated, err := profile.LoadContext(readFile(t, "examples", "context.json"))
	require.NoError(t, err)
	assert.Same(t, profile, validated.Profile())

	assert.Equal(t, map[string]Scalar{"kind": StringScalar("npc"), "level": IntegerScalar(3)}, validated.Conditions())

	quest, _ := profile.Type("Quest")
	assert.True(t, validated.Available(quest.Methods["advance"].When), "advance is available at level 3")
	chunk, _ := profile.Chunk()
	assert.True(t, validated.Available(chunk.Entries["on_option_chosen"].When))

	pages, ok := validated.SetMembers("pages")
	require.True(t, ok)
	assert.Equal(t, []Symbol{{Name: "end_conversation"}, {Name: "thanks"}}, pages, "constants precede document symbols")
	items, ok := validated.SetMembers("items")
	require.True(t, ok)
	assert.Equal(t, []Symbol{{Name: "pelt", Detail: "Wolf Pelt", Documentation: "A quest item."}}, items)
	_, ok = validated.SetMembers("spells")
	assert.False(t, ok)

	assert.Equal(t, []string{"Context.params"}, validated.FieldPaths())
	fields, target, ok := validated.Fields("Context.params")
	require.True(t, ok)
	assert.Equal(t, "Params", target)
	assert.Equal(t, map[string]ContextField{"pelts": {Type: NamedType(TypeInteger), Detail: "Range 1…10"}}, fields)
	_, _, ok = validated.Fields("Context.player")
	assert.False(t, ok)
}

func TestEmptyContextKeepsConstantsAndFailsGates(t *testing.T) {
	profile := exampleProfile(t)
	validated, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)

	pages, ok := validated.SetMembers("pages")
	require.True(t, ok)
	assert.Equal(t, []Symbol{{Name: "end_conversation"}}, pages, "constants remain when the document lists nothing")
	items, ok := validated.SetMembers("items")
	require.True(t, ok)
	assert.Empty(t, items)

	quest, _ := profile.Type("Quest")
	assert.False(t, validated.Available(quest.Methods["advance"].When), "a missing condition fails the gate")
	assert.True(t, validated.Available(nil))
}

func TestContextSymbolOrderIsPreserved(t *testing.T) {
	validated, err := exampleProfile(t).LoadContext([]byte(
		`{"schema_version": 1, "symbols": {"items": [{"name": "zinc"}, {"name": "amber"}, {"name": "moss"}]}}`))
	require.NoError(t, err)
	items, _ := validated.SetMembers("items")
	assert.Equal(t, []Symbol{{Name: "zinc"}, {Name: "amber"}, {Name: "moss"}}, items)
}

func TestContextEqualityIgnoresEmptyCollections(t *testing.T) {
	profile := exampleProfile(t)
	omitted, err := profile.LoadContext([]byte(`{"schema_version": 1}`))
	require.NoError(t, err)
	empty, err := profile.LoadContext([]byte(`{"schema_version": 1, "conditions": {}, "symbols": {}, "fields": {}}`))
	require.NoError(t, err)
	listed, err := profile.LoadContext([]byte(`{"schema_version": 1, "symbols": {"items": [{"name": "pelt"}]}}`))
	require.NoError(t, err)
	reordered, err := profile.LoadContext([]byte(`{"symbols": {"items": [{"name": "pelt"}]}, "schema_version": 1}`))
	require.NoError(t, err)

	assert.True(t, omitted.Equal(empty))
	assert.True(t, listed.Equal(reordered))
	assert.False(t, omitted.Equal(listed))
	assert.False(t, omitted.Equal(nil))

	other := exampleProfile(t)
	elsewhere, err := other.LoadContext([]byte(`{"schema_version": 1}`))
	require.NoError(t, err)
	assert.False(t, omitted.Equal(elsewhere), "a context belongs to the profile that validated it")
}

func TestRejectedContextLeavesThePreviousOneIntact(t *testing.T) {
	profile := exampleProfile(t)
	previous, err := profile.LoadContext(readFile(t, "examples", "context.json"))
	require.NoError(t, err)
	before := previous.Context()

	rejected, err := profile.LoadContext([]byte(`{"schema_version": 1, "symbols": {"spells": []}}`))
	assert.Nil(t, rejected)
	require.Error(t, err)
	assert.Equal(t, before, previous.Context())
}

func TestValidatedContextIsIsolatedFromItsInputs(t *testing.T) {
	declared := DocumentContext{
		SchemaVersion: 1,
		Conditions:    map[string]Scalar{"level": IntegerScalar(3)},
		Symbols:       map[string][]Symbol{"items": {{Name: "pelt"}}},
		Fields:        map[string]map[string]ContextField{"Context.params": {"pelts": {Type: NamedType(TypeInteger)}}},
	}
	validated, err := exampleProfile(t).ValidateContext(declared)
	require.NoError(t, err)
	before := validated.Context()

	declared.Conditions["level"] = IntegerScalar(1)
	declared.Symbols["items"][0].Name = "changed"
	declared.Fields["Context.params"]["extra"] = ContextField{Type: NamedType(TypeString)}
	copied := validated.Context()
	copied.Symbols["items"][0].Name = "changed"
	members, _ := validated.SetMembers("items")
	members[0].Name = "changed"
	fields, _, _ := validated.Fields("Context.params")
	fields["extra"] = ContextField{}
	validated.Conditions()["level"] = IntegerScalar(9)

	assert.Equal(t, before, validated.Context())
}

func TestGoDeclaredContextFailsLikeJSON(t *testing.T) {
	profile := exampleProfile(t)

	_, err := profile.ValidateContext(DocumentContext{})
	requireValidationError(t, err, "context", "$.schema_version", "unsupported schema version")

	_, err = profile.ValidateContext(DocumentContext{SchemaVersion: 1, Conditions: map[string]Scalar{"kind": {}}})
	requireValidationError(t, err, "context", "$.conditions.kind", "must be a string, boolean or integer")
}

func TestContextPathCannotCrossANonObjectField(t *testing.T) {
	profile, err := ValidateProfile(Profile{
		SchemaVersion: 1,
		Types: map[string]TypeDefinition{"Player": {Fields: map[string]Field{
			"level":  {Type: NamedType(TypeInteger)},
			"friend": {Type: OptionalType(NamedType("Player"))},
		}}},
	})
	require.NoError(t, err)

	_, err = profile.LoadContext([]byte(`{"schema_version": 1, "fields": {"Player.level": {"cap": {"type": "integer"}}}}`))
	requireValidationError(t, err, "context", `$.fields["Player.level"]`, "which is not an object type")

	validated, err := profile.LoadContext([]byte(`{"schema_version": 1, "fields": {"Player.friend.friend": {"nickname": {"type": "string"}}}}`))
	require.NoError(t, err)
	_, target, _ := validated.Fields("Player.friend.friend")
	assert.Equal(t, "Player", target)
}

func TestContextReaderIsBounded(t *testing.T) {
	profile := exampleProfile(t)
	oversized := `{"schema_version": 1}` + strings.Repeat(" ", MaxDocumentContextBytes)

	validated, err := profile.ReadContext(strings.NewReader(oversized))
	assert.Nil(t, validated)
	requireValidationError(t, err, "context", "$", "exceeds the 1048576 byte limit")

	validated, err = profile.ReadContext(strings.NewReader(`{"schema_version": 1}`))
	require.NoError(t, err)
	assert.True(t, validated.Context().Equal(EmptyDocumentContext()))
}
