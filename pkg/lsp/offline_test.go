package lsp_test

import (
	"bytes"
	"context"
	"fmt"
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const modulePath = "github.com/cafecito-games/luascript"

// serverImports returns the direct imports of every package of this module
// that pkg/lsp depends on, itself included, as the compiler sees them on
// this platform. Test files are left out.
func serverImports(t *testing.T) map[string][]string {
	t.Helper()
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	imports := map[string][]string{}
	pending := []string{modulePath + "/pkg/lsp"}
	for len(pending) > 0 {
		path := pending[0]
		pending = pending[1:]
		if _, visited := imports[path]; visited {
			continue
		}
		directory := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(path, modulePath)))
		parsed, err := build.Default.ImportDir(directory, 0)
		require.NoError(t, err)
		imports[path] = parsed.Imports
		for _, imported := range parsed.Imports {
			if strings.HasPrefix(imported, modulePath+"/") {
				pending = append(pending, imported)
			}
		}
	}
	return imports
}

// The server can only reach the operating system through a package it
// imports. This walks everything it compiles from this module and proves
// that none of it can launch a process or open a network connection, and
// that the server and the analysis it serves cannot open a file.
func TestTheServerHasNoWayToReachFilesProcessesOrTheNetwork(t *testing.T) {
	imports := serverImports(t)
	require.Contains(t, imports, modulePath+"/pkg/analysis")
	require.Contains(t, imports, modulePath+"/pkg/luascript")

	forbiddenEverywhere := func(imported string) bool {
		return imported == "os/exec" || imported == "net" || strings.HasPrefix(imported, "net/") ||
			imported == "plugin" || imported == "os/signal" || imported == "C" ||
			strings.HasPrefix(imported, "golang.org/x/sys") || strings.HasPrefix(imported, "golang.org/x/net")
	}
	// Packages that name the operating system at all, and why that is not
	// access to it. Anything new has to be argued for here.
	systemAccess := map[string][]string{
		// Classifies *os.PathError and syscall.Errno values of errors it is
		// handed. It opens nothing.
		modulePath + "/internal/runtime": {"os", "syscall"},
	}
	for path, direct := range imports {
		for _, imported := range direct {
			assert.False(t, forbiddenEverywhere(imported), "%s imports %s", path, imported)
			if !strings.Contains(imported, ".") && !strings.HasPrefix(imported, modulePath) {
				assert.True(t, isStandardLibrary(imported), "%s imports %s", path, imported)
			} else {
				assert.True(t, strings.HasPrefix(imported, modulePath+"/"), "%s imports %s from outside the module", path, imported)
			}
			if slices.Contains([]string{"os", "syscall", "io/ioutil"}, imported) {
				assert.Contains(t, systemAccess[path], imported, "%s imports %s", path, imported)
			}
		}
	}
	for _, path := range []string{modulePath + "/pkg/lsp", modulePath + "/pkg/analysis"} {
		for _, imported := range imports[path] {
			assert.NotContains(t, []string{"os", "syscall", "io/ioutil", "io/fs", "path/filepath", "net/url", "runtime/debug"}, imported, "%s imports %s", path, imported)
		}
	}
}

func isStandardLibrary(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

type treeEntry struct {
	mode     fs.FileMode
	size     int64
	modified int64
	content  string
}

// snapshotTree records everything under root that a write would change.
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
			recorded.size, recorded.content = info.Size(), string(content)
		}
		tree[path] = recorded
		return nil
	}))
	return tree
}

// offlineTranscript opens, queries, re-contexts and edits one URI.
func offlineTranscript(t *testing.T, uri string) []byte {
	t.Helper()
	source, position := cursor(t, uri, optionHook("ctx.player.bag:take(items.pelte, 1)\nlocal bag = ctx.player.b▮ag\nreturn pages.thanks"))
	transcript, err := lsptest.Transcript(
		lsptest.RequestMessage(1, "initialize", snippetClient(exampleContextJSON(t))),
		lsptest.NotificationMessage("initialized", map[string]any{}),
		lsptest.NotificationMessage("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "lua", "version": 1, "text": source},
		}),
		lsptest.RequestMessage(2, "textDocument/completion", position),
		lsptest.RequestMessage(3, "textDocument/hover", position),
		lsptest.RequestMessage(4, "textDocument/signatureHelp", position),
		lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": uri, "context": withoutItems(t)}),
		lsptest.NotificationMessage("textDocument/didChange", map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": 2}, "contentChanges": []any{map[string]any{"text": source + "\n"}},
		}),
		lsptest.RequestMessage(5, "textDocument/completion", position),
		lsptest.RequestMessage(6, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
	)
	require.NoError(t, err)
	return transcript
}

// quietOptions delay diagnostics until the session ends, so that a document
// is published exactly once, in its final state, however long the session
// took to get there.
func quietOptions(t testing.TB) lsp.Options {
	options := exampleOptions(t)
	options.Limits.DiagnosticDelay = time.Hour
	return options
}

// replies renders the output of a session with the URI replaced, so that
// sessions over different URIs can be compared. Responses and publications
// are each in a deterministic order, but not relative to each other.
func replies(t *testing.T, messages []lsptest.Message, uri string) (responses, notifications []string) {
	t.Helper()
	byID := map[string]string{}
	for _, message := range messages {
		text := strings.ReplaceAll(string(message.Raw), `"uri":`+encode(t, uri), `"uri":"<uri>"`)
		if message.IsResponse() {
			byID[string(message.ID)] = text
		} else {
			notifications = append(notifications, text)
		}
	}
	for id := 1; id <= len(byID); id++ {
		responses = append(responses, byID[fmt.Sprint(id)])
	}
	return responses, notifications
}

// A URI is a name the client chose and nothing else. The same session over
// a URI that names a real file with other content, a file that does not
// exist, a directory, a non-file scheme and text that is no URI at all
// answers identically, and leaves the file system exactly as it was.
func TestURIsAreOpaqueAndNeverResolved(t *testing.T) {
	root := t.TempDir()
	onDisk := filepath.Join(root, "hook.lua")
	require.NoError(t, os.WriteFile(onDisk, []byte("this is not what the editor holds ("), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".luarc.json"), []byte(`{"runtime": {"version": "Lua 5.1"}}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "profile.json"), []byte(`{"schema_version": 99}`), 0o600))
	t.Chdir(root)
	before := snapshotTree(t, root)

	server := newServer(t, quietOptions(t))
	uris := []string{
		"uzirworld-script:/wolf-hunt",
		"file://" + filepath.ToSlash(onDisk),
		"file://" + filepath.ToSlash(filepath.Join(root, "created-by-nobody.lua")),
		"file://" + filepath.ToSlash(root),
		onDisk,
		"hook.lua",
		"../../../../etc/passwd",
		"http://127.0.0.1:1/hook.lua",
		"untitled:Untitled-1",
		"not a uri at all \x00 %zz \\\\server\\share",
		"",
	}
	var expectedResponses, expectedNotifications []string
	for _, uri := range uris {
		messages, err := serveBytes(t, server, offlineTranscript(t, uri))
		require.NoError(t, err, "%q", uri)
		responses, notifications := replies(t, messages, uri)
		require.Len(t, responses, 6)
		if expectedResponses == nil {
			expectedResponses, expectedNotifications = responses, notifications
			require.Len(t, notifications, 1)
			require.Contains(t, notifications[0], "unknown-symbol", "the session analyzed the text the client sent")
			require.NotContains(t, notifications[0], "compile-error", "and never the text on disk")
			continue
		}
		assert.Equal(t, expectedResponses, responses, "%q", uri)
		assert.Equal(t, expectedNotifications, notifications, "%q", uri)
	}
	assert.Equal(t, before, snapshotTree(t, root), "the session changed the file system")
}

// A server that opened the path of a URI would block forever on a FIFO
// nobody writes to, so finishing this session proves it never tried.
func TestAURIThatNamesAFIFOIsNeverOpened(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "hook.lua")
	makeFIFO(t, fifo)
	var output bytes.Buffer
	server := newServer(t, quietOptions(t))
	require.NoError(t, server.Serve(context.Background(), bytes.NewReader(offlineTranscript(t, "file://"+filepath.ToSlash(fifo))), &output))
	messages, err := lsptest.ReadMessages(&output)
	require.NoError(t, err)
	responses, _ := replies(t, messages, "")
	assert.Len(t, responses, 6)
}

// The same inputs yield the same ordered results, in one session after
// another and whatever the number of workers.
func TestIdenticalSessionsYieldIdenticalResults(t *testing.T) {
	transcript := offlineTranscript(t, wolfURI)
	var expectedResponses, expectedNotifications []string
	for _, workers := range []int{1, 1, 4, 16} {
		options := quietOptions(t)
		options.Limits.MaxWorkers = workers
		messages, err := serveBytes(t, newServer(t, options), transcript)
		require.NoError(t, err)
		responses, notifications := replies(t, messages, wolfURI)
		if expectedResponses == nil {
			expectedResponses, expectedNotifications = responses, notifications
			continue
		}
		assert.Equal(t, expectedResponses, responses)
		assert.Equal(t, expectedNotifications, notifications)
	}
}
