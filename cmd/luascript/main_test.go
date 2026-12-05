package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestRunRequiresInput(t *testing.T) {
	exitCode := run(nil)
	assert.Equal(t, 1, exitCode)
}

func TestRunRejectsInvalidFlag(t *testing.T) {
	exitCode := run([]string{"--unknown-flag"})
	assert.Equal(t, 2, exitCode)
}

func TestRunRejectsOversizedExpression(t *testing.T) {
	exitCode := run([]string{"--max-source-bytes", "4", "-e", "return 12345"})
	assert.Equal(t, 1, exitCode)
}

func TestRunExecutesExpression(t *testing.T) {
	exitCode := run([]string{"-e", "return 40 + 2"})
	assert.Equal(t, 0, exitCode)
}

func TestRunPrintsVersion(t *testing.T) {
	exitCode := run([]string{"-version"})
	assert.Equal(t, 0, exitCode)
}

func TestPrintVersionReportsBuildInformation(t *testing.T) {
	var output strings.Builder
	printVersion(&output)
	assert.Equal(t, "luascript dev (commit none, built unknown)\n", output.String())
}

type cliResult struct {
	commandReport
	stdout string
	stderr string
	code   int
}

func invokeCLI(input string, args ...string) cliResult {
	var stdout, stderr strings.Builder
	code := runCLI(args, strings.NewReader(input), &stdout, &stderr)
	return cliResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func invokeJSON(t *testing.T, input string, args ...string) cliResult {
	t.Helper()
	result := invokeCLI(input, append(args, "--json")...)
	require.NoError(t, json.Unmarshal([]byte(result.stdout), &result.commandReport), result.stderr)
	assert.Empty(t, result.stderr)
	assert.Equal(t, 1, result.SchemaVersion)
	assert.Equal(t, result.code == 0, result.OK)
	return result
}

func TestCheckFromStdinDoesNotExecute(t *testing.T) {
	result := invokeJSON(t, "while true do end", "check", "-")
	require.Zero(t, result.code)
	assert.Equal(t, &sourceReport{File: "<stdin>", Bytes: 17}, result.Source)
	assert.Nil(t, result.Usage)
	assert.Nil(t, result.Returns)
}

func TestCheckReportsStructuredCompilerLocation(t *testing.T) {
	result := invokeJSON(t, "local a = 1\nreturn )", "check", "-")
	require.Equal(t, 1, result.code)
	assert.Equal(t, []diagnostic{{
		Code: "compile_error", File: "<stdin>", Line: 2, Column: 8,
		Message: "unexpected symbol near ')'",
	}}, result.Diagnostics)
}

func TestCheckUsesDialectOptions(t *testing.T) {
	script := "local global = 1; return global"
	require.Zero(t, invokeJSON(t, script, "check", "-").code)
	result := invokeJSON(t, script, "check", "-", "--reserved-global")
	require.Equal(t, 1, result.code)
	assert.Equal(t, "compile_error", result.Diagnostics[0].Code)
}

func TestSourceLimitForFilesAndStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file with spaces.lua")
	require.NoError(t, os.WriteFile(path, []byte("return 1"), 0o600))

	for _, source := range []string{"-", path} {
		assert.Zero(t, invokeJSON(t, "return 1", "check", source, "--max-source-bytes", "8").code)
		result := invokeJSON(t, "return 1", "check", source, "--max-source-bytes", "7")
		require.Equal(t, 1, result.code)
		assert.Equal(t, "source_too_large", result.Diagnostics[0].Code)
	}
}

func TestSubcommandFlagsAndLegacyOutput(t *testing.T) {
	result := invokeCLI("", "-e", "return 7, nil, {}")
	require.Zero(t, result.code)
	assert.Equal(t, "7\nnil\ntable\n", result.stdout)
	assert.Empty(t, result.stderr)

	result = invokeCLI("", "--help")
	require.Zero(t, result.code)
	assert.Contains(t, result.stdout, "check | test | describe")

	bad := invokeJSON(t, "", "test", "example.lua")
	require.Equal(t, 2, bad.code)
	assert.Equal(t, "usage", bad.Diagnostics[0].Code)

	bad = invokeCLI("", "test", "example.lua", "--json", "--cases")
	require.Equal(t, 2, bad.code)
	assert.Contains(t, bad.stdout, "flag needs an argument")
	assert.Empty(t, bad.stderr)
}

func TestRunReportsTypedValuesAndUsage(t *testing.T) {
	result := invokeJSON(t, "", "run", "-e", `return nil, 9223372036854775807, 1.0,
		{false, 2}, {ok=true}, {}, math.huge, string.char(255), nil`)
	require.Zero(t, result.code)
	require.NotNil(t, result.Returns)
	data, err := json.Marshal(result.Returns)
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"type":"nil","value":null},
		{"type":"integer","value":"9223372036854775807"},
		{"type":"float","value":1},
		{"type":"list","value":[{"type":"boolean","value":false},{"type":"integer","value":"2"}]},
		{"type":"table","value":{"ok":{"type":"boolean","value":true}}},
		{"type":"table","value":{}},
		{"type":"float","value":"+Inf"},
		{"type":"string","value":"/w==","encoding":"base64"},
		{"type":"nil","value":null}
	]`, string(data))
	require.NotNil(t, result.Usage)
	assert.Positive(t, result.Usage.ExecutionUnits)
	assert.Positive(t, result.Usage.MemoryBytes)

	empty := invokeJSON(t, "", "run", "-e", "")
	require.Zero(t, empty.code)
	require.NotNil(t, empty.Returns)
	assert.Empty(t, *empty.Returns)
}

func TestRunRejectsLossyResults(t *testing.T) {
	for _, source := range []string{
		`return {[1]="integer", ["1"]="string"}`,
		`return {[1000000000000]=true}`,
		`return {[true]=1}`,
		`return {[string.char(255)]=1}`,
		`return function() end`,
		`local a = {}; a.self = a; return a`,
		`local a = {}; return a, a`,
	} {
		t.Run(source, func(t *testing.T) {
			result := invokeJSON(t, source, "run", "-")
			require.Equal(t, 1, result.code)
			require.Len(t, result.Diagnostics, 1)
			assert.Equal(t, "unsupported_value", result.Diagnostics[0].Code)
			assert.NotNil(t, result.Usage)
		})
	}
}

func TestRunReportsRuntimeTraceAndQuotaFailures(t *testing.T) {
	result := invokeJSON(t, `local function fail() error("broken") end
local function wrapper() fail() end
wrapper()`, "run", "-")
	require.Equal(t, 1, result.code)
	assert.Contains(t, result.Diagnostics[0].Traceback, "in function fail (file <stdin>:1)")
	assert.Contains(t, result.Diagnostics[0].Traceback, "in function wrapper (file <stdin>:2)")
	assert.Positive(t, result.Usage.ExecutionUnits)

	result = invokeJSON(t, "while true do end", "run", "--max-execution-units", "50", "-")
	require.Equal(t, 1, result.code)
	assert.Equal(t, "execution_limit_exceeded", result.Diagnostics[0].Code)
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, uint64(50))

	result = invokeJSON(t, "return string.rep('x', 4000)", "run", "--max-memory-bytes", "1000", "-")
	require.Equal(t, 1, result.code)
	assert.Equal(t, "memory_limit_exceeded", result.Diagnostics[0].Code)
	assert.GreaterOrEqual(t, result.Usage.MemoryBytes, uint64(1000))
}

func TestDescribeMatchesRuntimeCapabilities(t *testing.T) {
	result := invokeJSON(t, "", "describe")
	require.Zero(t, result.code)
	info := result.Capabilities
	require.NotNil(t, info)
	assert.Equal(t, "Lua 5.5", info.LuaVersion)
	assert.Equal(t, limitsReport(luascript.DefaultLimits()), info.DefaultLimits)
	assert.True(t, slices.IsSorted(info.Globals))
	assert.Contains(t, info.Globals, "assert")
	assert.NotContains(t, info.Globals, "print")
	assert.NotContains(t, info.Globals, "require")
	require.Contains(t, info.Libraries, "math")
	assert.Contains(t, info.Libraries["math"], "maxinteger")
	assert.NotContains(t, info.Libraries["math"], "random")

	for _, global := range info.Globals {
		assert.Zero(t, invokeCLI("", "-e", "assert("+global+" ~= nil)").code)
	}
	for library, members := range info.Libraries {
		for _, member := range members {
			assert.Zero(t, invokeCLI("", "-e", "assert("+library+"."+member+" ~= nil)").code)
		}
	}
}

func TestLegacyModeRejectsExtraPositionalArguments(t *testing.T) {
	result := invokeCLI("", "-e", "return 1", "nonexistent.lua")
	assert.Equal(t, 2, result.code)
	assert.Empty(t, result.stdout)
	assert.Contains(t, result.stderr, "provide exactly one script path")

	result = invokeCLI("", "a.lua", "b.lua")
	assert.Equal(t, 2, result.code)
	assert.Empty(t, result.stdout)
	assert.Contains(t, result.stderr, "provide exactly one script path")

	jsonResult := invokeCLI("", "--json", "-e", "return 1", "nonexistent.lua")
	assert.Equal(t, 2, jsonResult.code)
	assert.Empty(t, jsonResult.stderr)
	var report commandReport
	require.NoError(t, json.Unmarshal([]byte(jsonResult.stdout), &report))
	assert.False(t, report.OK)
	require.Len(t, report.Diagnostics, 1)
	assert.Equal(t, "usage", report.Diagnostics[0].Code)
}

func TestLegacyModeHonorsJSONAfterUnknownFlag(t *testing.T) {
	result := invokeCLI("", "--unknown", "--json")
	assert.Equal(t, 2, result.code)
	assert.Empty(t, result.stderr)
	var report commandReport
	require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
	assert.False(t, report.OK)
	require.Len(t, report.Diagnostics, 1)
	assert.Equal(t, "usage", report.Diagnostics[0].Code)
	assert.Contains(t, report.Diagnostics[0].Message, "unknown")

	plain := invokeCLI("", "--unknown", "--json=false")
	assert.Equal(t, 2, plain.code)
	assert.Empty(t, plain.stdout)
	assert.Contains(t, plain.stderr, "unknown")

	// Operands after the script path must not override an earlier --json flag in legacy mode.
	trailing := invokeCLI("", "--unknown", "--json", "script.lua", "--json=false")
	assert.Equal(t, 2, trailing.code)
	assert.Empty(t, trailing.stderr)
	var trailingReport commandReport
	require.NoError(t, json.Unmarshal([]byte(trailing.stdout), &trailingReport))
	assert.False(t, trailingReport.OK)
	require.Len(t, trailingReport.Diagnostics, 1)
	assert.Equal(t, "usage", trailingReport.Diagnostics[0].Code)

	// When --json is the value of -e, do not treat it as enabling JSON output.
	exprValue := invokeCLI("", "-e", "--json", "--unknown")
	assert.Equal(t, 2, exprValue.code)
	assert.Empty(t, exprValue.stdout)
	assert.Contains(t, exprValue.stderr, "unknown")

	// A later --json=false after an unknown flag overrides an earlier --json in both modes.
	legacyDisabled := invokeCLI("", "--json", "--unknown", "--json=false")
	assert.Equal(t, 2, legacyDisabled.code)
	assert.Empty(t, legacyDisabled.stdout)
	assert.Contains(t, legacyDisabled.stderr, "unknown")

	subcmdDisabled := invokeCLI("", "run", "--json", "--unknown", "--json=false")
	assert.Equal(t, 2, subcmdDisabled.code)
	assert.Empty(t, subcmdDisabled.stdout)
	assert.Contains(t, subcmdDisabled.stderr, "unknown")
}

func TestVersionFlagWithJSONAndExtraArgs(t *testing.T) {
	jsonResult := invokeCLI("", "--version", "--json")
	assert.Equal(t, 0, jsonResult.code)
	assert.Empty(t, jsonResult.stderr)
	var report commandReport
	require.NoError(t, json.Unmarshal([]byte(jsonResult.stdout), &report))
	assert.True(t, report.OK)
	assert.Equal(t, "version", report.Command)
	require.NotNil(t, report.Version)
	assert.Equal(t, version, report.Version.Version)
	assert.Equal(t, commit, report.Version.Commit)
	assert.Equal(t, date, report.Version.BuildDate)

	extraArg := invokeCLI("", "--version", "script.lua")
	assert.Equal(t, 2, extraArg.code)
	assert.Empty(t, extraArg.stdout)
	assert.Contains(t, extraArg.stderr, "version takes no script or other options")

	extraArgJSON := invokeCLI("", "--version", "--json", "script.lua")
	assert.Equal(t, 2, extraArgJSON.code)
	assert.Empty(t, extraArgJSON.stderr)
	var errReport commandReport
	require.NoError(t, json.Unmarshal([]byte(extraArgJSON.stdout), &errReport))
	assert.False(t, errReport.OK)
	assert.Equal(t, "version", errReport.Command)
	require.Len(t, errReport.Diagnostics, 1)
	assert.Equal(t, "usage", errReport.Diagnostics[0].Code)

	withExpr := invokeCLI("", "--version", "-e", "return 1")
	assert.Equal(t, 2, withExpr.code)
	assert.Empty(t, withExpr.stdout)
	assert.Contains(t, withExpr.stderr, "version takes no script or other options")

	withUnknownJSON := invokeCLI("", "--version", "--json", "--unknown")
	assert.Equal(t, 2, withUnknownJSON.code)
	assert.Empty(t, withUnknownJSON.stderr)
	var unknownReport commandReport
	require.NoError(t, json.Unmarshal([]byte(withUnknownJSON.stdout), &unknownReport))
	assert.False(t, unknownReport.OK)
	assert.Equal(t, "version", unknownReport.Command)
	require.Len(t, unknownReport.Diagnostics, 1)
	assert.Equal(t, "usage", unknownReport.Diagnostics[0].Code)

	disabledVersionJSON := invokeCLI("", "--version", "--unknown", "--version=false", "--json")
	assert.Equal(t, 2, disabledVersionJSON.code)
	assert.Empty(t, disabledVersionJSON.stderr)
	var disabledReport commandReport
	require.NoError(t, json.Unmarshal([]byte(disabledVersionJSON.stdout), &disabledReport))
	assert.False(t, disabledReport.OK)
	assert.Equal(t, "run", disabledReport.Command)
}

func TestRunPlainPrintsUnsupportedLuaType(t *testing.T) {
	result := invokeCLI("", "run", "-e", "return function() end")
	assert.Equal(t, 0, result.code)
	assert.Empty(t, result.stderr)
	assert.Equal(t, "function\n", result.stdout)
}
