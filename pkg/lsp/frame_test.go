package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// serveBytes runs one session over a complete input and returns what Serve
// returned with the messages it wrote. The output must be protocol-only.
func serveBytes(t testing.TB, server *lsp.Server, input []byte) ([]lsptest.Message, error) {
	t.Helper()
	var output bytes.Buffer
	served := server.Serve(context.Background(), bytes.NewReader(input), &output)
	messages, err := lsptest.ReadMessages(&output)
	require.NoError(t, err, "the output holds something that is not a protocol message")
	return messages, served
}

func initializeFrame(t testing.TB) []byte {
	t.Helper()
	transcript, err := lsptest.Transcript(lsptest.RequestMessage(1, "initialize", map[string]any{"capabilities": map[string]any{}}))
	require.NoError(t, err)
	return transcript
}

func TestMalformedFramesEndTheSessionCleanly(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":2,"method":"shutdown"}`
	cases := map[string]string{
		"no Content-Length":                       "Content-Type: application/vscode-jsonrpc\r\n\r\n" + body,
		"a length that is no number":              "Content-Length: many\r\n\r\n" + body,
		"a negative length":                       "Content-Length: -1\r\n\r\n" + body,
		"a signed length":                         "Content-Length: +44\r\n\r\n" + body,
		"a length beyond int64":                   "Content-Length: 99999999999999999999\r\n\r\n" + body,
		"an empty length":                         "Content-Length: \r\n\r\n" + body,
		"a repeated length":                       "Content-Length: 44\r\nContent-Length: 44\r\n\r\n" + body,
		"a line without a colon":                  "Content-Length 44\r\n\r\n" + body,
		"bare line feeds":                         "Content-Length: 44\n\n" + body,
		"an endless header line":                  "Content-Length: 44; " + strings.Repeat("x", 4096) + "\r\n\r\n" + body,
		"too many header lines":                   strings.Repeat("X-Padding: 1\r\n", 9) + "Content-Length: 44\r\n\r\n" + body,
		"input ending in a header":                "Content-Length: 44\r\n",
		"input ending in a line":                  "Content-Len",
		"input ending in a body":                  "Content-Length: 44\r\n\r\n" + body[:10],
		"input ending in a skipped oversize body": "Content-Length: 999999999\r\n\r\n" + body,
		"text that is not a frame":                "GET / HTTP/1.1\r\n\r\n",
	}
	for name, garbage := range cases {
		t.Run(name, func(t *testing.T) {
			messages, err := serveBytes(t, newServer(t, lsp.Options{}), append(initializeFrame(t), garbage...))
			require.ErrorIs(t, err, lsp.ErrMalformedFrame)
			require.Len(t, messages, 1, "the request framed before the garbage is still answered, and nothing after it")
			assert.Equal(t, "1", string(messages[0].ID))
		})
	}
}

func TestFramesAcceptOptionalHeadersInAnyCase(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`
	input := "content-type: application/vscode-jsonrpc; charset=utf-8\r\nCONTENT-LENGTH:  " + strconv.Itoa(len(body)) + " \r\n\r\n" + body
	messages, err := serveBytes(t, newServer(t, lsp.Options{}), []byte(input))
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Nil(t, messages[0].Error)
}

func TestMalformedMessagesAreAnsweredPerJSONRPC(t *testing.T) {
	cases := []struct {
		name string
		body string
		id   string
		code lsp.ErrorCode
	}{
		{"an empty body", ``, "null", lsp.CodeParseError},
		{"broken JSON", `{"jsonrpc":"2.0","id":5,"method":`, "null", lsp.CodeParseError},
		{"bytes that are not UTF-8", "{\"jsonrpc\":\"2.0\",\"id\":5,\"method\":\"\xff\"}", "null", lsp.CodeParseError},
		{"trailing content", `{"jsonrpc":"2.0","id":5,"method":"shutdown"} {}`, "null", lsp.CodeParseError},
		{"a batch", `[{"jsonrpc":"2.0","id":5,"method":"shutdown"}]`, "null", lsp.CodeInvalidRequest},
		{"a scalar", `"shutdown"`, "null", lsp.CodeInvalidRequest},
		{"no version", `{"id":5,"method":"shutdown"}`, "5", lsp.CodeInvalidRequest},
		{"another version", `{"jsonrpc":"1.0","id":"five","method":"shutdown"}`, `"five"`, lsp.CodeInvalidRequest},
		{"a null id", `{"jsonrpc":"2.0","id":null,"method":"shutdown"}`, "null", lsp.CodeInvalidRequest},
		{"an object id", `{"jsonrpc":"2.0","id":{"n":5},"method":"shutdown"}`, "null", lsp.CodeInvalidRequest},
		{"a boolean id", `{"jsonrpc":"2.0","id":true,"method":"shutdown"}`, "null", lsp.CodeInvalidRequest},
		{"no method", `{"jsonrpc":"2.0","id":5}`, "5", lsp.CodeInvalidRequest},
		{"a method that is no string", `{"jsonrpc":"2.0","id":5,"method":7}`, "5", lsp.CodeInvalidRequest},
		{"a null method", `{"jsonrpc":"2.0","id":5,"method":null}`, "5", lsp.CodeInvalidRequest},
		{"a null version", `{"jsonrpc":null,"id":5,"method":"shutdown"}`, "5", lsp.CodeInvalidRequest},
		{"scalar params", `{"jsonrpc":"2.0","id":5,"method":"shutdown","params":7}`, "5", lsp.CodeInvalidRequest},
		{"a notification without a method", `{"jsonrpc":"2.0"}`, "null", lsp.CodeInvalidRequest},
		{"an unknown method", `{"jsonrpc":"2.0","id":5,"method":"$/unknown"}`, "5", lsp.CodeMethodNotFound},
		{"array params for a query", `{"jsonrpc":"2.0","id":-5.5,"method":"textDocument/hover","params":[]}`, "-5.5", lsp.CodeInvalidParams},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := append(initializeFrame(t), lsptest.Frame([]byte(testCase.body))...)
			// The session goes on after the rejection: this request is answered.
			input = append(input, lsptest.Frame([]byte(`{"jsonrpc":"2.0","id":"after","method":"shutdown"}`))...)
			messages, err := serveBytes(t, newServer(t, lsp.Options{}), input)
			require.NoError(t, err)
			require.Len(t, messages, 3)
			require.NotNil(t, messages[1].Error)
			assert.Equal(t, testCase.id, string(messages[1].ID))
			assert.Equal(t, int(testCase.code), messages[1].Error.Code)
			assert.Equal(t, `"after"`, string(messages[2].ID))
			assert.Equal(t, "null", string(messages[2].Result))
		})
	}
}

func TestUnknownNotificationsAndResponsesAreIgnored(t *testing.T) {
	transcript, err := lsptest.Transcript(
		lsptest.RequestMessage(1, "initialize", map[string]any{"capabilities": map[string]any{}}),
		lsptest.NotificationMessage("$/setTrace", map[string]any{"value": "verbose"}),
		lsptest.NotificationMessage("workspace/didChangeConfiguration", map[string]any{"settings": nil}),
		lsptest.NotificationMessage("textDocument/didSave", map[string]any{"textDocument": map[string]any{"uri": wolfURI}}),
		json.RawMessage(`{"jsonrpc":"2.0","id":41,"result":null}`),
		json.RawMessage(`{"jsonrpc":"2.0","id":42,"error":{"code":-32601,"message":"no such method"}}`),
		lsptest.RequestMessage(2, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
		lsptest.RequestMessage(3, "shutdown", nil),
	)
	require.NoError(t, err)
	messages, err := serveBytes(t, newServer(t, lsp.Options{}), transcript)
	require.NoError(t, err)
	require.Len(t, messages, 2, "nothing is answered after exit")
	assert.Equal(t, "2", string(messages[1].ID))
}

func TestTheLogNeverReachesTheOutput(t *testing.T) {
	var log bytes.Buffer
	options := exampleOptions(t)
	options.Log = &log
	transcript, err := lsptest.Transcript(
		[]byte(`not json`),
		lsptest.RequestMessage(1, "initialize", map[string]any{"capabilities": map[string]any{}}),
		lsptest.NotificationMessage("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": wolfURI, "version": 1}}),
		lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": wolfURI, "context": 1}),
	)
	require.NoError(t, err)
	messages, err := serveBytes(t, newServer(t, options), append(transcript, "Content-Length: x\r\n\r\n"...))
	require.ErrorIs(t, err, lsp.ErrMalformedFrame)
	assert.Len(t, messages, 4)
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	require.Len(t, lines, 3)
	for _, line := range lines {
		assert.True(t, strings.HasPrefix(line, "lsp: "), line)
	}
}

// FuzzServe feeds arbitrary bytes to a session. Whatever arrives, Serve
// returns and writes nothing but well-formed protocol messages.
func FuzzServe(f *testing.F) {
	open, err := lsptest.Transcript(
		lsptest.RequestMessage(1, "initialize", snippetClient(nil)),
		lsptest.NotificationMessage("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": wolfURI, "version": 1, "text": "local value = math."},
		}),
		lsptest.RequestMessage(2, "textDocument/completion", lsptest.Position(wolfURI, 0, 19)),
		lsptest.NotificationMessage("$/cancelRequest", map[string]any{"id": 2}),
		lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": wolfURI, "context": map[string]any{"schema_version": 1}}),
		lsptest.NotificationMessage("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": wolfURI}}),
		lsptest.RequestMessage(3, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
	)
	require.NoError(f, err)
	f.Add(open)
	f.Add([]byte("Content-Length: 2\r\n\r\n{}"))
	f.Add([]byte("Content-Length: 5\r\n\r\n[1,2]Content-Length: 1\r\n\r\n"))
	f.Add([]byte("Content-Length: 99999999\r\n\r\n{"))
	f.Add([]byte("\r\n\r\n"))
	limits := immediate()
	limits.MaxMessageBytes = 1 << 16
	server, err := lsp.NewServer(lsp.Options{Limits: limits})
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, input []byte) {
		_, _ = serveBytes(t, server, input)
	})
}
