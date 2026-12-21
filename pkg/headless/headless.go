// Package headless answers one editor query about one source text, without
// a server, a URI or an open document.
//
// It adds no analysis of its own. A [Query] names a query of pkg/analysis,
// the options a snippet-capable Markdown client gets it with, and the
// language server request that answers the same question, and
// [Query.Answer] encodes the value pkg/analysis returns. The luascript
// command line runs these queries as subcommands, and a language server
// whose client announces [ClientCapabilities] sends the same bytes for the
// same source, context and position. The code-actions query is asked the
// way a client asks whose cursor is at the offset and which holds the
// diagnostics the source has now: for the empty range there, with every
// current diagnostic in the request's context.
//
// [Queries] is the one list of them: the command line derives its
// subcommands from it and the fixtures of the parity package name its
// entries, so a query added there is available to all three.
package headless

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// MethodPublishDiagnostics is the Method of a query that a language server
// answers by publishing rather than by responding to a request. The answer
// is the diagnostics array of the publication.
const MethodPublishDiagnostics = "textDocument/publishDiagnostics"

// DefaultURI names the document in the result of a query with Query.URI
// when Input.URI is empty. It is a name and never a location.
const DefaultURI = "luascript-headless:/source"

// ErrInvalidInput marks a failure caused by what the caller supplied: an
// offset outside the source or inside a UTF-8 sequence, source that is not
// UTF-8, source over the active byte limit when the query needs a cursor,
// or a query that does not exist. Any other failure is operational.
var ErrInvalidInput = errors.New("invalid input")

// Query is one headless query. The zero value is no query.
type Query struct {
	// Name is the subcommand of the luascript command line and the "query"
	// of a fixture's case.json.
	Name string
	// Summary is one line of help for the subcommand.
	Summary string
	// Method is the language server method that answers the query:
	// a request, or MethodPublishDiagnostics.
	Method string
	// Cursor reports that the query is asked at a byte offset, which a
	// language server receives as a position. Other queries are about the
	// whole document.
	Cursor bool
	// URI reports that the result names the document it is about, as the
	// edit of a code action does, so the query takes Input.URI.
	URI bool

	answer func(diagnosis *analysis.Diagnosis, input Input) (any, error)
}

// The options every headless query is answered with. They are what a
// language server negotiates with a client that announces
// ClientCapabilities.
var (
	completionOptions = analysis.CompletionOptions{SnippetSupport: true, DocumentationFormat: analysis.MarkupMarkdown}
	hoverOptions      = analysis.HoverOptions{ContentFormat: analysis.MarkupMarkdown}
	signatureOptions  = analysis.SignatureHelpOptions{DocumentationFormat: analysis.MarkupMarkdown, LabelOffsetSupport: true}
)

var queries = []Query{
	{
		Name:    "complete",
		Summary: "Print the completion list at a byte offset.",
		Method:  "textDocument/completion",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.Completion(input.Offset, completionOptions)
		},
	},
	{
		Name:    "hover",
		Summary: "Print the hover at a byte offset, or null.",
		Method:  "textDocument/hover",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.Hover(input.Offset, hoverOptions)
		},
	},
	{
		Name:    "signature-help",
		Summary: "Print the signature help at a byte offset, or null.",
		Method:  "textDocument/signatureHelp",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.SignatureHelp(input.Offset, signatureOptions)
		},
	},
	{
		Name:    "diagnose",
		Summary: "Print the ordered diagnostics array of the source.",
		Method:  MethodPublishDiagnostics,
		answer: func(diagnosis *analysis.Diagnosis, _ Input) (any, error) {
			return diagnosis.Diagnostics, nil
		},
	},
	{
		Name:    "code-actions",
		Summary: "Print the quick fixes for the diagnostics at a byte offset.",
		Method:  "textDocument/codeAction",
		Cursor:  true,
		URI:     true,
		// The request is the one of a client whose cursor is at the offset
		// and which holds every diagnostic of the source as it is now.
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.CodeActions(analysis.CodeActionOptions{
				URI:         input.URI,
				Span:        analysis.Span{Start: input.Offset, End: input.Offset},
				Diagnostics: diagnosis.Diagnostics,
			})
		},
	},
}

// Queries returns every headless query in a fixed order.
func Queries() []Query {
	return append([]Query(nil), queries...)
}

// Lookup returns the query of a name.
func Lookup(name string) (Query, bool) {
	for _, query := range queries {
		if query.Name == name {
			return query, true
		}
	}
	return Query{}, false
}

// ClientCapabilities returns the capabilities member of the initialize
// params of the client the headless queries answer for: one that inserts
// snippets, reads Markdown and takes parameter labels as offsets. It
// announces nothing else, and in particular not
// textDocument.publishDiagnostics.relatedInformation, which would add a
// member that needs the document URI to each published diagnostic.
func ClientCapabilities() map[string]any {
	formats := func() []string { return []string{string(analysis.MarkupMarkdown), string(analysis.MarkupPlainText)} }
	return map[string]any{
		"textDocument": map[string]any{
			"completion": map[string]any{"completionItem": map[string]any{
				"snippetSupport": true, "documentationFormat": formats(),
			}},
			"hover": map[string]any{"contentFormat": formats()},
			"signatureHelp": map[string]any{"signatureInformation": map[string]any{
				"documentationFormat":  formats(),
				"parameterInformation": map[string]any{"labelOffsetSupport": true},
			}},
		},
	}
}

// Input is what a query is asked about.
type Input struct {
	// Source is the complete text, in UTF-8.
	Source []byte
	// Offset is the zero-based byte offset of the cursor in Source. The
	// end of the source is a valid offset. A query without a cursor
	// ignores it.
	Offset int
	// URI names the document in the result of a query with Query.URI.
	// Empty means DefaultURI. It is opaque and never resolved.
	URI string
	// Context is the validated document context, which carries the
	// profile.
	Context *analysis.ValidatedContext
	// Limits bounds the analysis. The zero value is the default of
	// analysis.Diagnose, which is also the default of a language server.
	Limits analysis.DiagnoseOptions
}

// Answer returns the JSON of the query's result: the raw result of the
// language server request, with null for no result, or the diagnostics
// array, which is never null.
//
// Incomplete or invalid Lua is analyzed like any other text. Source over
// the active byte limit yields exactly one source-limit diagnostic from a
// query without a cursor and fails a query with one, because there is no
// analyzed text to place the cursor in. A language server answers such a
// request with null, having published the diagnostic. A failure that wraps
// ErrInvalidInput is the caller's to fix.
//
// The answer depends only on the query and the input.
func (query Query) Answer(input Input) (json.RawMessage, error) {
	if query.answer == nil {
		return nil, fmt.Errorf("%w: %q is not a query", ErrInvalidInput, query.Name)
	}
	diagnosis, err := analysis.Diagnose(input.Source, input.Context, input.Limits)
	if err != nil {
		if errors.Is(err, analysis.ErrSourceNotUTF8) {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		return nil, err
	}
	if query.Cursor {
		if diagnosis.View == nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidInput, diagnosis.Diagnostics[0].Message)
		}
		if err := diagnosis.Syntax.SourceMap().CheckOffset(input.Offset); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
	}
	if input.URI == "" {
		input.URI = DefaultURI
	}
	result, err := query.answer(diagnosis, input)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}
