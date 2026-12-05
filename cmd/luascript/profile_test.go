package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLIRunProfileJSONAndText(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "work.lua")
	source := strings.Join([]string{
		"local text = string.rep('ab', 40)",
		"local function work()",
		"	local n = 0",
		"	for i = 1, 15 do",
		"		n = n + #string.gsub(text, 'a', 'A')",
		"	end",
		"	return n",
		"end",
		"return work()",
	}, "\n")
	require.NoError(t, os.WriteFile(scriptPath, []byte(source), 0o600))

	t.Run("json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI([]string{"run", "--profile", "--json", scriptPath}, strings.NewReader(""), &stdout, &stderr)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr.String())

		var report commandReport
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.True(t, report.OK)
		require.NotEmpty(t, report.Profile)
		assert.Equal(t, "work", report.Profile[0].Function)
		assert.Equal(t, 5, report.Profile[0].Line)
		assert.Positive(t, report.Profile[0].ExecutionUnits)
		assert.Positive(t, report.Profile[0].MemoryBytes)
	})

	t.Run("text", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI([]string{"run", "--profile", scriptPath}, strings.NewReader(""), &stdout, &stderr)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr.String())

		out := stdout.String()
		assert.Contains(t, out, "1200")
		assert.Contains(t, out, "SOURCE:LINE")
		assert.Contains(t, out, "FUNCTION")
		assert.Contains(t, out, "EXEC_UNITS")
		assert.Contains(t, out, "MEM_BYTES")
		assert.Contains(t, out, "work")
	})

	t.Run("budget_exhausted_includes_profile", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(
			[]string{"run", "--profile", "--json", "--max-execution-units", "500", scriptPath},
			strings.NewReader(""),
			&stdout,
			&stderr,
		)
		assert.Equal(t, 1, code)

		var report commandReport
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.False(t, report.OK)
		require.Len(t, report.Diagnostics, 1)
		assert.Equal(t, "execution_limit_exceeded", report.Diagnostics[0].Code)
		assert.NotEmpty(t, report.Profile)
	})
}

func TestCLITestProfileJSONAndText(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "handler.lua")
	source := strings.Join([]string{
		"return function(n)",
		"	local sum = 0",
		"	for i = 1, n do",
		"		sum = sum + i",
		"	end",
		"	return sum",
		"end",
	}, "\n")
	require.NoError(t, os.WriteFile(scriptPath, []byte(source), 0o600))

	casesPath := filepath.Join(dir, "cases.json")
	casesJSON := `{"cases":[{"name":"sum_ten","args":[10],"returns":[55]}]}`
	require.NoError(t, os.WriteFile(casesPath, []byte(casesJSON), 0o600))

	t.Run("json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(
			[]string{"test", "--profile", "--json", "--cases", casesPath, scriptPath},
			strings.NewReader(""),
			&stdout,
			&stderr,
		)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr.String())

		var report commandReport
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.True(t, report.OK)
		require.Len(t, report.Cases, 1)
		assert.NotEmpty(t, report.Cases[0].Profile)
		assert.Positive(t, report.Cases[0].Profile[0].ExecutionUnits)
	})

	t.Run("text", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(
			[]string{"test", "--profile", "--cases", casesPath, scriptPath},
			strings.NewReader(""),
			&stdout,
			&stderr,
		)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr.String())

		out := stdout.String()
		assert.Contains(t, out, "PASS sum_ten")
		assert.Contains(t, out, "SOURCE:LINE")
		assert.Contains(t, out, "EXEC_UNITS")
	})
}
