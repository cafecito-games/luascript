package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

func TestDescribeProfileSchemaMatchesThePublishedSchema(t *testing.T) {
	result := invokeCLI("", "describe", "--profile-schema")
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)
	assert.Equal(t, string(analysis.ProfileSchema()), result.stdout)
	assert.True(t, json.Valid([]byte(result.stdout)))
}

func TestDescribeContextSchemaMatchesThePublishedSchema(t *testing.T) {
	result := invokeCLI("", "describe", "--context-schema")
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)
	assert.Equal(t, string(analysis.DocumentContextSchema()), result.stdout)
	assert.True(t, json.Valid([]byte(result.stdout)))
}

func TestDescribeDefaultProfileIsTheValidatedDefault(t *testing.T) {
	result := invokeCLI("", "describe", "--default-profile")
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)
	assert.JSONEq(t, `{"schema_version": 1, "compile": {"reserved_global": false}}`, result.stdout)

	validated, err := analysis.LoadProfile([]byte(result.stdout))
	require.NoError(t, err)
	expected, err := analysis.ValidateProfile(analysis.DefaultProfile())
	require.NoError(t, err)
	assert.Equal(t, expected.Profile(), validated.Profile())

	live := describe()
	assert.Equal(t, live.Globals, validated.Sandbox().Globals(), "the default profile narrows nothing")
	assert.Equal(t, live.CompileOptions.ReservedGlobal, validated.ReservedGlobal())
	assert.Equal(t, live.DefaultLimits.SourceBytes, validated.MaxSourceBytes(live.DefaultLimits.SourceBytes))
}

func TestDescribeContractModesAreMutuallyExclusive(t *testing.T) {
	modes := []string{"--json", "--luarc", "--definitions", "--profile-schema", "--context-schema", "--default-profile"}
	for _, contractMode := range modes[3:] {
		for _, other := range modes {
			if other == contractMode {
				continue
			}
			result := invokeCLI("", "describe", contractMode, other)
			assert.Equal(t, 2, result.code, "%s with %s", contractMode, other)
			assert.Contains(t, result.stdout+result.stderr, "mutually exclusive", "%s with %s", contractMode, other)
		}
		positional := invokeCLI("", "describe", contractMode, "extra")
		assert.Equal(t, 2, positional.code)
		assert.Contains(t, positional.stderr, "describe takes no positional arguments")

		surface := invokeCLI("", "describe", contractMode, "--surface", "surface.json")
		assert.Equal(t, 2, surface.code)
		assert.Contains(t, surface.stderr, "--surface requires --definitions")
	}
}

func TestDescribeJSONReportsTheSharedCatalog(t *testing.T) {
	result := invokeJSON(t, "", "describe")
	require.Zero(t, result.code)
	require.NotNil(t, result.Capabilities)

	catalog := analysis.LiveCatalog()
	assert.Equal(t, catalog.LuaVersion(), result.Capabilities.LuaVersion)
	assert.Equal(t, catalog.Globals(), result.Capabilities.Globals)
	assert.Equal(t, catalog.Libraries(), sortedKeys(result.Capabilities.Libraries))
	for library, members := range result.Capabilities.Libraries {
		expected, ok := catalog.Members(library)
		require.True(t, ok)
		assert.Equal(t, expected, members)
	}
	assert.Contains(t, result.Capabilities.Globals, "coroutine")
	assert.Contains(t, result.Capabilities.Libraries["math"], "random")
	assert.Empty(t, result.Capabilities.HandleTypes)
}

func TestRunAndTestKeepTheExecutionProfilingFlag(t *testing.T) {
	result := invokeJSON(t, "", "run", "--profile", "-e", "return coroutine ~= nil and math.random ~= nil")
	require.Zero(t, result.code)
	assert.NotEmpty(t, result.Profile, "--profile still attributes execution cost on run")

	fileValued := invokeCLI("", "run", "--profile", "profile.json", "-e", "return 1")
	assert.NotZero(t, fileValued.code, "--profile takes no file on run")

	for _, command := range []string{"check", "compile"} {
		rejected := invokeCLI("", command, "--profile", "-e", "return 1")
		assert.Equal(t, 2, rejected.code, command)
	}
}
