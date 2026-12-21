package analysis_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

// compatibleSurface declares a handle chain World -> Player -> Bag, a
// self-referential Player and a typed global function. Every call returns a
// value that shares no memory with an earlier one.
func compatibleSurface() luascript.HostSurface {
	return luascript.HostSurface{
		Fields: []luascript.SurfaceField{
			{Name: "world", Type: "World", Description: "The running world."},
			{Name: "difficulty", Type: "integer", Optional: true},
		},
		Functions: []luascript.SurfaceFunction{{
			Name:        "find_player",
			Description: "Look a player up by id.",
			Params: []luascript.SurfaceParam{
				{Name: "id", Type: "integer"},
				{Name: "fallback", Type: "Player", Nullable: true},
				{Name: "strict", Type: "boolean", Optional: true},
				{Name: "hint", Type: "string", Optional: true, Nullable: true},
				{Name: "tags", Type: "string", Variadic: true},
			},
			Returns: []luascript.SurfaceReturn{
				{Type: "Player", Nullable: true},
				{Type: "string"},
			},
		}},
		Handles: []luascript.SurfaceHandle{
			{
				Name:   "World",
				Fields: []luascript.SurfaceField{{Name: "player", Type: "Player"}},
			},
			{
				Name: "Player",
				Fields: []luascript.SurfaceField{
					{Name: "bag", Type: "Bag", Description: "What the player carries."},
					{Name: "rival", Type: "Player", Optional: true},
				},
				Methods: []luascript.SurfaceFunction{{
					Name:    "rename",
					Params:  []luascript.SurfaceParam{{Name: "name", Type: "string"}},
					Returns: []luascript.SurfaceReturn{{Type: "Player"}},
				}},
				Functions: []luascript.SurfaceFunction{{
					Name:        "compare",
					Description: "Order two players by level.",
					Params: []luascript.SurfaceParam{
						{Name: "left", Type: "Player"},
						{Name: "right", Type: "Player"},
					},
					Returns: []luascript.SurfaceReturn{{Type: "number"}},
				}},
			},
			{
				Name: "Bag",
				Methods: []luascript.SurfaceFunction{
					{
						Name:        "take",
						Description: "Remove items from the bag.",
						Params: []luascript.SurfaceParam{
							{Name: "item", Type: "string"},
							{Name: "count", Type: "integer", Optional: true},
						},
						Returns: []luascript.SurfaceReturn{{Type: "integer"}, {Type: "boolean"}},
					},
					{Name: "clear"},
				},
			},
		},
	}
}

func handAuthoredProfile() analysis.Profile {
	player := analysis.NamedType("Player")
	return analysis.Profile{
		SchemaVersion: analysis.ProfileSchemaVersion,
		Globals: map[string]analysis.Global{
			"world":      {Type: analysis.NamedType("World"), Documentation: "The running world."},
			"difficulty": {Type: analysis.OptionalType(analysis.NamedType(analysis.TypeInteger))},
			"find_player": {
				Type: analysis.FunctionType(analysis.Signature{
					Params: []analysis.Parameter{
						{Name: "id", Type: analysis.NamedType(analysis.TypeInteger)},
						{Name: "fallback", Type: analysis.OptionalType(player)},
						{Name: "strict", Type: analysis.NamedType(analysis.TypeBoolean), Optional: true},
						{Name: "hint", Type: analysis.OptionalType(analysis.NamedType(analysis.TypeString)), Optional: true},
						{Name: "tags", Type: analysis.NamedType(analysis.TypeString), Variadic: true},
					},
					Returns: []analysis.Type{analysis.OptionalType(player), analysis.NamedType(analysis.TypeString)},
				}),
				Documentation: "Look a player up by id.",
			},
		},
		Types: map[string]analysis.TypeDefinition{
			"World": {Fields: map[string]analysis.Field{"player": {Type: player}}},
			"Player": {
				Fields: map[string]analysis.Field{
					"bag":   {Type: analysis.NamedType("Bag"), Documentation: "What the player carries."},
					"rival": {Type: analysis.OptionalType(player)},
					"compare": {
						Type: analysis.FunctionType(analysis.Signature{
							Params:  []analysis.Parameter{{Name: "left", Type: player}, {Name: "right", Type: player}},
							Returns: []analysis.Type{analysis.NamedType(analysis.TypeNumber)},
						}),
						Documentation: "Order two players by level.",
					},
				},
				Methods: map[string]analysis.Method{
					"rename": {
						Params:  []analysis.Parameter{{Name: "name", Type: analysis.NamedType(analysis.TypeString)}},
						Returns: []analysis.Type{player},
					},
				},
			},
			"Bag": {Methods: map[string]analysis.Method{
				"take": {
					Params: []analysis.Parameter{
						{Name: "item", Type: analysis.NamedType(analysis.TypeString)},
						{Name: "count", Type: analysis.NamedType(analysis.TypeInteger), Optional: true},
					},
					Returns:       []analysis.Type{analysis.NamedType(analysis.TypeInteger), analysis.NamedType(analysis.TypeBoolean)},
					Documentation: "Remove items from the bag.",
				},
				"clear": {},
			}},
		},
	}
}

func encodeProfile(t *testing.T, profile analysis.Profile) string {
	t.Helper()
	encoded, err := json.Marshal(profile)
	require.NoError(t, err)
	return string(encoded)
}

func TestHostSurfaceConvertsToTheHandAuthoredProfile(t *testing.T) {
	converted, err := analysis.ProfileFromHostSurface(compatibleSurface())
	require.NoError(t, err)

	authored := handAuthoredProfile()
	assert.Equal(t, authored, converted)
	assert.JSONEq(t, encodeProfile(t, authored), encodeProfile(t, converted))

	validated, err := analysis.ValidateProfile(converted)
	require.NoError(t, err)
	reached, err := validated.ResolveFieldPath("World", "player", "bag")
	require.NoError(t, err)
	assert.Equal(t, "Bag", reached)
	reached, err = validated.ResolveFieldPath("World", "player", "rival", "rival")
	require.NoError(t, err)
	assert.Equal(t, "Player", reached)
}

func TestHostSurfaceMethodsReceiveSelfImplicitlyAndFunctionsDoNot(t *testing.T) {
	converted, err := analysis.ProfileFromHostSurface(compatibleSurface())
	require.NoError(t, err)

	player := converted.Types["Player"]
	rename, isMethod := player.Methods["rename"]
	require.True(t, isMethod)
	require.Len(t, rename.Params, 1)
	assert.Equal(t, "name", rename.Params[0].Name)
	_, isField := player.Fields["rename"]
	assert.False(t, isField)

	compare, isField := player.Fields["compare"]
	require.True(t, isField)
	assert.Equal(t, analysis.TypeKindFunction, compare.Type.Kind())
	assert.Len(t, compare.Type.Function.Params, 2)
	_, isMethod = player.Methods["compare"]
	assert.False(t, isMethod)
}

func TestHostSurfaceKeepsNullableAndOptionalParametersApart(t *testing.T) {
	converted, err := analysis.ProfileFromHostSurface(compatibleSurface())
	require.NoError(t, err)

	parameters := converted.Globals["find_player"].Type.Function.Params
	byName := make(map[string]analysis.Parameter, len(parameters))
	for _, parameter := range parameters {
		byName[parameter.Name] = parameter
	}

	assert.False(t, byName["fallback"].Optional)
	assert.Equal(t, analysis.TypeKindOptional, byName["fallback"].Type.Kind())

	assert.True(t, byName["strict"].Optional)
	assert.Equal(t, analysis.TypeKindNamed, byName["strict"].Type.Kind())

	assert.True(t, byName["hint"].Optional)
	assert.Equal(t, analysis.TypeKindOptional, byName["hint"].Type.Kind())

	assert.True(t, byName["tags"].Variadic)
	assert.Equal(t, "string", byName["tags"].Type.String())
}

func TestHostSurfaceWithNoDeclarationsIsTheDefaultProfile(t *testing.T) {
	converted, err := analysis.ProfileFromHostSurface(luascript.HostSurface{})
	require.NoError(t, err)
	assert.Equal(t, analysis.DefaultProfile(), converted)
}

func TestHostSurfaceResolvesForwardAndRecursiveHandleReferences(t *testing.T) {
	surface := luascript.HostSurface{
		Fields: []luascript.SurfaceField{{Name: "root", Type: "Node"}},
		Handles: []luascript.SurfaceHandle{
			{
				Name: "Node",
				Fields: []luascript.SurfaceField{
					{Name: "next", Type: "Node", Optional: true},
					{Name: "owner", Type: "Tree"},
				},
				Methods: []luascript.SurfaceFunction{{
					Name:    "append",
					Params:  []luascript.SurfaceParam{{Name: "child", Type: "Node"}},
					Returns: []luascript.SurfaceReturn{{Type: "Node"}},
				}},
			},
			{Name: "Tree", Fields: []luascript.SurfaceField{{Name: "root", Type: "Node"}}},
		},
	}

	converted, err := analysis.ProfileFromHostSurface(surface)
	require.NoError(t, err)
	validated, err := analysis.ValidateProfile(converted)
	require.NoError(t, err)

	reached, err := validated.ResolveFieldPath("Node", "next", "next", "owner", "root", "next")
	require.NoError(t, err)
	assert.Equal(t, "Node", reached)
}

func TestHostSurfaceConversionReplaysToAnEqualProfile(t *testing.T) {
	surface := compatibleSurface()
	first, err := analysis.ProfileFromHostSurface(surface)
	require.NoError(t, err)
	for range 20 {
		again, err := analysis.ProfileFromHostSurface(surface)
		require.NoError(t, err)
		assert.Equal(t, first, again)
		assert.Equal(t, encodeProfile(t, first), encodeProfile(t, again))
	}
}

func TestHostSurfaceConversionReplaysToTheSameError(t *testing.T) {
	surface := compatibleSurface()
	surface.Handles[2].Methods[0].Returns[1].Type = "any"
	surface.Handles[1].Fields[0].Type = "list<Bag>"
	surface.Functions[0].Params[0].Type = ""

	_, first := analysis.ProfileFromHostSurface(surface)
	require.Error(t, first)
	for range 20 {
		_, again := analysis.ProfileFromHostSurface(surface)
		assert.Equal(t, first, again)
	}
	assert.Equal(t, "$.functions[0].params[0].type", conversionFailure(t, first).Path)
}

func TestHostSurfaceConversionNeitherMutatesNorAliasesItsInput(t *testing.T) {
	surface := compatibleSurface()
	before, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)

	converted, err := analysis.ProfileFromHostSurface(surface)
	require.NoError(t, err)
	assert.Equal(t, compatibleSurface(), surface)

	after, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))

	surface.Functions[0].Params[0] = luascript.SurfaceParam{Name: "changed", Type: "any"}
	surface.Functions[0].Returns[0].Type = "any"
	surface.Handles[1].Fields[0].Type = "any"
	surface.Handles[2].Methods[0].Params[0].Name = "changed"
	assert.Equal(t, handAuthoredProfile(), converted)

	converted.Globals["find_player"].Type.Function.Params[0].Name = "edited"
	converted.Types["Bag"].Methods["take"].Params[0].Name = "edited"
	delete(converted.Types, "World")
	replayed, err := analysis.ProfileFromHostSurface(compatibleSurface())
	require.NoError(t, err)
	assert.Equal(t, handAuthoredProfile(), replayed)
}

func TestConvertedProfileIsEnrichedAndValidatedAgain(t *testing.T) {
	converted, err := analysis.ProfileFromHostSurface(compatibleSurface())
	require.NoError(t, err)

	converted.SymbolSets = map[string]analysis.SymbolSet{"items": {}}
	bag := converted.Types["Bag"]
	take := bag.Methods["take"]
	take.Params[0].Type = analysis.SymbolType("items")
	take.Effects = []string{"mutates-player"}
	bag.Methods["take"] = take

	_, err = analysis.ValidateProfile(converted)
	require.NoError(t, err)

	take.Params[0].Type = analysis.SymbolType("quests")
	_, err = analysis.ValidateProfile(converted)
	var failure *analysis.ValidationError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, "profile", failure.Document)
	assert.Equal(t, "$.types.Bag.methods.take.params[0].type.symbol", failure.Path)
}

func conversionFailure(t *testing.T, err error) *analysis.ValidationError {
	t.Helper()
	var failure *analysis.ValidationError
	require.ErrorAs(t, err, &failure)
	return failure
}

func liveHandleType(t *testing.T, name string, methods ...string) *luascript.HandleType {
	t.Helper()
	callbacks := make(map[string]luascript.HostFunc, len(methods))
	for _, method := range methods {
		callbacks[method] = func(*luascript.HostCall) ([]luascript.Value, error) {
			t.Error("conversion must not invoke a handle callback")
			return nil, nil
		}
	}
	handleType, err := luascript.NewHandleType(name, luascript.HandleTypeOptions{
		Methods: callbacks,
		Index: func(*luascript.HostCall, string) (luascript.Value, error) {
			t.Error("conversion must not invoke a handle callback")
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)
	return handleType
}

// TestHostSurfaceRejectsWhatItCannotRepresent starts every case from the
// compatible surface, so each unsupported declaration follows valid ones.
func TestHostSurfaceRejectsWhatItCannotRepresent(t *testing.T) {
	cyclicFields := make([]luascript.SurfaceField, 1)
	cyclicFields[0] = luascript.SurfaceField{Name: "loop", Fields: cyclicFields}

	tests := []struct {
		name   string
		mutate func(surface *luascript.HostSurface)
		path   string
		reason string
	}{
		{
			name:   "empty field type",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Fields[1].Type = "" },
			path:   "$.handles[1].fields[1].type",
			reason: "a type is required; an untyped declaration is never widened to any",
		},
		{
			name:   "empty parameter type",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[2].Type = "  " },
			path:   "$.functions[0].params[2].type",
			reason: "a type is required; an untyped declaration is never widened to any",
		},
		{
			name:   "empty return type",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Methods[0].Returns[1].Type = "" },
			path:   "$.handles[2].methods[0].returns[1].type",
			reason: "a type is required; an untyped declaration is never widened to any",
		},
		{
			name:   "any",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "any" },
			path:   "$.fields[1].type",
			reason: `type "any" accepts every value; a profile has no any type and nothing is widened to one`,
		},
		{
			name:   "untyped table",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "table" },
			path:   "$.fields[1].type",
			reason: `type "table" is not a typed profile value; declare a handle and refer to it by name`,
		},
		{
			name:   "list",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Fields[0].Type = "list<Bag>" },
			path:   "$.handles[1].fields[0].type",
			reason: `type "list<Bag>": host surface lists are unsupported by conversion; declare the list in the profile`,
		},
		{
			name:   "array suffix",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Returns[1].Type = "string[]" },
			path:   "$.functions[0].returns[1].type",
			reason: `type "string[]": host surface lists are unsupported by conversion; declare the list in the profile`,
		},
		{
			name:   "map",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "map[string]integer" },
			path:   "$.fields[1].type",
			reason: `type "map[string]integer": a map has no version 1 counterpart`,
		},
		{
			name:   "generic table",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "table<string, Player>" },
			path:   "$.fields[1].type",
			reason: `type "table<string, Player>": a map has no version 1 counterpart`,
		},
		{
			name:   "enum literal",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[0].Type = `"easy"` },
			path:   "$.functions[0].params[0].type",
			reason: `type "\"easy\"" is a literal, which has no version 1 counterpart`,
		},
		{
			name: "enum reference",
			mutate: func(surface *luascript.HostSurface) {
				surface.Enums = []luascript.SurfaceEnum{{Name: "Mood", Values: []string{"calm", "angry"}}}
				surface.Handles[1].Fields[1].Type = "Mood"
			},
			path:   "$.handles[1].fields[1].type",
			reason: `type "Mood" refers to a string enum, which has no version 1 counterpart and is never converted to a symbol set`,
		},
		{
			name: "unreferenced enum declaration",
			mutate: func(surface *luascript.HostSurface) {
				surface.Enums = []luascript.SurfaceEnum{{Name: "Mood", Values: []string{"calm", "angry"}}}
			},
			path:   "$.enums[0]",
			reason: "a string enum has no version 1 counterpart and is never converted to a symbol set; remove it or author the profile directly",
		},
		{
			name:   "union",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "integer | string" },
			path:   "$.fields[1].type",
			reason: `type "integer | string" is a union, which is not converted; use the nullable flag for nil or author the profile directly`,
		},
		{
			name:   "nil suffix",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[0].Fields[0].Type = "Player?" },
			path:   "$.handles[0].fields[0].type",
			reason: `type "Player?" marks nil with "?"; use the optional or nullable flag with the exact type name`,
		},
		{
			name:   "function type string",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Type = "fun(id: integer): Player" },
			path:   "$.fields[1].type",
			reason: `type "fun(id: integer): Player" is a function type string; declare the function with typed params and returns instead`,
		},
		{
			name:   "primitive alias",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[0].Type = "int" },
			path:   "$.functions[0].params[0].type",
			reason: `type "int" is not an exact primitive name; write "integer"`,
		},
		{
			name:   "primitive in another case",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[0].Type = "Integer" },
			path:   "$.functions[0].params[0].type",
			reason: `type "Integer" is not an exact primitive name; write "integer"`,
		},
		{
			name:   "surrounding whitespace",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[0].Fields[0].Type = " Player" },
			path:   "$.handles[0].fields[0].type",
			reason: `type " Player" has surrounding whitespace; write the exact name`,
		},
		{
			name:   "unresolved reference",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Methods[0].Returns[0].Type = "Wallet" },
			path:   "$.handles[2].methods[0].returns[0].type",
			reason: `unresolved type reference "Wallet"; expected nil, boolean, integer, number, string or the name of a declared handle`,
		},
		{
			name:   "reference by LuaLS class name of another case",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[0].Type = "world" },
			path:   "$.fields[0].type",
			reason: `unresolved type reference "world"; expected nil, boolean, integer, number, string or the name of a declared handle`,
		},
		{
			name: "duplicate handle",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles = append(surface.Handles, luascript.SurfaceHandle{Name: "Player"})
			},
			path:   "$.handles[3].name",
			reason: `duplicate type "Player"`,
		},
		{
			name: "duplicate global field",
			mutate: func(surface *luascript.HostSurface) {
				surface.Fields = append(surface.Fields, luascript.SurfaceField{Name: "world", Type: "World"})
			},
			path:   "$.fields[2].name",
			reason: `duplicate global "world"`,
		},
		{
			name:   "global function shadowing a global field",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Name = "world" },
			path:   "$.functions[0].name",
			reason: `duplicate global "world"`,
		},
		{
			name:   "global colliding with the sandbox",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[1].Name = "math" },
			path:   "$.fields[1].name",
			reason: `conflicts with the sandbox global "math"`,
		},
		{
			name:   "global function colliding with the sandbox",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Name = "pairs" },
			path:   "$.functions[0].name",
			reason: `conflicts with the sandbox global "pairs"`,
		},
		{
			name:   "handle named like a primitive",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Name = "string" },
			path:   "$.handles[2].name",
			reason: `type name conflicts with the primitive type "string"`,
		},
		{
			name:   "dotted handle name",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Name = "game.Bag" },
			path:   "$.handles[2].name",
			reason: `type name "game.Bag" is not a Lua identifier`,
		},
		{
			name:   "unnamed handle",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[0].Name = "" },
			path:   "$.handles[0].name",
			reason: "a handle must be named to become a profile type",
		},
		{
			name:   "class name override",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].ClassName = "Inventory" },
			path:   "$.handles[2].class_name",
			reason: `class name "Inventory" renames the LuaLS class only; a profile type is named by its handle name "Bag"`,
		},
		{
			name:   "handle description",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Description = "A bag." },
			path:   "$.handles[2].description",
			reason: "a profile type carries no documentation; remove the description or author the profile directly",
		},
		{
			name:   "index type",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].IndexType = "integer" },
			path:   "$.handles[2].index_type",
			reason: "host surface handle indexing is unsupported by conversion; declare each field by name",
		},
		{
			name: "duplicate field",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[1].Fields = append(surface.Handles[1].Fields, luascript.SurfaceField{Name: "bag", Type: "Bag"})
			},
			path:   "$.handles[1].fields[2].name",
			reason: `duplicate field "bag"`,
		},
		{
			name:   "method colliding with a field",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Methods[0].Name = "bag" },
			path:   "$.handles[1].methods[0].name",
			reason: `conflicts with the field "bag" of the same type`,
		},
		{
			name:   "duplicate method",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Methods[1].Name = "take" },
			path:   "$.handles[2].methods[1].name",
			reason: `duplicate method "take"`,
		},
		{
			name:   "function shadowing a field",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Functions[0].Name = "rival" },
			path:   "$.handles[1].functions[0].name",
			reason: `duplicate field "rival"`,
		},
		{
			name:   "function colliding with a method",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Functions[0].Name = "rename" },
			path:   "$.handles[1].functions[0].name",
			reason: `conflicts with the method "rename" of the same type`,
		},
		{
			name:   "keyword field name",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Fields[1].Name = "end" },
			path:   "$.handles[1].fields[1].name",
			reason: `field name "end" is a reserved Lua keyword`,
		},
		{
			name:   "dotted global function",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Name = "world.find" },
			path:   "$.functions[0].name",
			reason: `dotted function name "world.find" attaches to an inline record; declare the function on a named handle and give the parent field that handle's type`,
		},
		{
			name:   "dotted handle function",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[1].Functions[0].Name = "bag.weigh" },
			path:   "$.handles[1].functions[0].name",
			reason: `dotted function name "bag.weigh" attaches to an inline record; declare the function on a named handle and give the parent field that handle's type`,
		},
		{
			name: "inline record fields",
			mutate: func(surface *luascript.HostSurface) {
				surface.Fields[1] = luascript.SurfaceField{
					Name:   "settings",
					Fields: []luascript.SurfaceField{{Name: "volume", Type: "integer"}},
				}
			},
			path:   "$.fields[1].fields",
			reason: "an inline record has no named profile type; declare it as a handle and refer to that handle by name",
		},
		{
			name:   "cyclic inline record fields",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Fields = cyclicFields },
			path:   "$.handles[2].fields[0].fields",
			reason: "an inline record has no named profile type; declare it as a handle and refer to that handle by name",
		},
		{
			name: "element fields",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].Fields = []luascript.SurfaceField{{
					Name:          "slots",
					ElementFields: []luascript.SurfaceField{{Name: "item", Type: "string"}},
				}}
			},
			path:   "$.handles[2].fields[0].element_fields",
			reason: "host surface lists are unsupported by conversion; declare the list in the profile",
		},
		{
			name:   "field class name",
			mutate: func(surface *luascript.HostSurface) { surface.Fields[0].ClassName = "WorldRecord" },
			path:   "$.fields[0].class_name",
			reason: "an inline record has no named profile type; declare it as a handle and refer to that handle by name",
		},
		{
			name: "inline record return",
			mutate: func(surface *luascript.HostSurface) {
				surface.Functions[0].Returns[1] = luascript.SurfaceReturn{
					Fields: []luascript.SurfaceField{{Name: "reason", Type: "string"}},
				}
			},
			path:   "$.functions[0].returns[1].fields",
			reason: "an inline record has no named profile type; declare it as a handle and refer to that handle by name",
		},
		{
			name:   "named return",
			mutate: func(surface *luascript.HostSurface) { surface.Handles[2].Methods[0].Returns[0].Name = "remaining" },
			path:   "$.handles[2].methods[0].returns[0].name",
			reason: "a profile return is a type without a name; remove the name",
		},
		{
			name: "return description",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].Methods[0].Returns[1].Description = "Whether any remain."
			},
			path:   "$.handles[2].methods[0].returns[1].description",
			reason: "a profile return carries no documentation; move it into the function description",
		},
		{
			name:   "parameter description",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[1].Description = "Used when absent." },
			path:   "$.functions[0].params[1].description",
			reason: "a profile parameter carries no documentation; move it into the function description",
		},
		{
			name:   "duplicate parameter",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[1].Name = "id" },
			path:   "$.functions[0].params[1].name",
			reason: `duplicate parameter "id"`,
		},
		{
			name:   "keyword parameter name",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[0].Name = "local" },
			path:   "$.functions[0].params[0].name",
			reason: `parameter name "local" is a reserved Lua keyword`,
		},
		{
			name:   "unnamed variadic parameter",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[4].Name = "" },
			path:   "$.functions[0].params[4].name",
			reason: "a variadic parameter needs a name in a profile; the LuaLS renderer ignores it",
		},
		{
			name:   "optional variadic parameter",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[4].Optional = true },
			path:   "$.functions[0].params[4]",
			reason: "a variadic parameter must not also be optional",
		},
		{
			name:   "variadic parameter before the end",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[0].Variadic = true },
			path:   "$.functions[0].params[0].variadic",
			reason: "only the final parameter may be variadic",
		},
		{
			name:   "required parameter after an optional one",
			mutate: func(surface *luascript.HostSurface) { surface.Functions[0].Params[3].Optional = false },
			path:   "$.functions[0].params[3]",
			reason: "a required parameter must not follow an optional one",
		},
		{
			name: "explicit self on a method",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[1].Methods[0].Params = []luascript.SurfaceParam{
					{Name: "self", Type: "Player"},
					{Name: "name", Type: "string"},
				}
			},
			path:   "$.handles[1].methods[0].params[0].name",
			reason: "a method receives self implicitly; remove the explicit self parameter or declare a dot function under functions",
		},
		{
			name: "live handle type with an undeclared method",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].HandleType = liveHandleType(t, "Bag", "take", "clear", "drop")
			},
			path:   "$.handles[2].handle_type",
			reason: `live method "drop" has no typed declaration; declare it under methods or functions`,
		},
		{
			name: "live handle type covered only by a data field",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].HandleType = liveHandleType(t, "Bag", "take", "clear", "weight")
				surface.Handles[2].Fields = []luascript.SurfaceField{{Name: "weight", Type: "number"}}
			},
			path:   "$.handles[2].handle_type",
			reason: `live method "weight" has no typed declaration; declare it under methods or functions`,
		},
		{
			name: "declared method absent from the live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].HandleType = liveHandleType(t, "Bag", "take")
			},
			path:   "$.handles[2].methods[1].name",
			reason: `"clear" is not a method of the live handle type "Bag"`,
		},
		{
			name: "dot function absent from the live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].HandleType = liveHandleType(t, "Bag", "take", "clear")
				surface.Handles[2].Functions = []luascript.SurfaceFunction{{Name: "drop"}}
			},
			path:   "$.handles[2].functions[0].name",
			reason: `"drop" is not a method of the live handle type "Bag"`,
		},
		{
			name: "invalid name supplied by the live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].Name = ""
				surface.Handles[2].HandleType = liveHandleType(t, "game.Bag", "take", "clear")
			},
			path:   "$.handles[2].handle_type",
			reason: `type name "game.Bag" is not a Lua identifier`,
		},
		{
			name: "primitive name supplied by the live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].Name = ""
				surface.Handles[2].HandleType = liveHandleType(t, "string", "take", "clear")
			},
			path:   "$.handles[2].handle_type",
			reason: `type name conflicts with the primitive type "string"`,
		},
		{
			name: "zero live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].Name = ""
				surface.Handles[2].HandleType = new(luascript.HandleType)
			},
			path:   "$.handles[2].handle_type",
			reason: "a handle must be named to become a profile type",
		},
		{
			name: "handle name contradicting the live handle type",
			mutate: func(surface *luascript.HostSurface) {
				surface.Handles[2].HandleType = liveHandleType(t, "Satchel", "take", "clear")
			},
			path:   "$.handles[2].name",
			reason: `handle name "Bag" does not match the live handle type "Satchel"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			surface := compatibleSurface()
			test.mutate(&surface)

			converted, err := analysis.ProfileFromHostSurface(surface)
			failure := conversionFailure(t, err)
			assert.Equal(t, "host surface", failure.Document)
			assert.Equal(t, test.path, failure.Path)
			assert.Equal(t, test.reason, failure.Reason)
			assert.Equal(t, "host surface: "+test.path+": "+test.reason, err.Error())
			assert.Equal(t, analysis.Profile{}, converted)
			_, unusable := analysis.ValidateProfile(converted)
			require.Error(t, unusable)

			_, again := analysis.ProfileFromHostSurface(surface)
			assert.Equal(t, failure, conversionFailure(t, again))
		})
	}
}

func TestHostSurfaceReportsTheFirstDefectInInputOrder(t *testing.T) {
	surface := compatibleSurface()
	surface.Handles[2].Methods[0].Returns[0].Type = "any"
	surface.Handles[1].Fields[1].Type = "any"
	_, err := analysis.ProfileFromHostSurface(surface)
	assert.Equal(t, "$.handles[1].fields[1].type", conversionFailure(t, err).Path)

	surface.Functions[0].Params[1].Type = "any"
	_, err = analysis.ProfileFromHostSurface(surface)
	assert.Equal(t, "$.functions[0].params[1].type", conversionFailure(t, err).Path)

	surface.Fields[0].Type = "any"
	_, err = analysis.ProfileFromHostSurface(surface)
	assert.Equal(t, "$.fields[0].type", conversionFailure(t, err).Path)

	surface.Handles[2].Name = "Bag.Inner"
	_, err = analysis.ProfileFromHostSurface(surface)
	assert.Equal(t, "$.handles[2].name", conversionFailure(t, err).Path)
}

func TestHostSurfaceVerifiesLiveHandleTypesAgainstTheirDeclarations(t *testing.T) {
	surface := compatibleSurface()
	surface.Handles[2].Name = ""
	surface.Handles[2].HandleType = liveHandleType(t, "Bag", "take", "clear")
	surface.Handles[1].HandleType = liveHandleType(t, "Player", "rename", "compare")

	converted, err := analysis.ProfileFromHostSurface(surface)
	require.NoError(t, err)
	assert.Equal(t, handAuthoredProfile(), converted)
}

func TestHostSurfaceAcceptsAHandleNamedLikeARendererAlias(t *testing.T) {
	surface := luascript.HostSurface{
		Fields:  []luascript.SurfaceField{{Name: "counter", Type: "int"}},
		Handles: []luascript.SurfaceHandle{{Name: "int", ClassName: "int"}},
	}
	converted, err := analysis.ProfileFromHostSurface(surface)
	require.NoError(t, err)
	assert.Equal(t, analysis.NamedType("int"), converted.Globals["counter"].Type)
}

func TestHostSurfaceDefectsVisibleOnlyInTheProfileAreReportedAgainstIt(t *testing.T) {
	surface := luascript.HostSurface{
		Handles: []luascript.SurfaceHandle{{Name: "Wide"}},
	}
	fields := make([]luascript.SurfaceField, analysis.MaxTypeExpressions+1)
	for index := range fields {
		fields[index] = luascript.SurfaceField{Name: fieldName(index), Type: "integer"}
	}
	surface.Handles[0].Fields = fields

	converted, err := analysis.ProfileFromHostSurface(surface)
	failure := conversionFailure(t, err)
	assert.Equal(t, "profile", failure.Document)
	assert.Contains(t, failure.Reason, "type expressions")
	assert.Equal(t, analysis.Profile{}, converted)
}

func fieldName(index int) string {
	const digits = "abcdefghijklmnop"
	name := []byte("f")
	for ; index > 0; index >>= 4 {
		name = append(name, digits[index&15])
	}
	return string(name)
}
