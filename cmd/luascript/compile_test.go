package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
)

func TestCompileAndRunBinaryChunk(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "math.lua")
	chunkPath := filepath.Join(dir, "math.luac")
	require.NoError(t, os.WriteFile(scriptPath, []byte(`return 6 * 7, "ok"`), 0o600))

	compileRes := invokeJSON(t, "", "compile", scriptPath, "-o", chunkPath)
	require.Zero(t, compileRes.code)
	assert.True(t, compileRes.OK)
	assert.Equal(t, "compile", compileRes.Command)
	require.NotNil(t, compileRes.Source)
	assert.Equal(t, scriptPath, compileRes.Source.File)
	require.NotNil(t, compileRes.Output)
	assert.Equal(t, chunkPath, compileRes.Output.File)
	assert.Positive(t, compileRes.Output.Bytes)

	runPlain := invokeCLI("", "run", chunkPath)
	require.Zero(t, runPlain.code)
	assert.Equal(t, "42\nok\n", runPlain.stdout)
	assert.Empty(t, runPlain.stderr)

	runJSON := invokeJSON(t, "", "run", chunkPath)
	require.Zero(t, runJSON.code)
	assert.True(t, runJSON.OK)
	require.NotNil(t, runJSON.Returns)
	assert.Equal(t, []encodedValue{
		{Type: "integer", Value: "42"},
		{Type: "string", Value: "ok"},
	}, *runJSON.Returns)

	// Stdin binary chunk auto-detection.
	rawChunk, err := os.ReadFile(chunkPath)
	require.NoError(t, err)
	var stdout, stderr bytes.Buffer
	exitCode := runCLI([]string{"run", "-"}, bytes.NewReader(rawChunk), &stdout, &stderr)
	require.Zero(t, exitCode)
	assert.Equal(t, "42\nok\n", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestCompileAndTestBinaryChunk(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "fn.lua")
	chunkPath := filepath.Join(dir, "fn.luac")
	casesPath := filepath.Join(dir, "cases.json")

	require.NoError(t, os.WriteFile(scriptPath, []byte(`return function(a, b) return a + b end`), 0o600))
	require.NoError(t, os.WriteFile(casesPath, []byte(`{
		"cases": [
			{"name": "adds", "args": [10, 32], "returns": [42]}
		]
	}`), 0o600))

	compilePlain := invokeCLI("", "compile", scriptPath, "-o", chunkPath)
	require.Zero(t, compilePlain.code)
	assert.Empty(t, compilePlain.stderr)

	testRes := invokeJSON(t, "", "test", chunkPath, "--cases", casesPath)
	require.Zero(t, testRes.code)
	assert.True(t, testRes.OK)
	require.Len(t, testRes.Cases, 1)
	assert.True(t, testRes.Cases[0].OK)
}

func TestCompileErrorsAndCorruptChunkDiagnostics(t *testing.T) {
	missingOutput := invokeJSON(t, "", "compile", "-e", "return 1")
	require.Equal(t, 2, missingOutput.code)
	assert.False(t, missingOutput.OK)
	require.Len(t, missingOutput.Diagnostics, 1)
	assert.Equal(t, "usage", missingOutput.Diagnostics[0].Code)

	dir := t.TempDir()
	chunkPath := filepath.Join(dir, "bad.luac")
	compileRes := invokeCLI("", "compile", "-e", "return 1", "-o", chunkPath)
	require.Zero(t, compileRes.code)

	raw, err := os.ReadFile(chunkPath)
	require.NoError(t, err)

	// Corrupt checksum -> invalid_chunk.
	corrupt := append([]byte(nil), raw...)
	corrupt[len(corrupt)-1] ^= 0xff
	require.NoError(t, os.WriteFile(chunkPath, corrupt, 0o600))
	badCRC := invokeCLI("", "run", "--json", chunkPath)
	require.Equal(t, 1, badCRC.code)
	var badCRCReport commandReport
	require.NoError(t, json.Unmarshal([]byte(badCRC.stdout), &badCRCReport))
	require.Len(t, badCRCReport.Diagnostics, 1)
	assert.Equal(t, "invalid_chunk", badCRCReport.Diagnostics[0].Code)

	// Version mismatch -> unsupported_chunk_version.
	wrongVer := append([]byte(nil), raw...)
	binary.BigEndian.PutUint16(wrongVer[6:8], code.BinaryCompilerVersion+1)
	require.NoError(t, os.WriteFile(chunkPath, wrongVer, 0o600))
	badVer := invokeCLI("", "run", "--json", chunkPath)
	require.Equal(t, 1, badVer.code)
	var badVerReport commandReport
	require.NoError(t, json.Unmarshal([]byte(badVer.stdout), &badVerReport))
	require.Len(t, badVerReport.Diagnostics, 1)
	assert.Equal(t, "unsupported_chunk_version", badVerReport.Diagnostics[0].Code)
}
