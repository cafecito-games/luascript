package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

// DefaultServerName is the serverInfo.name reported when Options.Name is
// empty.
const DefaultServerName = "luascript"

// Options configures a Server. The zero value serves the default profile
// under DefaultLimits.
type Options struct {
	// Name, Version and Commit identify the build: serverInfo.name,
	// serverInfo.version and capabilities.experimental.luascript.commit of
	// the initialize result. An empty Name is DefaultServerName. An empty
	// Version or Commit is left out.
	Name    string
	Version string
	Commit  string

	// Profile is the host contract of every session. Nil is the validated
	// analysis.DefaultProfile: the live sandbox and no host declarations.
	Profile *analysis.ValidatedProfile
	// ProfileError is why the host has no profile to serve, typically the
	// error of analysis.ReadProfile. When set, every initialize request
	// fails with CodeInvalidParams and the session serves nothing, so a
	// rejected profile is never replaced by a broader one. It cannot be
	// combined with Profile.
	ProfileError error

	// DocumentContexts supplies initial contexts by exact, opaque URI.
	// NewServer validates and snapshots them against Profile. A matching
	// didOpen uses this context in place of the client's default. A later
	// setDocumentContext applies until close, and reopening starts from
	// the host context again. An unmatched URI uses the session default.
	DocumentContexts map[string]analysis.DocumentContext

	// Contributors are the host's trusted extensions, in registration
	// order: each adds diagnostics, completion items, hover text or code
	// actions after the server's own. NewServer rejects an invalid name, a
	// repeated name and a contributor without a callback. Without
	// contributors a server answers exactly as the analysis does.
	Contributors []Contributor

	// CodeActionDocumentation advertises host help for action kinds to
	// clients that support it. NewServer validates and snapshots entries
	// and their command arguments in registration order.
	CodeActionDocumentation []CodeActionDocumentation

	// Limits bounds the work of one session. Zero fields take the values
	// of DefaultLimits.
	Limits Limits

	// Log receives one line per rejected input, failed pass and recovered
	// panic. Nil discards them. Serve never writes anything but protocol
	// messages to its output stream.
	Log io.Writer
}

// Limits are the bounds of one session. A zero field means its default.
type Limits struct {
	// MaxMessageBytes bounds the body of one received message. A longer
	// message is skipped without being buffered and answered with
	// CodeInvalidRequest under a null id, because its own id was not read.
	MaxMessageBytes int
	// MaxNestingDepth bounds how deep the arrays and objects of a received
	// message nest.
	MaxNestingDepth int
	// MaxURIBytes bounds a document URI. A didOpen with a longer one is
	// rejected.
	MaxURIBytes int
	// MaxOpenDocuments bounds the documents open at once. A didOpen beyond
	// it is rejected.
	MaxOpenDocuments int
	// MaxOpenBytes bounds the text retained across all open documents. A
	// document whose text does not fit in what the others leave is not
	// retained and is diagnosed as source-limit, like one over
	// MaxSourceBytes.
	MaxOpenBytes int
	// MaxSourceBytes is the host ceiling on one document's text, which the
	// profile's compile.max_source_bytes can lower. Text over the active
	// limit is never analyzed or truncated: the document gets exactly one
	// source-limit diagnostic and its queries answer null.
	MaxSourceBytes int
	// MaxSyntaxDepth is analysis.SyntaxOptions.MaxDepth.
	MaxSyntaxDepth int
	// Semantic bounds inference, as analysis.SemanticOptions does.
	Semantic analysis.SemanticOptions
	// MaxWorkers is the number of requests answered concurrently. One
	// further worker computes diagnostics.
	MaxWorkers int
	// MaxQueuedRequests bounds the requests waiting for a worker. A request
	// beyond it is answered at once with CodeRequestFailed.
	MaxQueuedRequests int
	// MaxCompletionItems bounds completion and inline completion lists. An
	// ordinary completion list that was cut says so in isIncomplete. It can be at most analysis.MaxCompletionItems.
	MaxCompletionItems int
	// MaxDiagnostics bounds the diagnostics published for one document. A
	// longer set keeps its first entries in published order and gains an
	// analysis-limit warning naming LimitDiagnostics.
	MaxDiagnostics int
	// MaxResultBytes bounds one serialized result. A completion list is
	// shortened to fit and marked incomplete, a diagnostic set is shortened
	// with an analysis-limit warning, and inline completions keep the
	// longest prefix that fits. An oversized first inline item and other
	// results over the limit fail with CodeRequestFailed.
	MaxResultBytes int
	// DiagnosticDelay is how long after a change a document's diagnostics
	// are computed, from the newest text and context at that moment, so a
	// burst of edits is diagnosed once. Later changes do not push a
	// scheduled pass back, so a document that never stops changing is
	// still diagnosed once per delay. Negative means no delay.
	DiagnosticDelay time.Duration
}

// The limits an analysis-limit diagnostic of the server names, next to those
// of the analysis itself.
const (
	// LimitDiagnostics is Limits.MaxDiagnostics.
	LimitDiagnostics analysis.SemanticLimit = "diagnostics"
	// LimitDiagnosticBytes is Limits.MaxResultBytes applied to a published
	// diagnostic set.
	LimitDiagnosticBytes analysis.SemanticLimit = LimitResultBytes
)

// DefaultLimits returns the limits a zero Limits resolves to.
func DefaultLimits() Limits {
	return Limits{
		MaxMessageBytes:    4 << 20,
		MaxNestingDepth:    analysis.MaxNestingDepth,
		MaxURIBytes:        4096,
		MaxOpenDocuments:   256,
		MaxOpenBytes:       8 << 20,
		MaxSourceBytes:     luascript.DefaultMaxSourceBytes,
		MaxSyntaxDepth:     analysis.DefaultMaxSyntaxDepth,
		Semantic:           analysis.SemanticOptions{MaxPasses: analysis.DefaultMaxInferencePasses, MaxSteps: analysis.DefaultMaxInferenceSteps, MaxEffectSteps: analysis.DefaultMaxEffectSteps},
		MaxWorkers:         4,
		MaxQueuedRequests:  64,
		MaxCompletionItems: analysis.DefaultMaxCompletionItems,
		MaxDiagnostics:     1000,
		MaxResultBytes:     4 << 20,
		DiagnosticDelay:    30 * time.Millisecond,
	}
}

func (limits Limits) withDefaults() (Limits, error) {
	defaults := DefaultLimits()
	fields := []struct {
		name     string
		value    *int
		fallback int
	}{
		{"MaxMessageBytes", &limits.MaxMessageBytes, defaults.MaxMessageBytes},
		{"MaxNestingDepth", &limits.MaxNestingDepth, defaults.MaxNestingDepth},
		{"MaxURIBytes", &limits.MaxURIBytes, defaults.MaxURIBytes},
		{"MaxOpenDocuments", &limits.MaxOpenDocuments, defaults.MaxOpenDocuments},
		{"MaxOpenBytes", &limits.MaxOpenBytes, defaults.MaxOpenBytes},
		{"MaxSourceBytes", &limits.MaxSourceBytes, defaults.MaxSourceBytes},
		{"MaxSyntaxDepth", &limits.MaxSyntaxDepth, defaults.MaxSyntaxDepth},
		{"Semantic.MaxPasses", &limits.Semantic.MaxPasses, defaults.Semantic.MaxPasses},
		{"Semantic.MaxSteps", &limits.Semantic.MaxSteps, defaults.Semantic.MaxSteps},
		{"Semantic.MaxEffectSteps", &limits.Semantic.MaxEffectSteps, defaults.Semantic.MaxEffectSteps},
		{"MaxWorkers", &limits.MaxWorkers, defaults.MaxWorkers},
		{"MaxQueuedRequests", &limits.MaxQueuedRequests, defaults.MaxQueuedRequests},
		{"MaxCompletionItems", &limits.MaxCompletionItems, defaults.MaxCompletionItems},
		{"MaxDiagnostics", &limits.MaxDiagnostics, defaults.MaxDiagnostics},
		{"MaxResultBytes", &limits.MaxResultBytes, defaults.MaxResultBytes},
	}
	for _, field := range fields {
		if *field.value < 0 {
			return Limits{}, fmt.Errorf("lsp: Limits.%s is negative", field.name)
		}
		if *field.value == 0 {
			*field.value = field.fallback
		}
	}
	if limits.MaxCompletionItems > analysis.MaxCompletionItems {
		return Limits{}, fmt.Errorf("lsp: Limits.MaxCompletionItems is over %d", analysis.MaxCompletionItems)
	}
	switch {
	case limits.DiagnosticDelay == 0:
		limits.DiagnosticDelay = defaults.DiagnosticDelay
	case limits.DiagnosticDelay < 0:
		limits.DiagnosticDelay = 0
	}
	return limits, nil
}

// Server answers Language Server Protocol 3.17 sessions for one host
// profile. It is immutable and safe for concurrent use: every Serve call is
// an independent session that shares nothing with any other.
type Server struct {
	name             string
	version          string
	commit           string
	profile          *analysis.ValidatedProfile
	profileError     error
	documentContexts map[string]*analysis.ValidatedContext
	apiDocument      virtualAPI
	limits           Limits
	// contributors are in registration order, which is the order they are
	// called in and the order of what they add.
	contributors        []Contributor
	codeActionProviders []codeActionProvider
	features            []feature
	routes              map[string]prepareFunc
	log                 *lineLog
	hooks               hooks
}

// hooks are seams for the package's own tests.
type hooks struct {
	// analyzed runs on the diagnostics worker after a snapshot was analyzed
	// and before its publication is queued.
	analyzed func(uri string, version int)
}

// NewServer validates options and returns a server for them.
func NewServer(options Options) (*Server, error) {
	return newServer(options, builtinFeatures())
}

func newServer(options Options, features []feature) (*Server, error) {
	limits, err := options.Limits.withDefaults()
	if err != nil {
		return nil, err
	}
	if err := validateContributors(options.Contributors); err != nil {
		return nil, err
	}
	documentation, err := encodeCodeActionDocumentation(options.CodeActionDocumentation)
	if err != nil {
		return nil, err
	}
	server := &Server{
		name:                options.Name,
		version:             options.Version,
		commit:              options.Commit,
		profile:             options.Profile,
		profileError:        options.ProfileError,
		limits:              limits,
		contributors:        slices.Clone(options.Contributors),
		codeActionProviders: codeActionProviders(options.Contributors),
		routes:              make(map[string]prepareFunc),
		log:                 &lineLog{output: options.Log},
	}
	if len(server.codeActionProviders) > 0 {
		features = append(features, codeActionFeature(documentation))
	}
	server.features = features
	if server.name == "" {
		server.name = DefaultServerName
	}
	switch {
	case server.profile != nil && server.profileError != nil:
		return nil, errors.New("lsp: Options.Profile and Options.ProfileError are mutually exclusive")
	case server.profile == nil && server.profileError == nil:
		server.profile, err = analysis.ValidateProfile(analysis.DefaultProfile())
		if err != nil {
			return nil, fmt.Errorf("lsp: the default profile is invalid: %w", err)
		}
	}
	if len(options.DocumentContexts) != 0 {
		if server.profileError != nil {
			return nil, errors.New("lsp: Options.DocumentContexts requires a valid profile")
		}
		server.documentContexts = make(map[string]*analysis.ValidatedContext, len(options.DocumentContexts))
		for _, uri := range slices.Sorted(maps.Keys(options.DocumentContexts)) {
			if uri == "" || !utf8.ValidString(uri) || len(uri) > limits.MaxURIBytes || isAPIDocumentURI(uri) {
				return nil, fmt.Errorf("lsp: invalid document context URI %q", uri)
			}
			initial, err := server.profile.ValidateContext(options.DocumentContexts[uri])
			if err != nil {
				return nil, fmt.Errorf("lsp: document context for %q: %w", uri, err)
			}
			server.documentContexts[uri] = initial
		}
	}
	server.apiDocument.profile = server.profile
	server.apiDocument.limit = limits.MaxResultBytes
	for _, feature := range features {
		for method, prepare := range feature.requests {
			if _, duplicate := server.routes[method]; duplicate {
				return nil, fmt.Errorf("lsp: two features answer %s", method)
			}
			server.routes[method] = prepare
		}
	}
	return server, nil
}

// ErrExitBeforeShutdown is returned by Serve when the client sent exit
// without a preceding shutdown request, which the protocol treats as an
// abnormal end.
var ErrExitBeforeShutdown = errors.New("lsp: exit received before shutdown")

// Serve runs one session: it reads Content-Length framed LSP 3.17 messages
// from input and writes framed messages, and nothing else, to output.
//
// Serve returns nil when the client sends exit after shutdown, and when
// input ends between two messages. It returns ErrExitBeforeShutdown for
// exit without shutdown and an error wrapping ErrMalformedFrame when input
// cannot be framed. In all four cases it first answers every request and
// publishes every diagnostic pass it had accepted, so a complete transcript
// piped through a session yields a complete reply. It returns the error of
// a failed write, and the context's error when ctx ends first, without
// finishing that work.
//
// Serve reads and writes only the two streams. It does not close them, and
// a read or write that is blocked when ctx ends is abandoned rather than
// awaited, so a host that cancels a session should also close its streams.
func (server *Server) Serve(ctx context.Context, input io.Reader, output io.Writer) error {
	if ctx == nil || input == nil || output == nil {
		return errors.New("lsp: Serve needs a context, an input and an output")
	}
	session := newSession(ctx, server, output)
	defer session.cancel()
	// Keep failures connected to the workers until the last write. A
	// broken pipe can interrupt a contributor even after EOF, and a host
	// cancellation can leave a blocked Write behind.
	written := make(chan error, 1)
	go func() {
		err := session.outbox.run()
		if err != nil {
			session.cancel()
		}
		written <- err
	}()

	frames := make(chan frameResult)
	stopReading := make(chan struct{})
	defer close(stopReading)
	go readFrames(newFrameReader(input, server.limits.MaxMessageBytes), frames, stopReading)

	session.start()
	err := session.dispatch(frames)
	session.stop()
	session.tasks.Wait()
	session.outbox.close()
	select {
	case writeError := <-written:
		if writeError != nil && err == nil {
			return fmt.Errorf("lsp: writing a message: %w", writeError)
		}
	case <-ctx.Done():
	}
	if err == nil {
		return ctx.Err()
	}
	return err
}

type frameResult struct {
	body []byte
	err  error
}

// readFrames feeds frames to the dispatcher until one fails. It runs apart
// from the dispatcher because a blocked Read cannot be interrupted.
func readFrames(reader *frameReader, frames chan<- frameResult, stop <-chan struct{}) {
	for {
		body, err := reader.read()
		var tooLarge *frameTooLargeError
		select {
		case frames <- frameResult{body: body, err: err}:
		case <-stop:
			return
		}
		if err != nil && !errors.As(err, &tooLarge) {
			return
		}
	}
}

// lineLog serializes log lines of every session of a server.
type lineLog struct {
	mutex  sync.Mutex
	output io.Writer
}

func (log *lineLog) printf(format string, arguments ...any) {
	if log.output == nil {
		return
	}
	log.mutex.Lock()
	defer log.mutex.Unlock()
	_, _ = fmt.Fprintf(log.output, "lsp: "+format+"\n", arguments...)
}
