package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// document is one open text document. The dispatcher replaces its snapshot
// on every accepted change and never mutates a snapshot.
type document struct {
	uri string
	// generation tells one open of a URI from a later reopen.
	generation uint64
	version    int
	// contextRevision counts the effective context replacements.
	contextRevision uint64
	context         *analysis.ValidatedContext
	snapshot        *snapshot
	// retainedBytes is the text the snapshot holds, which is none for text
	// over the active limit.
	retainedBytes int
}

// snapshotKey identifies the inputs a result was computed from.
type snapshotKey struct {
	uri             string
	generation      uint64
	version         int
	contextRevision uint64
}

// snapshot is the immutable state of a document between two changes. Every
// query and diagnostic pass over it shares one analysis.
type snapshot struct {
	key     snapshotKey
	text    []byte
	context *analysis.ValidatedContext
	options analysis.DiagnoseOptions
	// overLimit is the only diagnostic of text that was not retained.
	overLimit *analysis.Diagnostic
	// current ends when the document gets a newer snapshot or closes and
	// when the session abandons its work: from then on a diagnostic pass
	// over the snapshot cannot be published.
	current   context.Context
	supersede context.CancelFunc

	once      sync.Once
	diagnosis *analysis.Diagnosis
	err       error
}

// analyze returns the diagnosis of the snapshot, computing it on first use.
// Its View is nil for text over the active limit.
func (snapshot *snapshot) analyze() (*analysis.Diagnosis, error) {
	snapshot.once.Do(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				snapshot.diagnosis, snapshot.err = nil, fmt.Errorf("the analysis panicked: %v", recovered)
			}
		}()
		if snapshot.overLimit != nil {
			snapshot.diagnosis = &analysis.Diagnosis{Diagnostics: []analysis.Diagnostic{*snapshot.overLimit}}
			return
		}
		snapshot.diagnosis, snapshot.err = analysis.Diagnose(snapshot.text, snapshot.context, snapshot.options)
	})
	return snapshot.diagnosis, snapshot.err
}

// isCurrent reports whether a snapshot is still what its document holds, so
// that a result computed from it may be published.
func (session *session) isCurrent(candidate *snapshot) bool {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	document, open := session.documents[candidate.key.uri]
	return open && document.snapshot == candidate
}

// currentSnapshot returns the snapshot of an open document.
func (session *session) currentSnapshot(uri string) (*snapshot, bool) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	document, open := session.documents[uri]
	if !open {
		return nil, false
	}
	return document.snapshot, true
}

// replaceSnapshot gives a document new text, or with a nil text only a new
// context, and schedules its diagnostics. The caller holds the
// session mutex.
func (session *session) replaceSnapshot(document *document, text *string) {
	next := &snapshot{
		key: snapshotKey{
			uri:             document.uri,
			generation:      document.generation,
			version:         document.version,
			contextRevision: document.contextRevision,
		},
		context: document.context,
		options: analysis.DiagnoseOptions{
			MaxSourceBytes: session.limits.MaxSourceBytes,
			MaxDepth:       session.limits.MaxSyntaxDepth,
			Semantic:       session.limits.Semantic,
		},
	}
	next.current, next.supersede = context.WithCancel(session.context)
	if previous := document.snapshot; previous != nil {
		previous.supersede()
	}
	if previous := document.snapshot; text == nil && previous != nil {
		next.text, next.overLimit = previous.text, previous.overLimit
	} else if text != nil {
		session.openBytes -= document.retainedBytes
		document.retainedBytes = 0
		sourceLimit := session.server.profile.MaxSourceBytes(session.limits.MaxSourceBytes)
		budget := max(session.limits.MaxOpenBytes-session.openBytes, 0)
		switch size := len(*text); {
		case size > sourceLimit:
			diagnostic := analysis.SourceLimitDiagnostic(sourceLimit, size)
			next.overLimit = &diagnostic
		case size > budget:
			diagnostic := analysis.SourceLimitDiagnostic(budget, size)
			diagnostic.Message = fmt.Sprintf("source is %d bytes, over the %d bytes left of the %d bytes of open text the server retains",
				size, budget, session.limits.MaxOpenBytes)
			next.overLimit = &diagnostic
		default:
			next.text = []byte(*text)
			document.retainedBytes = size
			session.openBytes += size
		}
	}
	document.snapshot = next
	// A pass that is already due is not pushed back, so a document that
	// keeps changing is still diagnosed.
	if _, scheduled := session.pending[document.uri]; !scheduled {
		session.pending[document.uri] = time.Now().Add(session.limits.DiagnosticDelay)
		session.wakeDiagnostics()
	}
}

type textDocumentItem struct {
	URI     *string `json:"uri"`
	Version *int    `json:"version"`
	Text    *string `json:"text"`
}

type didOpenParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

type contentChange struct {
	Range json.RawMessage `json:"range"`
	Text  *string         `json:"text"`
}

type didChangeParams struct {
	TextDocument   textDocumentItem `json:"textDocument"`
	ContentChanges []contentChange  `json:"contentChanges"`
}

type didCloseParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

type setDocumentContextParams struct {
	URI     *string         `json:"uri"`
	Context json.RawMessage `json:"context"`
}

// notificationRoutes are the notifications that change session state. They
// run on the dispatcher, in receive order, and must not block on analysis.
// An error means the notification was not applied.
var notificationRoutes = map[string]func(session *session, params json.RawMessage) error{
	methodInitialized:        func(*session, json.RawMessage) error { return nil },
	methodDidOpen:            (*session).didOpen,
	methodDidChange:          (*session).didChange,
	methodDidClose:           (*session).didClose,
	methodSetDocumentContext: (*session).setDocumentContext,
	methodCancelRequest:      (*session).cancelRequest,
}

func paramsError(params json.RawMessage, target any) error {
	if failure := decodeParams(params, target); failure != nil {
		return errors.New(failure.Message)
	}
	return nil
}

func (session *session) didOpen(params json.RawMessage) error {
	var decoded didOpenParams
	if err := paramsError(params, &decoded); err != nil {
		return err
	}
	item := decoded.TextDocument
	if item.URI == nil || item.Version == nil || item.Text == nil {
		return errors.New("textDocument needs uri, version and text")
	}
	if isAPIDocumentURI(*item.URI) {
		return nil
	}
	if len(*item.URI) > session.limits.MaxURIBytes {
		return fmt.Errorf("the URI is %d bytes, over the limit of %d bytes", len(*item.URI), session.limits.MaxURIBytes)
	}
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if _, open := session.documents[*item.URI]; open {
		return fmt.Errorf("%q is already open", *item.URI)
	}
	if len(session.documents) >= session.limits.MaxOpenDocuments {
		return fmt.Errorf("%q was not opened: %d documents are open, which is the limit", *item.URI, len(session.documents))
	}
	initial := session.server.documentContexts[*item.URI]
	if initial == nil {
		initial = session.defaultContext
	}
	session.generations++
	opened := &document{
		uri:        *item.URI,
		generation: session.generations,
		version:    *item.Version,
		context:    initial,
	}
	session.documents[opened.uri] = opened
	session.replaceSnapshot(opened, item.Text)
	return nil
}

func (session *session) didChange(params json.RawMessage) error {
	var decoded didChangeParams
	if err := paramsError(params, &decoded); err != nil {
		return err
	}
	item := decoded.TextDocument
	if item.URI == nil || item.Version == nil {
		return errors.New("textDocument needs uri and version")
	}
	if isAPIDocumentURI(*item.URI) {
		return nil
	}
	if len(decoded.ContentChanges) == 0 {
		return fmt.Errorf("the change of %q carries no text", *item.URI)
	}
	var text *string
	for _, change := range decoded.ContentChanges {
		if change.Range != nil && string(change.Range) != string(nullJSON) {
			return fmt.Errorf("%q needs the full text: the server does not accept ranged changes", *item.URI)
		}
		if change.Text == nil {
			return fmt.Errorf("a content change of %q has no text", *item.URI)
		}
		text = change.Text
	}
	session.mutex.Lock()
	defer session.mutex.Unlock()
	changed, open := session.documents[*item.URI]
	if !open {
		return fmt.Errorf("%q is not open", *item.URI)
	}
	if *item.Version <= changed.version {
		return fmt.Errorf("version %d of %q is not newer than version %d", *item.Version, *item.URI, changed.version)
	}
	changed.version = *item.Version
	session.replaceSnapshot(changed, text)
	return nil
}

type publishDiagnosticsParams struct {
	URI         string `json:"uri"`
	Version     *int   `json:"version,omitempty"`
	Diagnostics []any  `json:"diagnostics"`
}

func (session *session) didClose(params json.RawMessage) error {
	var decoded didCloseParams
	if err := paramsError(params, &decoded); err != nil {
		return err
	}
	if decoded.TextDocument.URI == nil {
		return errors.New("textDocument needs a uri")
	}
	uri := *decoded.TextDocument.URI
	if isAPIDocumentURI(uri) {
		return nil
	}
	session.mutex.Lock()
	closed, open := session.documents[uri]
	if open {
		session.openBytes -= closed.retainedBytes
		closed.snapshot.supersede()
		delete(session.documents, uri)
		delete(session.pending, uri)
	}
	session.mutex.Unlock()
	if !open {
		return fmt.Errorf("%q is not open", uri)
	}
	// Queued after the document is gone, so the writer drops any pass that
	// was computed for it and this is the last word on the URI.
	session.notify(methodPublishDiagnostics, publishDiagnosticsParams{URI: uri, Diagnostics: []any{}})
	return nil
}

func (session *session) setDocumentContext(params json.RawMessage) error {
	var decoded setDocumentContextParams
	if err := paramsError(params, &decoded); err != nil {
		return err
	}
	if decoded.URI == nil {
		return errors.New("params need a uri")
	}
	if decoded.Context == nil {
		return fmt.Errorf("the push for %q has no context", *decoded.URI)
	}
	// Only the dispatcher changes documents, so the document stays open
	// while its context is validated outside the mutex.
	session.mutex.Lock()
	target, open := session.documents[*decoded.URI]
	session.mutex.Unlock()
	if !open {
		return fmt.Errorf("%q is not open", *decoded.URI)
	}
	replacement, err := session.server.profile.LoadContext(decoded.Context)
	if err != nil {
		return fmt.Errorf("the context for %q is invalid and the previous one stays in effect: %w (supported context versions: %v)",
			*decoded.URI, err, analysis.SupportedDocumentContextVersions())
	}
	// Equality only reads immutable contexts, and only the dispatcher can
	// replace target.context.
	if replacement.Equal(target.context) {
		return nil
	}
	session.mutex.Lock()
	target.context = replacement
	target.contextRevision++
	session.replaceSnapshot(target, nil)
	session.mutex.Unlock()
	session.refreshDocumentViews()
	return nil
}
