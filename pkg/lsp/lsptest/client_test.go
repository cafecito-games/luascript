package lsptest_test

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// Tests lean on ReadMessages to prove that an output is protocol-only, so
// it has to refuse everything that is not.
func TestReadMessagesRefusesAnythingButTheProtocol(t *testing.T) {
	response := `{"jsonrpc":"2.0","id":1,"result":null}`
	notification := `{"jsonrpc":"2.0","method":"window/showMessage","params":{"type":1,"message":"m"}}`
	valid := string(lsptest.Frame([]byte(response))) + string(lsptest.Frame([]byte(notification)))
	messages, err := lsptest.ReadMessages(strings.NewReader(valid))
	require.NoError(t, err)
	require.Len(t, messages, 2)
	assert.True(t, messages[0].IsResponse())
	assert.Equal(t, "window/showMessage", messages[1].Method)

	for name, output := range map[string]string{
		"a log line before a frame":  "starting up\n" + valid,
		"a log line between frames":  string(lsptest.Frame([]byte(response))) + "lsp: rejected\n" + string(lsptest.Frame([]byte(notification))),
		"text after the last frame":  valid + "bye\n",
		"a blank line after a frame": valid + "\r\n",
		"a truncated body":           valid[:len(valid)-1],
		"a body that is not JSON":    string(lsptest.Frame([]byte("panic: boom"))),
		"a body that is no message":  string(lsptest.Frame([]byte(`{"jsonrpc":"2.0"}`))),
		"a response with no outcome": string(lsptest.Frame([]byte(`{"jsonrpc":"2.0","id":1}`))),
		"a request with a result":    string(lsptest.Frame([]byte(`{"jsonrpc":"2.0","id":1,"method":"workspace/inlayHint/refresh","result":null}`))),
		"a wrong protocol version":   string(lsptest.Frame([]byte(`{"jsonrpc":"1.0","id":1,"result":null}`))),
		"bare line feeds":            "Content-Length: 38\n\n" + response,
	} {
		_, err := lsptest.ReadMessages(strings.NewReader(output))
		assert.Error(t, err, name)
	}
}

func TestTranscriptFramesEveryKindOfMessage(t *testing.T) {
	transcript, err := lsptest.Transcript(
		lsptest.RequestMessage(1, "shutdown", nil),
		[]byte("not json"),
		lsptest.NotificationMessage("exit", nil),
	)
	require.NoError(t, err)
	assert.Equal(t,
		"Content-Length: 44\r\n\r\n"+`{"id":1,"jsonrpc":"2.0","method":"shutdown"}`+
			"Content-Length: 8\r\n\r\nnot json"+
			"Content-Length: 33\r\n\r\n"+`{"jsonrpc":"2.0","method":"exit"}`,
		string(transcript))
}

func TestAClientTimesOutAndReportsAClosedOutput(t *testing.T) {
	server, err := lsp.NewServer(lsp.Options{})
	require.NoError(t, err)
	session := lsptest.Start(server)
	session.SetTimeout(20 * time.Millisecond)
	_, err = session.Await("window/showMessage", nil)
	require.ErrorContains(t, err, "timed out waiting for a window/showMessage notification")

	session.SetTimeout(lsptest.DefaultTimeout)
	require.NoError(t, session.End())
	_, err = session.Await("window/showMessage", nil)
	require.ErrorIs(t, err, lsptest.ErrClosed)
	_, err = session.Call("shutdown", nil)
	require.Error(t, err)
}

func TestAClientReportsOutputThatIsNotTheProtocol(t *testing.T) {
	client := lsptest.NewClient(strings.NewReader("warning: something\n"), &bytes.Buffer{})
	require.ErrorContains(t, client.Wait(), "does not end with CRLF")
}

func TestClientRoutesSameIDInBothDirections(t *testing.T) {
	input, output := io.Pipe()
	t.Cleanup(func() {
		_ = output.Close()
		_ = input.Close()
	})
	var sent bytes.Buffer
	client := lsptest.NewClient(input, &sent)
	pending, err := client.Request("shutdown", nil)
	require.NoError(t, err)
	require.Equal(t, 1, pending.ID)

	_, err = output.Write(lsptest.Frame([]byte(`{"jsonrpc":"2.0","id":1,"method":"workspace/inlayHint/refresh"}`)))
	require.NoError(t, err)
	_, err = output.Write(lsptest.Frame([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`)))
	require.NoError(t, err)
	require.NoError(t, output.Close())

	answer, err := pending.Await()
	require.NoError(t, err)
	assert.JSONEq(t, "null", string(answer))
	_, err = client.Await("workspace/inlayHint/refresh", nil)
	require.ErrorIs(t, err, lsptest.ErrClosed)
	request, err := client.AwaitMessage("the refresh request", lsptest.Message.IsRequest)
	require.NoError(t, err)
	assert.False(t, request.IsResponse())
	require.NoError(t, client.Reply(request, nil))

	messages, err := lsptest.ReadMessages(&sent)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	assert.True(t, messages[1].IsResponse())
	assert.Equal(t, request.ID, messages[1].ID)
	assert.JSONEq(t, "null", string(messages[1].Result))
}
