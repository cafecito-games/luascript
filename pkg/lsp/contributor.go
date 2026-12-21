package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// Contributor is a trusted, in-process extension of a server: host analysis
// that adds to what the server computes itself and never replaces it. A
// host registers contributors in Options.Contributors. Each callback is
// optional, and a contributor needs at least one.
//
// # Ordering
//
// The server always computes its own result first. It then calls the
// contributors in registration order, one after the other, and places what
// they return after its own:
//
//   - Diagnostics of every contributor merge with the built-in ones through
//     analysis.MergeDiagnostics, whose total order by range, code, message
//     and data is the published order whoever reported a finding.
//   - Completion items follow the built-in items, in registration order and
//     in the order each contributor returned them.
//   - Hover text follows the built-in text, one section per contributor in
//     registration order.
//   - Code actions follow the built-in actions the same way.
//
// # Validation
//
// A contributor is trusted to behave, but what it returns is still checked
// before any of it reaches a client: every range must lie inside the
// document, every diagnostic code must sit in the contributor's namespace
// and every result is subject to the Limits of the session. One invalid
// value rejects the whole result of that request or diagnostic pass; a
// result is never repaired, shortened to its valid part or published
// without the contributor. Each callback documents its own rules.
//
// # Failures
//
// A callback that returns an error, panics or returns an invalid value
// fails only the work it was called for. A request is answered with
// CodeInternalError. A diagnostic pass publishes nothing, so the client
// keeps the last complete set, and is reported once with a
// window/showMessage error. Either way the failure is written to
// Options.Log with the contributor's name, the session goes on, and the
// next request or pass calls the contributor again.
//
// # Cancellation
//
// Cancellation is cooperative. The server cannot interrupt a callback, so
// a contributor is trusted to watch its context and return promptly once
// it ends; what it returns after that is discarded. The context of a
// request ends when the client cancels the request with $/cancelRequest
// and when the session ends. The client gets its CodeRequestCancelled
// answer at once, but the worker stays occupied until the callback
// returns. The context of a diagnostic pass ends when the document
// changes, gets a new context or closes, and when the session ends, since
// the pass can no longer be published.
//
// # Concurrency and isolation
//
// Callbacks run on the session's workers, so one contributor is called
// concurrently for different requests, documents and sessions and must be
// safe for that. Everything a callback receives is immutable or a copy. A
// contributor must not retain or change a value after returning it, and
// is bound by the rules of the server: it must not resolve a URI, read or
// write a file, start a process, open a connection or run Lua.
type Contributor struct {
	// Name identifies the contributor in logs and failures and is the
	// namespace of its diagnostic codes. It is made of lowercase letters,
	// digits and hyphens, starts with a letter, is unique among the
	// contributors of a server and is not analysis.DiagnosticSource.
	Name string

	// Diagnostics returns the host's findings about a document. It runs in
	// every diagnostic pass over a document whose text was analyzed, after
	// the built-in diagnostics were computed.
	//
	// Each diagnostic needs a Range inside the document, a Severity the
	// protocol defines, a nonempty Message and a Code of the form
	// "<Name>.<code>". Its Source is the contributor's Name: an empty
	// Source is filled in and any other is rejected. Data must encode as
	// JSON. The Range of each Related place must lie inside the document
	// and its Message must not be empty. Span fields are derived from the
	// ranges and need not be set.
	//
	// The merged set is bounded by Limits.MaxDiagnostics and
	// Limits.MaxResultBytes like any other.
	Diagnostics func(ctx context.Context, document Document) ([]analysis.Diagnostic, error)

	// Completion returns further candidates at a cursor.
	//
	// Each item needs a nonempty Label, a Kind the protocol defines and an
	// InsertTextFormat, which may be analysis.InsertTextSnippet only when
	// the request's Options report SnippetSupport. Its TextEdit range must
	// lie inside the document, stay on one line and touch the cursor;
	// CompletionRequest.Replace is the range the built-in items use.
	// Documentation, when present, must be in the request's
	// DocumentationFormat. SortText is assigned by the server so that the
	// items sort after the built-in ones in the order returned.
	//
	// The combined list is bounded by Limits.MaxCompletionItems and
	// Limits.MaxResultBytes. Built-in items are kept first, and a list that
	// was cut says so in isIncomplete.
	Completion func(ctx context.Context, request CompletionRequest) ([]analysis.CompletionItem, error)

	// Hover returns further text about what is under a cursor, or nil for
	// nothing.
	//
	// The Contents must be nonempty and in the request's ContentFormat,
	// and the Range must lie inside the document and touch the cursor. The
	// answer carries the built-in text first and then each contributor's,
	// separated by a rule in Markdown and by a blank line in plain text.
	// Its range is the built-in one, or without built-in text the range of
	// the first contributor that answered.
	Hover func(ctx context.Context, request HoverRequest) (*analysis.Hover, error)

	// CodeActions returns the actions the host offers for a range of a
	// document. A server with at least one such callback advertises
	// codeActionProvider and answers textDocument/codeAction.
	//
	// Each action needs a nonempty Title and at least one edit or a
	// command. The ranges of its Edits and Diagnostics must lie inside the
	// document, and its Edits must not overlap. An action whose Kind does
	// not match the kinds the client asked for is left out.
	CodeActions func(ctx context.Context, request CodeActionRequest) ([]CodeAction, error)
}

// Document is the immutable state of one open document that a contributor
// is asked about: the text and context the request arrived at, or the ones
// a diagnostic pass covers.
type Document struct {
	// URI is the opaque name the client gave the document. It is not a
	// location and must not be resolved.
	URI string
	// Version is the client's version of the text.
	Version int
	// View is the semantic model of the text under the document's context.
	// It is never nil. Its Syntax method gives the syntax snapshot with the
	// source and its SourceMap, and its Context method the validated
	// document context with the profile.
	View *analysis.SemanticView
}

// CompletionRequest is a completion request as a contributor sees it.
type CompletionRequest struct {
	Document Document
	// Offset is the cursor as a byte offset into the document's source.
	Offset int
	// Replace is the range every built-in item replaces: the identifier
	// the cursor touches, or the empty range at the cursor.
	Replace analysis.Range
	// Options is what the client negotiated and the item bound of the
	// session. DocumentationFormat is never empty.
	Options analysis.CompletionOptions
}

// HoverRequest is a hover request as a contributor sees it.
type HoverRequest struct {
	Document Document
	// Offset is the cursor as a byte offset into the document's source.
	Offset int
	// Options is what the client negotiated. ContentFormat is never empty.
	Options analysis.HoverOptions
}

// CodeActionRequest is a textDocument/codeAction request as a contributor
// sees it.
type CodeActionRequest struct {
	Document Document
	// Range is the range the client asked about, with a character past the
	// end of a line moved to the end of that line. Span is the same range
	// in byte offsets.
	Range analysis.Range
	Span  analysis.Span
	// Diagnostics are the diagnostics of the client's context that this
	// server can have published: those with a string code and a range
	// inside the document. Data is the json.RawMessage the client sent, or
	// nil.
	Diagnostics []analysis.Diagnostic
	// Only lists the kinds the client asked for. Empty means any kind.
	Only []CodeActionKind
}

// CodeActionKind is the kind of a code action. Kinds are hierarchical: a
// client that asks for "quickfix" also accepts "quickfix.rename".
type CodeActionKind string

// The base kinds of the protocol.
const (
	CodeActionQuickFix CodeActionKind = "quickfix"
	CodeActionRefactor CodeActionKind = "refactor"
	CodeActionSource   CodeActionKind = "source"
)

// CodeActionDocumentation describes help for one code action kind.
type CodeActionDocumentation struct {
	// Kind must be nonblank and unique within a server's registrations.
	Kind CodeActionKind
	// Command supplies the title shown by the editor and the command it
	// runs to display help. The embedding host provides that client command.
	Command Command
}

// CodeAction is one action offered for a range. It is sent as a protocol
// CodeAction whose edit changes only the requested document. For clients
// that support versioned document changes, the server uses the version
// from CodeActionRequest.Document.
type CodeAction struct {
	// Title is the text shown to the author.
	Title string
	// Kind classifies the action. An action without one is only offered
	// to a client that did not restrict the kinds.
	Kind CodeActionKind
	// Diagnostics are the diagnostics the action resolves, usually taken
	// from the request.
	Diagnostics []analysis.Diagnostic
	// IsPreferred marks the action a client applies by default.
	IsPreferred bool
	// Edits change the document the action was requested for. The server
	// never edits any other document.
	Edits []analysis.TextEdit
	// Command is run by the client after the edits, or alone. The server
	// executes no commands, so it must be one the client implements.
	Command *Command
}

// Command is a protocol Command a client runs.
type Command struct {
	Title   string
	Command string
	// Arguments must encode as JSON.
	Arguments []any
}

// validateContributors checks the registrations of a server.
func validateContributors(contributors []Contributor) error {
	names := make(map[string]bool, len(contributors))
	for index, contributor := range contributors {
		name := contributor.Name
		switch {
		case !isContributorName(name):
			return fmt.Errorf("lsp: Options.Contributors[%d] has the name %q, which is not lowercase letters, digits and hyphens after a letter", index, name)
		case name == analysis.DiagnosticSource:
			return fmt.Errorf("lsp: Options.Contributors[%d] takes the name %q, which belongs to the built-in analysis", index, name)
		case names[name]:
			return fmt.Errorf("lsp: Options.Contributors has two contributors named %q", name)
		case contributor.Diagnostics == nil && contributor.Completion == nil && contributor.Hover == nil && contributor.CodeActions == nil:
			return fmt.Errorf("lsp: the contributor %q has no callback", name)
		}
		names[name] = true
	}
	return nil
}

func isContributorName(name string) bool {
	for index, character := range []byte(name) {
		letter := character >= 'a' && character <= 'z'
		if !letter && (index == 0 || character != '-' && (character < '0' || character > '9')) {
			return false
		}
	}
	return name != ""
}

func (server *Server) contributes(has func(Contributor) bool) bool {
	return slices.ContainsFunc(server.contributors, has)
}

// contributorFailure logs why the work of a contributor is discarded and
// returns the error that fails the request or pass it was called for.
func (server *Server) contributorFailure(name, work string, reason error) error {
	err := fmt.Errorf("contributor %q failed to contribute %s: %s", name, work, boundText(reason.Error(), maxShowMessageBytes/2))
	server.log.printf("%v", err)
	return err
}

// invoke calls one callback of a contributor. It turns a panic into the
// failure of the work at hand, and discards whatever a callback returns
// once its context has ended.
func invoke[Result any](ctx context.Context, server *Server, name, work string, call func() (Result, error)) (result Result, err error) {
	var none Result
	if canceled := ctx.Err(); canceled != nil {
		return none, canceled
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			result, err = none, server.contributorFailure(name, work, fmt.Errorf("it panicked: %v", recovered))
		}
	}()
	result, err = call()
	if canceled := ctx.Err(); canceled != nil {
		return none, canceled
	}
	if err != nil {
		return none, server.contributorFailure(name, work, err)
	}
	return result, nil
}

// contributedDiagnostics returns the validated findings of every
// contributor about a snapshot, one list per contributor.
func (session *session) contributedDiagnostics(due *snapshot, view *analysis.SemanticView) ([][]analysis.Diagnostic, error) {
	server := session.server
	document := Document{URI: due.key.uri, Version: due.key.version, View: view}
	sourceMap := view.Syntax().SourceMap()
	var lists [][]analysis.Diagnostic
	for _, contributor := range server.contributors {
		if contributor.Diagnostics == nil {
			continue
		}
		contributed, err := invoke(due.current, server, contributor.Name, "diagnostics", func() ([]analysis.Diagnostic, error) {
			return contributor.Diagnostics(due.current, document)
		})
		if err != nil {
			return nil, err
		}
		validated, err := validateDiagnostics(contributor.Name, sourceMap, contributed)
		if err != nil {
			return nil, server.contributorFailure(contributor.Name, "diagnostics", err)
		}
		lists = append(lists, validated)
	}
	return lists, nil
}

// validateDiagnostics checks the diagnostics of one contributor and
// returns copies that no longer share memory the contributor could change:
// spans are derived from the ranges and data is held encoded.
func validateDiagnostics(name string, sourceMap *analysis.SourceMap, contributed []analysis.Diagnostic) ([]analysis.Diagnostic, error) {
	namespace := name + "."
	validated := make([]analysis.Diagnostic, len(contributed))
	for index, diagnostic := range contributed {
		span, err := sourceMap.RangeToSpan(diagnostic.Range)
		if err != nil {
			return nil, fmt.Errorf("diagnostic %d has a range outside the document: %w", index, err)
		}
		diagnostic.Span = span
		code := string(diagnostic.Code)
		switch {
		case diagnostic.Severity < analysis.SeverityError || diagnostic.Severity > analysis.SeverityHint:
			return nil, fmt.Errorf("diagnostic %d has the severity %d, which the protocol does not define", index, int(diagnostic.Severity))
		case !strings.HasPrefix(code, namespace) || len(code) == len(namespace):
			return nil, fmt.Errorf("diagnostic %d has the code %q, which is not of the form %q", index, boundText(code, 128), namespace+"<code>")
		case diagnostic.Source != "" && diagnostic.Source != name:
			return nil, fmt.Errorf("diagnostic %d has the source %q instead of %q", index, boundText(diagnostic.Source, 128), name)
		case diagnostic.Message == "":
			return nil, fmt.Errorf("diagnostic %d has no message", index)
		}
		diagnostic.Source = name
		if diagnostic.Data, err = encodedValue(diagnostic.Data); err != nil {
			return nil, fmt.Errorf("diagnostic %d has data that does not encode: %w", index, err)
		}
		diagnostic.Related = slices.Clone(diagnostic.Related)
		for relatedIndex := range diagnostic.Related {
			related := &diagnostic.Related[relatedIndex]
			if related.Span, err = sourceMap.RangeToSpan(related.Range); err != nil {
				return nil, fmt.Errorf("diagnostic %d has a related range outside the document: %w", index, err)
			}
			if related.Message == "" {
				return nil, fmt.Errorf("diagnostic %d has a related place without a message", index)
			}
		}
		validated[index] = diagnostic
	}
	return validated, nil
}

// encodedValue returns a value as the JSON it encodes to, so that it is
// known to encode and can no longer change. Nil stays nil.
func encodedValue(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func (query positionQuery) document() Document {
	return Document{URI: query.uri, Version: query.version, View: query.view}
}

// touches reports whether a cursor is inside a span or at one of its ends.
func touches(span analysis.Span, offset int) bool {
	return span.Start <= offset && offset <= span.End
}

// contributedCompletion returns the validated items of every contributor
// at a cursor, in registration order.
func contributedCompletion(query positionQuery) ([]analysis.CompletionItem, error) {
	server := query.session.server
	replace, err := query.view.CompletionRange(query.offset)
	if err != nil {
		return nil, err
	}
	request := CompletionRequest{Document: query.document(), Offset: query.offset, Replace: replace, Options: query.client.completion}
	sourceMap := query.view.Syntax().SourceMap()
	var items []analysis.CompletionItem
	for _, contributor := range server.contributors {
		if contributor.Completion == nil {
			continue
		}
		contributed, err := invoke(query.context, server, contributor.Name, "completion", func() ([]analysis.CompletionItem, error) {
			return contributor.Completion(query.context, request)
		})
		if err != nil {
			return nil, err
		}
		for index, item := range contributed {
			if err := validateCompletionItem(item, sourceMap, request); err != nil {
				return nil, server.contributorFailure(contributor.Name, "completion", fmt.Errorf("item %d %w", index, err))
			}
		}
		items = append(items, contributed...)
	}
	return items, nil
}

// The first and last CompletionItemKind of LSP 3.17.
const (
	firstCompletionItemKind = 1
	lastCompletionItemKind  = 25
)

func validateCompletionItem(item analysis.CompletionItem, sourceMap *analysis.SourceMap, request CompletionRequest) error {
	switch {
	case item.Label == "":
		return errors.New("has no label")
	case item.Kind < firstCompletionItemKind || item.Kind > lastCompletionItemKind:
		return fmt.Errorf("has the kind %d, which the protocol does not define", int(item.Kind))
	case item.InsertTextFormat == analysis.InsertTextSnippet && !request.Options.SnippetSupport:
		return errors.New("is a snippet, which the client does not insert")
	case item.InsertTextFormat != analysis.InsertTextPlain && item.InsertTextFormat != analysis.InsertTextSnippet:
		return fmt.Errorf("has the insert text format %d, which the protocol does not define", int(item.InsertTextFormat))
	case item.Documentation != nil && item.Documentation.Kind != request.Options.DocumentationFormat:
		return fmt.Errorf("has %q documentation where the client reads %q", boundText(string(item.Documentation.Kind), 64), request.Options.DocumentationFormat)
	}
	span, err := sourceMap.RangeToSpan(item.TextEdit.Range)
	switch {
	case err != nil:
		return fmt.Errorf("has an edit range outside the document: %w", err)
	case item.TextEdit.Range.Start.Line != item.TextEdit.Range.End.Line:
		return errors.New("has an edit range over several lines")
	case !touches(span, request.Offset):
		return errors.New("has an edit range that does not touch the cursor")
	}
	return nil
}

// completionWithContributors answers with the list of the analysis followed
// by the contributed items, numbered on in sortText. Contributed items are
// the first to go when the list is over the item or byte limit.
func completionWithContributors(query positionQuery) (any, error) {
	options := query.client.completion
	var contributed []analysis.CompletionItem
	for first := true; ; first = false {
		list, err := query.view.Completion(query.offset, options)
		if err != nil {
			return nil, err
		}
		if first {
			if contributed, err = contributedCompletion(query); err != nil {
				return nil, err
			}
		}
		room := min(max(options.MaxItems-len(list.Items), 0), len(contributed))
		if room < len(contributed) {
			list.IsIncomplete = true
		}
		for _, item := range contributed[:room] {
			item.SortText = fmt.Sprintf("%05d", len(list.Items))
			list.Items = append(list.Items, item)
		}
		encoded, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= query.session.limits.MaxResultBytes || len(list.Items) <= 1 {
			return json.RawMessage(encoded), nil
		}
		options.MaxItems = len(list.Items) / 2
	}
}

// hoverSeparator stands between the texts of two sources of one hover.
func hoverSeparator(format analysis.MarkupKind) string {
	if format == analysis.MarkupMarkdown {
		return "\n\n---\n\n"
	}
	return "\n\n"
}

// hoverWithContributors answers with the hover of the analysis extended by
// the text of every contributor that has something to say.
func hoverWithContributors(query positionQuery) (any, error) {
	server := query.session.server
	builtin, err := query.view.Hover(query.offset, query.client.hover)
	if err != nil {
		return nil, err
	}
	request := HoverRequest{Document: query.document(), Offset: query.offset, Options: query.client.hover}
	sourceMap := query.view.Syntax().SourceMap()
	combined := builtin
	for _, contributor := range server.contributors {
		if contributor.Hover == nil {
			continue
		}
		contributed, err := invoke(query.context, server, contributor.Name, "hover", func() (*analysis.Hover, error) {
			return contributor.Hover(query.context, request)
		})
		if err != nil {
			return nil, err
		}
		if contributed == nil {
			continue
		}
		if err := validateHover(*contributed, sourceMap, request); err != nil {
			return nil, server.contributorFailure(contributor.Name, "hover", err)
		}
		if combined == nil {
			combined = &analysis.Hover{Contents: contributed.Contents, Range: contributed.Range}
			continue
		}
		combined = &analysis.Hover{
			Contents: analysis.MarkupContent{
				Kind:  request.Options.ContentFormat,
				Value: combined.Contents.Value + hoverSeparator(request.Options.ContentFormat) + contributed.Contents.Value,
			},
			Range: combined.Range,
		}
	}
	return combined, nil
}

func validateHover(hover analysis.Hover, sourceMap *analysis.SourceMap, request HoverRequest) error {
	switch {
	case hover.Contents.Value == "":
		return errors.New("the hover has no text")
	case hover.Contents.Kind != request.Options.ContentFormat:
		return fmt.Errorf("the hover is %q where the client reads %q", boundText(string(hover.Contents.Kind), 64), request.Options.ContentFormat)
	}
	span, err := sourceMap.RangeToSpan(hover.Range)
	switch {
	case err != nil:
		return fmt.Errorf("the hover has a range outside the document: %w", err)
	case !touches(span, request.Offset):
		return errors.New("the hover has a range that does not touch the cursor")
	}
	return nil
}
