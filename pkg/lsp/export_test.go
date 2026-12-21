package lsp

import (
	"context"
	"encoding/json"
)

// NewServerWithRequest returns a server that also answers method by calling
// handle on a worker, which is how tests occupy workers and fail tasks.
func NewServerWithRequest(options Options, method string, handle func(ctx context.Context, params json.RawMessage) (any, error)) (*Server, error) {
	extra := feature{
		advertise: func(map[string]any) {},
		requests: map[string]prepareFunc{method: func(_ *session, params json.RawMessage) (task, error) {
			return func(ctx context.Context) (any, error) { return handle(ctx, params) }, nil
		}},
	}
	return newServer(options, append(builtinFeatures(), extra))
}

// OnAnalyzed installs a function the diagnostics worker calls after it
// analyzed a snapshot and before it queues the publication.
func (server *Server) OnAnalyzed(analyzed func(uri string, version int)) {
	server.hooks.analyzed = analyzed
}

// MaxShowMessageBytes is the bound of one window/showMessage text.
const MaxShowMessageBytes = maxShowMessageBytes
