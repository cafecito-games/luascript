package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// task is the part of a request that a worker runs. It returns the result
// to encode, or a *ResponseError to answer with.
type task func(ctx context.Context) (any, error)

// request is one accepted request on its way to exactly one response.
type request struct {
	id     json.RawMessage
	method string
	task   task
	// context ends when the client cancels the request and when the
	// session abandons its work.
	context context.Context
	cancel  context.CancelFunc
	// responded is set by whoever answers first: the worker with a result,
	// or the dispatcher with a cancellation.
	responded atomic.Bool
}

// enqueue prepares a request on the dispatcher and queues its task. Every
// way out answers the request or leaves it queued to be answered.
func (session *session) enqueue(message *incoming) {
	fail := func(failure *ResponseError) {
		session.outbox.send(outgoing{payload: encodeError(message.ID, failure)})
	}
	prepare, known := session.server.routes[message.Method]
	if !known {
		fail(&ResponseError{Code: CodeMethodNotFound, Message: fmt.Sprintf("method %q is not supported", boundText(message.Method, 128))})
		return
	}
	key := requestKey(message.ID)
	session.mutex.Lock()
	_, duplicate := session.requests[key]
	queued := len(session.queue)
	session.mutex.Unlock()
	if duplicate {
		fail(invalidRequest("a request with id %s is still in flight", boundText(string(message.ID), 128)))
		return
	}
	if queued >= session.limits.MaxQueuedRequests {
		fail(&ResponseError{
			Code:    CodeRequestFailed,
			Message: fmt.Sprintf("the server is overloaded: %d requests are waiting, which is the limit", queued),
			Data:    OverloadData{Limit: LimitQueuedRequests, Maximum: session.limits.MaxQueuedRequests},
		})
		return
	}
	prepared, err := prepare(session, message.Params)
	if err != nil {
		fail(asResponseError(err))
		return
	}
	accepted := &request{id: message.ID, method: message.Method, task: prepared}
	accepted.context, accepted.cancel = context.WithCancel(session.context)
	session.mutex.Lock()
	session.requests[key] = accepted
	session.queue = append(session.queue, accepted)
	session.mutex.Unlock()
	session.queueChanged.Signal()
}

// requestKey identifies a request by the value of its id rather than by its
// spelling, so that "job-1" and "job\u002d1", or 7 and 7.0, name the same
// request. A string and a number never collide.
func requestKey(id json.RawMessage) string {
	var text string
	if len(id) > 0 && id[0] == '"' && json.Unmarshal(id, &text) == nil {
		return "s" + text
	}
	number, err := strconv.ParseFloat(string(id), 64)
	switch {
	case err != nil:
		return "n" + string(id)
	case number == 0:
		// Zero has a signed spelling that names the same value.
		return "n0"
	case bytes.ContainsAny(id, ".eE"):
		return "n" + strconv.FormatFloat(number, 'f', -1, 64)
	default:
		// A plain integer is already canonical, and keeping its digits
		// tells apart integers a float cannot.
		return "n" + string(id)
	}
}

type cancelParams struct {
	ID json.RawMessage `json:"id"`
}

// cancelRequest answers a request that is still waiting or running with
// CodeRequestCancelled. A request that was already answered, or never
// existed, is left alone, as the protocol asks.
func (session *session) cancelRequest(params json.RawMessage) error {
	var decoded cancelParams
	if failure := decodeParams(params, &decoded); failure != nil || !isRequestID(decoded.ID) {
		return nil
	}
	session.mutex.Lock()
	canceled, known := session.requests[requestKey(decoded.ID)]
	if known {
		// A waiting request gives its place in the queue back at once.
		session.queue = slices.DeleteFunc(session.queue, func(queued *request) bool { return queued == canceled })
	}
	session.mutex.Unlock()
	if known {
		session.respond(canceled, nil, &ResponseError{Code: CodeRequestCancelled, Message: "the request was canceled"})
	}
	return nil
}

// respond sends the one response of a request. Later calls do nothing.
func (session *session) respond(answered *request, result json.RawMessage, failure *ResponseError) {
	if !answered.responded.CompareAndSwap(false, true) {
		return
	}
	answered.cancel()
	session.mutex.Lock()
	delete(session.requests, requestKey(answered.id))
	session.mutex.Unlock()
	if failure != nil {
		session.outbox.send(outgoing{payload: encodeError(answered.id, failure)})
		return
	}
	encoded, err := encodeResult(answered.id, result)
	if err != nil {
		encoded = encodeError(answered.id, &ResponseError{Code: CodeInternalError, Message: "the result could not be encoded"})
	}
	session.outbox.send(outgoing{payload: encoded})
}

func (session *session) requestLoop() {
	for {
		next := session.nextRequest()
		if next == nil {
			return
		}
		session.run(next)
	}
}

// nextRequest blocks for the next queued request. It returns nil when the
// session abandons its work, and when it drains and nothing is queued.
func (session *session) nextRequest() *request {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	for len(session.queue) == 0 && session.stopping == stopNone {
		session.queueChanged.Wait()
	}
	if session.stopping == stopAbandon || len(session.queue) == 0 {
		return nil
	}
	next := session.queue[0]
	session.queue = slices.Delete(session.queue, 0, 1)
	return next
}

func (session *session) run(running *request) {
	result, err := session.execute(running)
	if err != nil {
		session.respond(running, nil, asResponseError(err))
		return
	}
	encoded, ok := result.(json.RawMessage)
	if !ok {
		encoded, err = json.Marshal(result)
		if err != nil {
			session.server.log.printf("the result of %q could not be encoded: %v", running.method, err)
			session.respond(running, nil, &ResponseError{Code: CodeInternalError, Message: "the result could not be encoded"})
			return
		}
	}
	if len(encoded) > session.limits.MaxResultBytes {
		session.respond(running, nil, &ResponseError{
			Code:    CodeRequestFailed,
			Message: fmt.Sprintf("the result is %d bytes, over the limit of %d bytes", len(encoded), session.limits.MaxResultBytes),
			Data:    OverloadData{Limit: LimitResultBytes, Maximum: session.limits.MaxResultBytes},
		})
		return
	}
	session.respond(running, encoded, nil)
}

// execute runs a task and turns a panic into the failure of that request
// alone.
func (session *session) execute(running *request) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			session.server.log.printf("recovered a panic answering %q: %v", running.method, recovered)
			result, err = nil, &ResponseError{Code: CodeInternalError, Message: "the server failed to answer the request"}
		}
	}()
	return running.task(running.context)
}

func asResponseError(err error) *ResponseError {
	var failure *ResponseError
	if errors.As(err, &failure) {
		return failure
	}
	return &ResponseError{Code: CodeInternalError, Message: err.Error()}
}

func (session *session) wakeDiagnostics() {
	select {
	case session.diagnosticsWake <- struct{}{}:
	default:
	}
}

// diagnosticsLoop publishes the diagnostics of each changed document once
// its delay has passed.
func (session *session) diagnosticsLoop() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	<-timer.C
	for {
		due, wait, running := session.nextDiagnostics()
		switch {
		case !running:
			return
		case due != nil:
			session.publishDiagnostics(due)
		case wait > 0:
			timer.Reset(wait)
			select {
			case <-session.diagnosticsWake:
				timer.Stop()
			case <-timer.C:
			}
		default:
			<-session.diagnosticsWake
		}
	}
}

// nextDiagnostics returns the current snapshot of the document that is due
// first, or how long until one is, which is zero when none is pending.
func (session *session) nextDiagnostics() (due *snapshot, wait time.Duration, running bool) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.stopping == stopAbandon {
		return nil, 0, false
	}
	if len(session.pending) == 0 {
		return nil, 0, session.stopping == stopNone
	}
	// Ties go to the smaller URI so that the order never depends on map
	// iteration.
	var first string
	var earliest time.Time
	found := false
	for uri, at := range session.pending {
		if !found || at.Before(earliest) || at.Equal(earliest) && uri < first {
			first, earliest, found = uri, at, true
		}
	}
	if remaining := time.Until(earliest); remaining > 0 && session.stopping == stopNone {
		return nil, remaining, true
	}
	delete(session.pending, first)
	return session.documents[first].snapshot, 0, true
}
