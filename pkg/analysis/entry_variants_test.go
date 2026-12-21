package analysis

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kindAt(t testing.TB, profile *ValidatedProfile, kind string, level int64) *ValidatedContext {
	t.Helper()
	doc := EmptyDocumentContext()
	doc.Conditions = map[string]Scalar{"kind": StringScalar(kind), "level": IntegerScalar(level)}
	context, err := profile.ValidateContext(doc)
	require.NoError(t, err)
	return context
}

func TestAnyOfMatchesNonRectangularConditions(t *testing.T) {
	poses := AnyOf{
		{"kind": InPredicate(StringScalar("object"), StringScalar("chest")), "level": MinPredicate(3)},
		{"kind": InPredicate(StringScalar("shared")), "level": MinPredicate(5)},
	}
	quests := AnyOf{
		{"kind": InPredicate(StringScalar("npc")), "level": MinPredicate(1)},
		{"kind": InPredicate(StringScalar("quest")), "level": MinPredicate(2)},
	}
	declared := DefaultProfile()
	declared.SymbolSets = map[string]SymbolSet{
		"poses":  {AnyOf: poses, Constants: []Symbol{{Name: "stand"}}},
		"quests": {AnyOf: quests, Constants: []Symbol{{Name: "hunt"}}},
	}
	declared.Globals = map[string]Global{
		"poses":  {Type: SetType("poses"), AnyOf: poses},
		"quests": {Type: SetType("quests"), AnyOf: quests},
		"player": {Type: NamedType("Player")},
	}
	declared.Types = map[string]TypeDefinition{
		"Player": {
			Methods: map[string]Method{"quest": {AnyOf: quests, Returns: []Type{NamedType("Quest")}}},
			Fields:  map[string]Field{"active": {AnyOf: quests, Type: NamedType("boolean")}},
		},
		"Quest": {Methods: map[string]Method{"is_active": {AnyOf: quests}}},
	}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	*poses[1]["level"].Min = 1
	quests[1]["kind"].In[0] = StringScalar("npc")
	set, _ := profile.SymbolSet("poses")
	*set.AnyOf[1]["level"].Min = 1
	encoded, err := json.Marshal(profile.Profile())
	require.NoError(t, err)
	checker := loadSchema(t, ProfileSchema())
	require.NoError(t, checker.check(checker.root, decodeLoose(t, encoded)))
	profile, err = LoadProfile(encoded)
	require.NoError(t, err)

	for _, tc := range []struct {
		kind      string
		level     int64
		available bool
	}{
		{"object", 2, false}, {"object", 3, true}, {"chest", 3, true}, {"shared", 4, false}, {"shared", 5, true},
	} {
		context := kindAt(t, profile, tc.kind, tc.level)
		diagnostics := diagnose(t, context, "return poses.stand")
		if tc.available {
			assert.Empty(t, diagnostics)
			continue
		}
		require.Len(t, diagnostics, 2)
		for _, diagnostic := range diagnostics {
			require.Equal(t, CodeUnavailable, diagnostic.Code)
			assert.Contains(t, diagnostic.Message, ") or (")
			failed := diagnostic.Data.(UnavailableData).Failed
			require.NotEmpty(t, failed)
			assert.Equal(t, 1, failed[0].Alternative)
			assert.Equal(t, 2, failed[len(failed)-1].Alternative)
		}
	}
	for _, tc := range []struct {
		kind      string
		level     int64
		available bool
	}{
		{"npc", 1, true}, {"quest", 1, false}, {"quest", 2, true},
	} {
		context := kindAt(t, profile, tc.kind, tc.level)
		for source, label := range map[string]string{
			"return que▮": "quests", "return quests.▮": "hunt", "return player.▮": "active",
			"return player:▮": "quest", "return player:quest():▮": "is_active",
		} {
			labels := completionLabels(completeAt(t, context, source, CompletionOptions{}))
			assert.Equal(t, tc.available, slices.Contains(labels, label), source)
		}
	}
}

func TestEntryVariantsSelectOneContract(t *testing.T) {
	profile, err := LoadProfile(readFile(t, "testdata", "profile", "valid", "entry-variants.json"))
	require.NoError(t, err)
	assert.Equal(t, []string{"on_open", "on_used"}, profile.EntryNames())
	chunk, _ := profile.Chunk()
	*chunk.EntryVariants["on_used"][2].AnyOf[0]["level"].Min = 7
	chunk.EntryVariants["on_used"][2].ForbidEffects[0] = "changed"
	chunk.EntryVariants["on_used"][2].Params[1].Name = "changed"
	const source = "local m = {}\nfunction m.on_used(c, target) c:mutate() return true end\nreturn m"
	const missing = "local m = {}\nreturn m"
	for _, tc := range []struct {
		kind                string
		level               int64
		want                DiagnosticCode
		targetType, snippet string
	}{
		{"object", 2, "", `symbol("objects")`, "on_used(ctx, object)"},
		{"item", 3, CodeReturnType, "nil", "on_used(ctx)"},
		{"shared", 4, CodeForbiddenEffect, `symbol("objects")`, "on_used(ctx, object)"},
		{"shared", 3, CodeUnavailable, "unknown", ""},
	} {
		t.Run(fmt.Sprintf("%s-level-%d", tc.kind, tc.level), func(t *testing.T) {
			context := kindAt(t, profile, tc.kind, tc.level)
			diagnostics := diagnose(t, context, source)
			if tc.want == "" {
				assert.Empty(t, diagnostics)
			} else {
				require.Len(t, diagnostics, 1)
				assert.Equal(t, tc.want, diagnostics[0].Code)
			}
			view, _ := analyzeSource(t, context, source)
			binding := view.Entries()[1]
			assert.Equal(t, tc.snippet != "", binding.Available)
			assert.Equal(t, tc.targetType, view.BindingValue(view.BindingOf(findName(t, view, "target"))).String())
			list := completeAt(t, context, "local m = {}\nfunction m.▮", CompletionOptions{SnippetSupport: true})
			actions, findings := actionsFor(t, context, missing)
			if tc.kind == "object" {
				require.Len(t, actions, 1)
				assert.Contains(t, requireFixed(t, context, missing, actions[0], CodeReturnType), "function m."+tc.snippet)
			} else {
				assert.Empty(t, findings)
				assert.Empty(t, actions)
			}
			hover := hoverAt(t, context, strings.Replace(source, "on_used", "on_▮used", 1), HoverOptions{})
			require.NotNil(t, hover)
			if !binding.Available {
				assert.Empty(t, list.Items)
				assert.Empty(t, binding.Entry.Params)
				assert.Empty(t, binding.Entry.ForbidEffects)
				assert.Contains(t, hover.Contents.Value, "Unavailable")
				assert.NotContains(t, hover.Contents.Value, "entry on_used")
				return
			}
			item := completionItem(t, list, "on_used")
			assert.Contains(t, item.TextEdit.NewText, tc.snippet)
			assert.Contains(t, hover.Contents.Value, "entry "+item.Detail)
		})
	}
}

func TestUnmatchedVariantsLeaveOtherEntryExpectationsIntact(t *testing.T) {
	profile, err := LoadProfile([]byte(`{
		"schema_version":1,
		"symbol_sets":{"pages":{}},
		"chunk":{
			"returns":"module",
			"entries":{"tick":{"returns":[{"symbol":"pages"}]}},
			"entry_variants":{"on_used":[{"when":{"kind":{"in":["item"]}},"returns":["boolean"]}]}
		}
	}`))
	require.NoError(t, err)
	context := kindAt(t, profile, "shared", 3)
	const prefix = "local function f() return result end return "
	view, _ := analyzeSource(t, context, prefix+"{on_used=f}")
	_, ok := view.Expected(expressionAt(t, view, "result"))
	assert.False(t, ok)
	view, _ = analyzeSource(t, context, prefix+"{on_used=f,tick=f}")
	expectation, ok := view.Expected(expressionAt(t, view, "result"))
	require.True(t, ok)
	assert.Equal(t, SymbolType("pages"), expectation.Type)
}

func TestConditionalProfileValidation(t *testing.T) {
	checker := loadSchema(t, ProfileSchema())
	for _, tc := range []struct{ fragment, path string }{
		{`"globals":{"x":{"type":"string","any_of":[]}}`, "$.globals.x.any_of"},
		{`"symbol_sets":{"s":{"when":{},"any_of":[{"kind":{"in":[true]}}]}}`, "$.symbol_sets.s.any_of"},
		{`"types":{"T":{"methods":{"f":{"any_of":[{}]}}}}`, "$.types.T.methods.f.any_of[0]"},
		{`"globals":{"x":{"type":"integer","any_of":[{"x":{"unknown":2}}]}}`, "$.globals.x.any_of[0].x.unknown"},
		{`"chunk":{"returns":"function","entry":{},"entry_variants":{}}`, "$.chunk.entry_variants"},
		{`"chunk":{"returns":"function","entry":{"any_of":[]}}`, "$.chunk.entry.any_of"},
		{`"chunk":{"returns":"module","entry_variants":{"f":[]}}`, "$.chunk.entry_variants.f"},
		{`"chunk":{"returns":"module","entry_variants":{"f":[{}]}}`, "$.chunk.entry_variants.f[0]"},
		{`"chunk":{"returns":"module","entry_variants":{"f":[{"when":{}}]}}`, "$.chunk.entry_variants.f[0]"},
		{`"chunk":{"returns":"module","entry_variants":{"f":[{"any_of":[{"k":{"in":[true,1]}}]}]}}`, "$.chunk.entry_variants.f[0].any_of[0].k.in[1]"},
	} {
		data := []byte(`{"schema_version":1,` + tc.fragment + "}")
		_, err := LoadProfile(data)
		requireValidationError(t, err, "profile", tc.path, "")
		assert.False(t, checker.accepts(decodeLoose(t, data)), tc.fragment)
	}
}

func TestVariantDisjointness(t *testing.T) {
	declared := DefaultProfile()
	variants := map[string][]Entry{}
	declared.Chunk = &Chunk{Returns: ChunkReturnsModule, EntryVariants: variants}
	first := Entry{AnyOf: AnyOf{
		{"level": MinPredicate(3)},
		{"level": InPredicate(IntegerScalar(1))},
	}}
	for _, tc := range []struct {
		other    When
		overlaps bool
	}{
		{When{"level": MinPredicate(4)}, true},
		{When{"level": InPredicate(IntegerScalar(2), IntegerScalar(3))}, true},
		{When{"level": InPredicate(Scalar{Kind: ScalarInteger, Integer: 1, Text: "ignored"})}, true},
		{When{"kind": InPredicate(StringScalar("object"))}, true},
		{When{"level": InPredicate(IntegerScalar(2))}, false},
		{When{"level": InPredicate(StringScalar("3"))}, false},
	} {
		variants["hook"] = []Entry{first, {When: tc.other}}
		_, err := ValidateProfile(declared)
		if tc.overlaps {
			requireValidationError(t, err, "profile", "$.chunk.entry_variants.hook[1]", "overlap")
		} else {
			require.NoError(t, err)
		}
	}
	variants["hook"] = []Entry{{AnyOf: slices.Repeat(first.AnyOf, MaxEntryVariantClauses/2+1)}}
	_, err := ValidateProfile(declared)
	requireValidationError(t, err, "profile", "$.chunk.entry_variants.hook[0]", "exceed")
	declared.Chunk.Entries = map[string]Entry{"hook": {}}
	_, err = ValidateProfile(declared)
	requireValidationError(t, err, "profile", "$.chunk.entry_variants.hook", "already declared")
}
