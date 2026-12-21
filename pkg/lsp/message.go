package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// ErrorCode is the code of a response error. The values are those of
// JSON-RPC 2.0 and LSP 3.17.
type ErrorCode int

const (
	// CodeParseError answers a message body that is not valid UTF-8 JSON.
	CodeParseError ErrorCode = -32700
	// CodeInvalidRequest answers a message that is not a JSON-RPC 2.0
	// request, a message over a size or nesting limit, a repeated
	// initialize, a request identifier already in flight and any request
	// after shutdown.
	CodeInvalidRequest ErrorCode = -32600
	// CodeMethodNotFound answers a request for a method the server does not
	// implement.
	CodeMethodNotFound ErrorCode = -32601
	// CodeInvalidParams answers params the method cannot accept, a document
	// that is not open, a position outside the text and an invalid profile
	// or default context at initialize.
	CodeInvalidParams ErrorCode = -32602
	// CodeInternalError answers a request whose handler failed or panicked.
	CodeInternalError ErrorCode = -32603
	// CodeServerNotInitialized answers a request sent before initialize
	// succeeded.
	CodeServerNotInitialized ErrorCode = -32002
	// CodeRequestFailed answers a valid request the server declines to
	// compute: the request queue is full, the serialized result is over
	// Limits.MaxResultBytes, a format request would grow the text over the
	// active source limit, or a selection nests deeper than
	// analysis.MaxSelectionRangeDepth. Data is an OverloadData.
	CodeRequestFailed ErrorCode = -32803
	// CodeRequestCancelled answers a request the client canceled with
	// $/cancelRequest before its response was sent.
	CodeRequestCancelled ErrorCode = -32800
)

// ResponseError is the error member of a response.
type ResponseError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Data    any       `json:"data,omitempty"`
}

func (failure *ResponseError) Error() string {
	return fmt.Sprintf("%s (code %d)", failure.Message, failure.Code)
}

// OverloadData is the data of a CodeRequestFailed response: the limit that
// refused the request and its configured maximum.
type OverloadData struct {
	// Limit is LimitQueuedRequests, LimitResultBytes, LimitSourceBytes or
	// LimitSelectionRangeDepth.
	Limit   string `json:"limit"`
	Maximum int    `json:"maximum"`
}

// The names of the limits an OverloadData reports.
const (
	LimitQueuedRequests = "queued-requests"
	LimitResultBytes    = "result-bytes"
	// LimitSourceBytes is the active source limit, which the text a format
	// request would produce must stay under.
	LimitSourceBytes = "source-bytes"
	// LimitSelectionRangeDepth is analysis.MaxSelectionRangeDepth, the
	// deepest chain of ranges a selection request is answered with.
	LimitSelectionRangeDepth = "selection-range-depth"
)

// ContractErrorData is the data of the CodeInvalidParams response that fails
// initialize when the session profile or the default document context is
// invalid.
type ContractErrorData struct {
	// Document is "profile" or "context".
	Document string `json:"document"`
	// Path locates the defect inside that document. It is empty when the
	// document could not be obtained at all, as with an unreadable file.
	Path string `json:"path,omitempty"`
	// Reason explains the rejection.
	Reason string `json:"reason"`
	// ProfileVersions and ContextVersions are the schema versions the
	// server accepts.
	ProfileVersions []int `json:"profileVersions"`
	ContextVersions []int `json:"contextVersions"`
}

func invalidParams(format string, arguments ...any) *ResponseError {
	return &ResponseError{Code: CodeInvalidParams, Message: fmt.Sprintf(format, arguments...)}
}

func invalidRequest(format string, arguments ...any) *ResponseError {
	return &ResponseError{Code: CodeInvalidRequest, Message: fmt.Sprintf(format, arguments...)}
}

const protocolVersion = "2.0"

var nullJSON = json.RawMessage("null")

// incoming is one decoded message. A nil ID means the message has none.
type incoming struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	// refreshReplyID identifies a well-formed reply to a server request.
	refreshReplyID string
}

func (message *incoming) isRequest() bool {
	return message.ID != nil
}

type wireMessage struct {
	Version json.RawMessage `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  json.RawMessage `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// decodeMessage validates one message body against JSON-RPC 2.0. On failure
// it returns the error to answer with and the identifier to answer under,
// which is null when the message did not carry a usable one. Malformed
// replies to server requests return no message or error.
func decodeMessage(body []byte, maxNestingDepth int) (*incoming, json.RawMessage, *ResponseError) {
	if !utf8.Valid(body) {
		return nil, nullJSON, &ResponseError{Code: CodeParseError, Message: "the message is not valid UTF-8"}
	}
	if !json.Valid(body) {
		return nil, nullJSON, &ResponseError{Code: CodeParseError, Message: "the message is not valid JSON"}
	}
	if trimmed := bytes.TrimLeft(body, " \t\r\n"); trimmed[0] != '{' {
		if trimmed[0] == '[' {
			return nil, nullJSON, invalidRequest("batches are not supported")
		}
		return nil, nullJSON, invalidRequest("the message is not an object")
	}
	var wire wireMessage
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, nullJSON, invalidRequest("the message is not a request object")
	}
	if wire.Result != nil || wire.Error != nil {
		if id := decodeRefreshReply(body, maxNestingDepth); id != "" {
			return &incoming{refreshReplyID: id}, nil, nil
		}
		return nil, nil, nil
	}
	id := nullJSON
	hasID := wire.ID != nil
	if hasID {
		if !isRequestID(wire.ID) {
			return nil, nullJSON, invalidRequest("the id must be a string or a number")
		}
		id = wire.ID
	}
	if depth := nestingDepth(body); depth > maxNestingDepth {
		return nil, id, invalidRequest("the message nests %d levels deep, over the limit of %d", depth, maxNestingDepth)
	}
	var version string
	if json.Unmarshal(wire.Version, &version) != nil || version != protocolVersion {
		return nil, id, invalidRequest(`the message does not declare "jsonrpc": "2.0"`)
	}
	if wire.Method == nil {
		return nil, id, invalidRequest("the message has no method")
	}
	message := &incoming{Params: wire.Params}
	if hasID {
		message.ID = id
	}
	if wire.Method[0] != '"' || json.Unmarshal(wire.Method, &message.Method) != nil {
		return nil, id, invalidRequest("the method must be a string")
	}
	if len(wire.Params) > 0 && wire.Params[0] != '{' && wire.Params[0] != '[' && !bytes.Equal(wire.Params, nullJSON) {
		return nil, id, invalidRequest("params must be an object or an array")
	}
	return message, nil, nil
}

func isRequestID(raw json.RawMessage) bool {
	return len(raw) > 0 && (raw[0] == '"' || raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9'))
}

// nestingDepth returns how deep the arrays and objects of valid JSON nest.
func nestingDepth(data []byte) int {
	depth, deepest := 0, 0
	inString, escaped := false, false
	for _, character := range data {
		switch {
		case escaped:
			escaped = false
		case inString:
			switch character {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
		case character == '"':
			inString = true
		case character == '{' || character == '[':
			depth++
			deepest = max(deepest, depth)
		case character == '}' || character == ']':
			depth--
		}
	}
	return deepest
}

// decodeParams decodes the params of a method into target, ignoring members
// the server does not use, as the protocol requires of a receiver.
func decodeParams(params json.RawMessage, target any) *ResponseError {
	if len(params) == 0 || bytes.Equal(params, nullJSON) {
		return invalidParams("params are required")
	}
	if params[0] != '{' {
		return invalidParams("params must be an object")
	}
	if err := json.Unmarshal(params, target); err != nil {
		return invalidParams("invalid params: %v", err)
	}
	return nil
}

type responseMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *ResponseError  `json:"error,omitempty"`
}

type notificationMessage struct {
	Version string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func encodeResult(id, result json.RawMessage) ([]byte, error) {
	return json.Marshal(responseMessage{Version: protocolVersion, ID: id, Result: result})
}

func encodeError(id json.RawMessage, failure *ResponseError) []byte {
	encoded, err := json.Marshal(responseMessage{Version: protocolVersion, ID: id, Error: failure})
	if err != nil {
		// Only Data can fail to encode, and the message alone still answers.
		encoded, _ = json.Marshal(responseMessage{Version: protocolVersion, ID: id, Error: &ResponseError{Code: failure.Code, Message: failure.Message}})
	}
	return encoded
}

func encodeNotification(method string, params any) ([]byte, error) {
	return json.Marshal(notificationMessage{Version: protocolVersion, Method: method, Params: params})
}
