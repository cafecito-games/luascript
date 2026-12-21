package analysis

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func keyedProfile() Profile {
	key := Parameter{Name: "name", Type: KeyType("private")}
	value := ValueOfType("name")
	set := Signature{Params: []Parameter{key, {Name: "value", Type: value}}}
	get := Signature{Params: []Parameter{key}, Returns: []Type{OptionalType(value)}}
	shared := Parameter{Name: "id", Type: KeyType("shared")}
	return Profile{
		SchemaVersion: 1,
		KeySets: map[string]KeySet{
			"private": {Fallback: KeyFallbackClosed},
			"shared":  {Fallback: KeyFallbackDynamic},
		},
		Globals: map[string]Global{
			"ctx":   {Type: NamedType("Context")},
			"input": {Type: NamedType(TypeString)},
			"fetch": {Type: FunctionType(Signature{Params: []Parameter{shared}, Returns: []Type{ValueOfType("id")}})},
			"store": {Type: FunctionType(Signature{Params: []Parameter{shared, {Name: "data", Type: ValueOfType("id")}}})},
			"emit": {Type: FunctionType(Signature{Params: []Parameter{
				{Name: "event", Type: NamedType(TypeString)}, {Name: "payload", Type: OptionalType(DynamicType())},
			}})},
		},
		Types: map[string]TypeDefinition{
			"Context": {Fields: map[string]Field{"state": {Type: NamedType("State")}}},
			"State": {
				Fields: map[string]Field{
					"get": {Type: FunctionType(get)},
					"set": {Type: FunctionType(set), Effects: []string{"write"}},
					"replace": {Type: FunctionType(Signature{
						Params:  []Parameter{{Name: "self", Type: NamedType("State")}, key, {Name: "next", Type: value}},
						Returns: []Type{value},
					})},
				},
				Methods: map[string]Method{
					"update": {
						Params:  []Parameter{key, {Name: "next", Type: OptionalType(value)}, {Name: "force", Type: NamedType(TypeBoolean)}},
						Returns: []Type{NamedType(TypeBoolean), value},
					},
				},
			},
		},
	}
}

func keyedDocument() DocumentContext {
	return DocumentContext{SchemaVersion: 1, Keys: map[string]map[string]Type{
		"private": {"steps": NamedType(TypeInteger), "don't": UnionType(LiteralType("go"), LiteralType("stop"))},
		"shared":  {"alert_level": NamedType(TypeInteger), "steps": NamedType(TypeBoolean)},
	}}
}

func keyedContext(t *testing.T) *ValidatedContext {
	t.Helper()
	profile, err := ValidateProfile(keyedProfile())
	require.NoError(t, err)
	context, err := profile.ValidateContext(keyedDocument())
	require.NoError(t, err)
	return context
}

func TestKeyedContractsRoundTripAndKeepTheirOwnDeclarations(t *testing.T) {
	input, document := keyedProfile(), keyedDocument()
	profile, err := ValidateProfile(input)
	require.NoError(t, err)
	context, err := profile.ValidateContext(document)
	require.NoError(t, err)

	delete(input.KeySets, "private")
	delete(profile.Profile().KeySets, "shared")
	*document.Keys["private"]["don't"].Union[0].Literal = "wrong"
	keys, ok := context.Keys("private")
	require.True(t, ok)
	*keys["don't"].Union[0].Literal = "changed"
	delete(context.Context().Keys["private"], "steps")

	assert.Equal(t, []string{"private", "shared"}, profile.KeySetNames())
	set, ok := profile.KeySet("private")
	require.True(t, ok)
	assert.Equal(t, KeyFallbackClosed, set.Fallback)
	_, ok = context.Keys("missing")
	assert.False(t, ok)
	assert.Equal(t, keyedDocument(), context.Context())

	wire, err := json.Marshal(profile.Profile())
	require.NoError(t, err)
	assert.True(t, loadSchema(t, ProfileSchema()).accepts(decodeLoose(t, wire)))
	reloaded, err := LoadProfile(wire)
	require.NoError(t, err)
	again, err := json.Marshal(reloaded.Profile())
	require.NoError(t, err)
	assert.Equal(t, wire, again)
	data, err := json.Marshal(context.Context())
	require.NoError(t, err)
	assert.True(t, loadSchema(t, DocumentContextSchema()).accepts(decodeLoose(t, data)))
	reparsed, err := reloaded.LoadContext(data)
	require.NoError(t, err)
	assert.Equal(t, context.Context(), reparsed.Context())
	assert.NotEqual(t, NamedType("dynamic").String(), DynamicType().String())
}

func TestKeyedCallsUseTheExactStringAndPreserveArgumentPositions(t *testing.T) {
	context := keyedContext(t)
	const source = `
local s = ctx.state
local get, set, update = s.get, s.set, s.update
local key = "st\x65ps"
set(key, 2)
local result = get(key)
local other = fetch([[steps]])
local flag, n = update(s, key, nil, false)
local next = s:replace('steps', 3)
local function read(k) return get(k) end
local total = read("steps")
return result, other, flag, n, next, total`
	assert.Empty(t, diagnose(t, context, source))
	view, _ := analyzeSource(t, context, source)
	for call, want := range map[string]string{
		"get(key)": "optional(integer)", "fetch([[steps]])": "boolean",
		"update(s, key, nil, false)": "boolean", "s:replace('steps', 3)": "integer",
		`read("steps")`: "optional(integer)",
	} {
		assert.Equal(t, want, valueText(view, expressionAt(t, view, call)), call)
	}
	results, open := view.ResultsOf(expressionAt(t, view, "update(s, key, nil, false)"))
	require.False(t, open)
	require.Len(t, results, 2)
	assert.Equal(t, TypeInteger, results[1].String())
	expected, ok := view.Expected(expressionAt(t, view, "nil"))
	require.True(t, ok)
	assert.Equal(t, "optional(integer)", expected.Type.String())
	assert.Equal(t, "next", expected.Parameter)
}

func TestKeyedDiagnosticsAndNilPolicies(t *testing.T) {
	context := keyedContext(t)
	for _, test := range []struct{ source, underlined, expected string }{
		{`ctx.state.set("steps", "two")`, `"two"`, "integer"},
		{`ctx.state.set("steps", nil)`, "nil", "integer"},
		{`ctx.state.set("bad", nil)`, `"bad"`, `key("private")`},
		{`ctx.state.get("alert_level")`, `"alert_level"`, `key("private")`},
		{`store("steps", 1)`, "1", "boolean"},
		{`store("extra", nil)`, "nil", "dynamic()"},
		{`store(false, nil)`, "false", `key("shared")`},
		{`local key = ...; ctx.state.set(key, nil)`, "nil", "dynamic()"},
		{`ctx.state:update("steps", 2, 1)`, "1", "boolean"},
		{`ctx.state:replace("steps", false)`, "false", "integer"},
		{`local update = ctx.state.update; update(ctx.state, "steps", false, true)`, "false", "optional(integer)"},
		{`local function pair() return "steps", false end; ctx.state.set(pair())`, "pair()", "integer"},
		{`emit(false, { data = 1 })`, "false", "string"},
	} {
		diagnostics := diagnose(t, context, test.source)
		require.Len(t, diagnostics, 1, test.source)
		require.Equal(t, CodeArgumentType, diagnostics[0].Code, test.source)
		assert.Equal(t, test.underlined, underlined(t, test.source, diagnostics[0]))
		assert.Equal(t, test.expected, diagnostics[0].Data.(ArgumentTypeData).Expected)
	}
	for _, source := range []string{`ctx.state.set("steps")`, `ctx.state.get("steps", nil)`} {
		diagnostics := diagnose(t, context, source)
		require.Len(t, diagnostics, 1)
		assert.Equal(t, CodeArgumentCount, diagnostics[0].Code)
	}
}

func TestDynamicValuesAndComputedKeysStayConservative(t *testing.T) {
	context := keyedContext(t)
	source := `
emit("name", 1)
emit("table", {x = false})
emit("callback", function() end)
emit("nil", nil)
store("extra", {x = true})
ctx.state.set(input, false)
ctx.state.set("steps", fetch("extra"))
local a = ctx.state.get(input)
local b = fetch("st" .. "eps")
local c = fetch("extra")
return c.unknown, a, b`
	assert.Empty(t, diagnose(t, context, source))
	view, _ := analyzeSource(t, context, source)
	for _, call := range []string{"ctx.state.get(input)", `fetch("st" .. "eps")`} {
		assert.False(t, view.ValueOf(expressionAt(t, view, call)).Known())
	}
	assert.Equal(t, "dynamic()", valueText(view, expressionAt(t, view, `fetch("extra")`)))

	profile := keyedProfile()
	profile.Chunk = &Chunk{Returns: ChunkReturnsModule, Entries: map[string]Entry{"run": {Required: true}}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	doc, err := validated.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	for _, source := range []string{`return fetch("x")`, `return {run = fetch("x")}`} {
		assert.Empty(t, diagnose(t, doc, source))
	}
}

func TestKeyAndValueQueriesShareTheCallBinding(t *testing.T) {
	context := keyedContext(t)
	assert.Equal(t, []string{`"don't"`, `"steps"`}, completionLabels(completeAt(t, context, `ctx.state.get("▮`, CompletionOptions{})))
	assert.Equal(t, []string{`'alert_level'`, `'steps'`}, completionLabels(completeAt(t, context, `fetch('▮')`, CompletionOptions{})))
	assert.Equal(t, []string{`"go"`, `"stop"`}, completionLabels(completeAt(t, context, `ctx.state.set("don't", "▮")`, CompletionOptions{})))
	view, cursor := analyzeSource(t, context, `ctx.state.get("st▮eps")`)
	hover, err := view.Hover(cursor, HoverOptions{})
	require.NoError(t, err)
	require.NotNil(t, hover)
	assert.Contains(t, hover.Contents.Value, `"steps": integer`)
	help, err := view.SignatureHelp(cursor, SignatureHelpOptions{})
	require.NoError(t, err)
	require.NotNil(t, help)
	assert.Equal(t, `State.get(name: key("private")) -> (optional(integer))`, help.Signatures[0].Label)

	for _, test := range []struct{ source, fixed string }{
		{`ctx.state.get("sptes")`, `ctx.state.get("steps")`},
		{`ctx.state.set('dont', "go")`, `ctx.state.set('don\'t', "go")`},
	} {
		actions, diagnostics := actionsFor(t, context, test.source)
		require.Len(t, diagnostics, 1)
		require.Len(t, actions, 1)
		assert.Equal(t, test.fixed, requireFixed(t, context, test.source, actions[0]))
	}
	actions, diagnostics := actionsFor(t, context, `local k = "sptes"; ctx.state.get(k)`)
	require.Len(t, diagnostics, 1)
	assert.Empty(t, actions)
}

func TestKeyedCallsKeepForbiddenEffects(t *testing.T) {
	profile := keyedProfile()
	profile.Chunk = &Chunk{Returns: ChunkReturnsFunction, Entry: &Entry{ForbidEffects: []string{"write"}}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	doc, err := validated.ValidateContext(keyedDocument())
	require.NoError(t, err)
	diagnostics := diagnose(t, doc, `local set = ctx.state.set; return function() set("steps", 1) end`)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeForbiddenEffect, diagnostics[0].Code)
}

func TestInvalidKeyDeclarationsReportTheirLocation(t *testing.T) {
	for _, test := range []struct{ body, path, reason string }{
		{`"key_sets":{"state":{}}`, ".key_sets.state.fallback", "required"},
		{`"key_sets":{"state":{"fallback":"guess"}}`, ".key_sets.state.fallback", "closed"},
		{`"globals":{"x":{"type":{"dynamic":false}}}`, ".globals.x.type.dynamic", "true"},
		{`"globals":{"x":{"type":{"dynamic":true,"key":"state"}}}`, ".globals.x.type", "exactly one"},
		{`"globals":{"x":{"type":{"key":"state"}}}`, ".globals.x.type.key", "parameter"},
		{`"globals":{"x":{"type":{"value_of":"missing"}}}`, ".globals.x.type.value_of", "parameter"},
		{`"globals":{"x":{"type":"dynamic"}}`, ".globals.x.type", "dangling type"},
		{`"chunk":{"returns":"function","entry":{"params":[{"name":"k","type":{"key":"state"}}]}}`, ".chunk.entry.params[0].type", "key parameter"},
	} {
		_, err := LoadProfile([]byte(`{"schema_version":1,` + test.body + `}`))
		requireValidationError(t, err, "profile", "$"+test.path, test.reason)
	}
	key := Parameter{Name: "k", Type: KeyType("private")}
	value := Parameter{Name: "v", Type: ValueOfType("k")}
	for _, test := range []struct {
		params       []Parameter
		returns      []Type
		path, reason string
	}{
		{[]Parameter{{Name: "k", Type: KeyType("missing")}}, nil, ".params[0].type.key", "dangling"},
		{[]Parameter{{Name: "k", Type: KeyType("private"), Optional: true}}, nil, ".params[0].type", "required"},
		{[]Parameter{{Name: "k", Type: KeyType("private"), Variadic: true}}, nil, ".params[0].type", "non-variadic"},
		{[]Parameter{key, {Name: "other", Type: KeyType("shared")}}, nil, ".params[1].type", "one required"},
		{[]Parameter{value, key}, nil, ".params[0].type.value_of", "earlier key"},
		{[]Parameter{key, value, {Name: "other", Type: value.Type}}, nil, ".params[2].type", "only one"},
		{[]Parameter{key}, []Type{OptionalType(ValueOfType("other"))}, ".returns[0].optional.value_of", "earlier key"},
		{[]Parameter{key}, []Type{ListType(value.Type)}, ".returns[0].list.value_of", "only a parameter"},
		{[]Parameter{key}, []Type{value.Type, value.Type}, ".returns[1]", "only one"},
	} {
		profile := keyedProfile()
		profile.Globals["bad"] = Global{Type: FunctionType(Signature{Params: test.params, Returns: test.returns})}
		_, err := ValidateProfile(profile)
		requireValidationError(t, err, "profile", "$.globals.bad.type.function"+test.path, test.reason)
	}

	profile, err := ValidateProfile(keyedProfile())
	require.NoError(t, err)
	for _, test := range []struct{ keys, path, reason string }{
		{`{"missing":{}}`, ".missing", "undeclared"},
		{`{"private":{"x":"integer","\u0078":"boolean"}}`, ".private.x", "duplicate"},
		{`{"private":{"x":"Missing"}}`, ".private.x", "dangling"},
		{`{"private":{"x":{"optional":"integer"}}}`, ".private.x", "exclude nil"},
		{`{"private":{"x":{"union":["integer","nil"]}}}`, ".private.x", "exclude nil"},
		{`{"private":{"x":{"dynamic":null}}}`, ".private.x.dynamic", "boolean"},
	} {
		_, err := profile.LoadContext([]byte(`{"schema_version":1,"keys":` + test.keys + `}`))
		requireValidationError(t, err, "context", "$.keys"+test.path, test.reason)
	}
}

func TestDocumentKeyLimitsAndEmptyCollections(t *testing.T) {
	profile, err := ValidateProfile(keyedProfile())
	require.NoError(t, err)
	empty, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	assert.Empty(t, completeAt(t, empty, `ctx.state.get("▮`, CompletionOptions{}).Items)
	diagnostics := diagnose(t, empty, `ctx.state.get("steps"); fetch("steps")`)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, `"steps"`, diagnostics[0].Data.(ArgumentTypeData).Actual)

	keys := make(map[string]Type)
	for i := range MaxDocumentKeys {
		keys[strconv.Itoa(i)] = NamedType(TypeInteger)
	}
	document := DocumentContext{SchemaVersion: 1, Keys: map[string]map[string]Type{"private": keys}}
	_, err = profile.ValidateContext(document)
	require.NoError(t, err)
	document.Keys["shared"] = map[string]Type{"x": DynamicType()}
	_, err = profile.ValidateContext(document)
	requireValidationError(t, err, "context", "$.keys.shared", "more than")
	for _, name := range []string{"\xff", strings.Repeat("x", MaxKeyBytes+1)} {
		document.Keys["private"] = map[string]Type{name: DynamicType()}
		_, err = profile.ValidateContext(document)
		requireValidationError(t, err, "context", memberPath("$.keys.private", name), "valid UTF-8")
	}
	declarations := keyedProfile()
	for i := range MaxKeySets {
		declarations.KeySets["set"+strconv.Itoa(i)] = KeySet{Fallback: KeyFallbackClosed}
	}
	_, err = ValidateProfile(declarations)
	requireValidationError(t, err, "profile", "$.key_sets", "more than")
}
