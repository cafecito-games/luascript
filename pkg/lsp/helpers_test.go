package lsp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const (
	wolfURI = "uzirworld-script:/wolf-hunt"
	bearURI = "uzirworld-script:/bear-hunt"
)

// examples is resolved before any test changes the working directory.
var examples = func() string {
	directory, err := filepath.Abs("../analysis/examples")
	if err != nil {
		panic(err)
	}
	return directory
}()

func exampleProfile(t testing.TB) *analysis.ValidatedProfile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(examples, "profile.json"))
	require.NoError(t, err)
	profile, err := analysis.LoadProfile(data)
	require.NoError(t, err)
	return profile
}

func exampleContextJSON(t testing.TB) json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(examples, "context.json"))
	require.NoError(t, err)
	return data
}

// withoutItems is the example context with an empty items set.
func withoutItems(t testing.TB) json.RawMessage {
	t.Helper()
	var document map[string]any
	require.NoError(t, json.Unmarshal(exampleContextJSON(t), &document))
	document["symbols"].(map[string]any)["items"] = []any{}
	encoded, err := json.Marshal(document)
	require.NoError(t, err)
	return encoded
}

// optionHook wraps body in the on_option_chosen entry of the example profile.
func optionHook(body string) string {
	return "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\n" + body + "\nend\nreturn npc"
}

// clean is a chunk the example profile has nothing to say about.
const clean = "local npc = {}\nreturn npc"

const takePelt = "ctx.player.bag:take(items.pelt, 1)\nreturn pages.thanks"

// immediate are limits that publish diagnostics without a delay.
func immediate() lsp.Limits {
	return lsp.Limits{DiagnosticDelay: -1}
}

func exampleOptions(t testing.TB) lsp.Options {
	return lsp.Options{Profile: exampleProfile(t), Limits: immediate()}
}

func newServer(t testing.TB, options lsp.Options) *lsp.Server {
	t.Helper()
	server, err := lsp.NewServer(options)
	require.NoError(t, err)
	return server
}

// start serves one session and ends it with the test if the test did not.
func start(t testing.TB, server *lsp.Server) *lsptest.Session {
	t.Helper()
	session := lsptest.Start(server)
	t.Cleanup(func() { _ = session.Abort() })
	return session
}

// snippetClient announces every capability the queries negotiate.
func snippetClient(defaultContext json.RawMessage) map[string]any {
	params := map[string]any{
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"completion": map[string]any{"completionItem": map[string]any{
					"snippetSupport": true, "documentationFormat": []string{"markdown", "plaintext"},
				}},
				"hover": map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"signatureHelp": map[string]any{"signatureInformation": map[string]any{
					"documentationFormat":  []string{"markdown", "plaintext"},
					"parameterInformation": map[string]any{"labelOffsetSupport": true},
				}},
				"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
	}
	if defaultContext != nil {
		params["initializationOptions"] = map[string]any{"defaultContext": defaultContext}
	}
	return params
}

// startExample serves the example profile to a snippet client whose default
// context is the example context.
func startExample(t testing.TB) *lsptest.Session {
	t.Helper()
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	return session
}

// cursor removes the ▮ marker from source and returns the protocol position
// it stood at.
func cursor(t testing.TB, uri, marked string) (source string, position map[string]any) {
	t.Helper()
	before, after, found := strings.Cut(marked, "▮")
	require.True(t, found, "the source needs a cursor marker")
	line := strings.Count(before, "\n")
	lineStart := strings.LastIndex(before, "\n") + 1
	character := len(utf16.Encode([]rune(before[lineStart:])))
	return before + after, lsptest.Position(uri, line, character)
}

func diagnosticCodes(t testing.TB, published lsptest.Published) []string {
	t.Helper()
	codes := make([]string, len(published.Diagnostics))
	for index, raw := range published.Diagnostics {
		var diagnostic struct {
			Code string `json:"code"`
		}
		require.NoError(t, json.Unmarshal(raw, &diagnostic))
		codes[index] = diagnostic.Code
	}
	return codes
}

func completionLabels(t testing.TB, result json.RawMessage) []string {
	t.Helper()
	var list struct {
		Items []struct {
			Label string `json:"label"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(result, &list))
	labels := make([]string, len(list.Items))
	for index, item := range list.Items {
		labels[index] = item.Label
	}
	return labels
}

func responseError(t testing.TB, err error) *lsptest.Error {
	t.Helper()
	var failure *lsptest.Error
	require.ErrorAs(t, err, &failure)
	return failure
}

// publications returns the publications for a URI among everything a
// session received, in arrival order.
func publications(t testing.TB, messages []lsptest.Message, uri string) []lsptest.Published {
	t.Helper()
	var found []lsptest.Published
	for _, message := range messages {
		if message.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var published lsptest.Published
		require.NoError(t, json.Unmarshal(message.Params, &published))
		if published.URI == uri {
			found = append(found, published)
		}
	}
	return found
}
