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
// current diagnostic in the request's context. Call hierarchy queries omit
// each item's opaque language server session data.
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
//     is one flag of the command line. [Query.RequestParams] places request
//     arguments in the params. The [InlayTypeHintsArgument] is a session
//     initialization option. A fixture gives a string, a boolean or
//     an integer as a member of the "arguments" object of its case.json,
//     and a place in the source ([ArgumentOffset], [ArgumentOffsets]) as a
//     marker in the source, like the cursor.
//
// [Queries] declares the arguments the command line and fixtures accept.
//
// # Formatting
//
// The format, format-range, format-ranges and format-on-type queries answer
// with the edits of analysis.SyntaxSnapshot.Format, FormatRange, FormatRanges
// and FormatOnType, which document the one fixed style. Like a language server they change
// nothing themselves: the answer is the edit list, [] when there is
// nothing to change and when the source is not complete enough to lay out
// safely.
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

// MethodPrepareCallHierarchy asks a server to resolve the hierarchy item
// at a document position.
const MethodPrepareCallHierarchy = "textDocument/prepareCallHierarchy"

// InlayTypeHintsArgument is the boolean argument for inlay-hints. It also
// names the corresponding language server initialization option.
const InlayTypeHintsArgument = "inlayTypeHints"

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
	// ArgumentOffset is a place in the source: a Go int holding a
	// zero-based UTF-8 byte offset, with the end of the source a valid
	// one. A language server receives it as a position. It is not a JSON
	// value: a fixture marks the place in its source.
	ArgumentOffset
	// ArgumentOffsets is a Go []int of byte offsets in the order they are
	// asked about. A required list must contain at least one offset.
	ArgumentOffsets
)

// IsPlace reports whether a value of the kind is a place in the source, or
// several, rather than a value of its own.
func (kind ArgumentKind) IsPlace() bool {
	return kind == ArgumentOffset || kind == ArgumentOffsets
}

func (kind ArgumentKind) String() string {
	switch kind {
	case ArgumentString:
		return "string"
	case ArgumentBoolean:
		return "boolean"
	case ArgumentInteger:
		return "integer"
	case ArgumentOffset:
		return "offset"
	case ArgumentOffsets:
		return "offsets"
	}
	return fmt.Sprintf("ArgumentKind(%d)", int(kind))
}

// Argument declares one named input of a query.
type Argument struct {
	// Name is the key of the argument in Arguments and, unless it is a
	// place in the source, in the "arguments" object of a fixture's
	// case.json. It is spelled as the language server request spells the
	// parameter, such as "newName".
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
// string, a bool, an int or a []int, as the argument's kind says.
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

// Offset returns an offset argument, or fallback when it is absent.
func (arguments Arguments) Offset(name string, fallback int) int {
	if value, given := arguments[name].(int); given {
		return value
	}
	return fallback
}

// Offsets returns an offsets argument, or nil when it is absent.
func (arguments Arguments) Offsets(name string) []int {
	value, _ := arguments[name].([]int)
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
	// PrepareMethod is the positional request that returns the item to
	// send to Method, when the query is answered in two requests.
	PrepareMethod string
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

	check  func(arguments Arguments) error
	answer func(diagnosis *analysis.Diagnosis, input Input) (any, error)
	// params returns the members the request's params hold beyond the
	// document and the position. With whole set it returns the complete
	// params instead, for a request that does not name its document as
	// textDocument.
	params func(request request) map[string]any
	whole  bool
}

// request is what the params of a language server request are built from.
// Its arguments have been checked, and its offsets lie in the source.
type request struct {
	uri       string
	arguments Arguments
	sourceMap *analysis.SourceMap
}

// position returns the protocol position of a byte offset.
func (asked request) position(offset int) analysis.Position {
	position, err := asked.sourceMap.OffsetToPosition(offset)
	if err != nil {
		panic("headless: an offset that was checked is outside its source: " + err.Error())
	}
	return position
}

// formatOptions is the options member of the format requests.
func (asked request) formatOptions() map[string]any {
	return map[string]any{
		"tabSize":      asked.arguments.Integer("tabSize"),
		"insertSpaces": asked.arguments.Boolean("insertSpaces"),
	}
}

// requestRange is the range member of a request about the span between
// the start and end arguments.
func (asked request) requestRange() map[string]any {
	span := spanOf(asked.arguments, asked.sourceMap.Len())
	return map[string]any{"start": asked.position(span.Start), "end": asked.position(span.End)}
}

// spanOf returns the span between the start and end arguments, which
// default to the two ends of a source of length bytes.
func spanOf(arguments Arguments, length int) analysis.Span {
	return analysis.Span{Start: arguments.Offset("start", 0), End: arguments.Offset("end", length)}
}

// checkFormatRanges checks that the offsets form a bounded list of
// ordered pairs before either adapter checks their source positions.
func checkFormatRanges(arguments Arguments) error {
	offsets := arguments.Offsets("ranges")
	if len(offsets) > 2*analysis.MaxFormatRanges {
		return fmt.Errorf("%w: give at most %d ranges", ErrInvalidInput, analysis.MaxFormatRanges)
	}
	if len(offsets)%2 != 0 {
		return fmt.Errorf("%w: give a start and end byte offset for every range", ErrInvalidInput)
	}
	for index := 0; index < len(offsets); index += 2 {
		if offsets[index+1] < offsets[index] {
			return fmt.Errorf("%w: %w: [%d, %d)", ErrInvalidInput, analysis.ErrInvalidSpan, offsets[index], offsets[index+1])
		}
	}
	return nil
}

func formatRangesOf(arguments Arguments) []analysis.Span {
	offsets := arguments.Offsets("ranges")
	spans := make([]analysis.Span, len(offsets)/2)
	for index := range spans {
		spans[index] = analysis.Span{Start: offsets[2*index], End: offsets[2*index+1]}
	}
	return spans
}

// typedOf returns the text a format-on-type query is about: the ch
// argument, or the line feed that triggers the query without one.
func typedOf(arguments Arguments) string {
	if typed, given := arguments["ch"].(string); given {
		return typed
	}
	return analysis.OnTypeFormatTrigger
}

func formatOptionsOf(arguments Arguments) analysis.FormatOptions {
	return analysis.FormatOptions{TabSize: arguments.Integer("tabSize"), InsertSpaces: arguments.Boolean("insertSpaces")}
}

// The arguments several queries share.
var (
	formatArguments = []Argument{
		{Name: "insertSpaces", Flag: "insert-spaces", Kind: ArgumentBoolean, Summary: "Indent with spaces instead of one tab a level"},
		{Name: "tabSize", Flag: "tab-size", Kind: ArgumentInteger, Summary: "The number of spaces of one level, from 1 to 16, with --insert-spaces"},
	}
	rangeArguments = []Argument{
		{Name: "start", Flag: "start", Kind: ArgumentOffset, Summary: "Zero-based UTF-8 byte offset the range starts at; the start of the source without it"},
		{Name: "end", Flag: "end", Kind: ArgumentOffset, Summary: "Zero-based UTF-8 byte offset the range ends before; the end of the source without it"},
	}
)

// formatAnswer maps what a format query cannot do to invalid input:
// options the style cannot honor, a range that ends before it starts, and
// text that would grow over the active source limit.
func formatAnswer(edits []analysis.TextEdit, err error) (any, error) {
	var tooLarge *analysis.SourceTooLargeError
	switch {
	case errors.Is(err, analysis.ErrInvalidQueryOptions), errors.Is(err, analysis.ErrInvalidSpan):
		return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	case errors.As(err, &tooLarge):
		return nil, fmt.Errorf("%w: the formatted %w", ErrInvalidInput, err)
	case err != nil:
		return nil, err
	}
	return edits, nil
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
	inlineCompletionQuery(),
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
	prepareHierarchyQuery(),
	followHierarchyQuery(true),
	followHierarchyQuery(false),
	{
		Name:    "definition",
		Summary: "Print the definition of the local or document table member at a byte offset, or null.",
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
		params: func(asked request) map[string]any {
			return map[string]any{"context": map[string]any{"includeDeclaration": asked.arguments.Boolean("includeDeclaration")}}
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
		Name:    "prepare-rename",
		Summary: "Print the range and current spelling of a renameable local at a byte offset, or null.",
		Method:  "textDocument/prepareRename",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.PrepareRename(input.Offset)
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
		params: func(asked request) map[string]any {
			return map[string]any{"newName": asked.arguments.String("newName")}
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
		params: func(asked request) map[string]any {
			return map[string]any{"uri": asked.uri, "set": asked.arguments.String("set"), "name": asked.arguments.String("name")}
		},
		whole: true,
	},
	{
		Name:    "symbol-at-position",
		Summary: "Print the host symbol identity, range and declaration status at a byte offset, or null.",
		Method:  "luascript/symbolAtPosition",
		Cursor:  true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.SymbolAtPosition(input.Offset)
		},
	},
	{
		Name:    "folding-ranges",
		Summary: "Print the ranges of lines that fold: blocks, tables, argument lists, long strings and comments.",
		Method:  "textDocument/foldingRange",
		answer: func(diagnosis *analysis.Diagnosis, _ Input) (any, error) {
			return diagnosis.Syntax.FoldingRanges(), nil
		},
	},
	{
		Name:    "selection-ranges",
		Summary: "Print, for each byte offset, the nested ranges of the syntax around it.",
		Method:  "textDocument/selectionRange",
		Arguments: []Argument{{
			Name: "positions", Flag: "offsets", Kind: ArgumentOffsets, Required: true,
			Summary: "Zero-based UTF-8 byte offsets to select around, separated by commas",
		}},
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			ranges, err := diagnosis.Syntax.SelectionRanges(input.Arguments.Offsets("positions"))
			var tooDeep *analysis.SelectionTooDeepError
			if errors.Is(err, analysis.ErrInvalidQueryOptions) || errors.As(err, &tooDeep) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			return ranges, err
		},
		params: func(asked request) map[string]any {
			positions := []analysis.Position{}
			for _, offset := range asked.arguments.Offsets("positions") {
				positions = append(positions, asked.position(offset))
			}
			return map[string]any{"positions": positions}
		},
	},
	{
		Name:    "inlay-hints",
		Summary: "Print parameter name hints and, with --type-hints, inferred host type hints in a range or the whole source.",
		Method:  "textDocument/inlayHint",
		Arguments: slices.Concat(rangeArguments, []Argument{{
			Name: InlayTypeHintsArgument, Flag: "type-hints", Kind: ArgumentBoolean,
			Summary: "Include inferred host object types after stable local names",
		}}),
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			options := analysis.InlayHintOptions{TypeHints: input.Arguments.Boolean(InlayTypeHintsArgument)}
			hints, err := diagnosis.View.InlayHintsWithOptions(spanOf(input.Arguments, len(input.Source)), options)
			if errors.Is(err, analysis.ErrInvalidSpan) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			return hints, err
		},
		params: func(asked request) map[string]any {
			return map[string]any{"range": asked.requestRange()}
		},
	},
	{
		Name:      "format",
		Summary:   "Print the text edits that put the source in the one fixed style, or [] for incomplete source.",
		Method:    "textDocument/formatting",
		Arguments: formatArguments,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return formatAnswer(diagnosis.Syntax.Format(formatOptionsOf(input.Arguments)))
		},
		params: func(asked request) map[string]any {
			return map[string]any{"options": asked.formatOptions()}
		},
	},
	{
		Name:      "format-range",
		Summary:   "Print the text edits of format on the lines a range touches.",
		Method:    "textDocument/rangeFormatting",
		Arguments: slices.Concat(rangeArguments, formatArguments),
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			span := spanOf(input.Arguments, len(input.Source))
			return formatAnswer(diagnosis.Syntax.FormatRange(span, formatOptionsOf(input.Arguments)))
		},
		params: func(asked request) map[string]any {
			return map[string]any{"range": asked.requestRange(), "options": asked.formatOptions()}
		},
	},
	{
		Name:    "format-ranges",
		Summary: "Print the text edits of format on the lines touched by any supplied range.",
		Method:  "textDocument/rangesFormatting",
		Arguments: slices.Concat([]Argument{{
			Name: "ranges", Flag: "offsets", Kind: ArgumentOffsets,
			Summary: fmt.Sprintf("Comma-separated start,end UTF-8 byte offsets for up to %d ranges (empty selects no lines)", analysis.MaxFormatRanges),
		}}, formatArguments),
		check: checkFormatRanges,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return formatAnswer(diagnosis.Syntax.FormatRanges(formatRangesOf(input.Arguments), formatOptionsOf(input.Arguments)))
		},
		params: func(asked request) map[string]any {
			spans := formatRangesOf(asked.arguments)
			ranges := make([]analysis.Range, len(spans))
			for index, span := range spans {
				ranges[index] = analysis.Range{Start: asked.position(span.Start), End: asked.position(span.End)}
			}
			return map[string]any{"ranges": ranges, "options": asked.formatOptions()}
		},
	},
	{
		Name:    "format-on-type",
		Summary: "Print the text edits that follow a typed line break: the indentation of the new line and a missing end.",
		Method:  "textDocument/onTypeFormatting",
		Cursor:  true,
		Arguments: slices.Concat([]Argument{{
			Name: "ch", Flag: "ch", Kind: ArgumentString,
			Summary: "The text that was typed before the cursor; a line feed without it, the only one with an effect",
		}}, formatArguments),
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return formatAnswer(diagnosis.Syntax.FormatOnType(input.Offset, typedOf(input.Arguments), formatOptionsOf(input.Arguments)))
		},
		params: func(asked request) map[string]any {
			return map[string]any{"ch": typedOf(asked.arguments), "options": asked.formatOptions()}
		},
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
// declared kind and valid shape. Answer and RequestParams check whether
// an offset lies in the source. A failure wraps ErrInvalidInput.
func (query Query) CheckArguments(arguments Arguments) error {
	if err := query.checkGiven(arguments); err != nil {
		return err
	}
	for _, declared := range query.Arguments {
		if _, given := arguments[declared.Name]; declared.Required && !given {
			return fmt.Errorf("%w: %s needs the argument %q", ErrInvalidInput, query.Name, declared.Name)
		}
	}
	if query.check != nil {
		return query.check(arguments)
	}
	return nil
}

// checkGiven checks the arguments that are present.
func (query Query) checkGiven(arguments Arguments) error {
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
		case ArgumentInteger, ArgumentOffset:
			_, matches = arguments[name].(int)
		case ArgumentOffsets:
			var offsets []int
			offsets, matches = arguments[name].([]int)
			matches = matches && (!declared.Required || len(offsets) > 0)
		}
		if !matches {
			return fmt.Errorf("%w: argument %q must be %s", ErrInvalidInput, name, article(declared))
		}
	}
	return nil
}

func article(argument Argument) string {
	switch argument.Kind {
	case ArgumentInteger, ArgumentOffset:
		return "an " + argument.Kind.String()
	case ArgumentOffsets:
		if argument.Required {
			return "one or more offsets"
		}
		return "a list of offsets"
	}
	return "a " + argument.Kind.String()
}

// checkPlaces reports whether every place among the arguments is a usable
// offset into the source of sourceMap.
func (query Query) checkPlaces(sourceMap *analysis.SourceMap, arguments Arguments) error {
	for _, declared := range query.Arguments {
		var offsets []int
		switch declared.Kind {
		case ArgumentOffset:
			if offset, given := arguments[declared.Name].(int); given {
				offsets = []int{offset}
			}
		case ArgumentOffsets:
			offsets = arguments.Offsets(declared.Name)
		}
		for _, offset := range offsets {
			if err := sourceMap.CheckOffset(offset); err != nil {
				return fmt.Errorf("%w: argument %q: %w", ErrInvalidInput, declared.Name, err)
			}
		}
	}
	return nil
}

// DecodeArguments reads the arguments of the query from a JSON object, the
// "arguments" member of a fixture's case.json. It rejects anything but one
// object, a member named twice, unknown names and values of the wrong kind.
// Empty data stands for no arguments.
//
// A place in the source has no JSON form, so naming one is rejected, and a
// required one is not missed here: the caller adds the places it has, as a
// fixture does from the markers in its source, and checks the whole with
// CheckArguments.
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
			if declared, known := query.argument(name); known && declared.Kind.IsPlace() {
				return nil, fmt.Errorf("%w: argument %q is a place in the source, which is marked there and not given as JSON", ErrInvalidInput, name)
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
	if err := query.checkGiven(arguments); err != nil {
		return nil, err
	}
	for _, declared := range query.Arguments {
		if _, given := arguments[declared.Name]; declared.Required && !given && !declared.Kind.IsPlace() {
			return nil, fmt.Errorf("%w: %s needs the argument %q", ErrInvalidInput, query.Name, declared.Name)
		}
	}
	return arguments, nil
}

// RequestParams returns the params of the language server request that asks
// the query about the document open under uri: the document, the position
// of the byte offset when the query has a cursor, and any arguments the
// request takes directly. When PrepareMethod is set, these are the params
// of that first request, which returns the item to use in the follow-up.
// sourceMap is the source map of the document's text, which turns the
// offset and every place among the arguments into a
// protocol position. It fails as CheckArguments does, and for an offset or
// a place outside the source or inside a UTF-8 sequence. A query answered
// by publication has no request and gets nil.
func (query Query) RequestParams(uri string, sourceMap *analysis.SourceMap, offset int, arguments Arguments) (map[string]any, error) {
	if err := query.CheckArguments(arguments); err != nil {
		return nil, err
	}
	if query.Method == MethodPublishDiagnostics {
		return nil, nil
	}
	if sourceMap == nil {
		return nil, fmt.Errorf("%w: the request params need the source map of the document", ErrInvalidInput)
	}
	if err := query.checkPlaces(sourceMap, arguments); err != nil {
		return nil, err
	}
	asked := request{uri: uri, arguments: arguments, sourceMap: sourceMap}
	if query.whole {
		return query.params(asked), nil
	}
	params := map[string]any{"textDocument": map[string]any{"uri": uri}}
	if query.Cursor {
		if err := sourceMap.CheckOffset(offset); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		params["position"] = asked.position(offset)
	}
	if query.params != nil {
		maps.Copy(params, query.params(asked))
	}
	return params, nil
}

// ClientCapabilities returns the capabilities member of the initialize
// params of the client the headless queries answer for: one that inserts
// snippets, previews inline completions, reads Markdown, takes parameter
// labels as offsets, reads an outline as nested symbols, formats multiple
// ranges and prepares renames. It does not announce
// textDocument.publishDiagnostics.relatedInformation,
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
			"inlineCompletion": struct{}{},
			"hover":            map[string]any{"contentFormat": formats()},
			"signatureHelp": map[string]any{"signatureInformation": map[string]any{
				"documentationFormat":  formats(),
				"parameterInformation": map[string]any{"labelOffsetSupport": true},
			}},
			"documentSymbol":  map[string]any{"hierarchicalDocumentSymbolSupport": true},
			"rangeFormatting": map[string]any{"rangesSupport": true},
			"rename":          map[string]any{"prepareSupport": true},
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
// array, which is never null. Call hierarchy items omit session data. The
// incoming and outgoing queries prepare a target at Input.Offset before
// following its direct calls.
//
// Incomplete or invalid Lua is analyzed like any other text. Source over
// the active byte limit yields exactly one source-limit diagnostic from
// diagnose and fails every other query, because there is no analyzed text
// to answer from. A language server answers such a request with null,
// having published the diagnostic.
//
// A failure that wraps ErrInvalidInput is the caller's to fix: arguments
// the query does not declare or of the wrong kind, a place no cursor can
// be at, or a request the analysis rejects, such as a rename of something
// that is not a local, format options the one style cannot honor, a
// format that would grow the source over the active byte limit or a
// selection that nests deeper than analysis.MaxSelectionRangeDepth.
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
	if diagnosis.Syntax != nil {
		if err := query.checkPlaces(diagnosis.Syntax.SourceMap(), input.Arguments); err != nil {
			return nil, err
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
