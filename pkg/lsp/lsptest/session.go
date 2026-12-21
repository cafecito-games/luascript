package lsptest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/cafecito-games/luascript/pkg/lsp"
)

// Session is a server running over in-memory pipes with its Client.
type Session struct {
	*Client
	input  *io.PipeWriter
	cancel context.CancelFunc
	served chan error
}

// Start serves one session of server in the background and returns the
// client end. The caller ends it with End or Abort.
func Start(server *lsp.Server) *Session {
	serverInput, clientOutput := io.Pipe()
	clientInput, serverOutput := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	session := &Session{input: clientOutput, cancel: cancel, served: make(chan error, 1)}
	go func() {
		err := server.Serve(ctx, serverInput, serverOutput)
		_ = serverOutput.Close()
		_ = serverInput.Close()
		session.served <- err
	}()
	session.Client = NewClient(clientInput, clientOutput)
	return session
}

// End closes the server's input, waits for the session to finish its work
// and returns what Serve returned. The messages the server sent on the way
// out stay readable through the Client.
func (session *Session) End() error {
	_ = session.input.Close()
	return session.finish()
}

// Abort cancels the session's context and returns what Serve returned.
func (session *Session) Abort() error {
	session.cancel()
	err := session.finish()
	_ = session.input.Close()
	return err
}

// Served waits for Serve to return on its own, as it does after exit or a
// framing error, and returns its result.
func (session *Session) Served() error {
	return session.finish()
}

func (session *Session) finish() error {
	err := <-session.served
	session.served <- err
	session.cancel()
	if waitError := session.Wait(); waitError != nil {
		return waitError
	}
	return err
}

// Initialize sends initialize with params, then initialized, and returns
// the initialize result. Nil params stand for a client that announces
// nothing.
func (client *Client) Initialize(params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{"capabilities": map[string]any{}}
	}
	result, err := client.Call("initialize", params)
	if err != nil {
		return nil, err
	}
	return result, client.Notify("initialized", map[string]any{})
}

// Open sends textDocument/didOpen.
func (client *Client) Open(uri string, version int, text string) error {
	return client.Notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "lua", "version": version, "text": text},
	})
}

// Change sends textDocument/didChange with the full text.
func (client *Client) Change(uri string, version int, text string) error {
	return client.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": version},
		"contentChanges": []any{map[string]any{"text": text}},
	})
}

// CloseDocument sends textDocument/didClose.
func (client *Client) CloseDocument(uri string) error {
	return client.Notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}})
}

// SetContext sends luascript/setDocumentContext. The context is a
// json.RawMessage or any value that encodes as one.
func (client *Client) SetContext(uri string, documentContext any) error {
	return client.Notify(lsp.MethodSetDocumentContext, map[string]any{"uri": uri, "context": documentContext})
}

// Position returns the params of a request about one position of a
// document, counted in zero-based lines and UTF-16 code units.
func Position(uri string, line, character int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
	}
}

// Published is the params of one textDocument/publishDiagnostics.
type Published struct {
	URI string `json:"uri"`
	// Version is nil when the publication clears a closed document.
	Version *int `json:"version"`
	// Diagnostics holds each diagnostic as the server encoded it.
	Diagnostics []json.RawMessage `json:"diagnostics"`
}

// Diagnostics returns the next publication for a URI that was not returned
// before.
func (client *Client) Diagnostics(uri string) (Published, error) {
	var published Published
	_, err := client.Await("textDocument/publishDiagnostics", func(params json.RawMessage) bool {
		var candidate Published
		if json.Unmarshal(params, &candidate) != nil || candidate.URI != uri {
			return false
		}
		published = candidate
		return true
	})
	return published, err
}

// DiagnosticsAt returns the next publication for a URI at a version. It
// skips publications of earlier versions, which a server may or may not
// have sent before it read the change. Any other publication arriving first
// is an error, because a server must not publish out of order.
func (client *Client) DiagnosticsAt(uri string, version int) (Published, error) {
	for {
		published, err := client.Diagnostics(uri)
		if err != nil {
			return published, err
		}
		switch {
		case published.Version != nil && *published.Version == version:
			return published, nil
		case published.Version != nil && *published.Version < version:
		default:
			return published, fmt.Errorf("lsptest: expected diagnostics of %q at version %d, got %s", uri, version, describeVersion(published.Version))
		}
	}
}

func describeVersion(version *int) string {
	if version == nil {
		return "a publication without a version"
	}
	return fmt.Sprintf("version %d", *version)
}
