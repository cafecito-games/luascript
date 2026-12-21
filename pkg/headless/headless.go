// Package headless answers one editor query about one source text, without
// a server or an open document.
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
//
// # Inputs beyond the source
//
// Every query takes the source and the context. What else one takes it
// declares, and the command line, the fixtures and the language server
// request are all derived from the declaration:
//
//   - [Query.Cursor]: a byte offset, [Input.Offset]. It is --offset on the
//     command line, the cursor marker of a fixture and the position of the
//     request.
//   - [Query.URI]: the result names the document, by [Input.URI] or by
//     [DefaultURI] without one. It is --uri on the command line, and the
//     URI the document is open under in a language server. A fixture's URI
//     follows from its name. The URI is echoed and never read.
//   - [Query.Arguments]: named values, [Input.Arguments]. Each [Argument]
//     is one flag of the command line and one member of the "arguments"
//     object of a fixture's case.json, and [Query.RequestParams] places it
//     in the params of the request.
//
// A query with further inputs declares arguments for them in [Queries];
// nothing else needs to change for the command line and the fixtures to
// carry them.
package headless

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"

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
// UTF-8, source over the active byte limit for any query but diagnose,
// arguments or a URI the query cannot use, a request the analysis rejects,
// or a query that does not exist. Any other failure is operational.
var ErrInvalidInput = errors.New("invalid input")

// ArgumentKind is the type of an argument's value.
type ArgumentKind int

const (
	// ArgumentString is a Go string and a JSON string.
	ArgumentString ArgumentKind = iota + 1
	// ArgumentBoolean is a Go bool and a JSON boolean.
	ArgumentBoolean
	// ArgumentInteger is a Go int and a JSON number without a fraction.
	ArgumentInteger
)

func (kind ArgumentKind) String() string {
	switch kind {
	case ArgumentString:
		return "string"
	case ArgumentBoolean:
		return "boolean"
	case ArgumentInteger:
		return "integer"
	}
	return fmt.Sprintf("ArgumentKind(%d)", int(kind))
}

// Argument declares one named input of a query.
type Argument struct {
	// Name is the key of the argument in Arguments and in the "arguments"
	// object of a fixture's case.json. It is spelled as the language server
	// request spells the parameter, such as "newName".
	Name string
	// Flag is the command line flag without its dashes, such as "new-name".
	Flag string
	Kind ArgumentKind
	// Required reports that the query fails without the argument. An
	// optional argument that is absent is the zero value of its kind.
	Required bool
	// Summary is one line of help for the flag.
	Summary string
}

// Arguments holds the values of a query's arguments by Argument.Name: a
// string, a bool or an int, as the argument's kind says.
type Arguments map[string]any

// String returns a string argument, or "" when it is absent.
func (arguments Arguments) String(name string) string {
	value, _ := arguments[name].(string)
	return value
}

// Boolean returns a boolean argument, or false when it is absent.
func (arguments Arguments) Boolean(name string) bool {
	value, _ := arguments[name].(bool)
	return value
}

// Integer returns an integer argument, or 0 when it is absent.
func (arguments Arguments) Integer(name string) int {
	value, _ := arguments[name].(int)
	return value
}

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
	// edit of a code action and a location do, so the query takes
	// Input.URI.
	URI bool
	// Arguments are the further inputs of the query, in the order the
	// command line lists them.
	Arguments []Argument

	answer func(diagnosis *analysis.Diagnosis, input Input) (any, error)
	// params returns the members the request's params hold beyond the
	// document and the position. With whole set it returns the complete
	// params instead, for a request that does not name its document as
	// textDocument.
	params func(uri string, arguments Arguments) map[string]any
	whole  bool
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
	{
		Name:    "semantic-tokens",
		Summary: "Print the semantic tokens of the source, encoded against the published legend.",
		Method:  "textDocument/semanticTokens/full",
		answer: func(diagnosis *analysis.Diagnosis, _ Input) (any, error) {
			return diagnosis.View.SemanticTokens(), nil
		},
	},
	{
		Name:    "document-symbols",
		Summary: "Print the outline of the source: its named functions, nested.",
		Method:  "textDocument/documentSymbol",
		answer: func(diagnosis *analysis.Diagnosis, _ Input) (any, error) {
			return diagnosis.View.DocumentSymbols(), nil
		},
	},
	{
		Name:    "definition",
		Summary: "Print the location that declares the local at a byte offset, or null.",
		Method:  "textDocument/definition",
		Cursor:  true,
		URI:     true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.Definition(input.Offset, input.URI)
		},
	},
	{
		Name:    "references",
		Summary: "Print the locations that use the local or symbol at a byte offset.",
		Method:  "textDocument/references",
		Cursor:  true,
		URI:     true,
		Arguments: []Argument{{
			Name: "includeDeclaration", Flag: "include-declaration", Kind: ArgumentBoolean,
			Summary: "List the declaring name of a local with its references",
		}},
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.References(input.Offset, analysis.ReferenceOptions{
				URI: input.URI, IncludeDeclaration: input.Arguments.Boolean("includeDeclaration"),
			})
		},
		params: func(_ string, arguments Arguments) map[string]any {
			return map[string]any{"context": map[string]any{"includeDeclaration": arguments.Boolean("includeDeclaration")}}
		},
	},
	{
		Name:    "highlight",
		Summary: "Print the highlighted occurrences of the local or symbol at a byte offset.",
		Method:  "textDocument/documentHighlight",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.DocumentHighlights(input.Offset)
		},
	},
	{
		Name:    "rename",
		Summary: "Print the workspace edit that renames the local at a byte offset.",
		Method:  "textDocument/rename",
		Cursor:  true,
		URI:     true,
		Arguments: []Argument{{
			Name: "newName", Flag: "new-name", Kind: ArgumentString, Required: true,
			Summary: "The name to give the local",
		}},
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			edit, err := diagnosis.View.Rename(input.Offset, analysis.RenameOptions{URI: input.URI, NewName: input.Arguments.String("newName")})
			if errors.Is(err, analysis.ErrRenameRejected) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			return edit, err
		},
		params: func(_ string, arguments Arguments) map[string]any {
			return map[string]any{"newName": arguments.String("newName")}
		},
	},
	{
		Name:    "symbol-references",
		Summary: "Print the locations that read a name from a symbol set.",
		Method:  "luascript/symbolReferences",
		URI:     true,
		Arguments: []Argument{
			{Name: "set", Flag: "set", Kind: ArgumentString, Required: true, Summary: "The symbol set the name is read from"},
			{Name: "name", Flag: "name", Kind: ArgumentString, Required: true, Summary: "The symbol name"},
		},
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			locations, err := diagnosis.View.SymbolReferences(input.URI, input.Arguments.String("set"), input.Arguments.String("name"))
			if errors.Is(err, analysis.ErrUnknownSymbolSet) || errors.Is(err, analysis.ErrInvalidQueryOptions) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			return locations, err
		},
		params: func(uri string, arguments Arguments) map[string]any {
			return map[string]any{"uri": uri, "set": arguments.String("set"), "name": arguments.String("name")}
		},
		whole: true,
	},
}

// Queries returns every headless query in a fixed order.
func Queries() []Query {
	listed := make([]Query, len(queries))
	for index, query := range queries {
		listed[index] = query.clone()
	}
	return listed
}

// Lookup returns the query of a name.
func Lookup(name string) (Query, bool) {
	for _, query := range queries {
		if query.Name == name {
			return query.clone(), true
		}
	}
	return Query{}, false
}

func (query Query) clone() Query {
	query.Arguments = slices.Clone(query.Arguments)
	return query
}

// argument returns the declaration of a named argument.
func (query Query) argument(name string) (Argument, bool) {
	for _, declared := range query.Arguments {
		if declared.Name == name {
			return declared, true
		}
	}
	return Argument{}, false
}

// CheckArguments reports whether arguments are what the query declares:
// every required argument present, none undeclared, and each value of its
// declared kind. A failure wraps ErrInvalidInput.
func (query Query) CheckArguments(arguments Arguments) error {
	for _, name := range slices.Sorted(maps.Keys(arguments)) {
		declared, known := query.argument(name)
		if !known {
			return fmt.Errorf("%w: %s takes no argument %q", ErrInvalidInput, query.Name, name)
		}
		matches := false
		switch declared.Kind {
		case ArgumentString:
			_, matches = arguments[name].(string)
		case ArgumentBoolean:
			_, matches = arguments[name].(bool)
		case ArgumentInteger:
			_, matches = arguments[name].(int)
		}
		if !matches {
			return fmt.Errorf("%w: argument %q must be %s", ErrInvalidInput, name, article(declared.Kind))
		}
	}
	for _, declared := range query.Arguments {
		if _, given := arguments[declared.Name]; declared.Required && !given {
			return fmt.Errorf("%w: %s needs the argument %q", ErrInvalidInput, query.Name, declared.Name)
		}
	}
	return nil
}

func article(kind ArgumentKind) string {
	if kind == ArgumentInteger {
		return "an " + kind.String()
	}
	return "a " + kind.String()
}

// DecodeArguments reads the arguments of the query from a JSON object, the
// "arguments" member of a fixture's case.json. It rejects anything but one
// object, a member named twice and whatever CheckArguments rejects. Empty
// data stands for no arguments.
func (query Query) DecodeArguments(data []byte) (Arguments, error) {
	arguments := Arguments{}
	if len(bytes.TrimSpace(data)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if opening, err := decoder.Token(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		} else if opening != json.Delim('{') {
			return nil, fmt.Errorf("%w: the arguments must be a JSON object", ErrInvalidInput)
		}
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			name, _ := token.(string)
			if _, seen := arguments[name]; seen {
				return nil, fmt.Errorf("%w: argument %q is given twice", ErrInvalidInput, name)
			}
			var value any
			if err := decoder.Decode(&value); err != nil {
				return nil, fmt.Errorf("%w: argument %q: %w", ErrInvalidInput, name, err)
			}
			if number, isNumber := value.(json.Number); isNumber {
				// Only a number that is an int is an integer argument; any
				// other stays a json.Number, which no kind accepts.
				if integer, err := strconv.Atoi(number.String()); err == nil {
					value = integer
				}
			}
			arguments[name] = value
		}
		if _, err := decoder.Token(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: content follows the arguments", ErrInvalidInput)
		}
	}
	if err := query.CheckArguments(arguments); err != nil {
		return nil, err
	}
	return arguments, nil
}

// RequestParams returns the params of the language server request that asks
// the query about the document open under uri: the document, the position
// when the query has a cursor, and the arguments where the request takes
// them. It fails as CheckArguments does. A query answered by publication
// has no request and gets nil.
func (query Query) RequestParams(uri string, position analysis.Position, arguments Arguments) (map[string]any, error) {
	if err := query.CheckArguments(arguments); err != nil {
		return nil, err
	}
	if query.Method == MethodPublishDiagnostics {
		return nil, nil
	}
	if query.whole {
		return query.params(uri, arguments), nil
	}
	params := map[string]any{"textDocument": map[string]any{"uri": uri}}
	if query.Cursor {
		params["position"] = map[string]any{"line": position.Line, "character": position.Character}
	}
	if query.params != nil {
		maps.Copy(params, query.params(uri, arguments))
	}
	return params, nil
}

// ClientCapabilities returns the capabilities member of the initialize
// params of the client the headless queries answer for: one that inserts
// snippets, reads Markdown, takes parameter labels as offsets and reads an
// outline as nested symbols. It announces nothing else. In particular it
// does not announce textDocument.publishDiagnostics.relatedInformation,
// which would add a member that needs the document URI to each published
// diagnostic, nor workspace.workspaceEdit.documentChanges, which would make
// a rename name a document version that a query without a server has none
// of.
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
			"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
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
	// Empty means DefaultURI. It is copied into the result and never read,
	// resolved or compared. Other queries ignore it.
	URI string
	// Arguments are the values of the arguments the query declares.
	Arguments Arguments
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
// the active byte limit yields exactly one source-limit diagnostic from
// diagnose and fails every other query, because there is no analyzed text
// to answer from. A language server answers such a request with null,
// having published the diagnostic.
//
// A failure that wraps ErrInvalidInput is the caller's to fix: arguments
// the query does not declare or of the wrong kind, a place no cursor can
// be at, or a request the analysis rejects, such as a rename
// of something that is not a local.
//
// The answer depends only on the query and the input.
func (query Query) Answer(input Input) (json.RawMessage, error) {
	if query.answer == nil {
		return nil, fmt.Errorf("%w: %q is not a query", ErrInvalidInput, query.Name)
	}
	if err := query.CheckArguments(input.Arguments); err != nil {
		return nil, err
	}
	diagnosis, err := analysis.Diagnose(input.Source, input.Context, input.Limits)
	if err != nil {
		if errors.Is(err, analysis.ErrSourceNotUTF8) {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		return nil, err
	}
	if query.Method != MethodPublishDiagnostics && diagnosis.View == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, diagnosis.Diagnostics[0].Message)
	}
	if query.Cursor {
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
