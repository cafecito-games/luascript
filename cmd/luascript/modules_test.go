package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCLIRunWithModuleRootAndTraversalProtection(t *testing.T) {
	dir := t.TempDir()
	modRoot := filepath.Join(dir, "mods")
	require.NoError(t, os.MkdirAll(filepath.Join(modRoot, "math"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modRoot, "math", "vec.lua"), []byte(`
		return {
			add = function(a, b) return a + b end,
		}
	`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret.lua"), []byte(`return "secret"`), 0o600))

	scriptPath := filepath.Join(dir, "main.lua")
	require.NoError(t, os.WriteFile(scriptPath, []byte(`
		local vec = require("math.vec")
		return vec.add(20, 22)
	`), 0o600))

	var stdout, stderr bytes.Buffer
	exitCode := runCLI([]string{"run", "--module-root", modRoot, "--json", scriptPath}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 0, exitCode, stderr.String())

	var report commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	require.True(t, report.OK)
	require.NotNil(t, report.Returns)
	require.Len(t, *report.Returns, 1)
	require.Equal(t, "42", (*report.Returns)[0].Value)

	// Path traversal attempts must all be rejected.
	badNames := []string{
		"../secret",
		"math/../secret",
		"/etc/passwd",
		`math\vec`,
		".math.vec",
		"math.vec.",
		"math..vec",
		"",
		"math\x00vec",
	}
	for _, bad := range badNames {
		stdout.Reset()
		stderr.Reset()
		expr := `local ok, err = pcall(require, ` + quoteLuaString(bad) + `); return ok, err`
		code := runCLI([]string{"run", "--module-root", modRoot, "--json", "-e", expr}, strings.NewReader(""), &stdout, &stderr)
		require.Equal(t, 0, code, "case %q: %s", bad, stderr.String())
		var rep commandReport
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &rep))
		require.True(t, rep.OK)
		require.NotNil(t, rep.Returns)
		require.Len(t, *rep.Returns, 2)
		require.Equal(t, false, (*rep.Returns)[0].Value, "traversal %q should fail", bad)
	}

	// Missing module root fails cleanly.
	stdout.Reset()
	stderr.Reset()
	code := runCLI([]string{"run", "--module-root", filepath.Join(dir, "missing"), "--json", "-e", "return 1"}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 1, code)
	var missingRep commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &missingRep))
	require.False(t, missingRep.OK)
	require.Equal(t, "read_source", missingRep.Diagnostics[0].Code)
}

func quoteLuaString(text string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			builder.WriteString(`\\`)
		case '"':
			builder.WriteString(`\"`)
		case 0:
			builder.WriteString(`\0`)
		default:
			builder.WriteByte(text[i])
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

func TestCLICheckWithModuleRoot(t *testing.T) {
	dir := t.TempDir()
	modRoot := filepath.Join(dir, "mods")
	require.NoError(t, os.MkdirAll(filepath.Join(modRoot, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modRoot, "sub", "ok.lua"), []byte(`return { x = 1 }`), 0o600))

	entry := filepath.Join(dir, "entry.lua")
	require.NoError(t, os.WriteFile(entry, []byte(`return require("sub.ok")`), 0o600))

	var stdout, stderr bytes.Buffer
	code := runCLI([]string{"check", "--module-root", modRoot, "--json", entry}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())

	// Add a broken module inside modRoot; check must catch it.
	badMod := filepath.Join(modRoot, "sub", "broken.lua")
	require.NoError(t, os.WriteFile(badMod, []byte(`return function(`), 0o600))

	stdout.Reset()
	stderr.Reset()
	code = runCLI([]string{"check", "--module-root", modRoot, "--json", entry}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 1, code)

	var rep commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &rep))
	require.False(t, rep.OK)
	require.Len(t, rep.Diagnostics, 1)
	require.Equal(t, "compile_error", rep.Diagnostics[0].Code)
	require.Equal(t, badMod, rep.Diagnostics[0].File)
}

func TestCLITestWithFixtureModulesAndModuleRoot(t *testing.T) {
	dir := t.TempDir()
	modRoot := filepath.Join(dir, "mods")
	require.NoError(t, os.MkdirAll(modRoot, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modRoot, "from_disk.lua"), []byte(`return { value = 100 }`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(modRoot, "shared.lua"), []byte(`return { value = 1 }`), 0o600))

	scriptPath := filepath.Join(dir, "script.lua")
	require.NoError(t, os.WriteFile(scriptPath, []byte(`
		return function(modname)
			local m = require(modname)
			m.value = m.value + 1
			return m.value
		end
	`), 0o600))

	casesJSON := `{
		"modules": {
			"shared": "return { value = 10 }"
		},
		"cases": [
			{
				"name": "suite module overrides disk",
				"args": ["shared"],
				"returns": [11]
			},
			{
				"name": "case module overrides suite",
				"modules": {
					"shared": "return { value = 50 }"
				},
				"args": ["shared"],
				"returns": [51]
			},
			{
				"name": "isolation after mutation",
				"args": ["shared"],
				"returns": [11]
			},
			{
				"name": "falls back to module-root",
				"args": ["from_disk"],
				"returns": [101]
			}
		]
	}`
	casesPath := filepath.Join(dir, "cases.json")
	require.NoError(t, os.WriteFile(casesPath, []byte(casesJSON), 0o600))

	var stdout, stderr bytes.Buffer
	code := runCLI([]string{"test", "--module-root", modRoot, "--cases", casesPath, "--json", scriptPath}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 0, code, stdout.String()+stderr.String())

	var rep commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &rep))
	require.True(t, rep.OK)
	require.Len(t, rep.Cases, 4)
	for _, c := range rep.Cases {
		require.True(t, c.OK, "case %q failed: %+v", c.Name, c.Diagnostics)
	}
}

func TestCLITestFixtureInvalidModuleSource(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "script.lua")
	require.NoError(t, os.WriteFile(scriptPath, []byte(`return function() return 1 end`), 0o600))

	casesJSON := `{
		"modules": {
			"bad": "return function("
		},
		"cases": [
			{
				"name": "unused",
				"returns": [1]
			}
		]
	}`
	casesPath := filepath.Join(dir, "cases.json")
	require.NoError(t, os.WriteFile(casesPath, []byte(casesJSON), 0o600))

	var stdout, stderr bytes.Buffer
	code := runCLI([]string{"test", "--cases", casesPath, "--json", scriptPath}, strings.NewReader(""), &stdout, &stderr)
	require.Equal(t, 1, code)

	var rep commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &rep))
	require.False(t, rep.OK)
	require.Equal(t, "invalid_cases", rep.Diagnostics[0].Code)
}
