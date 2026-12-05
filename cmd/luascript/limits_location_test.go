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

func TestCLILimitErrorDiagnosticsIncludeLocation(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "runaway.lua")
	source := strings.Join([]string{
		"local total = 0",
		"local function spin()",
		"	while true do",
		"		total = total + 1",
		"	end",
		"end",
		"spin()",
	}, "\n")
	require.NoError(t, os.WriteFile(scriptPath, []byte(source), 0o600))

	var stdout, stderr bytes.Buffer
	code := runCLI(
		[]string{"run", "--json", "--max-execution-units", "500", scriptPath},
		strings.NewReader(""),
		&stdout,
		&stderr,
	)
	assert.Equal(t, 1, code)
	assert.Empty(t, stderr.String())

	var report commandReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	assert.False(t, report.OK)
	require.Len(t, report.Diagnostics, 1)
	diag := report.Diagnostics[0]
	assert.Equal(t, "execution_limit_exceeded", diag.Code)
	assert.Contains(t, diag.File, "runaway.lua")
	assert.True(t, diag.Line >= 3 && diag.Line <= 5, "expected line in loop (3..5), got %d", diag.Line)
	assert.Contains(t, diag.Traceback, "in function spin")
}
