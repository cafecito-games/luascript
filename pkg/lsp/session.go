package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

type lifecycleState int

const (
	stateUninitialized lifecycleState = iota
	stateRunning
	stateShutDown
)

// stopMode is how a session ends its accepted work.
type stopMode int

const (
	stopNone stopMode = iota
	// stopDrain finishes every queued request and pending diagnostic pass.
	// It is how a session ends when its client ends it.
	stopDrain
	// stopAbandon finishes only the tasks already running. It is how a
	// session ends when its context does or its output fails.
	stopAbandon
)

// session is the state of one Serve call. The dispatcher, which is the
// goroutine that called Serve, is the only writer of documents and of the
// lifecycle state, and it handles messages in receive order. Workers only
// take queued tasks and read immutable snapshots.
type session struct {
	server *Server
	limits Limits
	outbox *outbox
	// context is the parent of every request context. It ends when the
	// session abandons its work.
	context context.Context
	cancel  context.CancelFunc
	// tasks counts the workers.
	tasks sync.WaitGroup

	// state belongs to the dispatcher alone.
	state lifecycleState

	mutex          sync.Mutex
	queueChanged   *sync.Cond
	stopping       stopMode
	client         clientSettings
	defaultContext *analysis.ValidatedContext
	documents      map[string]*document
	openBytes      int
	generations    uint64
	requests       map[string]*request
	queue          []*request
	// pending holds when each changed document is due for diagnostics.
	pending map[string]time.Time
	// diagnosticsWake holds one token while the diagnostics worker has
	// state to look at again.
	diagnosticsWake chan struct{}
}

func newSession(ctx context.Context, server *Server, output io.Writer) *session {
	session := &session{
		server:          server,
		limits:          server.limits,
		documents:       make(map[string]*document),
		requests:        make(map[string]*request),
		pending:         make(map[string]time.Time),
		diagnosticsWake: make(chan struct{}, 1),
	}
	session.queueChanged = sync.NewCond(&session.mutex)
	session.context, session.cancel = context.WithCancel(context.WithoutCancel(ctx))
	session.outbox = newOutbox(output, session.isCurrent)
	return session
}

func (session *session) start() {
	go session.outbox.run()
	for range session.limits.MaxWorkers {
		session.tasks.Go(session.requestLoop)
	}
	session.tasks.Go(session.diagnosticsLoop)
}

func (session *session) stop(mode stopMode) {
	session.mutex.Lock()
	session.stopping = mode
	session.mutex.Unlock()
	if mode == stopAbandon {
		session.cancel()
	}
	session.queueChanged.Broadcast()
	session.wakeDiagnostics()
}

// dispatch handles messages until the session ends and reports how to end
// the work accepted so far.
func (session *session) dispatch(ctx context.Context, frames <-chan frameResult) (stopMode, error) {
	for {
		select {
		case <-ctx.Done():
			return stopAbandon, ctx.Err()
		case <-session.outbox.failed:
			return stopAbandon, nil
		case frame := <-frames:
			var tooLarge *frameTooLargeError
			switch {
			case frame.err == nil:
				if finished, err := session.receive(frame.body); finished {
					return stopDrain, err
				}
			case frame.err == io.EOF:
				return stopDrain, nil
			case errors.As(frame.err, &tooLarge):
				session.server.log.printf("skipped a message: %v", tooLarge)
				session.outbox.send(outgoing{payload: encodeError(nullJSON, invalidRequest("the %v", tooLarge))})
			default:
				return stopDrain, fmt.Errorf("lsp: %w", frame.err)
			}
		}
	}
}

// receive handles one message body. It reports whether the client asked the
// session to exit.
func (session *session) receive(body []byte) (finished bool, err error) {
	message, id, failure := decodeMessage(body, session.limits.MaxNestingDepth)
	if failure != nil {
		session.server.log.printf("rejected a message: %s", failure.Message)
		session.outbox.send(outgoing{payload: encodeError(id, failure)})
		return false, nil
	}
	if message.response {
		return false, nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			session.server.log.printf("recovered a panic handling %q: %v", message.Method, recovered)
			if message.isRequest() {
				session.outbox.send(outgoing{payload: encodeError(message.ID, &ResponseError{Code: CodeInternalError, Message: "the server failed to handle the request"})})
			}
			finished, err = false, nil
		}
	}()
	if message.isRequest() {
		session.receiveRequest(message)
		return false, nil
	}
	return session.receiveNotification(message)
}

func (session *session) receiveRequest(message *incoming) {
	fail := func(failure *ResponseError) {
		session.outbox.send(outgoing{payload: encodeError(message.ID, failure)})
	}
	switch session.state {
	case stateUninitialized:
		if message.Method != methodInitialize {
			fail(&ResponseError{Code: CodeServerNotInitialized, Message: "the server is not initialized"})
			return
		}
		result, failure := session.initialize(message.Params)
		if failure != nil {
			session.server.log.printf("initialize failed: %s", failure.Message)
			fail(failure)
			return
		}
		session.reply(message.ID, result)
	case stateShutDown:
		fail(invalidRequest("the server is shut down"))
	default:
		switch message.Method {
		case methodInitialize:
			fail(invalidRequest("the server is already initialized"))
		case methodShutdown:
			session.state = stateShutDown
			session.reply(message.ID, nil)
		default:
			session.enqueue(message)
		}
	}
}

func (session *session) receiveNotification(message *incoming) (finished bool, err error) {
	if message.Method == methodExit {
		if session.state != stateShutDown {
			return true, ErrExitBeforeShutdown
		}
		return true, nil
	}
	if session.state != stateRunning {
		return false, nil
	}
	handle, known := notificationRoutes[message.Method]
	if !known {
		return false, nil
	}
	if rejection := handle(session, message.Params); rejection != nil {
		session.reject(message.Method, rejection)
	}
	return false, nil
}

// reply answers a request the dispatcher handled itself.
func (session *session) reply(id json.RawMessage, result any) {
	encoded, err := json.Marshal(result)
	if err == nil {
		encoded, err = encodeResult(id, encoded)
	}
	if err != nil {
		session.outbox.send(outgoing{payload: encodeError(id, &ResponseError{Code: CodeInternalError, Message: "the result could not be encoded"})})
		return
	}
	session.outbox.send(outgoing{payload: encoded})
}

// notify sends a notification that no later change can make stale.
func (session *session) notify(method string, params any) {
	encoded, err := encodeNotification(method, params)
	if err != nil {
		session.server.log.printf("dropped a %s notification: %v", method, err)
		return
	}
	session.outbox.send(outgoing{payload: encoded})
}

const (
	messageTypeError = 1
	// maxShowMessageBytes bounds the text of one window/showMessage.
	maxShowMessageBytes = 1024
)

type showMessageParams struct {
	Type    int    `json:"type"`
	Message string `json:"message"`
}

// reject reports a notification the server did not apply. A notification
// has no response, so the reason goes to the log and to the user.
func (session *session) reject(method string, reason error) {
	text := fmt.Sprintf("%s rejected: %v", method, reason)
	session.server.log.printf("%s", text)
	session.showError(text)
}

func (session *session) showError(text string) {
	session.notify(methodShowMessage, showMessageParams{Type: messageTypeError, Message: boundText(text, maxShowMessageBytes)})
}

// boundText cuts text to at most limit bytes on a character boundary and
// marks the cut.
func boundText(text string, limit int) string {
	const ellipsis = "…"
	if len(text) <= limit {
		return text
	}
	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + ellipsis
}

// outgoing is one message for the client. A message that carries a snapshot
// is only written while that snapshot is still its document's current one.
type outgoing struct {
	payload  []byte
	snapshot *snapshot
}

// outboxCapacity bounds the messages waiting to be written. A sender blocks
// while the queue is full, which is what slows a session down to a client
// that does not read.
const outboxCapacity = 64

// outbox serializes every write to the output stream on one goroutine.
type outbox struct {
	output    io.Writer
	isCurrent func(*snapshot) bool
	messages  chan outgoing
	// aborted is closed when pending messages are to be dropped.
	aborted   chan struct{}
	abortOnce sync.Once
	// failed is closed when a write failed.
	failed chan struct{}
	// done is closed when the writer has returned.
	done chan struct{}

	mutex sync.Mutex
	err   error
}

func newOutbox(output io.Writer, isCurrent func(*snapshot) bool) *outbox {
	return &outbox{
		output:    output,
		isCurrent: isCurrent,
		messages:  make(chan outgoing, outboxCapacity),
		aborted:   make(chan struct{}),
		failed:    make(chan struct{}),
		done:      make(chan struct{}),
	}
}

func (outbox *outbox) send(message outgoing) {
	select {
	case outbox.messages <- message:
	case <-outbox.aborted:
	}
}

func (outbox *outbox) abort() {
	outbox.abortOnce.Do(func() { close(outbox.aborted) })
}

// close ends the writer once it has written what is queued. No send may
// follow it.
func (outbox *outbox) close() {
	close(outbox.messages)
}

func (outbox *outbox) failure() error {
	outbox.mutex.Lock()
	defer outbox.mutex.Unlock()
	return outbox.err
}

func (outbox *outbox) run() {
	defer close(outbox.done)
	for {
		select {
		case <-outbox.aborted:
			return
		case message, open := <-outbox.messages:
			if !open {
				return
			}
			// The check and the write are not atomic, and need not be: a
			// change that outdates the snapshot queues its own message
			// behind this one.
			if message.snapshot != nil && !outbox.isCurrent(message.snapshot) {
				continue
			}
			if err := writeFrame(outbox.output, message.payload); err != nil {
				outbox.mutex.Lock()
				outbox.err = err
				outbox.mutex.Unlock()
				close(outbox.failed)
				outbox.abort()
				return
			}
		}
	}
}
