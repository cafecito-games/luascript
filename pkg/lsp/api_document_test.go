package lsp_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const contentMethod = "workspace/textDocumentContent"

func apiClient() map[string]any {
	return map[string]any{"capabilities": map[string]any{"workspace": map[string]any{
		"textDocumentContent": map[string]any{},
	}}}
}

func apiProfile(t testing.TB, documentation string) *analysis.ValidatedProfile {
	t.Helper()
	profile := analysis.DefaultProfile()
	profile.Sandbox.Exclude = []string{"math.random", "coroutine"}
	profile.Globals = map[string]analysis.Global{
		"inventory": {Type: analysis.NamedType("Inventory")},
		"items":     {Type: analysis.SetType("items")},
	}
	profile.SymbolSets = map[string]analysis.SymbolSet{"items": {}}
	profile.Types = map[string]analysis.TypeDefinition{
		"Inventory": {
			Fields: map[string]analysis.Field{"capacity": {Type: analysis.NamedType("integer")}},
			Methods: map[string]analysis.Method{
				"take": {
					Params:        []analysis.Parameter{{Name: "count", Type: analysis.NamedType("integer")}},
					Returns:       []analysis.Type{analysis.NamedType("boolean")},
					Documentation: documentation,
				},
			},
		},
	}
	validated, err := analysis.ValidateProfile(profile)
	require.NoError(t, err)
	return validated
}

func TestVirtualAPIDefinitionsOpenGeneratedContent(t *testing.T) {
	server := newServer(t, lsp.Options{Profile: apiProfile(t, "Take 𝄞 from the inventory.\r\nReturns true on success.")})
	session := start(t, server)
	initialized, err := session.Initialize(apiClient())
	require.NoError(t, err)
	var capabilities struct {
		Capabilities struct {
			Workspace struct {
				Content struct {
					Schemes []string `json:"schemes"`
				} `json:"textDocumentContent"`
			} `json:"workspace"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(initialized, &capabilities))
	require.Equal(t, []string{"luascript-api"}, capabilities.Capabilities.Workspace.Content.Schemes)

	var generatedURI string
	for i, tc := range []struct {
		source string
		name   string
		line   string
	}{
		{"return _G.math.fl▮oor(1)", "floor", "function math.floor(x) end"},
		{"return inventory:ta▮ke(1)", "take", "function Inventory:take(count) end"},
		{"return inventory['capa▮city']", "capacity", "---@field capacity integer"},
		{"return inve▮ntory", "inventory", "inventory = nil"},
	} {
		source, pos := cursor(t, wolfURI, tc.source)
		if i == 0 {
			require.NoError(t, session.Open(wolfURI, 1, source))
		} else {
			require.NoError(t, session.Change(wolfURI, i+1, source))
		}
		result, err := session.Call("textDocument/definition", pos)
		require.NoError(t, err)
		var target analysis.Location
		require.NoError(t, json.Unmarshal(result, &target))
		require.True(t, strings.HasPrefix(target.URI, "luascript-api:/"), "%s", result)
		if i == 0 {
			generatedURI = target.URI
		}
		assert.Equal(t, generatedURI, target.URI)
		params := map[string]string{"uri": target.URI}
		content, err := session.Call(contentMethod, params)
		require.NoError(t, err)
		var document struct {
			Text string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(content, &document))
		assert.Contains(t, document.Text, "-- Take 𝄞 from the inventory.\n-- Returns true on success.")
		assert.NotContains(t, document.Text, "function math.random(")
		assert.NotContains(t, document.Text, "coroutine")
		mapping, err := analysis.NewSourceMap([]byte(document.Text))
		require.NoError(t, err)
		span, err := mapping.RangeToSpan(target.Range)
		require.NoError(t, err)
		assert.Equal(t, tc.name, document.Text[span.Start:span.End])
		assert.Equal(t, tc.line, strings.Split(document.Text, "\n")[target.Range.Start.Line])
		again, err := session.Call(contentMethod, params)
		require.NoError(t, err)
		assert.Equal(t, content, again)
	}
}

func expectAPILocation(t testing.TB, session *lsptest.Session) analysis.Location {
	t.Helper()
	source, pos := cursor(t, wolfURI, "return inventory:ta▮ke(1)")
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/definition", pos)
	require.NoError(t, err)
	var location analysis.Location
	require.NoError(t, json.Unmarshal(result, &location))
	require.NotEmpty(t, location.URI)
	return location
}

func callAPIContent(t testing.TB, session *lsptest.Session, uri string) json.RawMessage {
	t.Helper()
	result, err := session.Call(contentMethod, map[string]string{"uri": uri})
	require.NoError(t, err)
	return result
}

func TestVirtualAPIDefinitionPreservesLocalAndLegacyAnswers(t *testing.T) {
	server := newServer(t, lsp.Options{Profile: apiProfile(t, "Host docs."), Limits: immediate()})
	modern := start(t, server)
	_, err := modern.Initialize(apiClient())
	require.NoError(t, err)
	legacy := start(t, server)
	initialized, err := legacy.Initialize(map[string]any{})
	require.NoError(t, err)
	assert.NotContains(t, string(initialized), "textDocumentContent")
	uri := expectAPILocation(t, modern).URI
	_, err = legacy.Call(contentMethod, map[string]string{"uri": uri})
	assert.Equal(t, int(lsp.CodeMethodNotFound), responseError(t, err).Code)

	draft := analysis.EmptyDocumentContext()
	draft.Symbols = map[string][]analysis.Symbol{
		"items": {{Name: "draftLabel", Documentation: "Only this draft uses the label."}},
	}
	draft.Fields = map[string]map[string]analysis.ContextField{
		"Inventory": {"draftField": {Type: analysis.NamedType("integer"), Detail: "Only this draft uses the field."}},
	}
	draft.Conditions = map[string]analysis.Scalar{"feature": analysis.StringScalar("draftOnlyCondition")}
	require.NoError(t, modern.SetContext(wolfURI, draft))
	content := callAPIContent(t, modern, uri)
	assert.NotContains(t, string(content), "Only this draft")
	assert.NotContains(t, string(content), "draftOnlyCondition")
	assert.NotContains(t, string(content), "draftField")
	assert.NotContains(t, string(content), "draftLabel")

	for i, tc := range []struct {
		name   string
		marked string
		local  bool
	}{
		{"host method on legacy client", "return inventory:ta▮ke(1)", false},
		{"excluded builtin", "return _G.math.ra▮ndom()", false},
		{"excluded library", "return corou▮tine.wrap", false},
		{"unknown member", "return inventory.mi▮ssing", false},
		{"dynamic key", "local key = 'take'\nreturn inventory[k▮ey]", true},
		{"unknown receiver", "local inv\nreturn inv:ta▮ke(1)", false},
		{"context member", "return inventory.draftF▮ield", false},
		{"context label", "return items['draftL▮abel']", false},
		{"shadowed global", "local inventory = {}\nreturn invent▮ory", true},
		{"shadowed library", "local math = {}\nreturn math.fl▮oor(1)", false},
		{"document field", "local math = {floor = function() end}\nreturn math.fl▮oor(1)", true},
		{"shadowed builtin", "local function pairs() end\nreturn pa▮irs()", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, pos := cursor(t, wolfURI, tc.marked)
			require.NoError(t, modern.Change(wolfURI, i+2, source))
			if i == 0 {
				require.NoError(t, legacy.Open(wolfURI, 1, source))
			} else {
				require.NoError(t, legacy.Change(wolfURI, i+1, source))
			}
			old, err := legacy.Call("textDocument/definition", pos)
			require.NoError(t, err)
			current, err := modern.Call("textDocument/definition", pos)
			require.NoError(t, err)
			if i == 0 {
				assert.JSONEq(t, "null", string(old))
				assert.NotEqual(t, old, current)
				return
			}
			assert.Equal(t, old, current)
			if tc.local {
				var loc analysis.Location
				require.NoError(t, json.Unmarshal(current, &loc))
				assert.Equal(t, wolfURI, loc.URI)
			} else {
				assert.JSONEq(t, "null", string(current))
			}
		})
	}
}

func TestVirtualAPIContentRejectsForeignURIsAndIgnoresClientText(t *testing.T) {
	profile := apiProfile(t, "First profile.")
	first := start(t, newServer(t, lsp.Options{Profile: profile, Limits: immediate()}))
	_, err := first.Initialize(apiClient())
	require.NoError(t, err)
	firstURI := expectAPILocation(t, first).URI
	expected := callAPIContent(t, first, firstURI)

	normalized := profile.Profile()
	slices.Reverse(normalized.Sandbox.Exclude)
	equivalent, err := analysis.ValidateProfile(normalized)
	require.NoError(t, err)
	same := start(t, newServer(t, lsp.Options{Profile: equivalent}))
	_, err = same.Initialize(apiClient())
	require.NoError(t, err)
	assert.Equal(t, firstURI, expectAPILocation(t, same).URI)
	assert.Equal(t, expected, callAPIContent(t, same, firstURI))

	second := start(t, newServer(t, lsp.Options{Profile: apiProfile(t, "Second profile.")}))
	_, err = second.Initialize(apiClient())
	require.NoError(t, err)
	secondURI := expectAPILocation(t, second).URI
	require.NotEqual(t, firstURI, secondURI)

	require.NoError(t, first.Open(firstURI, 1, "client text"))
	require.NoError(t, first.Change(firstURI, 2, "more client text"))
	assert.Equal(t, expected, callAPIContent(t, first, firstURI))
	_, err = first.Call("textDocument/definition", lsptest.Position(firstURI, 0, 0))
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	require.NoError(t, first.CloseDocument(firstURI))
	assert.Equal(t, expected, callAPIContent(t, first, firstURI))

	fileURI := "file:///arbitrary.lua"
	require.NoError(t, first.Open(fileURI, 1, "return 'draft text'"))
	forged := "luascript-api:/v1/" + strings.Repeat("0", 64) + "/api.lua"
	require.NoError(t, first.Open(forged, 1, "forged draft text"))
	for _, uri := range []string{
		fileURI,
		wolfURI,
		secondURI,
		forged,
		strings.Replace(firstURI, "/v1/", "/v2/", 1),
		strings.Replace(firstURI, "api.lua", "%61pi.lua", 1),
		firstURI + "?query",
		firstURI + "#fragment",
		"",
	} {
		_, err := first.Call(contentMethod, map[string]string{"uri": uri})
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, "%s", uri)
	}
	_, err = second.Call(contentMethod, map[string]string{"uri": firstURI})
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	require.NoError(t, first.End())
	for _, message := range first.Received() {
		if message.Method == "textDocument/publishDiagnostics" {
			var publication lsptest.Published
			require.NoError(t, json.Unmarshal(message.Params, &publication))
			assert.NotEqual(t, firstURI, publication.URI)
		}
	}
}

func TestVirtualAPIContentAndDefinitionHonorURIBudgetAndEncodedResultBudget(t *testing.T) {
	profile := apiProfile(t, strings.Repeat(`<">&𝄞`, 100))
	startClient := func(t *testing.T, limits lsp.Limits) *lsptest.Session {
		t.Helper()
		session := start(t, newServer(t, lsp.Options{Profile: profile, Limits: limits}))
		_, err := session.Initialize(apiClient())
		require.NoError(t, err)
		return session
	}
	unlimited := startClient(t, lsp.Limits{})
	location := expectAPILocation(t, unlimited)
	content := callAPIContent(t, unlimited, location.URI)
	assert.Contains(t, string(content), `\u003c\"\u003e\u0026𝄞`)

	exact := startClient(t, lsp.Limits{MaxResultBytes: len(content), MaxURIBytes: len(location.URI)})
	assert.Equal(t, location, expectAPILocation(t, exact))
	assert.Equal(t, content, callAPIContent(t, exact, location.URI))

	for _, tc := range []struct {
		name     string
		limits   lsp.Limits
		wantCode lsp.ErrorCode
	}{
		{"escaped JSON exceeds limit", lsp.Limits{MaxResultBytes: len(content) - 1}, lsp.CodeRequestFailed},
		{"raw text also exceeds limit", lsp.Limits{MaxResultBytes: 256}, lsp.CodeRequestFailed},
		{"URI exceeds limit", lsp.Limits{MaxURIBytes: len(location.URI) - 1}, lsp.CodeInvalidParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := startClient(t, tc.limits)
			source, position := cursor(t, wolfURI, "return inventory:ta▮ke(1)")
			require.NoError(t, session.Open(wolfURI, 1, source))
			result, err := session.Call("textDocument/definition", position)
			require.NoError(t, err)
			assert.JSONEq(t, "null", string(result))

			_, err = session.Call(contentMethod, map[string]string{"uri": location.URI})
			failure := responseError(t, err)
			assert.Equal(t, int(tc.wantCode), failure.Code)
			if tc.wantCode == lsp.CodeRequestFailed {
				var data lsp.OverloadData
				require.NoError(t, json.Unmarshal(failure.Data, &data))
				assert.Equal(t, lsp.LimitResultBytes, data.Limit)
				assert.Equal(t, tc.limits.MaxResultBytes, data.Maximum)
			}
		})
	}
}

func BenchmarkVirtualAPIDefinition(b *testing.B) {
	server := newServer(b, lsp.Options{Profile: apiProfile(b, "Take 𝄞 from the inventory.")})
	for _, tc := range []struct {
		name   string
		client map[string]any
	}{
		{"legacy", map[string]any{}},
		{"content-provider", apiClient()},
	} {
		b.Run(tc.name, func(b *testing.B) {
			session := start(b, server)
			_, err := session.Initialize(tc.client)
			require.NoError(b, err)
			source, pos := cursor(b, wolfURI, "return inventory:ta▮ke(1)")
			require.NoError(b, session.Open(wolfURI, 1, source))
			_, err = session.Call("textDocument/definition", pos)
			require.NoError(b, err)
			b.ReportAllocs()
			for b.Loop() {
				_, err := session.Call("textDocument/definition", pos)
				require.NoError(b, err)
			}
		})
	}
}
