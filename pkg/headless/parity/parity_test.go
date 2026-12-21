package parity_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/headless/parity"
	"github.com/cafecito-games/luascript/pkg/lsp"
)

var (
	update = flag.Bool("update", false, "rewrite each fixture's expected result from the Go interface")
	binary = flag.String("luascript", "", "path of a luascript binary to replay the fixtures through as well")
)

func publishedCases(t testing.TB) []*parity.Case {
	t.Helper()
	cases, err := parity.LoadAll(parity.Published(), parity.PublishedVersion)
	require.NoError(t, err)
	require.NotEmpty(t, cases)
	return cases
}

// Every published fixture holds what the Go API and a language server of
// this process return, and what the binary named by -luascript returns from
// its subcommands and from `lsp` over its pipes.
func TestPublishedFixturesAgreeAcrossInterfaces(t *testing.T) {
	interfaces := []parity.Interface{parity.Go(), parity.Server(lsp.Options{})}
	if *binary != "" {
		path, err := filepath.Abs(*binary)
		require.NoError(t, err)
		interfaces = append(interfaces, parity.CommandLine(parity.Binary(path)), parity.StdioServer(parity.Binary(path)))
	}
	for _, fixture := range publishedCases(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			if *update {
				rewriteExpected(t, fixture)
			}
			require.NoError(t, parity.Verify(fixture, interfaces...))
		})
	}
}

// rewriteExpected stores the answer of the Go interface as the fixture's
// expected result, indented for review.
func rewriteExpected(t *testing.T, fixture *parity.Case) {
	t.Helper()
	answer, err := parity.Go().Answer(fixture)
	require.NoError(t, err)
	var indented bytes.Buffer
	require.NoError(t, json.Indent(&indented, answer, "", "  "))
	indented.WriteByte('\n')
	path := filepath.Join("fixtures", parity.PublishedVersion, fixture.Name, "expected.json")
	require.NoError(t, os.WriteFile(path, indented.Bytes(), 0o644))
	fixture.Expected = indented.Bytes()
}

func TestRepeatedAnswersAreIdentical(t *testing.T) {
	for _, fixture := range publishedCases(t) {
		for _, asked := range []parity.Interface{parity.Go(), parity.Server(lsp.Options{})} {
			first, err := asked.Answer(fixture)
			require.NoError(t, err)
			second, err := asked.Answer(fixture)
			require.NoError(t, err)
			assert.Equal(t, string(first), string(second), "%s through %s", fixture.Name, asked.Name())
		}
	}
}
