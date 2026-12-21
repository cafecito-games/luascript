package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// DiagnosticSource is the source every built-in diagnostic carries.
const DiagnosticSource = "luascript"

// DiagnosticSeverity ranks a diagnostic. The values are the protocol's.
type DiagnosticSeverity int

const (
	// SeverityError marks source the compiler or the host contract rejects.
	SeverityError DiagnosticSeverity = 1
	// SeverityWarning marks a result the author should know is partial.
	SeverityWarning DiagnosticSeverity = 2
	// SeverityInformation is unused by built-in diagnostics and exists for
	// contributors.
	SeverityInformation DiagnosticSeverity = 3
	// SeverityHint is unused by built-in diagnostics and exists for
	// contributors.
	SeverityHint DiagnosticSeverity = 4
)

func (severity DiagnosticSeverity) String() string {
	switch severity {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInformation:
		return "information"
	case SeverityHint:
		return "hint"
	default:
		return fmt.Sprintf("DiagnosticSeverity(%d)", int(severity))
	}
}

// DiagnosticCode is the stable string code of a diagnostic.
type DiagnosticCode string

// The codes of the built-in diagnostics. Each names the type of the Data it
// carries.
const (
	// CodeCompileError is an error of the real compiler. Data is
	// CompileErrorData.
	CodeCompileError DiagnosticCode = "compile-error"
	// CodeSourceLimit is source over the active byte limit. It is the only
	// diagnostic of such a document. Data is SourceLimitData.
	CodeSourceLimit DiagnosticCode = "source-limit"
	// CodeUnknownGlobal is a name that is no local, host global, sandbox
	// builtin or global of the document. Data is UnknownGlobalData.
	CodeUnknownGlobal DiagnosticCode = "unknown-global"
	// CodeUnknownMember is a name that a known receiver does not declare.
	// Data is UnknownMemberData.
	CodeUnknownMember DiagnosticCode = "unknown-member"
	// CodeUnknownSymbol is a name that is no member of a symbol set. Data
	// is UnknownSymbolData.
	CodeUnknownSymbol DiagnosticCode = "unknown-symbol"
	// CodeUnavailable is a declared name whose gate fails under the active
	// conditions, or a builtin the profile excludes. Data is
	// UnavailableData.
	CodeUnavailable DiagnosticCode = "unavailable"
	// CodeForbiddenEffect is a call of a host member tagged with an effect
	// that an entry reaching the call forbids. Data is ForbiddenEffectData.
	CodeForbiddenEffect DiagnosticCode = "forbidden-effect"
	// CodeArgumentCount is a call with fewer or more arguments than the
	// callee declares. Data is ArgumentCountData.
	CodeArgumentCount DiagnosticCode = "argument-count"
	// CodeArgumentType is an argument whose type the parameter does not
	// accept. Data is ArgumentTypeData.
	CodeArgumentType DiagnosticCode = "argument-type"
	// CodeComparisonType reports a known string outside the literal choices
	// of the opposite operand of == or ~=. Data is ComparisonTypeData.
	CodeComparisonType DiagnosticCode = "comparison-type"
	// CodeReturnType is an entry function that returns the wrong number or
	// types of values, or definitely ends without returning the values its
	// entry declares. Data is ReturnTypeData.
	CodeReturnType DiagnosticCode = "return-type"
	// CodeChunkShape is a chunk that does not return the declared shape, or a
	// module that defines an entry as something other than a function. Data
	// is ChunkShapeData.
	CodeChunkShape DiagnosticCode = "chunk-shape"
	// CodeMissingEntry is a required, available entry the module does not
	// define. Data is MissingEntryData.
	CodeMissingEntry DiagnosticCode = "missing-entry"
	// CodeAnalysisLimit is an exhausted analysis budget, after which the
	// other diagnostics are partial. Data is ExhaustedLimitData.
	CodeAnalysisLimit DiagnosticCode = "analysis-limit"
)

// Diagnostic is one finding about a document. It encodes as a protocol
// diagnostic: range, severity, code, source, message and data. Span and
// Related are left out of the encoding, because a protocol location needs
// the document URI that only the transport knows.
type Diagnostic struct {
	// Range is the offending token in protocol coordinates: zero-based
	// lines and UTF-16 code units, half-open. It is zero-width at an
	// insertion point.
	Range    Range              `json:"range"`
	Severity DiagnosticSeverity `json:"severity"`
	Code     DiagnosticCode     `json:"code"`
	// Source is DiagnosticSource for every built-in diagnostic.
	Source string `json:"source"`
	// Message is the text shown to the author. A compile error keeps the
	// compiler's message unchanged.
	Message string `json:"message"`
	// Data is the machine-readable detail a client needs to act on the
	// diagnostic. For a built-in code it is the data type that code
	// documents, by value, and it always encodes as a JSON object.
	Data any `json:"data"`
	// Span is Range as byte offsets in the analyzed source.
	Span Span `json:"-"`
	// Related are other places in the same document that explain the
	// finding, in the order the reporter lists them.
	Related []DiagnosticRelated `json:"-"`
}

// DiagnosticRelated is a place in the same document that explains a
// diagnostic.
type DiagnosticRelated struct {
	Range   Range
	Span    Span
	Message string
}

// CompileErrorData is the data of a compile-error: the location as the
// compiler reported it, a one-based line and a one-based column counted in
// code points. A field is zero, and omitted from JSON, when the compiler
// gave none.
type CompileErrorData struct {
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
}

// SourceLimitData is the data of a source-limit: the active limit and the
// size of the source, both in bytes.
type SourceLimitData struct {
	Limit  int `json:"limit"`
	Actual int `json:"actual"`
}

// UnknownGlobalData is the data of an unknown-global. Suggestion is the
// closest name in scope, or empty when none is close.
type UnknownGlobalData struct {
	Name       string `json:"name"`
	Suggestion string `json:"suggestion,omitempty"`
}

// UnknownMemberData is the data of an unknown-member. Receiver is the
// declared object type the name was looked up on, such as "Player", a
// primitive type name, or the path of a sandbox library, such as "math".
// Suggestion is the closest available member, or empty when none is close.
type UnknownMemberData struct {
	Name       string `json:"name"`
	Receiver   string `json:"receiver,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

// UnknownSymbolData is the data of an unknown-symbol. Suggestion is the
// closest member of the same set, or empty when none is close.
type UnknownSymbolData struct {
	Set        string `json:"set"`
	Name       string `json:"name"`
	Suggestion string `json:"suggestion,omitempty"`
}

// UnavailableData is the data of an unavailable. A gated declaration lists
// the predicates that failed in Failed. An excluded builtin gives its
// canonical path in Excluded and the profile exclusion that removed it in
// Exclusion; the two differ when a whole library is excluded.
type UnavailableData struct {
	Name      string            `json:"name"`
	Failed    []FailedCondition `json:"failed,omitempty"`
	Excluded  string            `json:"excluded,omitempty"`
	Exclusion string            `json:"exclusion,omitempty"`
}

// ForbiddenEffectData is the data of a forbidden-effect: the entry whose
// policy is violated, the effect tag it forbids and the member whose call
// has that effect, named as in ArgumentCountData, such as "Bag:take".
type ForbiddenEffectData struct {
	Entry  string `json:"entry"`
	Effect string `json:"effect"`
	Member string `json:"member"`
}

// ArgumentCount is the number of arguments a callee accepts. Max is nil for
// a variadic callee.
type ArgumentCount struct {
	Min int  `json:"min"`
	Max *int `json:"max,omitempty"`
}

// ArgumentCountData is the data of an argument-count. Expected and Actual
// count the arguments as written, so the receiver of a colon call is not
// among them and the self of a method called with a dot is. Actual is a
// lower bound when the last argument expands to an unknown number of
// values. Callee names the declaration, such as "Bag:take".
type ArgumentCountData struct {
	Expected ArgumentCount `json:"expected"`
	Actual   int           `json:"actual"`
	Callee   string        `json:"callee"`
}

// ArgumentTypeData is the data of an argument-type. Expected and Actual are
// types rendered as Type.String does, with "table" and "function" for
// values of the document. Argument is the zero-based index of the value
// among the arguments as passed, which is past the written arguments for a
// later result of a final call, Parameter the declared parameter name, or "self", and Callee
// the declaration as in ArgumentCountData. Suggestion is an unquoted string
// literal correction when there is a unique closest match.
type ArgumentTypeData struct {
	Expected   string `json:"expected"`
	Actual     string `json:"actual"`
	Argument   int    `json:"argument"`
	Parameter  string `json:"parameter,omitempty"`
	Callee     string `json:"callee"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ComparisonTypeData names the allowed choices and the value compared
// against them. Suggestion has the same meaning as in ArgumentTypeData.
type ComparisonTypeData struct {
	Expected   string `json:"expected"`
	Actual     string `json:"actual"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ReturnTypeData is the data of a return-type. Expected lists the result
// types the entry declares and Actual the values returned, both rendered as
// in ArgumentTypeData, with "unknown" for a value the analysis cannot type.
// Index is the zero-based result position of a single mismatched value, and
// nil when the number of values is wrong or the function ends without
// returning. Suggestion has the same meaning as in ArgumentTypeData.
type ReturnTypeData struct {
	Entry      string   `json:"entry"`
	Expected   []string `json:"expected"`
	Actual     []string `json:"actual"`
	Index      *int     `json:"index,omitempty"`
	Suggestion string   `json:"suggestion,omitempty"`
}

// ChunkShapeData is the data of a chunk-shape. Expected is "module" or
// "function". Entry names a non-function field of a module. Actual is what
// the source supplies instead, rendered as in ArgumentTypeData.
type ChunkShapeData struct {
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Entry    string `json:"entry,omitempty"`
}

// MissingEntryData is the data of a missing-entry.
type MissingEntryData struct {
	Entry string `json:"entry"`
}

// ExhaustedLimitData is the data of an analysis-limit: the exhausted budget
// and its active maximum.
type ExhaustedLimitData struct {
	Limit   SemanticLimit `json:"limit"`
	Maximum int           `json:"maximum"`
}

// newDiagnostic builds a built-in error diagnostic over span, which must be
// valid in sourceMap.
func newDiagnostic(sourceMap *SourceMap, span Span, code DiagnosticCode, message string, data any) Diagnostic {
	protocolRange, err := sourceMap.SpanToRange(span)
	if err != nil {
		// Spans come from tokens and nodes of the same source, so this is
		// unreachable; the document start keeps the finding visible anyway.
		span, protocolRange = Span{}, Range{}
	}
	return Diagnostic{
		Range: protocolRange, Severity: SeverityError, Code: code,
		Source: DiagnosticSource, Message: message, Data: data, Span: span,
	}
}

// diagnosticKey orders diagnostics. Data is compared by its JSON encoding,
// which is stable because every data type encodes its fields in a fixed
// order.
type diagnosticKey struct {
	diagnostic Diagnostic
	data       []byte
}

func compareDiagnosticKeys(left, right diagnosticKey) int {
	first, second := left.diagnostic, right.diagnostic
	for _, difference := range [...]int{
		first.Range.Start.Line - second.Range.Start.Line,
		first.Range.Start.Character - second.Range.Start.Character,
		first.Range.End.Line - second.Range.End.Line,
		first.Range.End.Character - second.Range.End.Character,
		strings.Compare(string(first.Code), string(second.Code)),
		strings.Compare(first.Message, second.Message),
		bytes.Compare(left.data, right.data),
		int(first.Severity) - int(second.Severity),
		strings.Compare(first.Source, second.Source),
	} {
		if difference != 0 {
			return difference
		}
	}
	return 0
}

// MergeDiagnostics combines the findings of any number of passes into the
// one ordered list a document publishes. The order is by range start, range
// end, code, message and the JSON encoding of data, then severity and
// source. It depends only on the diagnostics, never on the order of the
// lists or of their elements, and diagnostics that agree on all of those
// are reported once.
//
// Every pass that reports about a document, built in or contributed, merges
// through this function, so the published order has one definition.
func MergeDiagnostics(lists ...[]Diagnostic) []Diagnostic {
	var keys []diagnosticKey
	for _, list := range lists {
		for _, diagnostic := range list {
			data, err := json.Marshal(diagnostic.Data)
			if err != nil {
				data = nil
			}
			keys = append(keys, diagnosticKey{diagnostic: diagnostic, data: data})
		}
	}
	slices.SortStableFunc(keys, compareDiagnosticKeys)
	keys = slices.CompactFunc(keys, func(left, right diagnosticKey) bool {
		return compareDiagnosticKeys(left, right) == 0
	})
	merged := make([]Diagnostic, len(keys))
	for index, key := range keys {
		merged[index] = key.diagnostic
	}
	return merged
}
