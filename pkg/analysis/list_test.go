package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scoutListProfile() Profile {
	records := ListType(NamedType("Target"))
	return Profile{
		SchemaVersion: ProfileSchemaVersion,
		Types: map[string]TypeDefinition{
			"Context": {Fields: map[string]Field{
				"visible": {Type: FunctionType(Signature{Returns: []Type{records}})},
				"distance": {Type: FunctionType(Signature{
					Params:  []Parameter{{Name: "ref", Type: NamedType(TypeString)}},
					Returns: []Type{NamedType(TypeNumber)},
				})},
				"consume": {Type: FunctionType(Signature{
					Params: []Parameter{{Name: "targets", Type: records}},
				})},
			}},
			"Target": {Fields: map[string]Field{
				"ref": {Type: NamedType(TypeString), Documentation: "The target's reference."},
			}},
		},
		Chunk: &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{
			"scan": {Params: []Parameter{
				{Name: "ctx", Type: NamedType("Context")},
				{Name: "index", Type: NamedType(TypeInteger)},
			}, Returns: []Type{records}},
		}},
	}
}

func scoutListDocument() DocumentContext {
	records := ListType(NamedType("Target"))
	return DocumentContext{
		SchemaVersion: DocumentContextSchemaVersion,
		Fields: map[string]map[string]ContextField{
			"Context": {
				"ranges":    {Type: ListType(NamedType(TypeInteger))},
				"groups":    {Type: ListType(records)},
				"uncertain": {Type: OptionalType(ListType(OptionalType(NamedType("Target"))))},
			},
			"Target": {
				"label": {Type: NamedType(TypeString), Detail: "Document label"},
			},
		},
	}
}

func scoutListContext(t *testing.T) *ValidatedContext {
	t.Helper()
	profile, err := ValidateProfile(scoutListProfile())
	require.NoError(t, err)
	context, err := profile.ValidateContext(scoutListDocument())
	require.NoError(t, err)
	return context
}

func scoutHook(body string) string {
	return "local scout = {}\nfunction scout.scan(ctx, index)\n" + body + "\nend\nreturn scout"
}

func TestListTypesRoundTripThroughProfilesAndContexts(t *testing.T) {
	context := scoutListContext(t)
	profileJSON, err := json.Marshal(context.Profile().Profile())
	require.NoError(t, err)
	contextJSON, err := json.Marshal(context.Context())
	require.NoError(t, err)
	assert.True(t, loadSchema(t, ProfileSchema()).accepts(decodeLoose(t, profileJSON)))
	assert.True(t, loadSchema(t, DocumentContextSchema()).accepts(decodeLoose(t, contextJSON)))

	profile, err := LoadProfile(profileJSON)
	require.NoError(t, err)
	document, err := profile.LoadContext(contextJSON)
	require.NoError(t, err)
	ctx, ok := profile.Type("Context")
	require.True(t, ok)
	assert.Equal(t, ListType(NamedType("Target")), ctx.Fields["visible"].Type.Function.Returns[0])
	assert.Equal(t, "optional(list(optional(Target)))", document.Context().Fields["Context"]["uncertain"].Type.String())
	*ctx.Fields["visible"].Type.Function.Returns[0].List = NamedType(TypeString)
	*document.Context().Fields["Context"]["groups"].Type.List = NamedType(TypeBoolean)
	profileCopy, err := json.Marshal(profile.Profile())
	require.NoError(t, err)
	assert.JSONEq(t, string(profileJSON), string(profileCopy), "copied profile element types are isolated")
	assert.Equal(t, context.Context(), document.Context(), "copied document element types are isolated")
}

func TestInvalidListDeclarationsReportTheirPath(t *testing.T) {
	cases := []struct {
		name     string
		declared string
		path     string
		reason   string
	}{
		{"undeclared", `{"list":{"list":"Missing"}}`, "$.globals.value.type.list.list", "dangling type reference"},
		{"array", `{"list":["string"]}`, "$.globals.value.type.list", "must be a type name"},
		{"null", `{"list":null}`, "$.globals.value.type.list", "must be a type name"},
		{"mixed", `{"list":"string","optional":"string"}`, "$.globals.value.type", "must have exactly one"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadProfile([]byte(`{"schema_version":1,"globals":{"value":{"type":` + tc.declared + `}}}`))
			var validation *ValidationError
			require.ErrorAs(t, err, &validation)
			assert.Equal(t, tc.path, validation.Path)
			assert.Contains(t, validation.Reason, tc.reason)
		})
	}

	profile := scoutListContext(t).Profile()
	_, err := profile.LoadContext([]byte(`{"schema_version":1,"fields":{"Context":{"bad":{"type":{"list":"Missing"}}}}}`))
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	assert.Equal(t, "$.fields.Context.bad.type.list", validation.Path)
	assert.Contains(t, validation.Reason, "dangling type reference")

	deep := NamedType(TypeString)
	for range MaxNestingDepth {
		deep = ListType(deep)
	}
	declared := scoutListProfile()
	declared.Globals = map[string]Global{"value": {Type: deep}}
	_, err = ValidateProfile(declared)
	require.ErrorAs(t, err, &validation)
	assert.Equal(t, "$.globals.value.type"+strings.Repeat(".list", MaxNestingDepth), validation.Path)
	assert.Contains(t, validation.Reason, "type nesting exceeds")

	serialized := `{"schema_version":1,"globals":{"value":{"type":` +
		strings.Repeat(`{"list":`, MaxNestingDepth) + `"string"` +
		strings.Repeat("}", MaxNestingDepth) + `}}}`
	_, err = LoadProfile([]byte(serialized))
	require.ErrorAs(t, err, &validation)
	assert.Equal(t, "$.globals.value.type"+strings.Repeat(".list", MaxNestingDepth-3), validation.Path)
	assert.Contains(t, validation.Reason, "nesting exceeds")
}

func TestDeclaredListsKeepElementTypesWithoutInferringBounds(t *testing.T) {
	view, _ := analyzeSource(t, scoutListContext(t), scoutHook(`
local visible = ctx.visible()
if #visible == 0 then return {} end
local nearest = visible[1]
local indexed = visible[index]
local named = nearest["ref"]
local distance = ctx.distance(indexed.ref)
local label = nearest.label
local range = ctx.ranges[index]
local nested = ctx.groups[index][1]
local uncertain = ctx.uncertain[1]
local length = #ctx.uncertain
local ordinary = { ref = "ordinary" }
local table_value = ordinary["ref"]
local empty_item = ({})[1]
local unresolved = visible[empty_item]
local fractional = visible[0.5]
local untyped = visible["key"]
local ambiguous = visible
if index == 0 then ambiguous = ctx.ranges end
local ambiguous_item = ambiguous[1]
ctx.consume(visible)
return visible
`))
	for expression, expected := range map[string]string{
		"#visible":             "integer",
		"visible[1]":           "optional(Target)",
		"visible[index]":       "optional(Target)",
		`nearest["ref"]`:       "string",
		"indexed.ref":          "string",
		"nearest.label":        "string",
		"ctx.ranges[index]":    "optional(integer)",
		"ctx.groups[index]":    "optional(list(Target))",
		"ctx.groups[index][1]": "optional(Target)",
		"ctx.uncertain[1]":     "optional(Target)",
		"#ctx.uncertain":       "unknown",
		`ordinary["ref"]`:      "string",
		"({})[1]":              "unknown",
		"visible[empty_item]":  "unknown",
		"visible[0.5]":         "unknown",
		`visible["key"]`:       "unknown",
		"ambiguous[1]":         "unknown",
	} {
		assert.Equal(t, expected, valueText(view, expressionAt(t, view, expression)), expression)
	}
	assert.Empty(t, view.Diagnostics())
	call := expressionAt(t, view, "ctx.consume(visible)")
	expectation, ok := view.Expected(call.ChildWithRole(RoleArguments).ChildWithRole(RoleArgument))
	require.True(t, ok)
	assert.Equal(t, ListType(NamedType("Target")), expectation.Type)
}

func TestEditorQueriesRetainHostRecordMembersAfterListIndexing(t *testing.T) {
	context := scoutListContext(t)
	for _, body := range []string{
		"local visible = ctx.visible()\nreturn visible[1].▮",
		"local nearest = ctx.visible()[index]\nreturn nearest.▮",
	} {
		items := completeAt(t, context, scoutHook(body), CompletionOptions{DocumentationFormat: MarkupMarkdown})
		ref := completionItem(t, items, "ref")
		assert.Equal(t, "Target.ref: string", ref.Detail)
		assert.Equal(t, &MarkupContent{Kind: MarkupMarkdown, Value: "The target's reference."}, ref.Documentation)
		assert.Contains(t, completionLabels(items), "label")
	}

	hover := hoverAt(t, context, scoutHook("local nearest = ctx.visible()[index]\nctx.distance(nearest.re▮f)\nreturn {}"), HoverOptions{})
	require.NotNil(t, hover)
	assert.Equal(t, "Target.ref: string\n\nThe target's reference.", hover.Contents.Value)

	hover = hoverAt(t, context, scoutHook("local nea▮rest = ctx.visible()[1]\nreturn {}"), HoverOptions{})
	require.NotNil(t, hover)
	assert.Equal(t, "local nearest: optional(Target)", hover.Contents.Value)

	view, _ := analyzeSource(t, context, scoutHook(`local visible = ctx.visible()
local nearest = visible[1]
ctx.distance(nearest.reff)
ctx.consume(ctx.ranges)
ctx.consume(function() end)
ctx.consume({})
return visible`))
	assert.Equal(t, []string{
		`unknown-member 4:21-4:25 {"name":"reff","receiver":"Target","suggestion":"ref"}`,
		`argument-type 5:12-5:22 {"expected":"list(Target)","actual":"list(integer)","argument":0,"parameter":"targets","callee":"Context.consume"}`,
		`argument-type 6:12-6:26 {"expected":"list(Target)","actual":"function","argument":0,"parameter":"targets","callee":"Context.consume"}`,
	}, renderDiagnostics(view.Diagnostics()))
}
