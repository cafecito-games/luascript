package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func functionContext(t *testing.T) *ValidatedContext {
	t.Helper()
	profile, err := LoadProfile(readFile(t, "examples", "function-profile.json"))
	require.NoError(t, err)
	context, err := profile.LoadContext(readFile(t, "examples", "function-context.json"))
	require.NoError(t, err)
	return context
}

func TestFunctionEntryProfile(t *testing.T) {
	profile := functionContext(t).Profile()
	encoded, err := json.Marshal(profile.Profile())
	require.NoError(t, err)
	checker := loadSchema(t, ProfileSchema())
	require.NoError(t, checker.check(checker.root, decodeLoose(t, encoded)))
	reloaded, err := LoadProfile(encoded)
	require.NoError(t, err)
	assert.Equal(t, profile.Profile(), reloaded.Profile())
	assert.Empty(t, profile.EntryNames())
	chunk, ok := profile.Chunk()
	require.True(t, ok)
	chunk.Entry.Params[0].Name = "modified"
	assert.Equal(t, "ctx", profile.Profile().Chunk.Entry.Params[0].Name)

	for _, tc := range []struct {
		chunk string
		path  string
	}{
		{`{"returns":"function"}`, "$.chunk.entry"},
		{`{"returns":"function","entries":{},"entry":{}}`, "$.chunk.entries"},
		{`{"returns":"module","entry":{}}`, "$.chunk.entry"},
		{`{"returns":"function","entry":{"when":{}}}`, "$.chunk.entry.when"},
		{`{"returns":"function","entry":{"required":false}}`, "$.chunk.entry.required"},
		{`{"returns":"function","entry":{"params":[{"name":"arg"}]}}`, "$.chunk.entry.params[0].type"},
		{`{"returns":"function","entry":{"returns":"string"}}`, "$.chunk.entry.returns"},
		{`{"returns":"function","entry":{"forbid_effects":[""]}}`, "$.chunk.entry.forbid_effects[0]"},
	} {
		data := []byte(`{"schema_version":1,"chunk":` + tc.chunk + "}")
		_, err := LoadProfile(data)
		requireValidationError(t, err, "profile", tc.path, "")
		assert.False(t, checker.accepts(decodeLoose(t, data)), tc.chunk)
	}
	for _, tc := range []struct {
		chunk Chunk
		path  string
	}{
		{Chunk{Returns: ChunkReturnsFunction}, "$.chunk.entry"},
		{Chunk{Returns: ChunkReturnsFunction, Entries: map[string]Entry{}, Entry: &Entry{}}, "$.chunk.entries"},
		{Chunk{Returns: ChunkReturnsModule, Entry: &Entry{}}, "$.chunk.entry"},
		{Chunk{Returns: ChunkReturnsFunction, Entry: &Entry{Required: true}}, "$.chunk.entry.required"},
		{Chunk{Returns: ChunkReturnsFunction, Entry: &Entry{When: When{}}}, "$.chunk.entry.when"},
		{Chunk{Returns: ChunkReturnsFunction, Entry: &Entry{Returns: []Type{NamedType("Missing")}}}, "$.chunk.entry.returns[0]"},
	} {
		declared := DefaultProfile()
		declared.Chunk = &tc.chunk
		_, err := ValidateProfile(declared)
		requireValidationError(t, err, "profile", tc.path, "")
	}
}

func TestFunctionEntryBindsByPosition(t *testing.T) {
	context := functionContext(t)
	named := string(readFile(t, "examples", "function.lua"))
	anonymous := strings.Replace(strings.TrimSuffix(named, "return act\n"), "local function act", "return function", 1)
	for _, source := range []string{named, anonymous} {
		assert.Empty(t, diagnose(t, context, source))
		view, _ := analyzeSource(t, context, source)
		assert.Empty(t, view.Module().Entries)
		assert.Empty(t, view.MissingEntries())
		entries := view.Entries()
		require.Len(t, entries, 1)
		require.Equal(t, EntryBound, entries[0].Status)
		assert.Equal(t, []string{"return"}, entries[0].Function.Entries())
		entries[0].Entry.Params[0].Name = "mutated"
		assert.Equal(t, "ctx", view.Entries()[0].Entry.Params[0].Name)
		expectation, ok := view.Expected(expressionAt(t, view, `"success"`))
		require.True(t, ok)
		assert.Equal(t, NamedType("string"), expectation.Type)
		list := completeAt(t, context, strings.Replace(source, "threshold", "▮", 1), CompletionOptions{})
		assert.Equal(t, []string{"threshold"}, completionLabels(list))
		hover := hoverAt(t, context, strings.Replace(source, "threshold", "th▮reshold", 1), HoverOptions{})
		require.NotNil(t, hover)
		assert.Equal(t, "Args.threshold: integer", hover.Contents.Value)
		typos := strings.NewReplacer("tick", "tik", "threshold", "threshol").Replace(source)
		diagnostics := diagnose(t, context, typos)
		require.Len(t, diagnostics, 2)
		for index, expected := range []string{"tick", "threshold"} {
			d := diagnostics[index]
			assert.Equal(t, CodeUnknownMember, d.Code)
			assert.Equal(t, []string{"tik", "threshol"}[index], underlined(t, typos, d))
			assert.Equal(t, expected, d.Data.(UnknownMemberData).Suggestion)
		}
	}
	hover := hoverAt(t, context, strings.Replace(named, "return act", "return a▮ct", 1), HoverOptions{})
	require.NotNil(t, hover)
	assert.Contains(t, hover.Contents.Value, "act(world, params)")
	assert.Contains(t, hover.Contents.Value, "entry return(ctx: Context, args: Args) -> (string)")
}

func TestFunctionEntryRequiresAnUnambiguousTarget(t *testing.T) {
	context := functionContext(t)
	const helpers = "local function a(x) return false end\nlocal function b(y) return true end\n"
	for _, suffix := range []string{
		"", "return", "return a(", "return a.", "return (a", "return a +",
		"if ... then return a end return b", "if ... then return a end return",
		"if ... then return a end return ...", "return ... and a or b",
	} {
		view, _ := analyzeSource(t, context, helpers+suffix)
		assert.Empty(t, view.Entries(), suffix)
		for _, diagnostic := range diagnose(t, context, helpers+suffix) {
			assert.NotEqual(t, CodeReturnType, diagnostic.Code, suffix)
		}
	}
	view, _ := analyzeSource(t, context, helpers+"if ... then return a end return a")
	require.Len(t, view.Entries(), 1)
	assert.Equal(t, "a", view.Entries()[0].Function.Name())
	for _, source := range []string{"return function(w, p) return p.▮", "return function(w, p) return p.th▮"} {
		assert.Equal(t, []string{"threshold"}, completionLabels(completeAt(t, context, source, CompletionOptions{})))
	}
	view, _ = analyzeSource(t, context, `return function(w, p) return "su`)
	require.Len(t, view.Entries(), 1)
}

func TestFunctionEntryDiagnostics(t *testing.T) {
	context := functionContext(t)
	for _, source := range []string{
		`return function() return "ok" end`,
		`local function act(w) return tostring(w.tick) end return act`,
		"return ...", "return tostring",
	} {
		assert.Empty(t, diagnose(t, context, source), source)
	}
	for _, tc := range []struct {
		source string
		code   DiagnosticCode
		span   string
	}{
		{"return false", CodeChunkShape, "false"},
		{"return {}", CodeChunkShape, "{}"},
		{"return math", CodeChunkShape, "math"},
		{"return", CodeChunkShape, "return"},
		{"local function helper() end", CodeChunkShape, ""},
		{"return function() return false end", CodeReturnType, "false"},
		{"local function act() end return act", CodeReturnType, "end"},
	} {
		diagnostics := diagnose(t, context, tc.source)
		require.Len(t, diagnostics, 1, tc.source)
		assert.Equal(t, tc.code, diagnostics[0].Code)
		assert.Equal(t, tc.span, underlined(t, tc.source, diagnostics[0]))
	}
	declared := context.Profile().Profile()
	declared.Chunk.Entry.ForbidEffects = []string{"write"}
	declared.Globals = map[string]Global{"write": {Type: FunctionType(Signature{}), Effects: []string{"write"}}}
	profile, err := ValidateProfile(declared)
	require.NoError(t, err)
	context, err = profile.ValidateContext(context.Context())
	require.NoError(t, err)
	assert.Empty(t, diagnose(t, context, "return write"))
	for _, source := range []string{
		`local function helper() write() end
return function() helper() return "ok" end`,
		`local helpers = {save = function() write() end}
local function act() helpers.save() return "ok" end
return act`,
	} {
		diagnostics := diagnose(t, context, source)
		require.Len(t, diagnostics, 1)
		assert.Equal(t, CodeForbiddenEffect, diagnostics[0].Code)
		assert.Equal(t, "write", underlined(t, source, diagnostics[0]))
		assert.Len(t, diagnostics[0].Related, 2)
	}
}
