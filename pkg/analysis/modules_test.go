package analysis

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func modulesContext(t testing.TB, sandbox ProfileSandbox) *ValidatedContext {
	t.Helper()
	profile, err := ValidateProfile(Profile{SchemaVersion: ProfileSchemaVersion, Sandbox: sandbox})
	require.NoError(t, err)
	context, err := profile.ValidateContext(DocumentContext{SchemaVersion: DocumentContextSchemaVersion})
	require.NoError(t, err)
	return context
}

func TestModulesAddRequireToTheProfileSandboxOnly(t *testing.T) {
	liveBefore := LiveCatalog().Globals()
	sandbox := modulesContext(t, ProfileSandbox{Modules: true, Exclude: []string{"coroutine"}}).Profile().Sandbox()

	entry, found := sandbox.Lookup("require")
	require.True(t, found)
	assert.Equal(t, CatalogFunction, entry.Kind)
	assert.Equal(t, "function", entry.LuaType)
	assert.NotEmpty(t, entry.Summary)
	assert.Equal(t, "function require(name) end", entry.Declaration)
	_, throughEnvironment := sandbox.Lookup("_G.require")
	assert.True(t, throughEnvironment)
	assert.IsIncreasing(t, sandbox.Globals())
	assert.Contains(t, sandbox.Globals(), "require")
	assert.Equal(t, []string{"coroutine"}, sandbox.Excluded())

	assert.Equal(t, liveBefore, LiveCatalog().Globals())
	_, found = LiveCatalog().Lookup("require")
	assert.False(t, found, "the live catalog describes a sandbox without a loader")
}

func TestRequireDiagnosticsFollowTheModulesSetting(t *testing.T) {
	enabled := modulesContext(t, ProfileSandbox{Modules: true})
	for _, source := range []string{
		`local m = require("m") return m.anything(1).else_where`,
		`local ok, m = pcall(require, "m") return ok, m`,
		`return _G.require("m")`,
		`local load_module = _G.require return load_module("m")`,
	} {
		assert.Empty(t, diagnose(t, enabled, source), source)
	}
	for source, code := range map[string]DiagnosticCode{
		`return require(3)`:                         CodeArgumentType,
		`return _G.require({})`:                     CodeArgumentType,
		`local alias = require return alias(false)`: CodeArgumentType,
		`return require()`:                          CodeArgumentCount,
		`return _G:require("m")`:                    CodeArgumentCount,
	} {
		diagnostics := diagnose(t, enabled, source)
		require.Len(t, diagnostics, 1, source)
		assert.Equal(t, code, diagnostics[0].Code, source)
	}

	misspelled := diagnose(t, enabled, `return requir("m")`)
	require.Len(t, misspelled, 1)
	assert.Equal(t, CodeUnknownGlobal, misspelled[0].Code)
	assert.Contains(t, misspelled[0].Message, `"require"`)

	stock := diagnose(t, modulesContext(t, ProfileSandbox{}), `return require("m")`)
	require.Len(t, stock, 1)
	assert.Equal(t, CodeUnknownGlobal, stock[0].Code)
}

func TestEditorQueriesDescribeRequire(t *testing.T) {
	context := modulesContext(t, ProfileSandbox{Modules: true})

	item := completionItem(t, completeAt(t, context, "local m = req▮", CompletionOptions{}), "require")
	assert.Equal(t, CompletionKindFunction, item.Kind)
	assert.Equal(t, "function require(name)", item.Detail)

	hover := hoverAt(t, context, `local m = requ▮ire("m")`, HoverOptions{})
	require.NotNil(t, hover)
	assert.Contains(t, hover.Contents.Value, "---@param name string\n---@return any\nfunction require(name)")

	help := signatureAt(t, context, `local m = require(▮)`, SignatureHelpOptions{})
	require.NotNil(t, help)
	require.Len(t, help.Signatures, 1)
	assert.Equal(t, "require(name)", help.Signatures[0].Label)
	assert.Zero(t, help.ActiveParameter)

	document, err := context.Profile().RenderAPIDocument(t.Context(), 1<<20)
	require.NoError(t, err)
	assert.Contains(t, document.Text(), "---@param name string\n---@return any\nfunction require(name) end\n")
}

func TestModulesSurviveAProfileRoundTrip(t *testing.T) {
	declared := Profile{SchemaVersion: ProfileSchemaVersion, Sandbox: ProfileSandbox{Modules: true}}
	encoded, err := json.Marshal(declared)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"sandbox":{"modules":true}`)

	loaded, err := LoadProfile(encoded)
	require.NoError(t, err)
	assert.Equal(t, declared.Sandbox, loaded.Profile().Sandbox)
}

func TestDeclaredRequireStillWorksWithoutModules(t *testing.T) {
	profile, err := LoadProfile([]byte(`{"schema_version": 1, "globals": {"require": {"type": {"function": {
		"params": [{"name": "name", "type": "string"}], "returns": [{"dynamic": true}]}}}}}`))
	require.NoError(t, err)
	context, err := profile.ValidateContext(DocumentContext{SchemaVersion: DocumentContextSchemaVersion})
	require.NoError(t, err)
	assert.Empty(t, diagnose(t, context, `return require("m").value`))
	diagnostics := diagnose(t, context, `return require(3)`)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, CodeArgumentType, diagnostics[0].Code)
}
