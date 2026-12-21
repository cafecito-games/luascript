package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/headless/parity"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// inProcess runs the command line of this package without a process.
func inProcess(arguments []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	return runCLI(arguments, stdin, stdout, stderr), nil
}

func publishedFixtures(t testing.TB) []*parity.Case {
	t.Helper()
	cases, err := parity.LoadAll(parity.Published(), parity.PublishedVersion)
	require.NoError(t, err)
	return cases
}

func publishedFixture(t testing.TB, name string) *parity.Case {
	t.Helper()
	for _, fixture := range publishedFixtures(t) {
		if fixture.Name == name {
			return fixture
		}
	}
	require.Failf(t, "no fixture", "%s is not published", name)
	return nil
}

// writeFixtureInputs stores a fixture's profile and context as the files
// the command line reads.
func writeFixtureInputs(t testing.TB, fixture *parity.Case) (profilePath, contextPath string) {
	t.Helper()
	directory := t.TempDir()
	profilePath = filepath.Join(directory, "profile.json")
	contextPath = filepath.Join(directory, "context.json")
	require.NoError(t, os.WriteFile(profilePath, fixture.Profile, 0o600))
	require.NoError(t, os.WriteFile(contextPath, fixture.Context, 0o600))
	return profilePath, contextPath
}

// The Go API, the subcommands and `luascript lsp` answer every published
// fixture with the expected value, and with the same bytes as each other.
func TestPublishedFixturesAgreeAcrossGoCommandLineAndStdioServer(t *testing.T) {
	interfaces := []parity.Interface{parity.Go(), parity.CommandLine(inProcess), parity.StdioServer(inProcess)}
	rows := map[string]bool{}
	for _, fixture := range publishedFixtures(t) {
		rows[fixture.Name] = true
		t.Run(fixture.Name, func(t *testing.T) {
			require.NoError(t, parity.Verify(fixture, interfaces...))
			var answers []string
			for _, asked := range interfaces {
				answer, err := asked.Answer(fixture)
				require.NoError(t, err, asked.Name())
				answers = append(answers, string(answer))
			}
			assert.Equal(t, answers[0], answers[1], "the command line and the Go API encode differently")
			assert.Equal(t, answers[0], answers[2], "the language server and the Go API encode differently")
		})
	}
	// Every adoption row of the contract, a typo, a context change,
	// incomplete input and an emoji before the cursor are all published.
	for _, name := range []string{
		"advance-offered-at-level-3", "advance-absent-at-level-2", "advance-call-unavailable-at-level-2",
		"take-first-argument-completion", "take-first-argument-signature", "take-count-after-comma-signature",
		"return-ranks-pages-first", "option-equality-ranks-options-first",
		"player-members-with-missing-end", "missing-end-compile-error",
		"helper-forbidden-effect",
		"items-declared-no-diagnostics", "items-emptied-unknown-symbol",
		"excluded-globals-completion", "excluded-math-members-completion", "excluded-builtins-diagnosed",
		"symbol-typo-suggestion",
		"emoji-before-cursor-completion", "emoji-before-cursor-crlf-hover", "emoji-before-diagnostic-crlf",
		"entry-snippets-at-end-of-file", "keyword-hover-null", "outside-call-signature-null",
		"default-profile-string-members", "default-profile-unknown-global",
		"semantic-tokens-every-type", "semantic-tokens-utf16-multiline-crlf", "semantic-tokens-missing-end",
		"document-symbols-entries-and-locals", "document-symbols-missing-end",
		"definition-shadowed-local", "definition-upvalue", "definition-host-global-null",
		"references-outer-local", "references-with-declaration", "references-symbol-at-cursor",
		"highlight-reads-and-writes", "rename-outer-local", "rename-after-emoji-crlf",
		"symbol-references-items-pelt", "symbol-references-quests-pelt", "symbol-references-undeclared-label",
		"symbol-at-position-quoted-alias", "symbol-at-position-undeclared-label",
		"symbol-at-position-constant", "symbol-at-position-dynamic-key-null",
		"code-action-symbol-typo", "code-action-emoji-before-typo-crlf", "code-action-typo-without-suggestion",
		"code-action-cursor-off-the-typo", "code-action-missing-entry",
		"code-action-missing-entries-after-emoji-crlf", "code-action-missing-entry-two-returns",
		"folding-ranges-blocks-tables-comments", "folding-ranges-missing-end",
		"selection-ranges-nested", "selection-ranges-after-emoji-crlf",
		"inlay-hints-host-and-local-calls", "inlay-hints-in-range-after-emoji-crlf", "inlay-hints-mixed-host-types-and-parameters",
		"format-indents-with-tabs", "format-two-spaces-crlf-keeps-strings-and-comments",
		"format-already-formatted", "format-missing-end-no-edits",
		"format-range-two-lines", "format-range-from-marker-to-end",
		"format-ranges-disjoint-after-emoji-crlf", "format-ranges-empty",
		"format-on-type-inserts-end-after-function", "format-on-type-end-already-there",
		"format-on-type-nested-then-spaces-crlf", "format-on-type-inside-long-comment",
		"format-on-type-inside-long-string", "format-on-type-malformed-source", "format-on-type-other-character",
	} {
		assert.True(t, rows[name], "fixture %s is not published", name)
	}
}

// The fixtures hold what the contract's adoption table promises, so a
// regenerated golden file cannot quietly record a regression.
func TestPublishedFixturesHoldTheAdoptionRows(t *testing.T) {
	labels := func(name string) []string {
		var list struct {
			Items []struct {
				Label        string `json:"label"`
				LabelDetails struct {
					Description string `json:"description"`
				} `json:"labelDetails"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(publishedFixture(t, name).Expected, &list))
		found := make([]string, len(list.Items))
		for index, item := range list.Items {
			found[index] = item.Label
			if item.LabelDetails.Description != "" && index == 0 {
				found[index] += " (" + item.LabelDetails.Description + ")"
			}
		}
		return found
	}
	codes := func(name string) []string {
		var diagnostics []struct {
			Code string `json:"code"`
			Data struct {
				Entry      string `json:"entry"`
				Suggestion string `json:"suggestion"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(publishedFixture(t, name).Expected, &diagnostics))
		found := make([]string, len(diagnostics))
		for index, diagnostic := range diagnostics {
			found[index] = strings.TrimSpace(string(diagnostic.Code) + " " + diagnostic.Data.Entry + diagnostic.Data.Suggestion)
		}
		return found
	}
	activeParameter := func(name string) int {
		var help struct {
			ActiveParameter int `json:"activeParameter"`
		}
		require.NoError(t, json.Unmarshal(publishedFixture(t, name).Expected, &help))
		return help.ActiveParameter
	}

	assert.Equal(t, []string{"advance"}, labels("advance-offered-at-level-3"))
	assert.Empty(t, labels("advance-absent-at-level-2"))
	assert.Equal(t, []string{"unavailable"}, codes("advance-call-unavailable-at-level-2"))
	assert.Equal(t, "items.pelt (Wolf Pelt)", labels("take-first-argument-completion")[0])
	assert.Equal(t, 0, activeParameter("take-first-argument-signature"))
	assert.Equal(t, 1, activeParameter("take-count-after-comma-signature"))
	assert.Equal(t, []string{"pages.end_conversation", "pages.thanks"}, labels("return-ranks-pages-first")[:2])
	assert.Equal(t, "options.hand_over", labels("option-equality-ranks-options-first")[0])
	assert.Equal(t, []string{"bag (Bag)"}, labels("player-members-with-missing-end"))
	assert.Equal(t, []string{"compile-error"}, codes("missing-end-compile-error"))
	assert.Equal(t, []string{"forbidden-effect on_notice"}, codes("helper-forbidden-effect"))
	assert.Empty(t, codes("items-declared-no-diagnostics"))
	assert.Equal(t, []string{"unknown-symbol"}, codes("items-emptied-unknown-symbol"))
	assert.Equal(t, []string{"unknown-symbol pelt"}, codes("symbol-typo-suggestion"))
	assert.Equal(t, []string{"unavailable", "unavailable"}, codes("excluded-builtins-diagnosed"))
	globals := labels("excluded-globals-completion")
	assert.Contains(t, globals, "math")
	assert.NotContains(t, globals, "coroutine")
	members := labels("excluded-math-members-completion")
	assert.Contains(t, members, "floor")
	assert.NotContains(t, members, "random")
	assert.NotContains(t, members, "randomseed")
	assert.Equal(t, "null", strings.TrimSpace(string(publishedFixture(t, "keyword-hover-null").Expected)))
	assert.Equal(t, "null", strings.TrimSpace(string(publishedFixture(t, "outside-call-signature-null").Expected)))

	// The exclusions narrow the editor's view only: describe still lists
	// what the runtime provides.
	described := invokeJSON(t, "", "describe")
	require.NotNil(t, described.Capabilities)
	assert.Contains(t, described.stdout, `"coroutine"`)
	assert.Contains(t, described.stdout, `"random"`)

	// The adoption fixtures use the profile and context the contract
	// publishes, not a variant of them.
	example, err := os.ReadFile(exampleProfilePath)
	require.NoError(t, err)
	assert.Equal(t, string(example), string(publishedFixture(t, "advance-offered-at-level-3").Profile))
	assert.Equal(t, string(exampleContext), string(publishedFixture(t, "advance-offered-at-level-3").Context))
}

// Replacing the context of one open document changes that document's
// diagnostics without a text edit and leaves the other document's alone,
// and each ends up with exactly what `diagnose` prints for its context.
func TestContextChangeMatchesDiagnoseForEachDocument(t *testing.T) {
	declared := publishedFixture(t, "items-declared-no-diagnostics")
	emptied := publishedFixture(t, "items-emptied-unknown-symbol")
	require.Equal(t, string(declared.Source), string(emptied.Source))
	require.Equal(t, string(declared.Profile), string(emptied.Profile))
	profilePath, _ := writeFixtureInputs(t, declared)

	const changedURI, keptURI = "uzirworld-script:/wolf-hunt", "uzirworld-script:/bear-hunt"
	open := func(uri string) map[string]any {
		return openHook(uri, string(declared.Source))
	}
	push := func(uri string, documentContext []byte) map[string]any {
		return lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": uri, "context": json.RawMessage(documentContext)})
	}
	messages, result := serveCLI(t, transcript(t,
		lsptest.RequestMessage(1, "initialize", map[string]any{"capabilities": headless.ClientCapabilities()}),
		lsptest.NotificationMessage("initialized", map[string]any{}),
		open(changedURI), open(keptURI),
		push(changedURI, declared.Context), push(keptURI, declared.Context),
		push(changedURI, emptied.Context),
		lsptest.RequestMessage(2, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
	), "--profile", profilePath)
	require.Zero(t, result.code, result.stderr)

	final := map[string]string{}
	for _, message := range messages {
		if message.Method != headless.MethodPublishDiagnostics {
			continue
		}
		var publication struct {
			URI         string          `json:"uri"`
			Version     int             `json:"version"`
			Diagnostics json.RawMessage `json:"diagnostics"`
		}
		require.NoError(t, json.Unmarshal(message.Params, &publication))
		assert.Equal(t, 1, publication.Version, "the text was never edited")
		final[publication.URI] = string(publication.Diagnostics)
	}

	diagnose := func(fixture *parity.Case) string {
		profilePath, contextPath := writeFixtureInputs(t, fixture)
		result := invokeCLI(string(fixture.Source), "diagnose", "--json", "--profile", profilePath, "--context", contextPath, "-")
		require.Zero(t, result.code, result.stderr)
		return strings.TrimSuffix(result.stdout, "\n")
	}
	assert.Equal(t, diagnose(emptied), final[changedURI])
	assert.Contains(t, final[changedURI], `"unknown-symbol"`)
	assert.Equal(t, diagnose(declared), final[keptURI])
	assert.Equal(t, "[]", final[keptURI])
}

// The binary a user installs answers the fixtures and the recorded sessions
// from separate processes exactly as the code does in this one. It is a
// release build for this machine, or the binary named by -luascript.
func TestBuiltBinaryReplaysThePublishedFixtures(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the command line")
	}
	binary, _ := nativeBinary(t)

	launch := parity.Binary(binary)
	for _, fixture := range publishedFixtures(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, parity.Verify(fixture, parity.CommandLine(launch), parity.StdioServer(launch)))
		})
	}
	for _, recorded := range loadRecordings(t) {
		t.Run("session "+recorded.name, func(t *testing.T) {
			t.Parallel()
			for range 3 {
				recorded.verify(t, recorded.replay(t, launch, recorded.input(false)), false)
				recorded.verify(t, recorded.replay(t, launch, recorded.input(true)), true)
			}
		})
	}

	// A process reports each outcome in its exit status.
	var stdout, stderr bytes.Buffer
	code, err := launch([]string{"hover", "--offset", "0", "-"}, strings.NewReader("return 1"), &stdout, &stderr)
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "null\n", stdout.String())
	code, err = launch([]string{"hover", "--offset", "9", "-"}, strings.NewReader("return 1"), io.Discard, io.Discard)
	require.NoError(t, err)
	assert.Equal(t, 2, code)
	code, err = launch([]string{"diagnose", filepath.Join(t.TempDir(), "missing.lua")}, strings.NewReader(""), io.Discard, io.Discard)
	require.NoError(t, err)
	assert.Equal(t, 1, code)
}

func TestQueriesReadAPathOrStdinAlike(t *testing.T) {
	fixture := publishedFixture(t, "take-hover")
	profilePath, contextPath := writeFixtureInputs(t, fixture)
	sourcePath := filepath.Join(t.TempDir(), "hook.lua")
	require.NoError(t, os.WriteFile(sourcePath, fixture.Source, 0o600))
	offset := strconv.Itoa(fixture.Offset)

	fromPath := invokeCLI("", "hover", "--json", "--profile", profilePath, "--context", contextPath, "--offset", offset, sourcePath)
	require.Zero(t, fromPath.code, fromPath.stderr)
	assert.Empty(t, fromPath.stderr)
	fromStdin := invokeCLI(string(fixture.Source), "hover", "--json", "--profile", profilePath, "--context", contextPath, "--offset", offset, "-")
	require.Zero(t, fromStdin.code, fromStdin.stderr)
	assert.Equal(t, fromPath.stdout, fromStdin.stdout)

	// The result is the raw value on one line: no report around it, and
	// nothing of the transport.
	assert.True(t, strings.HasSuffix(fromPath.stdout, "}\n"))
	assert.Equal(t, 1, strings.Count(fromPath.stdout, "\n"))
	assert.NotContains(t, fromPath.stdout, "schema_version")
	assert.NotContains(t, fromPath.stdout, "jsonrpc")
	equal, err := parity.Equal([]byte(fromPath.stdout), fixture.Expected)
	require.NoError(t, err)
	assert.True(t, equal)

	// Flags may follow the source, --json is optional because JSON is the
	// only output, and a repeated query prints the same bytes.
	reordered := invokeCLI("", "hover", sourcePath, "--offset="+offset, "--context", contextPath, "--profile", profilePath)
	require.Zero(t, reordered.code, reordered.stderr)
	assert.Equal(t, fromPath.stdout, reordered.stdout)
}

// A fix printed by code-actions, applied to the source as a client applies
// it, leaves nothing for diagnose to report at that place.
func TestCodeActionsPrintEditsThatResolveTheirDiagnostics(t *testing.T) {
	type printedAction struct {
		Title       string            `json:"title"`
		Kind        string            `json:"kind"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
		Edit        struct {
			Changes map[string][]analysis.TextEdit `json:"changes"`
		} `json:"edit"`
	}
	for _, name := range []string{"code-action-symbol-typo", "code-action-emoji-before-typo-crlf", "code-action-missing-entry", "code-action-missing-entries-after-emoji-crlf"} {
		t.Run(name, func(t *testing.T) {
			fixture := publishedFixture(t, name)
			profilePath, contextPath := writeFixtureInputs(t, fixture)
			source := string(fixture.Source)
			shared := []string{"--profile", profilePath, "--context", contextPath, "-"}

			before := invokeCLI(source, append([]string{"diagnose"}, shared...)...)
			require.Zero(t, before.code, before.stderr)
			result := invokeCLI(source, append([]string{"code-actions", "--offset", strconv.Itoa(fixture.Offset), "--uri", "wolf:/hunt"}, shared...)...)
			require.Zero(t, result.code, result.stderr)
			var actions []printedAction
			require.NoError(t, json.Unmarshal([]byte(result.stdout), &actions))
			require.NotEmpty(t, actions)
			action := actions[0]
			assert.Equal(t, "quickfix", action.Kind)
			require.Len(t, action.Diagnostics, 1)
			target := string(action.Diagnostics[0])
			require.Contains(t, before.stdout, target, "the action names a diagnostic of the source")
			edits := action.Edit.Changes["wolf:/hunt"]
			require.Len(t, edits, 1)

			sourceMap, err := analysis.NewSourceMap(fixture.Source)
			require.NoError(t, err)
			span, err := sourceMap.RangeToSpan(edits[0].Range)
			require.NoError(t, err)
			fixed := source[:span.Start] + edits[0].NewText + source[span.End:]

			after := invokeCLI(fixed, append([]string{"diagnose"}, shared...)...)
			require.Zero(t, after.code, after.stderr)
			var data struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(action.Diagnostics[0], &data))
			assert.NotContains(t, after.stdout, `"data":`+string(data.Data), "the finding is gone")
			assert.NotContains(t, after.stdout, "compile-error")

			// The default name of the document is fixed and resolves to nothing.
			unnamed := invokeCLI(source, append([]string{"code-actions", "--offset", strconv.Itoa(fixture.Offset)}, shared...)...)
			require.Zero(t, unnamed.code, unnamed.stderr)
			assert.Equal(t, strings.ReplaceAll(result.stdout, "wolf:/hunt", headless.DefaultURI), unnamed.stdout)
		})
	}

	nothing := invokeCLI("local npc = {}\nreturn npc\n", "code-actions", "--offset", "0", "-")
	require.Zero(t, nothing.code, nothing.stderr)
	assert.Equal(t, "[]\n", nothing.stdout)
}

func TestQueriesWithoutProfileOrContextUseTheDefaults(t *testing.T) {
	source := "local text = \"wolf\"\nreturn string.upper(text)\n"

	result := invokeCLI(source, "diagnose", "-")
	require.Zero(t, result.code, result.stderr)
	assert.Equal(t, "[]\n", result.stdout)

	result = invokeCLI(source, "hover", "--offset", strconv.Itoa(strings.Index(source, "upper")), "-")
	require.Zero(t, result.code, result.stderr)
	assert.Contains(t, result.stdout, `"kind":"markdown"`)
	assert.Contains(t, result.stdout, "string.upper")

	// Without a profile nothing is excluded, so the sandbox's coroutines
	// are offered.
	result = invokeCLI("return ", "complete", "--offset", "7", "-")
	require.Zero(t, result.code, result.stderr)
	assert.Contains(t, result.stdout, `"label":"coroutine"`)

	// A context alone is validated against the default profile.
	contextPath := filepath.Join(t.TempDir(), "context.json")
	require.NoError(t, os.WriteFile(contextPath, []byte(`{"schema_version":1,"conditions":{"level":3}}`), 0o600))
	result = invokeCLI(source, "diagnose", "--context", contextPath, "-")
	require.Zero(t, result.code, result.stderr)
	assert.Equal(t, "[]\n", result.stdout)
}

func TestQueriesAcceptTheEndOfTheSourceAndRejectOtherOffsets(t *testing.T) {
	source := "local wolf = \"🐺\"\r\nreturn wolf."
	emoji := strings.Index(source, "🐺")

	atEnd := invokeCLI(source, "complete", "--offset", strconv.Itoa(len(source)), "-")
	require.Zero(t, atEnd.code, atEnd.stderr)
	assert.Contains(t, atEnd.stdout, `"items":[`)
	for _, command := range []string{"hover", "signature-help"} {
		result := invokeCLI(source, command, "--offset", strconv.Itoa(len(source)), "-")
		require.Zero(t, result.code, result.stderr)
		assert.Equal(t, "null\n", result.stdout, command)
	}
	empty := invokeCLI("", "complete", "--offset", "0", "-")
	require.Zero(t, empty.code, empty.stderr)

	rejected := []struct {
		name    string
		offset  string
		message string
	}{
		{"past the end", strconv.Itoa(len(source) + 1), "byte offset is outside the source"},
		{"negative", "-1", "byte offset is outside the source"},
		{"inside the emoji", strconv.Itoa(emoji + 1), "byte offset is inside a UTF-8 sequence"},
		{"not a number", "twelve", "invalid value"},
		{"a fraction", "1.5", "invalid value"},
		{"beyond an integer", "99999999999999999999", "invalid value"},
	}
	for _, testCase := range rejected {
		t.Run(testCase.name, func(t *testing.T) {
			for _, command := range []string{"complete", "hover", "signature-help"} {
				result := invokeCLI(source, command, "--json", "--offset", testCase.offset, "-")
				assert.Equal(t, 2, result.code, command)
				assert.Empty(t, result.stdout, command)
				assert.Contains(t, result.stderr, "luascript: "+command+": ", command)
				assert.Contains(t, result.stderr, testCase.message, command)
			}
		})
	}
}

func TestQueriesRejectInvalidUsage(t *testing.T) {
	source := "return 1\n"
	sourcePath := filepath.Join(t.TempDir(), "hook.lua")
	require.NoError(t, os.WriteFile(sourcePath, []byte(source), 0o600))
	cases := []struct {
		name      string
		arguments []string
		message   string
	}{
		{"no offset", []string{"hover", "-"}, "--offset is required"},
		{"an offset for diagnose", []string{"diagnose", "--offset", "0", "-"}, "flag provided but not defined: -offset"},
		{"no source", []string{"diagnose"}, "provide exactly one script path"},
		{"two sources", []string{"diagnose", sourcePath, sourcePath}, "provide exactly one script path"},
		{"an expression", []string{"diagnose", "-e", "return 1"}, "flag provided but not defined: -e"},
		{"an unknown flag", []string{"complete", "--offset", "0", "--snippets", "-"}, "flag provided but not defined: -snippets"},
		{"the profile on stdin", []string{"diagnose", "--profile", "-", sourcePath}, "--profile cannot read stdin"},
		{"the context on stdin", []string{"diagnose", "--context", "-", sourcePath}, "--context cannot read stdin"},
		{"an empty profile path", []string{"diagnose", "--profile=", sourcePath}, "--profile needs a file path"},
		{"an empty context path", []string{"diagnose", "--context=", sourcePath}, "--context needs a file path"},
		{"a profile flag without a value", []string{"diagnose", sourcePath, "--profile"}, "flag needs an argument: -profile"},
		{"text output", []string{"diagnose", "--json=false", "-"}, "the result is always JSON"},
		{"code actions without an offset", []string{"code-actions", "-"}, "--offset is required"},
		{"an empty document name", []string{"code-actions", "--offset", "0", "--uri=", "-"}, "--uri needs the name of the document"},
		{"an empty document name for references", []string{"references", "--offset", "0", "--uri=", "-"}, "--uri needs the name of the document"},
		{"a document name for hover", []string{"hover", "--offset", "0", "--uri", "wolf:/hunt", "-"}, "flag provided but not defined: -uri"},
		{"a document name for a highlight", []string{"highlight", "--offset", "0", "--uri", "a:b", "-"}, "flag provided but not defined: -uri"},
		{"no new name", []string{"rename", "--offset", "0", "-"}, "--new-name is required: The name to give the local"},
		{"a new name for another query", []string{"definition", "--offset", "0", "--new-name", "x", "-"}, "flag provided but not defined: -new-name"},
		{"no offset for symbol at position", []string{"symbol-at-position", "-"}, "--offset is required"},
		{"no symbol set", []string{"symbol-references", "--name", "pelt", "-"}, "--set is required"},
		{"no symbol name", []string{"symbol-references", "--set", "items", "-"}, "--name is required"},
		{"a boolean that is none", []string{"references", "--offset", "0", "--include-declaration=maybe", "-"}, "invalid boolean value"},
		{"an offset for a whole-document query", []string{"semantic-tokens", "--offset", "0", "-"}, "flag provided but not defined: -offset"},
		{"no offsets to select around", []string{"selection-ranges", "-"}, "--offsets is required"},
		{"offsets that are no numbers", []string{"selection-ranges", "--offsets", "1,two", "-"}, `"two" is not a byte offset; give integers separated by commas`},
		{"an empty offset in a list", []string{"selection-ranges", "--offsets", "1,,2", "-"}, `"" is not a byte offset`},
		{"an empty list of offsets", []string{"selection-ranges", "--offsets=", "-"}, `"" is not a byte offset`},
		{"an offset past the end in a list", []string{"selection-ranges", "--offsets", "0,99", "-"}, `argument "positions": byte offset is outside the source`},
		{"a type hint flag that is no boolean", []string{"inlay-hints", "--type-hints=maybe", "-"}, "invalid boolean value"},
		{"a range start that is no number", []string{"inlay-hints", "--start", "first", "-"}, "invalid value"},
		{"a range past the end", []string{"inlay-hints", "--end", "99", "-"}, `argument "end": byte offset is outside the source`},
		{"a range that ends first", []string{"format-range", "--start", "5", "--end", "2", "-"}, "span ends before it starts"},
		{"an offset for a format", []string{"format", "--offset", "0", "-"}, "flag provided but not defined: -offset"},
		{"spaces without a size", []string{"format", "--insert-spaces", "-"}, "a tab size of 0; it must be from 1 to 16"},
		{"too many spaces", []string{"format", "--insert-spaces", "--tab-size", "17", "-"}, "a tab size of 17; it must be from 1 to 16"},
		{"a tab size that is no number", []string{"format", "--tab-size", "wide", "-"}, "invalid value"},
		{"an on-type format without an offset", []string{"format-on-type", "-"}, "--offset is required"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := invokeCLI(source, testCase.arguments...)
			assert.Equal(t, 2, result.code)
			assert.Empty(t, result.stdout)
			assert.Contains(t, result.stderr, testCase.message)
			assert.Equal(t, 1, strings.Count(result.stderr, "\n"), result.stderr)
		})
	}
}

func TestQueriesRejectMalformedInputFiles(t *testing.T) {
	directory := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(directory, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	source := write("hook.lua", "return 1\n")
	cases := []struct {
		name      string
		arguments []string
		message   string
	}{
		{"profile that is not JSON", []string{"--profile", write("broken.json", `{"schema_version": 1,`)}, "profile: $"},
		{"profile of another version", []string{"--profile", write("future.json", `{"schema_version": 2}`)}, "$.schema_version"},
		{"profile with an unknown field", []string{"--profile", write("unknown.json", `{"schema_version": 1, "extra": true}`)}, "$.extra"},
		{"profile with an unknown exclusion", []string{"--profile", write("exclusion.json", `{"schema_version": 1, "sandbox": {"exclude": ["nothing"]}}`)}, "$.sandbox.exclude[0]"},
		{"context that is not JSON", []string{"--context", write("broken-context.json", `[`)}, "context: $"},
		{"context of an undeclared set", []string{"--profile", exampleProfilePath, "--context", write("set.json", `{"schema_version": 1, "symbols": {"monsters": []}}`)}, "$.symbols.monsters"},
		{"context for another profile", []string{"--context", write("example.json", string(exampleContext))}, "$.symbols"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := invokeCLI("", append(append([]string{"diagnose"}, testCase.arguments...), source)...)
			assert.Equal(t, 2, result.code, result.stderr)
			assert.Empty(t, result.stdout)
			assert.Contains(t, result.stderr, "luascript: diagnose: ")
			assert.Contains(t, result.stderr, testCase.message)
		})
	}

	notUTF8 := invokeCLI("return \"\xff\"", "diagnose", "-")
	assert.Equal(t, 2, notUTF8.code)
	assert.Empty(t, notUTF8.stdout)
	assert.Contains(t, notUTF8.stderr, analysis.ErrSourceNotUTF8.Error())
}

func TestQueriesReportOperationalFailuresWithExitCodeOne(t *testing.T) {
	directory := t.TempDir()
	missing := filepath.Join(directory, "missing")
	source := filepath.Join(directory, "hook.lua")
	require.NoError(t, os.WriteFile(source, []byte("return 1\n"), 0o600))

	for name, arguments := range map[string][]string{
		"source":             {"diagnose", missing},
		"profile":            {"diagnose", "--profile", missing, source},
		"context":            {"diagnose", "--context", missing, source},
		"source directory":   {"diagnose", directory},
		"profile directory":  {"diagnose", "--profile", directory, source},
		"context directory ": {"diagnose", "--context", directory, source},
	} {
		t.Run(name, func(t *testing.T) {
			result := invokeCLI("", arguments...)
			assert.Equal(t, 1, result.code, result.stderr)
			assert.Empty(t, result.stdout)
			assert.Contains(t, result.stderr, "luascript: diagnose: reading the ")
		})
	}

	var stderr strings.Builder
	code := runCLI([]string{"diagnose", "-"}, failingReader{}, io.Discard, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "reading the source <stdin>")

	stderr.Reset()
	code = runCLI([]string{"diagnose", source}, strings.NewReader(""), failingWriter{}, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "writing the result")
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("the pipe broke") }

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the pipe closed") }

// Incomplete and invalid Lua is what an editor holds most of the time. It
// is analyzed, and what is wrong with it is a finding, not a failure.
func TestQueriesAnalyzeIncompleteAndInvalidLua(t *testing.T) {
	for _, source := range []string{"local function", "return ((((", "if then else", "x = = 1\nlocal", "\"unfinished", "--[[ never closed"} {
		diagnosed := invokeCLI(source, "diagnose", "-")
		require.Zero(t, diagnosed.code, "%q: %s", source, diagnosed.stderr)
		assert.Contains(t, diagnosed.stdout, `"code":"compile-error"`, source)
		for _, command := range []string{"complete", "hover", "signature-help"} {
			result := invokeCLI(source, command, "--offset", strconv.Itoa(len(source)), "-")
			require.Zero(t, result.code, "%s %q: %s", command, source, result.stderr)
			assert.True(t, json.Valid([]byte(result.stdout)), "%s %q", command, source)
		}
	}
}

// The example profile lowers the source limit to 16384 bytes.
func TestQueriesSurfaceTheSourceLimitInsteadOfTruncating(t *testing.T) {
	source := strings.Repeat("-- padding\n", 1500)

	diagnosed := invokeCLI(source, "diagnose", "--profile", exampleProfilePath, "-")
	require.Zero(t, diagnosed.code, diagnosed.stderr)
	assert.Contains(t, diagnosed.stdout, `"code":"source-limit"`)
	assert.Contains(t, diagnosed.stdout, `"data":{"limit":16384,"actual":16500}`)
	assert.Equal(t, 1, strings.Count(diagnosed.stdout, `"code":`))

	hover := invokeCLI(source, "hover", "--profile", exampleProfilePath, "--offset", "3", "-")
	assert.Equal(t, 2, hover.code)
	assert.Empty(t, hover.stdout)
	assert.Contains(t, hover.stderr, "source is 16500 bytes, over the limit of 16384 bytes")

	// Beyond what any query reads, nothing is analyzed at all.
	previous := maxQuerySourceBytes
	maxQuerySourceBytes = 64
	t.Cleanup(func() { maxQuerySourceBytes = previous })
	atLimit := invokeCLI(strings.Repeat("-", 64), "diagnose", "-")
	assert.Zero(t, atLimit.code, atLimit.stderr)
	over := invokeCLI(strings.Repeat("-", 65), "diagnose", "-")
	assert.Equal(t, 2, over.code)
	assert.Empty(t, over.stdout)
	assert.Contains(t, over.stderr, "<stdin> is over the 64 bytes a query reads")
}

func TestQueryHelpNamesTheFlagsOfEachQuery(t *testing.T) {
	for _, query := range headless.Queries() {
		direct := invokeCLI("", query.Name, "--help")
		require.Zero(t, direct.code)
		assert.Empty(t, direct.stderr)
		assert.Contains(t, direct.stdout, "Usage: luascript "+query.Name+" ")
		assert.Contains(t, direct.stdout, query.Summary)
		assert.Contains(t, direct.stdout, "-profile string")
		assert.Contains(t, direct.stdout, "-context string")
		assert.Equal(t, query.Cursor, strings.Contains(direct.stdout, "-offset int"), query.Name)
		assert.Equal(t, query.URI, strings.Contains(direct.stdout, "-uri string"), query.Name)
		assert.Equal(t, query.URI, strings.Contains(direct.stdout, "[--uri <uri>]"), query.Name)
		for _, argument := range query.Arguments {
			assert.Contains(t, direct.stdout, "  -"+argument.Flag, query.Name)
			assert.Contains(t, direct.stdout, argument.Summary, query.Name)
		}

		viaHelp := invokeCLI("", "help", query.Name)
		require.Zero(t, viaHelp.code)
		assert.Equal(t, direct.stdout, viaHelp.stdout)

		assert.Contains(t, invokeCLI("", "--help").stdout, " | "+query.Name+" | ")
	}

	typo := invokeCLI("", "diagnos", "script.lua")
	assert.Equal(t, 2, typo.code)
	assert.Contains(t, typo.stderr, `did you mean "diagnose"?`)
}

// run and test keep --profile as the switch for execution profiling, and
// take none of the flags of the queries.
func TestRunAndTestKeepTheirProfilingFlag(t *testing.T) {
	directory := t.TempDir()
	script := filepath.Join(directory, "work.lua")
	require.NoError(t, os.WriteFile(script, []byte("local total = 0\nfor index = 1, 10 do total = total + index end\nreturn total\n"), 0o600))

	// The next operand is the script, not a profile file to read.
	profiled := invokeJSON(t, "", "run", "--profile", script)
	require.Zero(t, profiled.code)
	require.NotEmpty(t, profiled.Profile)
	assert.Equal(t, script, profiled.Source.File)
	plain := invokeJSON(t, "", "run", script)
	require.Zero(t, plain.code)
	assert.Empty(t, plain.Profile)

	handler := filepath.Join(directory, "handler.lua")
	require.NoError(t, os.WriteFile(handler, []byte("return function(count) return count + 1 end\n"), 0o600))
	cases := filepath.Join(directory, "cases.json")
	require.NoError(t, os.WriteFile(cases, []byte(`{"cases":[{"name":"adds","args":[1],"returns":[2]}]}`), 0o600))
	tested := invokeJSON(t, "", "test", "--profile", handler, "--cases", cases)
	require.Zero(t, tested.code, tested.stdout)
	require.Len(t, tested.Cases, 1)
	assert.NotEmpty(t, tested.Cases[0].Profile)

	for _, command := range []string{"run", "test", "check", "compile"} {
		for _, queryFlag := range []string{"--offset", "--context"} {
			rejected := invokeJSON(t, "", command, queryFlag, "0", script)
			assert.Equal(t, 2, rejected.code, "%s %s", command, queryFlag)
			assert.Equal(t, "usage", rejected.Diagnostics[0].Code)
		}
	}
	rejected := invokeJSON(t, "", "check", "--profile", script)
	assert.Equal(t, 2, rejected.code)
}

// The navigation queries take the document's URI and their arguments as
// flags, print the raw result, and reject what the analysis rejects as
// invalid input.
func TestNavigationQueriesTakeTheirArgumentsAsFlags(t *testing.T) {
	source := "local count = 1\nlocal function add(count) return count end\nreturn add(count), items.pelt\n"
	offset := strconv.Itoa(strings.Index(source, "count), items"))
	const uri = "uzirworld-script:/wolf-hunt"

	definition := invokeCLI(source, "definition", "--uri", uri, "--offset", offset, "-")
	require.Zero(t, definition.code, definition.stderr)
	assert.JSONEq(t, `{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}}}`, definition.stdout)

	// Without --uri the result names the document by the default name.
	unnamed := invokeCLI(source, "definition", "--offset", offset, "-")
	require.Zero(t, unnamed.code, unnamed.stderr)
	assert.Equal(t, strings.Replace(definition.stdout, uri, headless.DefaultURI, 1), unnamed.stdout)

	references := invokeCLI(source, "references", "--uri", uri, "--offset", offset, "-")
	require.Zero(t, references.code, references.stderr)
	assert.Equal(t, 1, strings.Count(references.stdout, `"uri"`))
	withDeclaration := invokeCLI(source, "references", "--uri", uri, "--offset", offset, "--include-declaration", "-")
	require.Zero(t, withDeclaration.code, withDeclaration.stderr)
	assert.Equal(t, 2, strings.Count(withDeclaration.stdout, `"uri"`))
	explicit := invokeCLI(source, "references", "-", "--include-declaration=false", "--offset", offset, "--uri="+uri)
	require.Zero(t, explicit.code, explicit.stderr)
	assert.Equal(t, references.stdout, explicit.stdout)

	highlight := invokeCLI(source, "highlight", "--offset", offset, "-")
	require.Zero(t, highlight.code, highlight.stderr)
	assert.Equal(t, 2, strings.Count(highlight.stdout, `"kind"`))

	renamed := invokeCLI(source, "rename", "--uri", uri, "--offset", offset, "--new-name", "total", "-")
	require.Zero(t, renamed.code, renamed.stderr)
	assert.JSONEq(t, `{"changes":{"uzirworld-script:/wolf-hunt":[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"total"},
		{"range":{"start":{"line":2,"character":11},"end":{"line":2,"character":16}},"newText":"total"}
	]}}`, renamed.stdout)

	symbols := invokeCLI(source, "symbol-references", "--profile", exampleProfilePath, "--uri", uri, "--set", "items", "--name", "pelt", "-")
	require.Zero(t, symbols.code, symbols.stderr)
	assert.JSONEq(t, `[{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":2,"character":25},"end":{"line":2,"character":29}}}]`, symbols.stdout)

	tokens := invokeCLI(source, "semantic-tokens", "-")
	require.Zero(t, tokens.code, tokens.stderr)
	assert.True(t, strings.HasPrefix(tokens.stdout, `{"data":[0,0,5,1,0,`), tokens.stdout)
	outline := invokeCLI(source, "document-symbols", "-")
	require.Zero(t, outline.code, outline.stderr)
	assert.Contains(t, outline.stdout, `"name":"add","detail":"(count)","kind":12`)

	for name, testCase := range map[string]struct {
		arguments []string
		message   string
	}{
		"capture":               {[]string{"rename", "--uri", uri, "--offset", offset, "--new-name", "add", "-"}, "would change what the name at line 3, column 12 refers to"},
		"a reserved word":       {[]string{"rename", "--uri", uri, "--offset", offset, "--new-name", "end", "-"}, `"end" is a reserved word`},
		"a name with a dash":    {[]string{"rename", "--uri", uri, "--offset", offset, "--new-name=-x", "-"}, `"-x" is not a valid name`},
		"something not a local": {[]string{"rename", "--uri", uri, "--offset", strconv.Itoa(strings.Index(source, "items")), "--new-name", "x", "-"}, "only locals and upvalues can be renamed"},
		"an unknown symbol set": {[]string{"symbol-references", "--uri", uri, "--set", "items", "--name", "pelt", "-"}, `unknown symbol set: "items"`},
		"an empty symbol name":  {[]string{"symbol-references", "--profile", exampleProfilePath, "--uri", uri, "--set", "items", "--name=", "-"}, "the symbol name is empty"},
	} {
		result := invokeCLI(source, testCase.arguments...)
		assert.Equal(t, 2, result.code, name)
		assert.Empty(t, result.stdout, name)
		assert.Contains(t, result.stderr, testCase.message, name)
		assert.Equal(t, 1, strings.Count(result.stderr, "\n"), result.stderr)
	}
}

// The editing queries take places as byte offsets and the style's two
// options as flags, and print edits without applying them.
func TestEditingQueriesTakePlacesAndOptionsAsFlags(t *testing.T) {
	source := "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\nif option then\nctx.player.bag:take(items.pelt,1)\nend\nend\nreturn npc\n"
	shared := []string{"--profile", exampleProfilePath, "--context", filepath.Join(filepath.Dir(exampleProfilePath), "context.json"), "-"}
	run := func(arguments ...string) string {
		t.Helper()
		result := invokeCLI(source, append(arguments, shared...)...)
		require.Zero(t, result.code, result.stderr)
		assert.Empty(t, result.stderr)
		return strings.TrimSpace(result.stdout)
	}
	take := strings.Index(source, "ctx.player.bag")
	pelt := strings.Index(source, "pelt")

	assert.JSONEq(t, `[{"startLine":1,"endLine":4},{"startLine":2,"endLine":3}]`, run("folding-ranges"))

	var selected []analysis.SelectionRange
	require.NoError(t, json.Unmarshal([]byte(run("selection-ranges", "--offsets", strconv.Itoa(pelt)+", 0")), &selected))
	require.Len(t, selected, 2)
	assert.Equal(t, analysis.Range{Start: analysis.Position{Line: 3, Character: 26}, End: analysis.Position{Line: 3, Character: 30}}, selected[0].Range)
	require.NotNil(t, selected[0].Parent)

	hints := run("inlay-hints")
	assert.JSONEq(t, `[
		{"position":{"line":3,"character":20},"label":"item:","kind":2,"paddingRight":true},
		{"position":{"line":3,"character":31},"label":"count:","kind":2,"paddingRight":true}
	]`, hints)
	assert.Equal(t, hints, run("inlay-hints", "--start", strconv.Itoa(take), "--end", strconv.Itoa(len(source))))
	assert.Equal(t, "[]", run("inlay-hints", "--end", strconv.Itoa(take)))
	assert.JSONEq(t, `[{"position":{"line":3,"character":31},"label":"count:","kind":2,"paddingRight":true}]`, run("inlay-hints", "--start", strconv.Itoa(pelt)))

	tabs := `[
		{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":0}},"newText":"\t"},
		{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":0}},"newText":"\t\t"},
		{"range":{"start":{"line":3,"character":31},"end":{"line":3,"character":31}},"newText":" "},
		{"range":{"start":{"line":4,"character":0},"end":{"line":4,"character":0}},"newText":"\t"}
	]`
	assert.JSONEq(t, tabs, run("format"))
	assert.JSONEq(t, tabs, run("format", "--tab-size", "8"), "a tab is one tab whatever its width")
	assert.JSONEq(t, strings.NewReplacer(`\t\t`, "      ", `\t`, "   ").Replace(tabs), run("format", "--insert-spaces", "--tab-size=3"))
	assert.JSONEq(t, tabs, run("format-range"), "without a range the whole source is formatted")
	assert.JSONEq(t, `[
		{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":0}},"newText":"\t\t"},
		{"range":{"start":{"line":3,"character":31},"end":{"line":3,"character":31}},"newText":" "}
	]`, run("format-range", "--start", strconv.Itoa(take), "--end", strconv.Itoa(take+3)))

	typing := "local npc = {}\nfunction npc.on_notice(ctx)\n\nreturn npc\n"
	typed := invokeCLI(typing, append([]string{"format-on-type", "--offset", strconv.Itoa(strings.Index(typing, "\nreturn")), "--insert-spaces", "--tab-size", "2"}, shared...)...)
	require.Zero(t, typed.code, typed.stderr)
	assert.JSONEq(t, `[
		{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":0}},"newText":"  "},
		{"range":{"start":{"line":3,"character":0},"end":{"line":3,"character":0}},"newText":"end\n"}
	]`, typed.stdout)
	other := invokeCLI(typing, append([]string{"format-on-type", "--offset", strconv.Itoa(strings.Index(typing, "\nreturn")), "--ch", "d"}, shared...)...)
	require.Zero(t, other.code, other.stderr)
	assert.Equal(t, "[]\n", other.stdout)

	// Source that is not complete is given no edits rather than a guess.
	incomplete := invokeCLI("do\nlocal a=1\n", "format", "-")
	require.Zero(t, incomplete.code, incomplete.stderr)
	assert.Equal(t, "[]\n", incomplete.stdout)

	usage := invokeCLI("", "format-range", "--help").stdout
	assert.Contains(t, usage, "[--start <offset>] [--end <offset>] [--insert-spaces] [--tab-size <integer>] <script.lua | ->")
	assert.Contains(t, invokeCLI("", "selection-ranges", "--help").stdout, " --offsets <offsets> <script.lua | ->")
}

func TestFormatRangesCLI(t *testing.T) {
	source := "do\r\nf( '🎵' )\r\ng( 2 )\r\nend"
	point := strings.Index(source, "g(")
	pointPair := fmt.Sprintf("%d,%d", point, point)
	single := invokeCLI(source, "format-range", "--start", strconv.Itoa(point), "--end", strconv.Itoa(point), "-")
	require.Zero(t, single.code, single.stderr)
	require.NotEqual(t, "[]\n", single.stdout)
	multi := invokeCLI(source, "format-ranges", "--offsets", pointPair, "-")
	require.Zero(t, multi.code, multi.stderr)
	assert.Equal(t, single.stdout, multi.stdout)

	for _, flags := range [][]string{nil, {"--offsets="}} {
		arguments := append([]string{"format-ranges"}, flags...)
		result := invokeCLI(source, append(arguments, "-")...)
		require.Zero(t, result.code, result.stderr)
		assert.Equal(t, "[]\n", result.stdout)
	}
	for _, testCase := range []struct {
		offsets string
		message string
	}{
		{"1", "give a start and end byte offset for every range"},
		{"0,1,3,2", "span ends before it starts"},
		{"0,1,9,9", "byte offset is inside a UTF-8 sequence"},
		{"0,1,99,99", "byte offset is outside the source"},
		{"0,,1", "is not a byte offset"},
		{strings.Repeat("0,0,", analysis.MaxFormatRanges) + "0,0", "give at most 1024 ranges"},
	} {
		result := invokeCLI(source, "format-ranges", "--offsets", testCase.offsets, "-")
		assert.Equal(t, 2, result.code)
		assert.Empty(t, result.stdout)
		assert.Contains(t, result.stderr, testCase.message)
	}
	help := invokeCLI("", "format-ranges", "--help")
	assert.Contains(t, help.stdout, "[--offsets <offsets>]")
	assert.Contains(t, help.stdout, "start,end UTF-8 byte offsets")
}
