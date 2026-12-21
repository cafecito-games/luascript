// Package lsptest drives a language server over its streams, for tests of
// pkg/lsp, of a host that embeds it and of a binary that serves it.
//
// A Client speaks the framed protocol over any reader and writer, so the
// same test code runs against an in-memory session ([Start]), the stock
// command line and a host binary. [Transcript] and [ReadMessages] cover the
// one-shot form: a complete input written ahead of time and the complete
// output read back afterwards, which a server answers in full because it
// finishes its accepted work when its input ends.
//
// The package frames and parses messages on its own, sharing no code with
// the server it tests.
package lsptest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultTimeout is how long a Client waits for a message before it gives
// up.
const DefaultTimeout = 30 * time.Second

// ErrClosed reports that the server's output ended before the awaited
// message arrived.
var ErrClosed = errors.New("lsptest: the server closed its output")

// Message is one message received from a server.
type Message struct {
	// ID is the raw id of a request or response, and nil for a notification.
	ID json.RawMessage
	// Method is set on requests and notifications.
	Method string
	Params json.RawMessage
	// Result is the raw result of a successful response.
	Result json.RawMessage
	// Error is the error of a failed response.
	Error *Error
	// Raw is the whole message body.
	Raw json.RawMessage
}

// IsResponse reports whether the message answers a request.
func (message Message) IsResponse() bool {
	return message.ID != nil && message.Method == ""
}

// IsRequest reports whether the server sent a request to the client.
func (message Message) IsRequest() bool {
	return message.ID != nil && message.Method != ""
}

// Error is the error member of a response.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (failure *Error) Error() string {
	return fmt.Sprintf("%s (code %d)", failure.Message, failure.Code)
}

// Client is the client end of one session. It is safe for concurrent use.
type Client struct {
	output io.Writer

	writeMutex sync.Mutex

	mutex   sync.Mutex
	timeout time.Duration
	nextID  int
	// responses holds the answers to requests of this client by id.
	responses map[string]Message
	// awaited marks the ids a response is still expected for.
	awaited map[string]bool
	// inbox holds every other message in arrival order.
	inbox    []Message
	consumed []bool
	received []Message
	// changed is closed and replaced whenever state changes.
	changed chan struct{}
	closed  bool
	readErr error
}

// NewClient returns a client that reads the server's output from input and
// writes the server's input to output. It reads until input ends.
func NewClient(input io.Reader, output io.Writer) *Client {
	client := &Client{
		output:    output,
		timeout:   DefaultTimeout,
		responses: make(map[string]Message),
		awaited:   make(map[string]bool),
		changed:   make(chan struct{}),
	}
	go client.read(bufio.NewReader(input))
	return client
}

// SetTimeout changes how long the client waits for a message.
func (client *Client) SetTimeout(timeout time.Duration) {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	client.timeout = timeout
}

func (client *Client) read(reader *bufio.Reader) {
	for {
		message, err := readMessage(reader)
		client.mutex.Lock()
		if err != nil {
			client.closed = true
			if !errors.Is(err, io.EOF) {
				client.readErr = err
			}
		} else {
			client.received = append(client.received, message)
			if key := string(message.ID); message.IsResponse() && client.awaited[key] {
				delete(client.awaited, key)
				client.responses[key] = message
			} else {
				client.inbox = append(client.inbox, message)
				client.consumed = append(client.consumed, false)
			}
		}
		close(client.changed)
		client.changed = make(chan struct{})
		client.mutex.Unlock()
		if err != nil {
			return
		}
	}
}

// wait blocks until take, called with the client locked, reports success.
func (client *Client) wait(what string, take func() bool) error {
	client.mutex.Lock()
	deadline := time.NewTimer(client.timeout)
	defer deadline.Stop()
	for {
		if take() {
			client.mutex.Unlock()
			return nil
		}
		if client.closed {
			err := client.readErr
			client.mutex.Unlock()
			if err != nil {
				return fmt.Errorf("lsptest: waiting for %s: %w", what, err)
			}
			return fmt.Errorf("waiting for %s: %w", what, ErrClosed)
		}
		changed := client.changed
		client.mutex.Unlock()
		select {
		case <-changed:
		case <-deadline.C:
			return fmt.Errorf("lsptest: timed out waiting for %s", what)
		}
		client.mutex.Lock()
	}
}

// Pending is a request whose response has not been read yet.
type Pending struct {
	client *Client
	// ID is the id the request was sent under.
	ID     int
	method string
}

// Request sends a request and returns without waiting for its response.
func (client *Client) Request(method string, params any) (*Pending, error) {
	client.mutex.Lock()
	client.nextID++
	id := client.nextID
	client.awaited[strconv.Itoa(id)] = true
	client.mutex.Unlock()
	body, err := json.Marshal(struct {
		Version string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", id, method, params})
	if err != nil {
		return nil, err
	}
	if err := client.WriteMessage(body); err != nil {
		return nil, err
	}
	return &Pending{client: client, ID: id, method: method}, nil
}

// Await returns the result of the request. A response that carries an error
// is returned as an *Error.
func (pending *Pending) Await() (json.RawMessage, error) {
	client := pending.client
	key := strconv.Itoa(pending.ID)
	var response Message
	err := client.wait(fmt.Sprintf("the response to %s (id %d)", pending.method, pending.ID), func() bool {
		found, ok := client.responses[key]
		if ok {
			response = found
			delete(client.responses, key)
		}
		return ok
	})
	if err != nil {
		return nil, err
	}
	if response.Error != nil {
		return nil, response.Error
	}
	return response.Result, nil
}

// Call sends a request and waits for its result.
func (client *Client) Call(method string, params any) (json.RawMessage, error) {
	pending, err := client.Request(method, params)
	if err != nil {
		return nil, err
	}
	return pending.Await()
}

// Notify sends a notification.
func (client *Client) Notify(method string, params any) error {
	body, err := json.Marshal(struct {
		Version string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", method, params})
	if err != nil {
		return err
	}
	return client.WriteMessage(body)
}

// Reply sends a successful response to a request received from the server.
func (client *Client) Reply(request Message, result any) error {
	if !request.IsRequest() {
		return errors.New("lsptest: can only reply to a server request")
	}
	body, err := json.Marshal(struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{"2.0", request.ID, result})
	if err != nil {
		return err
	}
	return client.WriteMessage(body)
}

// Cancel asks the server to cancel a request.
func (client *Client) Cancel(pending *Pending) error {
	return client.Notify("$/cancelRequest", map[string]int{"id": pending.ID})
}

// WriteMessage sends body as one framed message, whatever it holds.
func (client *Client) WriteMessage(body []byte) error {
	return client.WriteRaw(Frame(body))
}

// WriteRaw sends bytes as they are, for input that is not a valid frame.
func (client *Client) WriteRaw(data []byte) error {
	client.writeMutex.Lock()
	defer client.writeMutex.Unlock()
	_, err := client.output.Write(data)
	return err
}

// AwaitMessage returns the first message, in arrival order, that match
// accepts and no earlier AwaitMessage or Await returned. Responses to this
// client's own requests are not offered; a response the client did not ask
// for, such as an error under a null id, is.
func (client *Client) AwaitMessage(what string, match func(Message) bool) (Message, error) {
	var found Message
	err := client.wait(what, func() bool {
		for index, message := range client.inbox {
			if !client.consumed[index] && match(message) {
				client.consumed[index] = true
				found = message
				return true
			}
		}
		return false
	})
	return found, err
}

// Await returns the params of the first notification of a method that match
// accepts and that was not returned before. A nil match accepts any.
func (client *Client) Await(method string, match func(params json.RawMessage) bool) (json.RawMessage, error) {
	message, err := client.AwaitMessage("a "+method+" notification", func(message Message) bool {
		return message.ID == nil && message.Method == method && (match == nil || match(message.Params))
	})
	return message.Params, err
}

// Received returns every message read so far, in arrival order.
func (client *Client) Received() []Message {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	return append([]Message(nil), client.received...)
}

// Wait blocks until the server's output ends. It returns an error when the
// output held anything but well-formed messages.
func (client *Client) Wait() error {
	err := client.wait("the end of the output", func() bool { return false })
	if errors.Is(err, ErrClosed) {
		return nil
	}
	return err
}

// Frame returns body as one Content-Length framed message.
func Frame(body []byte) []byte {
	return append([]byte("Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"), body...)
}

// Transcript frames messages into one input stream. A []byte or
// json.RawMessage is framed as it is, and any other value as its JSON
// encoding.
func Transcript(messages ...any) ([]byte, error) {
	var transcript bytes.Buffer
	for _, message := range messages {
		var body []byte
		switch typed := message.(type) {
		case []byte:
			body = typed
		case json.RawMessage:
			body = typed
		default:
			encoded, err := json.Marshal(message)
			if err != nil {
				return nil, err
			}
			body = encoded
		}
		transcript.Write(Frame(body))
	}
	return transcript.Bytes(), nil
}

// RequestMessage returns a request to put in a Transcript.
func RequestMessage(id int, method string, params any) map[string]any {
	message := NotificationMessage(method, params)
	message["id"] = id
	return message
}

// NotificationMessage returns a notification to put in a Transcript.
func NotificationMessage(method string, params any) map[string]any {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	return message
}

// ReadMessages parses a complete output stream. It fails when the stream
// holds anything but well-formed messages, which is how a test proves that
// an output carries the protocol and nothing else.
func ReadMessages(output io.Reader) ([]Message, error) {
	reader := bufio.NewReader(output)
	var messages []Message
	for {
		message, err := readMessage(reader)
		if errors.Is(err, io.EOF) {
			return messages, nil
		}
		if err != nil {
			return messages, err
		}
		messages = append(messages, message)
	}
}

// readMessage reads one framed message. It returns a bare io.EOF only when
// the stream ends between two messages.
func readMessage(reader *bufio.Reader) (Message, error) {
	length := -1
	for first := true; ; first = false {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && first && line == "" {
				return Message{}, io.EOF
			}
			return Message{}, fmt.Errorf("lsptest: the output ends inside a header: %q", line)
		}
		if !strings.HasSuffix(line, "\r\n") {
			return Message{}, fmt.Errorf("lsptest: header line %q does not end with CRLF", line)
		}
		line = strings.TrimSuffix(line, "\r\n")
		if line == "" {
			break
		}
		name, value, found := strings.Cut(line, ": ")
		if !found {
			return Message{}, fmt.Errorf("lsptest: %q is not a header line", line)
		}
		if name != "Content-Length" {
			continue
		}
		length, err = strconv.Atoi(value)
		if err != nil || length < 0 {
			return Message{}, fmt.Errorf("lsptest: invalid Content-Length %q", value)
		}
	}
	if length < 0 {
		return Message{}, errors.New("lsptest: a header has no Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return Message{}, fmt.Errorf("lsptest: the output ends inside a message body: %w", err)
	}
	return parseMessage(body)
}

func parseMessage(body []byte) (Message, error) {
	var wire struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   *Error          `json:"error"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return Message{}, fmt.Errorf("lsptest: a message body is not a JSON object: %w: %q", err, body)
	}
	if wire.Version != "2.0" {
		return Message{}, fmt.Errorf("lsptest: a message does not declare JSON-RPC 2.0: %q", body)
	}
	message := Message{ID: wire.ID, Method: wire.Method, Params: wire.Params, Result: wire.Result, Error: wire.Error, Raw: body}
	switch {
	case wire.Method != "" && (wire.Result != nil || wire.Error != nil):
		return Message{}, fmt.Errorf("lsptest: a request or notification cannot carry a response: %q", body)
	case wire.Method == "" && wire.ID == nil:
		return Message{}, fmt.Errorf("lsptest: a message is missing both an id and a method: %q", body)
	case wire.Method == "" && (wire.Result == nil) == (wire.Error == nil):
		return Message{}, fmt.Errorf("lsptest: a response needs exactly one of result and error: %q", body)
	}
	return message, nil
}
