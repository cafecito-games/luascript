package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

var updateGolden = flag.Bool("update", false, "update golden testdata files")

func assertGolden(t *testing.T, relativePath, actual string) {
	t.Helper()
	fullPath := filepath.Join("testdata", relativePath)
	if *updateGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte(actual), 0o644))
		return
	}
	expected, err := os.ReadFile(fullPath)
	require.NoError(t, err, "run `go test ./cmd/luascript -update` to generate golden files")
	assert.Equal(t, string(expected), actual)
}

func TestDescribeLuaRCGolden(t *testing.T) {
	result := invokeCLI("", "describe", "--luarc")
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)

	assertGolden(t, "describe_luarc.golden.json", result.stdout)

	var config luaRCConfig
	require.NoError(t, json.Unmarshal([]byte(result.stdout), &config))
	info := describe()
	assert.Equal(t, info.LuaVersion, config.RuntimeVersion)
	assert.Equal(t, map[string]string{
		"basic":   "disable",
		"debug":   "disable",
		"io":      "disable",
		"os":      "disable",
		"package": "disable",
		"string":  "disable",
	}, config.RuntimeBuiltin)
}

func TestDescribeDefinitionsGolden(t *testing.T) {
	result := invokeCLI("", "describe", "--definitions")
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)

	assertGolden(t, "describe_definitions.golden.lua", result.stdout)
	assert.True(t, strings.HasPrefix(result.stdout, "---@meta\n"))

	_, err := luascript.Compile("luascript.meta.lua", []byte(result.stdout), luascript.CompileOptions{
		MaxSourceBytes: len(result.stdout) + 1024,
	})
	require.NoError(t, err, "generated definitions must compile as valid Lua 5.5")
}

func TestDescribeDefinitionsMatchesLiveCapabilities(t *testing.T) {
	jsonResult := invokeJSON(t, "", "describe")
	require.Zero(t, jsonResult.code)
	require.NotNil(t, jsonResult.Capabilities)

	defResult := invokeCLI("", "describe", "--definitions")
	require.Zero(t, defResult.code, defResult.stderr)
	assert.Empty(t, defResult.stderr)

	declared := parseLuaDeclarations(defResult.stdout)

	for _, globalName := range jsonResult.Capabilities.Globals {
		assert.Contains(t, declared, globalName, "global %q from describe --json must be declared in --definitions", globalName)
		if _, isLibrary := jsonResult.Capabilities.Libraries[globalName]; !isLibrary {
			entry, _ := analysis.LiveCatalog().Lookup(globalName)
			assert.NotEmpty(t, entry.Declaration, "global %q should have a typed entry in the sandbox catalog", globalName)
		}
	}
	for library, members := range jsonResult.Capabilities.Libraries {
		assert.Contains(t, declared, library, "library %q must be declared in --definitions", library)
		for _, member := range members {
			qualified := library + "." + member
			assert.Contains(t, declared, qualified, "member %q from describe --json must be declared in --definitions", qualified)
			entry, _ := analysis.LiveCatalog().Lookup(qualified)
			assert.NotEmpty(t, entry.Declaration, "member %q should have a typed entry in the sandbox catalog", qualified)
		}
	}

	omittedSymbols := []string{
		"io", "os", "debug", "package",
		"print", "warn", "load", "dofile", "loadfile", "collectgarbage", "require",
		"string.dump", "string.pack", "string.packsize", "string.unpack",
	}
	for _, omitted := range omittedSymbols {
		assert.NotContains(t, declared, omitted, "omitted symbol %q must not be declared in --definitions", omitted)
	}
}

func parseLuaDeclarations(source string) map[string]struct{} {
	pattern := regexp.MustCompile(`^(?:function\s+([A-Za-z_][A-Za-z0-9_.]*)\s*\(|([A-Za-z_][A-Za-z0-9_.]*)\s*=)`)
	declared := make(map[string]struct{})
	for line := range strings.SplitSeq(source, "\n") {
		matches := pattern.FindStringSubmatch(line)
		if matches == nil {
			continue
		}
		if matches[1] != "" {
			declared[matches[1]] = struct{}{}
		} else if matches[2] != "" {
			declared[matches[2]] = struct{}{}
		}
	}
	return declared
}

func TestDescribeLuaRCDerivesFromCapabilities(t *testing.T) {
	base := describe()

	// Removing a single member from a complete library disables it automatically.
	partialTable := capabilities{
		LuaVersion: base.LuaVersion,
		Globals:    append([]string(nil), base.Globals...),
		Libraries: map[string][]string{
			"coroutine": append([]string(nil), base.Libraries["coroutine"]...),
			"math":      append([]string(nil), base.Libraries["math"]...),
			"string":    append([]string(nil), base.Libraries["string"]...),
			"table":     {"concat", "insert", "move", "pack", "remove", "sort", "unpack"},
			"utf8":      append([]string(nil), base.Libraries["utf8"]...),
		},
	}
	config := partialTable.buildLuaRC()
	assert.Equal(t, "disable", config.RuntimeBuiltin["table"])
	assert.NotContains(t, config.RuntimeBuiltin, "math")
	assert.NotContains(t, config.RuntimeBuiltin, "coroutine")
	assert.NotContains(t, config.RuntimeBuiltin, "utf8")

	// Adding package table without global require still leaves package disabled.
	partialPackage := capabilities{
		LuaVersion: "Lua 5.5",
		Globals:    append([]string(nil), base.Globals...),
		Libraries: map[string][]string{
			"package": {"config", "cpath", "loaded", "loadlib", "path", "preload", "searchers", "searchpath"},
		},
	}
	assert.Equal(t, "disable", partialPackage.buildLuaRC().RuntimeBuiltin["package"])
}

func TestDescribeDefinitionsDrivenByCapabilities(t *testing.T) {
	custom := capabilities{
		LuaVersion: "Lua 5.5",
		Globals:    []string{"_VERSION", "assert", "custom_global", "math"},
		Libraries: map[string][]string{
			"math": {"abs", "custom_fn"},
		},
	}
	var output strings.Builder
	require.NoError(t, custom.writeDefinitions(&output))

	declared := parseLuaDeclarations(output.String())
	assert.Equal(t, map[string]struct{}{
		"_VERSION":       {},
		"assert":         {},
		"custom_global":  {},
		"math":           {},
		"math.abs":       {},
		"math.custom_fn": {},
	}, declared)
}

func TestDescribeModeFlagsValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantJSON bool
	}{
		{name: "json_and_luarc", args: []string{"describe", "--json", "--luarc"}, wantJSON: true},
		{name: "json_and_definitions", args: []string{"describe", "--json", "--definitions"}, wantJSON: true},
		{name: "luarc_and_definitions", args: []string{"describe", "--luarc", "--definitions"}, wantJSON: false},
		{name: "all_three", args: []string{"describe", "--json", "--luarc", "--definitions"}, wantJSON: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := invokeCLI("", tc.args...)
			require.Equal(t, 2, result.code)
			if tc.wantJSON {
				assert.Empty(t, result.stderr)
				var report commandReport
				require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
				assert.False(t, report.OK)
				require.Len(t, report.Diagnostics, 1)
				assert.Equal(t, "usage", report.Diagnostics[0].Code)
				assert.Contains(t, report.Diagnostics[0].Message, "mutually exclusive")
			} else {
				assert.Empty(t, result.stdout)
				assert.Contains(t, result.stderr, "mutually exclusive")
			}
		})
	}

	for _, mode := range []string{"--luarc", "--definitions"} {
		positional := invokeCLI("", "describe", mode, "extra")
		assert.Equal(t, 2, positional.code)
		assert.Empty(t, positional.stdout)
		assert.Contains(t, positional.stderr, "describe takes no positional arguments")
	}

	help := invokeCLI("", "describe", "--help")
	require.Zero(t, help.code)
	assert.Contains(t, help.stdout, "--luarc")
	assert.Contains(t, help.stdout, "--definitions")
}

func TestDescribeLSPOutputIsDeterministic(t *testing.T) {
	firstLuaRC := invokeCLI("", "describe", "--luarc")
	secondLuaRC := invokeCLI("", "describe", "--luarc")
	require.Zero(t, firstLuaRC.code)
	require.Zero(t, secondLuaRC.code)
	assert.Equal(t, firstLuaRC.stdout, secondLuaRC.stdout)

	firstDefs := invokeCLI("", "describe", "--definitions")
	secondDefs := invokeCLI("", "describe", "--definitions")
	require.Zero(t, firstDefs.code)
	require.Zero(t, secondDefs.code)
	assert.Equal(t, firstDefs.stdout, secondDefs.stdout)
}

func TestDescribeDefinitionsWithSurface(t *testing.T) {
	surfaceJSON := `{
  "enums": [
    {"name": "Status", "values": ["ok", "failed"]}
  ],
  "handles": [
    {
      "name": "Mob",
      "fields": [{"name": "id", "type": "string"}],
      "methods": [
        {
          "name": "hp",
          "returns": [{"type": "int32"}]
        }
      ]
    }
  ],
  "fields": [
    {
      "name": "blackboard",
      "fields": [
        {
          "name": "custom",
          "fields": [
            {"name": "get", "type": "any"}
          ]
        }
      ]
    }
  ],
  "functions": [
    {
      "name": "blackboard.custom.get",
      "params": [{"name": "key", "type": "string"}],
      "returns": [{"type": "any"}]
    },
    {
      "name": "observe",
      "params": [{"name": "ref", "type": "string"}],
      "returns": [
        {
          "type": "table | nil",
          "class_name": "Observed",
          "fields": [
            {"name": "status", "type": "Status"},
            {"name": "mob", "type": "Mob"}
          ]
        }
      ]
    }
  ]
}`

	surfacePath := filepath.Join(t.TempDir(), "surface.json")
	require.NoError(t, os.WriteFile(surfacePath, []byte(surfaceJSON), 0o644))

	fromFile := invokeCLI("", "describe", "--definitions", "--surface", surfacePath)
	require.Zero(t, fromFile.code, fromFile.stderr)
	assert.Empty(t, fromFile.stderr)

	fromStdin := invokeCLI(surfaceJSON, "describe", "--definitions", "--surface", "-")
	require.Zero(t, fromStdin.code, fromStdin.stderr)
	assert.Empty(t, fromStdin.stderr)
	assert.Equal(t, fromFile.stdout, fromStdin.stdout)

	output := fromFile.stdout
	assert.True(t, strings.HasPrefix(output, "---@meta\n"))
	assert.Contains(t, output, "function assert(v, message, ...) end\n")
	assert.Contains(t, output, "---@alias Status\n")
	assert.Contains(t, output, "---@class Mob\n")
	assert.Contains(t, output, "---@field hp fun(self: Mob): integer\n")
	assert.Contains(t, output, "---@field get fun(key: string): any\n")
	assert.Contains(t, output, "---@class Observed\n")
	assert.Contains(t, output, "---@return Observed | nil\n")
	assert.Contains(t, output, "function observe(ref) end\n")

	_, err := luascript.Compile("workspace.meta.lua", []byte(output), luascript.CompileOptions{
		MaxSourceBytes: len(output) + 1024,
	})
	require.NoError(t, err, "combined stdlib + host definitions must compile as valid Lua 5.5")
}

func TestDescribeSurfaceDottedHandleAndSelflessFunctions(t *testing.T) {
	surfaceJSON := `{
  "enums": [
    {"name": "MyHost.Decision", "values": ["success", "failure"]}
  ],
  "handles": [
    {
      "name": "Context",
      "class_name": "MyHost.Context",
      "fields": [
        {"name": "tick", "type": "int64"}
      ],
      "functions": [
        {
          "name": "emit",
          "params": [
            {"name": "name", "type": "string"},
            {"name": "payload", "type": "string", "nullable": true}
          ],
          "returns": [{"type": "bool"}]
        }
      ]
    }
  ]
}`

	res := invokeCLI(surfaceJSON, "describe", "--definitions", "--surface", "-")
	require.Zero(t, res.code, res.stderr)
	assert.Empty(t, res.stderr)
	assert.Contains(t, res.stdout, "---@alias MyHost.Decision\n")
	assert.Contains(t, res.stdout, "---@class MyHost.Context\n")
	assert.Contains(t, res.stdout, "---@field emit fun(name: string, payload: string | nil): boolean\n")
	assert.NotContains(t, res.stdout, "Context = {}")
}

func TestDescribeSurfaceValidationErrors(t *testing.T) {
	// --surface without --definitions is a usage error (exit 2).
	for _, args := range [][]string{
		{"describe", "--surface", "surface.json"},
		{"describe", "--luarc", "--surface", "surface.json"},
	} {
		result := invokeCLI("", args...)
		assert.Equal(t, 2, result.code)
		assert.Empty(t, result.stdout)
		assert.Contains(t, result.stderr, "--surface requires --definitions")
	}

	jsonResult := invokeCLI("", "describe", "--json", "--surface", "surface.json")
	assert.Equal(t, 2, jsonResult.code)
	assert.Empty(t, jsonResult.stderr)
	var report commandReport
	require.NoError(t, json.Unmarshal([]byte(jsonResult.stdout), &report))
	assert.False(t, report.OK)
	require.Len(t, report.Diagnostics, 1)
	assert.Contains(t, report.Diagnostics[0].Message, "--surface requires --definitions")

	// Unknown JSON key fails closed.
	unknownField := invokeCLI(`{"unknown": true}`, "describe", "--definitions", "--surface", "-")
	assert.Equal(t, 1, unknownField.code)
	assert.Empty(t, unknownField.stdout)
	assert.Contains(t, unknownField.stderr, "reading surface")

	// Trailing JSON document fails closed.
	trailing := invokeCLI(`{}{} `, "describe", "--definitions", "--surface", "-")
	assert.Equal(t, 1, trailing.code)
	assert.Empty(t, trailing.stdout)
	assert.Contains(t, trailing.stderr, "single JSON document")

	// Invalid surface (dangling dotted function) fails closed without partial output.
	invalidSurface := invokeCLI(`{"functions":[{"name":"missing.fn"}]}`, "describe", "--definitions", "--surface", "-")
	assert.Equal(t, 1, invalidSurface.code)
	assert.Empty(t, invalidSurface.stdout)
	assert.Contains(t, invalidSurface.stderr, "does not exist")
}
