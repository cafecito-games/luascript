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
	assert.Equal(t, 2, exitCode)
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
	assert.Contains(t, result.stdout, "check | compile | test | describe")

	bad := invokeJSON(t, "", "test", "example.lua")
	require.Equal(t, 2, bad.code)
	assert.Equal(t, "usage", bad.Diagnostics[0].Code)

	bad = invokeCLI("", "test", "example.lua", "--json", "--cases")
	require.Equal(t, 2, bad.code)
	assert.Contains(t, bad.stdout, "flag needs an argument")
	assert.Empty(t, bad.stderr)
}

func TestRunReportsTypedValuesAndUsage(t *testing.T) {
	result := invokeJSON(t, "", "run", "--strict", "-e", `return nil, 9223372036854775807, 1.0,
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
	for _, tc := range []struct {
		source   string
		jsonOnly bool
	}{
		{source: `return {[1]="integer", ["1"]="string"}`},
		{source: `return {[1000000000000]=true}`},
		{source: `return {[true]=1}`},
		{source: `return {[string.char(255)]=1}`, jsonOnly: true},
		{source: `return function() end`},
		{source: `local a = {}; a.self = a; return a`},
		{source: `local a = {}; return a, a`},
	} {
		t.Run(tc.source, func(t *testing.T) {
			result := invokeJSON(t, tc.source, "run", "--strict", "-")
			require.Equal(t, 1, result.code)
			require.Len(t, result.Diagnostics, 1)
			assert.Equal(t, "unsupported_value", result.Diagnostics[0].Code)
			assert.NotNil(t, result.Usage)

			if !tc.jsonOnly {
				plain := invokeCLI(tc.source, "run", "--strict", "-")
				assert.Equal(t, 1, plain.code)
				assert.Empty(t, plain.stdout)
				assert.NotEmpty(t, plain.stderr)
			}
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
	require.Contains(t, info.Libraries, "coroutine")
	assert.Equal(t, []string{
		"close", "create", "isyieldable", "resume", "running", "status", "wrap", "yield",
	}, info.Libraries["coroutine"])
	require.Contains(t, info.Libraries, "math")
	assert.Contains(t, info.Libraries["math"], "maxinteger")
	assert.Contains(t, info.Libraries["math"], "random")
	assert.Contains(t, info.Libraries["math"], "randomseed")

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

func TestUsageErrorsExitTwoAcrossCommands(t *testing.T) {
	commands := []struct {
		name   string
		prefix []string
	}{
		{name: "legacy", prefix: nil},
		{name: "run", prefix: []string{"run"}},
		{name: "check", prefix: []string{"check"}},
		{name: "test", prefix: []string{"test"}},
	}
	cases := []struct {
		name string
		args []string
	}{
		{name: "no_script", args: nil},
		{name: "bad_flag", args: []string{"-x"}},
		{name: "two_paths", args: []string{"a.lua", "b.lua"}},
	}
	for _, cmd := range commands {
		for _, tc := range cases {
			t.Run(cmd.name+"/"+tc.name, func(t *testing.T) {
				fullArgs := append(append([]string(nil), cmd.prefix...), tc.args...)
				plain := invokeCLI("", fullArgs...)
				assert.Equal(t, 2, plain.code)
				assert.Empty(t, plain.stdout)
				assert.NotEmpty(t, plain.stderr)

				jsonArgs := append(append([]string(nil), cmd.prefix...), "--json")
				jsonArgs = append(jsonArgs, tc.args...)
				result := invokeCLI("", jsonArgs...)
				assert.Equal(t, 2, result.code)
				assert.Empty(t, result.stderr)
				var report commandReport
				require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
				assert.False(t, report.OK)
				require.Len(t, report.Diagnostics, 1)
				assert.Equal(t, "usage", report.Diagnostics[0].Code)
			})
		}
	}
}

func TestRunStrictFlagDecoupledFromJSON(t *testing.T) {
	sparseScript := "return {1, nil, 3}"

	plainDefault := invokeCLI("", "run", "-e", sparseScript)
	assert.Equal(t, 0, plainDefault.code)
	assert.Equal(t, "table\n", plainDefault.stdout)
	assert.Empty(t, plainDefault.stderr)

	jsonDefault := invokeJSON(t, "", "run", "-e", sparseScript)
	assert.Equal(t, 0, jsonDefault.code)
	assert.True(t, jsonDefault.OK)
	require.NotNil(t, jsonDefault.Returns)

	plainStrict := invokeCLI("", "run", "--strict", "-e", sparseScript)
	assert.Equal(t, 1, plainStrict.code)
	assert.Empty(t, plainStrict.stdout)
	assert.Contains(t, plainStrict.stderr, "sparse integer keys")

	jsonStrict := invokeJSON(t, "", "run", "--strict", "-e", sparseScript)
	assert.Equal(t, 1, jsonStrict.code)
	assert.False(t, jsonStrict.OK)
	require.Len(t, jsonStrict.Diagnostics, 1)
	assert.Equal(t, "unsupported_value", jsonStrict.Diagnostics[0].Code)

	legacyStrict := invokeCLI("", "--strict", "-e", sparseScript)
	assert.Equal(t, 1, legacyStrict.code)
	assert.Empty(t, legacyStrict.stdout)
	assert.Contains(t, legacyStrict.stderr, "sparse integer keys")
}

func TestHelpSupportsJSONAndSubcommand(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        []string
		wantCommand string
		wantContain string
	}{
		{name: "legacy_help_json", args: []string{"--help", "--json"}, wantCommand: "run", wantContain: "luascript [flags]"},
		{name: "legacy_json_help", args: []string{"--json", "--help"}, wantCommand: "run", wantContain: "luascript [flags]"},
		{name: "run_help_json", args: []string{"run", "--help", "--json"}, wantCommand: "run", wantContain: "luascript run [flags]"},
		{name: "check_help_json", args: []string{"check", "--help", "--json"}, wantCommand: "check", wantContain: "luascript check [flags]"},
		{name: "test_help_json", args: []string{"test", "--help", "--json"}, wantCommand: "test", wantContain: "luascript test [flags]"},
		{name: "describe_help_json", args: []string{"describe", "--help", "--json"}, wantCommand: "describe", wantContain: "luascript describe"},
		{name: "help_subcommand_json", args: []string{"help", "--json"}, wantCommand: "help", wantContain: "luascript [flags]"},
		{name: "help_run_json", args: []string{"help", "run", "--json"}, wantCommand: "run", wantContain: "luascript run [flags]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := invokeCLI("", tc.args...)
			require.Zero(t, result.code)
			assert.Empty(t, result.stderr)
			var report commandReport
			require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
			assert.Equal(t, 1, report.SchemaVersion)
			assert.Equal(t, tc.wantCommand, report.Command)
			assert.True(t, report.OK)
			assert.Nil(t, report.Limits)
			assert.Contains(t, report.Help, tc.wantContain)
		})
	}

	topHelp := invokeCLI("", "help")
	legacyHelp := invokeCLI("", "--help")
	assert.Equal(t, 0, topHelp.code)
	assert.Equal(t, legacyHelp.stdout, topHelp.stdout)

	runSubHelp := invokeCLI("", "help", "run")
	runFlagHelp := invokeCLI("", "run", "--help")
	assert.Equal(t, 0, runSubHelp.code)
	assert.Equal(t, runFlagHelp.stdout, runSubHelp.stdout)

	unknownHelp := invokeJSON(t, "", "help", "chekc")
	assert.Equal(t, 2, unknownHelp.code)
	require.Len(t, unknownHelp.Diagnostics, 1)
	assert.Equal(t, "usage", unknownHelp.Diagnostics[0].Code)
	assert.Contains(t, unknownHelp.Diagnostics[0].Message, `did you mean "check"`)

	extraHelp := invokeJSON(t, "", "help", "run", "extra")
	assert.Equal(t, 2, extraHelp.code)
	require.Len(t, extraHelp.Diagnostics, 1)
	assert.Equal(t, "usage", extraHelp.Diagnostics[0].Code)
}

func TestMistypedSubcommandRejectedAsUsageError(t *testing.T) {
	for _, tc := range []struct {
		typo    string
		suggest string
	}{
		{typo: "rnu", suggest: "run"},
		{typo: "chekc", suggest: "check"},
		{typo: "tset", suggest: "test"},
		{typo: "describ", suggest: "describe"},
		{typo: "hlep", suggest: "help"},
	} {
		t.Run(tc.typo, func(t *testing.T) {
			plain := invokeCLI("", tc.typo)
			assert.Equal(t, 2, plain.code)
			assert.Empty(t, plain.stdout)
			assert.Contains(t, plain.stderr, `did you mean "`+tc.suggest+`"`)

			withTrailingJSON := invokeCLI("", tc.typo, "--json")
			assert.Equal(t, 2, withTrailingJSON.code)
			assert.Empty(t, withTrailingJSON.stderr)
			var report commandReport
			require.NoError(t, json.Unmarshal([]byte(withTrailingJSON.stdout), &report))
			assert.False(t, report.OK)
			assert.NotNil(t, report.Limits)
			require.Len(t, report.Diagnostics, 1)
			assert.Equal(t, "usage", report.Diagnostics[0].Code)
			assert.Contains(t, report.Diagnostics[0].Message, `did you mean "`+tc.suggest+`"`)

			withLeadingJSON := invokeCLI("", "--json", tc.typo)
			assert.Equal(t, 2, withLeadingJSON.code)
			assert.Empty(t, withLeadingJSON.stderr)
			var leadingReport commandReport
			require.NoError(t, json.Unmarshal([]byte(withLeadingJSON.stdout), &leadingReport))
			assert.False(t, leadingReport.OK)
			require.Len(t, leadingReport.Diagnostics, 1)
			assert.Equal(t, "usage", leadingReport.Diagnostics[0].Code)
		})
	}

	// Explicit -- terminator treats a near-miss name as a script path.
	terminated := invokeCLI("", "--json", "--", "chekc")
	assert.Equal(t, 1, terminated.code)
	var terminatedReport commandReport
	require.NoError(t, json.Unmarshal([]byte(terminated.stdout), &terminatedReport))
	require.Len(t, terminatedReport.Diagnostics, 1)
	assert.Equal(t, "read_source", terminatedReport.Diagnostics[0].Code)

	// Unrelated missing file still fails as read_source (exit 1).
	missing := invokeCLI("", "--json", "nonexistent.lua")
	assert.Equal(t, 1, missing.code)
	var missingReport commandReport
	require.NoError(t, json.Unmarshal([]byte(missing.stdout), &missingReport))
	require.Len(t, missingReport.Diagnostics, 1)
	assert.Equal(t, "read_source", missingReport.Diagnostics[0].Code)
}

func TestJSONFailureReportsIncludeLimits(t *testing.T) {
	defaults := limitsReport(luascript.DefaultLimits())

	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantExec uint64
	}{
		{name: "legacy_bad_flag", args: []string{"--json", "-x"}, wantCode: 2, wantExec: defaults.ExecutionUnits},
		{name: "run_bad_flag", args: []string{"run", "--json", "-x"}, wantCode: 2, wantExec: defaults.ExecutionUnits},
		{name: "check_bad_flag", args: []string{"check", "--json", "-x"}, wantCode: 2, wantExec: defaults.ExecutionUnits},
		{name: "test_bad_flag", args: []string{"test", "--json", "-x"}, wantCode: 2, wantExec: defaults.ExecutionUnits},
		{name: "run_partial_limits_before_bad_flag", args: []string{"run", "--json", "--max-execution-units", "500", "-x"}, wantCode: 2, wantExec: 500},
		{name: "run_missing_script", args: []string{"run", "--json"}, wantCode: 2, wantExec: defaults.ExecutionUnits},
		{name: "run_compile_error", args: []string{"run", "--json", "-e", "return )"}, wantCode: 1, wantExec: defaults.ExecutionUnits},
		{name: "run_runtime_error", args: []string{"run", "--json", "-e", `error("boom")`}, wantCode: 1, wantExec: defaults.ExecutionUnits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := invokeCLI("", tc.args...)
			require.Equal(t, tc.wantCode, result.code)
			assert.Empty(t, result.stderr)
			var report commandReport
			require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
			assert.False(t, report.OK)
			require.NotNil(t, report.Limits)
			assert.Equal(t, tc.wantExec, report.Limits.ExecutionUnits)
			assert.Equal(t, defaults.SourceBytes, report.Limits.SourceBytes)
			assert.Equal(t, defaults.MemoryBytes, report.Limits.MemoryBytes)
		})
	}

	describeBad := invokeCLI("", "describe", "--json", "-x")
	assert.Equal(t, 2, describeBad.code)
	var describeReport commandReport
	require.NoError(t, json.Unmarshal([]byte(describeBad.stdout), &describeReport))
	assert.Nil(t, describeReport.Limits)

	versionBad := invokeCLI("", "--version", "--json", "-x")
	assert.Equal(t, 2, versionBad.code)
	var versionErrReport commandReport
	require.NoError(t, json.Unmarshal([]byte(versionBad.stdout), &versionErrReport))
	assert.Nil(t, versionErrReport.Limits)
}

func TestRunSeedFlagAndReportSeed(t *testing.T) {
	defaultRun := invokeJSON(t, "", "run", "-e", "return math.random(0), math.random(6)")
	require.Zero(t, defaultRun.code)
	require.NotNil(t, defaultRun.Seed)
	assert.Equal(t, uint64(0), *defaultRun.Seed)
	require.NotNil(t, defaultRun.Returns)
	assert.Equal(t, []encodedValue{
		{Type: "integer", Value: "4554719557422691265"},
		{Type: "integer", Value: "1"},
	}, *defaultRun.Returns)

	seededRun := invokeJSON(t, "", "run", "--seed", "42", "-e", "return math.random(0), math.random(100)")
	require.Zero(t, seededRun.code)
	require.NotNil(t, seededRun.Seed)
	assert.Equal(t, uint64(42), *seededRun.Seed)
	require.NotNil(t, seededRun.Returns)
	assert.Equal(t, []encodedValue{
		{Type: "integer", Value: "-1276290044721465627"},
		{Type: "integer", Value: "50"},
	}, *seededRun.Returns)

	// Replaying with the reported seed reproduces the exact result.
	replayRun := invokeJSON(t, "", "run", "--seed", "42", "-e", "return math.random(0), math.random(100)")
	require.Zero(t, replayRun.code)
	assert.Equal(t, seededRun.Returns, replayRun.Returns)
}
