package analysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// corpusExpectation describes why one invalid corpus document is rejected.
// SchemaRejects is false for defects a JSON Schema cannot express, such as
// duplicate keys or references between declarations.
type corpusExpectation struct {
	Path          string `json:"path"`
	Reason        string `json:"reason"`
	SchemaRejects bool   `json:"schema_rejects"`
}

func readFile(t *testing.T, elements ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(elements...))
	require.NoError(t, err)
	return data
}

func corpusFiles(t *testing.T, kind, validity string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join("testdata", kind, validity, "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, matches)
	sort.Strings(matches)
	return matches
}

// invalidCorpus pairs every invalid document with its expectation and fails
// when either side is missing, so a new document cannot go unchecked.
func invalidCorpus(t *testing.T, kind string) map[string]corpusExpectation {
	t.Helper()
	var expectations map[string]corpusExpectation
	require.NoError(t, json.Unmarshal(readFile(t, "testdata", kind, "invalid-expectations.json"), &expectations))
	files := corpusFiles(t, kind, "invalid")
	require.Len(t, files, len(expectations))
	for _, file := range files {
		require.Contains(t, expectations, filepath.Base(file))
	}
	return expectations
}

func exampleProfile(t *testing.T) *ValidatedProfile {
	t.Helper()
	profile, err := LoadProfile(readFile(t, "examples", "profile.json"))
	require.NoError(t, err)
	return profile
}

func requireValidationError(t *testing.T, err error, document, path, reason string) {
	t.Helper()
	var failure *ValidationError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, document, failure.Document)
	assert.Equal(t, path, failure.Path)
	assert.Contains(t, failure.Reason, reason)
	assert.True(t, strings.HasPrefix(err.Error(), document+": "+path+": "), err.Error())
}

func TestValidProfileCorpusRoundTrips(t *testing.T) {
	files := append(corpusFiles(t, "profile", "valid"), filepath.Join("examples", "profile.json"))
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			source := readFile(t, file)
			validated, err := LoadProfile(source)
			require.NoError(t, err)

			encoded, err := json.Marshal(validated.Profile())
			require.NoError(t, err)
			reloaded, err := LoadProfile(encoded)
			require.NoError(t, err)

			again, err := json.Marshal(reloaded.Profile())
			require.NoError(t, err)
			assert.Equal(t, string(encoded), string(again), "encoding must be deterministic")
		})
	}
}

func TestInvalidProfileCorpusIsRejectedWithPathAndReason(t *testing.T) {
	for name, expectation := range invalidCorpus(t, "profile") {
		t.Run(name, func(t *testing.T) {
			source := readFile(t, "testdata", "profile", "invalid", name)
			validated, err := LoadProfile(source)
			assert.Nil(t, validated, "a rejected profile must yield no profile")
			requireValidationError(t, err, "profile", expectation.Path, expectation.Reason)

			_, repeated := LoadProfile(source)
			assert.Equal(t, err, repeated, "rejection must be deterministic")
		})
	}
}

func TestValidContextCorpusRoundTrips(t *testing.T) {
	profile := exampleProfile(t)
	files := append(corpusFiles(t, "context", "valid"), filepath.Join("examples", "context.json"))
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			validated, err := profile.LoadContext(readFile(t, file))
			require.NoError(t, err)

			encoded, err := json.Marshal(validated.Context())
			require.NoError(t, err)
			reloaded, err := profile.LoadContext(encoded)
			require.NoError(t, err)
			assert.True(t, validated.Equal(reloaded))
		})
	}
}

func TestInvalidContextCorpusIsRejectedWithPathAndReason(t *testing.T) {
	profile := exampleProfile(t)
	for name, expectation := range invalidCorpus(t, "context") {
		t.Run(name, func(t *testing.T) {
			source := readFile(t, "testdata", "context", "invalid", name)
			validated, err := profile.LoadContext(source)
			assert.Nil(t, validated, "a rejected context must yield no context")
			requireValidationError(t, err, "context", expectation.Path, expectation.Reason)

			_, repeated := profile.LoadContext(source)
			assert.Equal(t, err, repeated, "rejection must be deterministic")
		})
	}
}
