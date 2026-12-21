package analysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedCorpus(f *testing.F, kind string) {
	f.Helper()
	patterns := []string{
		filepath.Join("testdata", kind, "valid", "*.json"),
		filepath.Join("testdata", kind, "invalid", "*.json"),
		filepath.Join("examples", "*.json"),
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		require.NoError(f, err)
		for _, match := range matches {
			f.Add(readFileBytes(f, match))
		}
	}
}

func readFileBytes(f *testing.F, path string) []byte {
	f.Helper()
	data, err := os.ReadFile(path)
	require.NoError(f, err)
	return data
}

// FuzzLoadProfile checks that arbitrary input is either rejected with a
// located reason or accepted as a profile whose encoding loads back unchanged.
func FuzzLoadProfile(f *testing.F) {
	seedCorpus(f, "profile")
	f.Fuzz(func(t *testing.T, data []byte) {
		validated, err := LoadProfile(data)
		if err != nil {
			var failure *ValidationError
			require.ErrorAs(t, err, &failure)
			assert.NotEmpty(t, failure.Path)
			assert.NotEmpty(t, failure.Reason)
			assert.Nil(t, validated)
			return
		}
		encoded, err := json.Marshal(validated.Profile())
		require.NoError(t, err)
		reloaded, err := LoadProfile(encoded)
		require.NoError(t, err)
		again, err := json.Marshal(reloaded.Profile())
		require.NoError(t, err)
		assert.Equal(t, string(encoded), string(again))
	})
}

// FuzzLoadContext is the document context counterpart of FuzzLoadProfile.
func FuzzLoadContext(f *testing.F) {
	seedCorpus(f, "context")
	profile, err := LoadProfile(readFileBytes(f, filepath.Join("examples", "profile.json")))
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, data []byte) {
		validated, err := profile.LoadContext(data)
		if err != nil {
			var failure *ValidationError
			require.ErrorAs(t, err, &failure)
			assert.NotEmpty(t, failure.Path)
			assert.NotEmpty(t, failure.Reason)
			assert.Nil(t, validated)
			return
		}
		encoded, err := json.Marshal(validated.Context())
		require.NoError(t, err)
		reloaded, err := profile.LoadContext(encoded)
		require.NoError(t, err)
		assert.True(t, validated.Equal(reloaded))
	})
}
