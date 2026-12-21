package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const hookURI = "uzirworld-script:/wolf-hunt"

// exampleFiles are resolved before any test changes the working directory.
var exampleProfilePath, exampleContext = func() (string, json.RawMessage) {
	directory, err := filepath.Abs("../../pkg/analysis/examples")
	if err != nil {
		panic(err)
	}
	documentContext, err := os.ReadFile(filepath.Join(directory, "context.json"))
	if err != nil {
		panic(err)
	}
	return filepath.Join(directory, "profile.json"), documentContext
}()

// serveCLI runs `luascript lsp` over a complete transcript. Its stdout must
// hold protocol messages and nothing else.
func serveCLI(t *testing.T, transcript []byte, arguments ...string) ([]lsptest.Message, cliResult) {
	t.Helper()
	result := invokeCLI(string(transcript), append([]string{"lsp"}, arguments...)...)
	messages, err := lsptest.ReadMessages(strings.NewReader(result.stdout))
	require.NoError(t, err, "stdout holds something that is not a protocol message: %q", result.stdout)
	return messages, result
}

func transcript(t *testing.T, messages ...any) []byte {
	t.Helper()
	framed, err := lsptest.Transcript(messages...)
	require.NoError(t, err)
	return framed
}

func initializeRequest(defaultContext json.RawMessage) map[string]any {
	params := map[string]any{"capabilities": map[string]any{}}
	if defaultContext != nil {
		params["initializationOptions"] = map[string]any{"defaultContext": defaultContext}
	}
	return lsptest.RequestMessage(1, "initialize", params)
}

func openHook(uri, text string) map[string]any {
	return lsptest.NotificationMessage("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "lua", "version": 1, "text": text},
	})
}

func response(t *testing.T, messages []lsptest.Message, id string) lsptest.Message {
	t.Helper()
	for _, message := range messages {
		if message.IsResponse() && string(message.ID) == id {
			return message
		}
	}
	require.Failf(t, "no response", "id %s in %d messages", id, len(messages))
	return lsptest.Message{}
}

func TestLSPReportsTheBuildIdentityOfDescribe(t *testing.T) {
	previousVersion, previousCommit := version, commit
	version, commit = "9.8.7-test", "abc1234"
	t.Cleanup(func() { version, commit = previousVersion, previousCommit })

	described := invokeJSON(t, "", "describe")
	require.Zero(t, described.code)

	messages, result := serveCLI(t, transcript(t, initializeRequest(nil)))
	require.Zero(t, result.code, result.stderr)
	var initialized struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Experimental struct {
				LuaScript lsp.ExperimentalCapabilities `json:"luascript"`
			} `json:"experimental"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(response(t, messages, "1").Result, &initialized))
	assert.Equal(t, "luascript", initialized.ServerInfo.Name)
	assert.Equal(t, described.Capabilities.Version, initialized.ServerInfo.Version)
	assert.Equal(t, described.Capabilities.Commit, initialized.Capabilities.Experimental.LuaScript.Commit)
	assert.Equal(t, "9.8.7-test", initialized.ServerInfo.Version)
	assert.Equal(t, "abc1234", initialized.Capabilities.Experimental.LuaScript.Commit)
}

func TestLSPServesTheNamedProfile(t *testing.T) {
	source := "local npc = {}\nfunction npc.on_option_chosen(ctx, option)\nctx.player.bag:take(items.pelte, 1)\nctx.player.\nend\nreturn npc"
	session := transcript(t,
		initializeRequest(exampleContext),
		openHook(hookURI, source),
		lsptest.RequestMessage(2, "textDocument/completion", lsptest.Position(hookURI, 3, 11)),
		lsptest.RequestMessage(3, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
	)

	messages, result := serveCLI(t, session, "--profile", exampleProfilePath)
	require.Zero(t, result.code, result.stderr)
	assert.Empty(t, result.stderr)
	assert.Contains(t, string(response(t, messages, "2").Result), `"label":"bag"`)
	assert.Contains(t, result.stdout, `"code":"unknown-symbol"`)

	// Without a profile the same session runs against the live sandbox
	// alone: the default context no longer fits, and nothing is served.
	messages, result = serveCLI(t, session)
	assert.Equal(t, 1, result.code, "exit arrives while the session is still uninitialized")
	failure := response(t, messages, "1").Error
	require.NotNil(t, failure)
	assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
	assert.NotContains(t, result.stdout, "publishDiagnostics")
}

func TestLSPFailsInitializeOnAnUnusableProfile(t *testing.T) {
	directory := t.TempDir()
	invalid := filepath.Join(directory, "invalid.json")
	require.NoError(t, os.WriteFile(invalid, []byte(`{"schema_version": 1, "compile": {"reserved_global": false}, "globals": {"items": {"type": {"set": "items"}}}}`), 0o600))
	unsupported := filepath.Join(directory, "unsupported.json")
	require.NoError(t, os.WriteFile(unsupported, []byte(`{"schema_version": 7, "compile": {"reserved_global": false}}`), 0o600))
	session := transcript(t,
		initializeRequest(nil),
		openHook(hookURI, "return math.pi"),
		lsptest.RequestMessage(2, "textDocument/hover", lsptest.Position(hookURI, 0, 9)),
	)

	cases := []struct {
		path   string
		data   lsp.ContractErrorData
		reason string
	}{
		{invalid, lsp.ContractErrorData{Document: "profile", Path: "$.globals.items.type.set"}, "items"},
		{unsupported, lsp.ContractErrorData{Document: "profile", Path: "$.schema_version"}, "unsupported schema version"},
		{filepath.Join(directory, "missing.json"), lsp.ContractErrorData{Document: "profile"}, "missing.json"},
		{directory, lsp.ContractErrorData{Document: "profile"}, "is a directory"},
	}
	for _, testCase := range cases {
		messages, result := serveCLI(t, session, "--profile", testCase.path)
		assert.Zero(t, result.code, "the session ran and ended with its input")
		assert.Contains(t, result.stderr, "luascript: lsp: ", "the reason is logged where a person starting the server sees it")
		require.Len(t, messages, 2)

		failure := response(t, messages, "1").Error
		require.NotNil(t, failure, testCase.path)
		assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
		var data lsp.ContractErrorData
		require.NoError(t, json.Unmarshal(failure.Data, &data))
		assert.Equal(t, testCase.data.Document, data.Document)
		assert.Equal(t, testCase.data.Path, data.Path, testCase.path)
		assert.Contains(t, data.Reason, testCase.reason)
		assert.Equal(t, []int{1}, data.ProfileVersions)
		assert.Equal(t, []int{1}, data.ContextVersions)

		// Nothing is served from a broader profile in the meantime.
		assert.Equal(t, int(lsp.CodeServerNotInitialized), response(t, messages, "2").Error.Code)
	}
}

func TestLSPRejectsUnusableArgumentsBeforeServing(t *testing.T) {
	session := string(transcript(t, initializeRequest(nil)))
	cases := map[string][]string{
		"cannot read stdin":             {"lsp", "--profile", "-"},
		"needs a file path":             {"lsp", "--profile="},
		"no positional arguments":       {"lsp", "hook.lua"},
		"flag needs an argument":        {"lsp", "--profile"},
		"flag provided but not defined": {"lsp", "--json"},
	}
	for message, arguments := range cases {
		result := invokeCLI(session, arguments...)
		assert.Equal(t, 2, result.code, "%v", arguments)
		assert.Empty(t, result.stdout, "%v", arguments)
		assert.Contains(t, result.stderr, message)
	}
}

func TestLSPExitCodesFollowTheProtocol(t *testing.T) {
	initialize := initializeRequest(nil)
	shutdown := lsptest.RequestMessage(2, "shutdown", nil)
	exit := lsptest.NotificationMessage("exit", nil)

	_, result := serveCLI(t, transcript(t, initialize, shutdown, exit))
	assert.Zero(t, result.code)
	assert.Empty(t, result.stderr)

	_, result = serveCLI(t, transcript(t, initialize))
	assert.Zero(t, result.code, "the end of input is a clean stop")
	assert.Empty(t, result.stderr)

	_, result = serveCLI(t, nil)
	assert.Zero(t, result.code)
	assert.Empty(t, result.stdout)

	_, result = serveCLI(t, transcript(t, initialize, exit))
	assert.Equal(t, 1, result.code)
	assert.Contains(t, result.stderr, "exit received before shutdown")

	messages, result := serveCLI(t, append(transcript(t, initialize), "Content-Length: none\r\n\r\n{}"...))
	assert.Equal(t, 1, result.code)
	assert.Contains(t, result.stderr, "malformed frame")
	assert.Len(t, messages, 1)
}

func TestLSPKeepsEverythingButTheProtocolOffStdout(t *testing.T) {
	session := transcript(t,
		[]byte(`{"jsonrpc":"2.0","id":`),
		initializeRequest(nil),
		openHook(hookURI, "return ("),
		lsptest.NotificationMessage("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": hookURI, "version": 1}}),
		lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": hookURI, "context": map[string]any{"schema_version": 3}}),
		lsptest.RequestMessage(2, "textDocument/hover", lsptest.Position(hookURI, 9, 9)),
		lsptest.RequestMessage(3, "workspace/executeCommand", map[string]any{"command": "sh"}),
	)
	messages, result := serveCLI(t, session)
	assert.Zero(t, result.code)
	assert.Len(t, messages, 7, "a parse error, the initialize result, two rejections, the diagnostics and two errors")
	logged := strings.Split(strings.TrimSpace(result.stderr), "\n")
	assert.Len(t, logged, 3)
	for _, line := range logged {
		assert.True(t, strings.HasPrefix(line, "lsp: "), line)
	}
}

func TestLSPHelpDescribesTheCommand(t *testing.T) {
	for _, arguments := range [][]string{{"lsp", "--help"}, {"help", "lsp"}} {
		result := invokeCLI("", arguments...)
		assert.Zero(t, result.code)
		assert.Contains(t, result.stdout, "Usage: luascript lsp [--profile <profile.json>]")
		assert.Contains(t, result.stdout, "Read the host profile from a JSON file")
	}
	assert.Contains(t, invokeCLI("", "--help").stdout, "describe | lsp | complete | inline-completion | hover | signature-help | diagnose | code-actions | ")
	suggestion := invokeCLI("", "lps")
	assert.Equal(t, 2, suggestion.code)
	assert.Contains(t, suggestion.stderr, `did you mean "lsp"?`)
}

// On run and test, --profile stays the boolean that turns on execution
// profiling. Only lsp reads it as a file.
func TestProfileIsAFileOnlyForLSP(t *testing.T) {
	result := invokeJSON(t, "", "run", "--profile", "-e", "return 1")
	require.Zero(t, result.code)
	assert.NotEmpty(t, result.Profile)

	result = invokeJSON(t, "return 1", "run", "--profile", "-")
	require.Zero(t, result.code, "the dash is the script on stdin, not a profile path")
	assert.NotEmpty(t, result.Profile)
}

type treeEntry struct {
	mode     fs.FileMode
	modified int64
	content  string
}

func snapshotTree(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	tree := map[string]treeEntry{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		recorded := treeEntry{mode: info.Mode(), modified: info.ModTime().UnixNano()}
		if info.Mode().IsRegular() {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			recorded.content = string(content)
		}
		tree[path] = recorded
		return nil
	}))
	return tree
}

// The command reads the profile it is given and nothing else. It runs here
// in a directory holding a file under the document's URI with other content
// and configuration files an editor tool might go looking for. The session
// answers from the text the client sent, under the default profile, and the
// directory is byte for byte what it was.
func TestLSPReadsOnlyTheProfileItIsGiven(t *testing.T) {
	root := t.TempDir()
	onDisk := filepath.Join(root, "hook.lua")
	require.NoError(t, os.WriteFile(onDisk, []byte("local on_disk = nope.nope("), 0o600))
	decoy, err := os.ReadFile(exampleProfilePath)
	require.NoError(t, err)
	for _, name := range []string{"profile.json", "luascript.json", ".luascript.json", ".luarc.json"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), decoy, 0o600))
	}
	t.Chdir(root)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	before := snapshotTree(t, root)

	for _, uri := range []string{"file://" + filepath.ToSlash(onDisk), "hook.lua", "file://" + filepath.ToSlash(filepath.Join(root, "new.lua"))} {
		messages, result := serveCLI(t, transcript(t,
			initializeRequest(nil),
			openHook(uri, "local value = items"),
			lsptest.RequestMessage(2, "textDocument/hover", lsptest.Position(uri, 0, 16)),
			lsptest.NotificationMessage("textDocument/didChange", map[string]any{
				"textDocument": map[string]any{"uri": uri, "version": 2}, "contentChanges": []any{map[string]any{"text": "return math.pi"}},
			}),
			lsptest.RequestMessage(3, "textDocument/hover", lsptest.Position(uri, 0, 13)),
			lsptest.RequestMessage(4, "shutdown", nil),
			lsptest.NotificationMessage("exit", nil),
		))
		require.Zero(t, result.code, result.stderr)
		// No profile found lying around declares the items global.
		assert.Equal(t, "null", string(response(t, messages, "2").Result), uri)
		assert.Contains(t, string(response(t, messages, "3").Result), "math.pi", uri)
		assert.NotContains(t, result.stdout, "on_disk")
	}
	assert.Equal(t, before, snapshotTree(t, root), "the command changed the file system")
}
