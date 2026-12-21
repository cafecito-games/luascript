package analysis

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestExampleProfileEncodesBackToTheSameDocument(t *testing.T) {
	source := readFile(t, "examples", "profile.json")
	validated, err := LoadProfile(source)
	require.NoError(t, err)

	encoded, err := json.Marshal(validated.Profile())
	require.NoError(t, err)
	assert.JSONEq(t, string(source), string(encoded))
}

func TestExtensionsRoundTripThroughJSON(t *testing.T) {
	source := readFile(t, "testdata", "profile", "valid", "extensions.json")
	validated, err := LoadProfile(source)
	require.NoError(t, err)

	encoded, err := json.Marshal(validated.Profile())
	require.NoError(t, err)
	assert.JSONEq(t, string(source), string(encoded))

	player, ok := validated.Type("Player")
	require.True(t, ok)
	assert.Equal(t, OptionalType(NamedType(TypeString)), player.Fields["nickname"].Type)
	assert.Equal(t, UnionType(NamedType(TypeInteger), NamedType(TypeString)), player.Methods["score"].Returns[0])
	assert.Equal(t, FunctionType(Signature{Params: []Parameter{}, Returns: []Type{NamedType(TypeBoolean)}}), player.Fields["on_levelup"].Type)
	assert.Equal(t, []Type{
		NamedType(TypeNumber), NamedType(TypeNumber), OptionalType(SymbolType("pages")),
	}, player.Methods["locate"].Returns, "multiple returns keep their order")
	assert.True(t, player.Methods["locate"].Params[0].Optional)

	log, ok := validated.Global("log")
	require.True(t, ok)
	assert.True(t, log.Type.Function.Params[1].Variadic)
	assert.Equal(t, []string{"writes-log"}, log.Effects)
}

func TestGoDeclarationsMatchTheJSONContract(t *testing.T) {
	declared := Profile{
		SchemaVersion: ProfileSchemaVersion,
		Compile:       ProfileCompile{ReservedGlobal: true, MaxSourceBytes: 4096},
		Sandbox:       ProfileSandbox{Exclude: []string{"math.random"}},
		SymbolSets: map[string]SymbolSet{
			"items": {When: When{"expansion": InPredicate(BooleanScalar(true))}},
			"pages": {Constants: []Symbol{{Name: "end_conversation", Detail: "End", Documentation: "Closes the dialog."}}},
		},
		Globals: map[string]Global{
			"pages": {Type: SetType("pages")},
			"log": {
				Type: FunctionType(Signature{Params: []Parameter{
					{Name: "message", Type: NamedType(TypeString)},
					{Name: "values", Type: UnionType(NamedType(TypeInteger), NamedType(TypeString)), Variadic: true},
				}}),
				Summary:       "Write to the host log.",
				Documentation: "Appends one **line**.",
				Signature:     "log(message, ...)",
				When:          When{"tier": InPredicate(IntegerScalar(1), IntegerScalar(2))},
				Effects:       []string{"writes-log"},
			},
		},
		Types: map[string]TypeDefinition{
			"Player": {
				Fields: map[string]Field{
					"nickname":   {Type: OptionalType(NamedType(TypeString))},
					"on_levelup": {Type: FunctionType(Signature{Returns: []Type{NamedType(TypeBoolean)}})},
					"target":     {Type: OptionalType(NamedType("Player"))},
				},
				Methods: map[string]Method{
					"locate": {
						Params:  []Parameter{{Name: "precise", Type: NamedType(TypeBoolean), Optional: true}},
						Returns: []Type{NamedType(TypeNumber), NamedType(TypeNumber), OptionalType(SymbolType("pages"))},
						Summary: "Return the position and an optional page.",
					},
					"score": {
						Returns: []Type{UnionType(NamedType(TypeInteger), NamedType(TypeString))},
						When:    When{"level": MinPredicate(3), "kind": InPredicate(StringScalar("npc"), StringScalar("boss"))},
					},
				},
			},
		},
		Chunk: &Chunk{
			Returns: ChunkReturnsModule,
			Entries: map[string]Entry{
				"on_tick": {
					Params: []Parameter{
						{Name: "player", Type: NamedType("Player")},
						{Name: "delta", Type: NamedType(TypeNumber), Optional: true},
					},
					Returns:       []Type{NamedType(TypeBoolean), OptionalType(NamedType(TypeString))},
					Required:      true,
					ForbidEffects: []string{"writes-log"},
				},
			},
		},
	}
	validated, err := ValidateProfile(declared)
	require.NoError(t, err)

	encoded, err := json.Marshal(validated.Profile())
	require.NoError(t, err)
	assert.JSONEq(t, string(readFile(t, "testdata", "profile", "valid", "extensions.json")), string(encoded))
}

func TestRecursiveNamedReferencesResolve(t *testing.T) {
	validated, err := LoadProfile(readFile(t, "testdata", "profile", "valid", "recursive.json"))
	require.NoError(t, err)

	resolved, err := validated.ResolveFieldPath("Node", "next", "next", "next")
	require.NoError(t, err)
	assert.Equal(t, "Node", resolved, "a self reference resolves through an optional field")

	resolved, err = validated.ResolveFieldPath("Tree", "root", "owner", "root", "next")
	require.NoError(t, err)
	assert.Equal(t, "Node", resolved, "mutually recursive types resolve in either order")

	resolved, err = validated.ResolveFieldPath("Tree")
	require.NoError(t, err)
	assert.Equal(t, "Tree", resolved)

	_, err = validated.ResolveFieldPath("Tree", "root", "missing")
	require.EqualError(t, err, `analysis: resolving Tree.root.missing: type "Node" has no field "missing"`)
	_, err = validated.ResolveFieldPath("Forest")
	assert.EqualError(t, err, `analysis: resolving Forest: type "Forest" is not declared`)
}

func TestFieldPathStopsAtNonObjectTypes(t *testing.T) {
	validated, err := ValidateProfile(Profile{
		SchemaVersion: ProfileSchemaVersion,
		Types: map[string]TypeDefinition{
			"Player": {Fields: map[string]Field{
				"level": {Type: NamedType(TypeInteger)},
				"mount": {Type: UnionType(NamedType("Player"), NamedType(TypeNil))},
			}},
		},
	})
	require.NoError(t, err)

	_, err = validated.ResolveFieldPath("Player", "level")
	require.ErrorContains(t, err, `has type integer, which is not an object type`)
	_, err = validated.ResolveFieldPath("Player", "mount")
	assert.ErrorContains(t, err, `which is not an object type`)
}

func TestGoDeclarationsFailLikeJSON(t *testing.T) {
	cyclic := Type{}
	cyclic.Optional = &cyclic

	for _, tc := range []struct {
		name    string
		profile Profile
		path    string
		reason  string
	}{
		{
			name:    "zero value has no version",
			profile: Profile{},
			path:    "$.schema_version",
			reason:  "unsupported schema version",
		},
		{
			name: "type with two forms",
			profile: Profile{
				SchemaVersion: 1,
				SymbolSets:    map[string]SymbolSet{"items": {}},
				Globals:       map[string]Global{"value": {Type: Type{Name: "integer", Set: "items"}}},
			},
			path:   "$.globals.value.type",
			reason: "exactly one",
		},
		{
			name:    "type with no form",
			profile: Profile{SchemaVersion: 1, Globals: map[string]Global{"value": {}}},
			path:    "$.globals.value.type",
			reason:  "exactly one",
		},
		{
			name:    "cyclic type value",
			profile: Profile{SchemaVersion: 1, Globals: map[string]Global{"value": {Type: cyclic}}},
			path:    "$.globals.value.type" + strings.Repeat(".optional", MaxNestingDepth),
			reason:  "type nesting exceeds 64 levels",
		},
		{
			name: "invalid scalar in predicate",
			profile: Profile{SchemaVersion: 1, SymbolSets: map[string]SymbolSet{
				"items": {When: When{"kind": InPredicate(Scalar{})}},
			}},
			path:   "$.symbol_sets.items.when.kind.in[0]",
			reason: "must be a string, boolean or integer",
		},
		{
			name: "negative source limit",
			profile: Profile{
				SchemaVersion: 1,
				Compile:       ProfileCompile{MaxSourceBytes: -1},
			},
			path:   "$.compile.max_source_bytes",
			reason: "must be between 0",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			validated, err := ValidateProfile(tc.profile)
			assert.Nil(t, validated)
			requireValidationError(t, err, "profile", tc.path, tc.reason)
		})
	}
}

func TestBranchingCyclicTypeIsRejectedWithoutExpanding(t *testing.T) {
	signature := &Signature{}
	branching := Type{Function: signature}
	signature.Returns = []Type{branching, branching}

	validated, err := ValidateProfile(Profile{SchemaVersion: 1, Globals: map[string]Global{"value": {Type: branching}}})
	assert.Nil(t, validated)
	var failure *ValidationError
	require.ErrorAs(t, err, &failure)
	assert.Contains(t, failure.Reason, "type nesting exceeds 64 levels")

	profile := exampleProfile(t)
	context, err := profile.ValidateContext(DocumentContext{
		SchemaVersion: 1,
		Fields:        map[string]map[string]ContextField{"Context.params": {"value": {Type: branching}}},
	})
	assert.Nil(t, context)
	require.ErrorAs(t, err, &failure)
	assert.Contains(t, failure.Reason, "type nesting exceeds 64 levels")
}

func TestSharedTypeValuesCannotExpandWithoutBound(t *testing.T) {
	// Each level doubles the expressions reachable from the root while adding
	// only two levels of nesting, so the tree is finite but enormous.
	shared := NamedType(TypeInteger)
	for range 25 {
		shared = UnionType(shared, OptionalType(shared))
	}

	validated, err := ValidateProfile(Profile{SchemaVersion: 1, Globals: map[string]Global{"value": {Type: shared}}})
	assert.Nil(t, validated)
	var failure *ValidationError
	require.ErrorAs(t, err, &failure)
	assert.Contains(t, failure.Reason, "declares more than 1048576 type expressions")
}

func TestFirstDefectDoesNotDependOnMapOrder(t *testing.T) {
	profile := Profile{SchemaVersion: 1, Types: map[string]TypeDefinition{}}
	for _, name := range []string{"Zeta", "Alpha", "Mid", "Beta", "Omega", "Gamma", "Delta", "Kappa"} {
		profile.Types[name] = TypeDefinition{Fields: map[string]Field{"link": {Type: NamedType("Missing" + name)}}}
	}
	for range 50 {
		_, err := ValidateProfile(profile)
		requireValidationError(t, err, "profile", "$.types.Alpha.fields.link.type", `dangling type reference "MissingAlpha"`)
	}
}

func TestValidatedProfileIsIsolatedFromItsInputs(t *testing.T) {
	declared := Profile{
		SchemaVersion: 1,
		Sandbox:       ProfileSandbox{Exclude: []string{"coroutine"}},
		Types: map[string]TypeDefinition{"Bag": {Methods: map[string]Method{
			"take": {Params: []Parameter{{Name: "count", Type: NamedType(TypeInteger)}}, Effects: []string{"mutates-player"}},
		}}},
	}
	validated, err := ValidateProfile(declared)
	require.NoError(t, err)
	before, err := json.Marshal(validated.Profile())
	require.NoError(t, err)

	declared.Sandbox.Exclude[0] = "math"
	declared.Types["Bag"].Methods["take"].Params[0].Name = "changed"
	declared.Types["Bag"].Methods["take"].Effects[0] = "changed"
	declared.Types["Injected"] = TypeDefinition{}

	copied := validated.Profile()
	copied.Types["Bag"].Methods["take"].Params[0].Name = "changed"
	delete(copied.Types, "Bag")
	bag, _ := validated.Type("Bag")
	bag.Methods["take"].Effects[0] = "changed"

	after, err := json.Marshal(validated.Profile())
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	assert.Equal(t, []string{"Bag"}, validated.TypeNames())
}

func TestProfileSourceLimitOnlyLowersTheHostCeiling(t *testing.T) {
	load := func(limit int) *ValidatedProfile {
		validated, err := ValidateProfile(Profile{SchemaVersion: 1, Compile: ProfileCompile{MaxSourceBytes: limit}})
		require.NoError(t, err)
		return validated
	}
	assert.Equal(t, 16384, load(0).MaxSourceBytes(16384), "zero keeps the host ceiling")
	assert.Equal(t, 4096, load(4096).MaxSourceBytes(16384), "a lower limit applies")
	assert.Equal(t, 16384, load(1<<20).MaxSourceBytes(16384), "a higher limit never widens the ceiling")
	assert.False(t, load(0).ReservedGlobal())
}

func TestDefaultProfileDeclaresNothing(t *testing.T) {
	validated, err := ValidateProfile(DefaultProfile())
	require.NoError(t, err)
	assert.Empty(t, validated.GlobalNames())
	assert.Empty(t, validated.TypeNames())
	assert.Empty(t, validated.SymbolSetNames())
	assert.Empty(t, validated.EntryNames())
	_, hasChunk := validated.Chunk()
	assert.False(t, hasChunk)
	assert.Equal(t, LiveCatalog().Globals(), validated.Sandbox().Globals())

	encoded, err := json.Marshal(DefaultProfile())
	require.NoError(t, err)
	assert.JSONEq(t, `{"schema_version":1,"compile":{"reserved_global":false}}`, string(encoded))
}

func TestExclusionsNarrowAnalysisOnly(t *testing.T) {
	liveBefore := LiveCatalog().Globals()
	validated := exampleProfile(t)

	sandbox := validated.Sandbox()
	assert.NotContains(t, sandbox.Globals(), "coroutine")
	assert.NotContains(t, sandbox.Libraries(), "coroutine")
	_, found := sandbox.Lookup("coroutine.wrap")
	assert.False(t, found)
	members, ok := sandbox.Members("math")
	require.True(t, ok)
	assert.NotContains(t, members, "random")
	assert.NotContains(t, members, "randomseed")
	assert.Contains(t, members, "floor")
	assert.Equal(t, []string{"coroutine", "math.random", "math.randomseed"}, sandbox.Excluded())

	assert.Equal(t, liveBefore, LiveCatalog().Globals(), "the live catalog is never narrowed")
	_, found = LiveCatalog().Lookup("math.random")
	assert.True(t, found)

	chunk, err := luascript.Compile("probe.lua", []byte(
		`return type(coroutine.wrap), type(math.random), type(math.randomseed)`), luascript.CompileOptions{})
	require.NoError(t, err)
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, result.Values, 3)
	for _, value := range result.Values {
		kind, _ := value.AsString()
		assert.Equal(t, "function", kind, "the runtime still provides excluded builtins")
	}
}

func TestProfileReadersAreBounded(t *testing.T) {
	padding := strings.Repeat(" ", MaxProfileBytes)
	oversized := []byte(`{"schema_version": 1}` + padding)

	_, err := ParseProfile(oversized)
	requireValidationError(t, err, "profile", "$", "exceeding the 4194304 byte limit")

	validated, err := ReadProfile(bytes.NewReader(oversized))
	assert.Nil(t, validated)
	requireValidationError(t, err, "profile", "$", "exceeds the 4194304 byte limit")

	validated, err = ReadProfile(strings.NewReader(`{"schema_version": 1}`))
	require.NoError(t, err)
	assert.NotNil(t, validated)

	failure := errors.New("disk on fire")
	_, err = ReadProfile(failingReader{failure})
	assert.ErrorIs(t, err, failure)
}

type failingReader struct{ err error }

func (reader failingReader) Read([]byte) (int, error) { return 0, reader.err }

func TestProfileNestingIsBounded(t *testing.T) {
	nested := func(depth int) []byte {
		return []byte(`{"schema_version": 1, "globals": {"value": {"type": ` +
			strings.Repeat(`{"optional": `, depth) + `"integer"` + strings.Repeat(`}`, depth) + `}}}`)
	}
	_, err := LoadProfile(nested(MaxNestingDepth - 4))
	require.NoError(t, err)

	_, err = LoadProfile(nested(MaxNestingDepth))
	var failure *ValidationError
	require.ErrorAs(t, err, &failure)
	assert.Contains(t, failure.Reason, "nesting exceeds 64 levels")
}

func TestProfileRejectsInvalidUTF8AndEmptyInput(t *testing.T) {
	_, err := ParseProfile([]byte("{\"schema_version\": 1, \"globals\": {\"\xff\": {\"type\": \"integer\"}}}"))
	requireValidationError(t, err, "profile", "$", "not valid UTF-8")

	_, err = ParseProfile(nil)
	requireValidationError(t, err, "profile", "$", "document is empty")
}

func TestStandardUnmarshalIsStrict(t *testing.T) {
	var profile Profile
	err := json.Unmarshal([]byte(`{"schema_version": 1, "types": {"Bag": {}, "Bag": {}}}`), &profile)
	requireValidationError(t, err, "profile", "$.types.Bag", "duplicate key")

	var wrapper struct {
		Profile Profile `json:"profile"`
	}
	err = json.Unmarshal([]byte(`{"profile": {"schema_version": 1, "unknown": 1}}`), &wrapper)
	requireValidationError(t, err, "profile", "$.unknown", "unknown field")

	var expression Type
	require.NoError(t, json.Unmarshal([]byte(`{"union": ["integer", {"optional": "Player"}]}`), &expression))
	assert.Equal(t, UnionType(NamedType(TypeInteger), OptionalType(NamedType("Player"))), expression)
	assert.Equal(t, "union(integer, optional(Player))", expression.String())

	_, err = json.Marshal(Type{})
	assert.ErrorContains(t, err, "exactly one")
}

func TestWhenGatesFailClosed(t *testing.T) {
	gate := When{
		"kind":  InPredicate(StringScalar("npc"), StringScalar("boss")),
		"level": MinPredicate(3),
	}
	assert.True(t, gate.Matches(map[string]Scalar{"kind": StringScalar("npc"), "level": IntegerScalar(3)}))
	assert.Equal(t, []string{"level"}, gate.Unmet(map[string]Scalar{"kind": StringScalar("boss"), "level": IntegerScalar(2)}))
	assert.Equal(t, []string{"kind", "level"}, gate.Unmet(nil), "missing values fail")
	assert.Equal(t, []string{"kind", "level"}, gate.Unmet(map[string]Scalar{
		"kind": IntegerScalar(1), "level": StringScalar("3"),
	}), "mistyped values fail")

	assert.True(t, When(nil).Matches(nil), "an omitted gate always passes")
	assert.False(t, InPredicate(IntegerScalar(1)).Matches(BooleanScalar(true), true), "kinds never compare equal")
	assert.True(t, InPredicate(BooleanScalar(false)).Matches(BooleanScalar(false), true))
}
