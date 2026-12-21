package analysis

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIDocumentRendersTheValidatedInventoryAndNameRanges(t *testing.T) {
	profile := DefaultProfile()
	profile.Sandbox.Exclude = []string{"math.random", "coroutine"}
	profile.Globals = map[string]Global{
		"z_inventory": {Type: NamedType("Inventory")},
		"a_load": {Type: FunctionType(Signature{
			Params:  []Parameter{{Name: "ids", Variadic: true, Type: NamedType("integer")}},
			Returns: []Type{NamedType("Inventory")},
		})},
	}
	profile.Types = map[string]TypeDefinition{
		"Inventory": {
			Fields:  map[string]Field{"capacity": {Type: NamedType("integer"), Summary: "Contains 𝄞 parts.\rCounted in units."}},
			Methods: map[string]Method{"get": {Params: []Parameter{{Name: "count", Type: NamedType("integer"), Optional: true}}}},
		},
	}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	document, err := validated.RenderAPIDocument(t.Context(), MaxProfileBytes)
	require.NoError(t, err)
	mapping, err := NewSourceMap([]byte(document.Text()))
	require.NoError(t, err)

	declared := map[APIDeclaration]bool{
		{kind: MemberGlobal, name: "a_load"}:                      true,
		{kind: MemberGlobal, name: "z_inventory"}:                 true,
		{kind: apiTypeDeclaration, name: "Inventory"}:             true,
		{kind: MemberField, owner: "Inventory", name: "capacity"}: true,
		{kind: MemberMethod, owner: "Inventory", name: "get"}:     true,
	}
	for _, global := range validated.Sandbox().Globals() {
		declared[APIDeclaration{kind: MemberBuiltin, name: global}] = true
		members, _ := validated.Sandbox().Members(global)
		for _, name := range members {
			declared[APIDeclaration{kind: MemberBuiltin, owner: global, name: name}] = true
		}
	}
	require.Len(t, document.ranges, len(declared))
	for id := range declared {
		at, ok := document.RangeOf(id)
		require.True(t, ok, "%+v", id)
		span, err := mapping.RangeToSpan(at)
		require.NoError(t, err)
		assert.Equal(t, id.name, document.Text()[span.Start:span.End])
	}
	assert.Contains(t, document.Text(), "---@param ... integer\n---@return Inventory\nfunction a_load(...) end")
	assert.Contains(t, document.Text(), "-- Contains 𝄞 parts.\n-- Counted in units.\n---@field capacity integer")
	assert.Contains(t, document.Text(), "---@param count? integer\nfunction Inventory:get(count) end")
	first, _ := document.RangeOf(APIDeclaration{kind: MemberGlobal, name: "a_load"})
	last, _ := document.RangeOf(APIDeclaration{kind: MemberGlobal, name: "z_inventory"})
	assert.Less(t, first.Start.Line, last.Start.Line)

	exact, err := validated.RenderAPIDocument(t.Context(), len(document.Text()))
	require.NoError(t, err)
	assert.Equal(t, document, exact)
	partial, err := validated.RenderAPIDocument(t.Context(), len(document.Text())-1)
	require.ErrorIs(t, err, ErrAPIDocumentLimit)
	assert.Nil(t, partial)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	partial, err = validated.RenderAPIDocument(canceled, MaxProfileBytes)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, partial)
}
