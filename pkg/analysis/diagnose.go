package analysis

import (
	"errors"
	"fmt"
	"slices"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// compileChunkName is the chunk name the document is compiled under. It
// never reaches a diagnostic: only the compiler's message and location do.
const compileChunkName = "document"

// DiagnoseOptions configures Diagnose.
type DiagnoseOptions struct {
	// MaxSourceBytes is the host's ceiling on the source size. Zero uses
	// luascript.DefaultMaxSourceBytes. The profile's max_source_bytes can
	// lower it and never raises it.
	MaxSourceBytes int
	// MaxDepth is SyntaxOptions.MaxDepth.
	MaxDepth int
	// Semantic bounds inference.
	Semantic SemanticOptions
}

// Diagnosis is the result of Diagnose: the ordered diagnostics of one
// source under one context, and the snapshot and view they were computed
// from, for a caller that goes on to answer queries about the same text.
type Diagnosis struct {
	// Diagnostics is the complete, ordered replacement set for the
	// document. It is never nil.
	Diagnostics []Diagnostic
	// Syntax and View are nil when the source is over the byte limit, in
	// which case nothing of it was analyzed.
	Syntax *SyntaxSnapshot
	View   *SemanticView
}

// Diagnose computes every built-in diagnostic of source under context: the
// real compiler's error with the profile's compile options, the findings
// against the host contract, the effects an entry forbids, and any
// exhausted analysis budget.
//
// Source over the active byte limit yields exactly one source-limit
// diagnostic and no snapshot. Incomplete or invalid Lua is not a failure.
// Diagnose fails, without a result, when context is nil, when an option is
// negative and when source is not valid UTF-8 (ErrSourceNotUTF8).
//
// The result is a pure function of source, context and options. It shares
// no state with any other call, so replacing a document's context means
// calling Diagnose again with the new one.
func Diagnose(source []byte, context *ValidatedContext, options DiagnoseOptions) (*Diagnosis, error) {
	if context == nil {
		return nil, fmt.Errorf("%w: the context is nil", ErrInvalidSemanticInput)
	}
	syntaxOptions, err := SyntaxOptions{
		ReservedGlobal: context.profile.ReservedGlobal(),
		MaxSourceBytes: options.MaxSourceBytes,
		MaxDepth:       options.MaxDepth,
	}.withDefaults()
	if err != nil {
		return nil, err
	}
	if _, err := options.Semantic.withDefaults(); err != nil {
		return nil, err
	}
	syntaxOptions.MaxSourceBytes = context.profile.MaxSourceBytes(syntaxOptions.MaxSourceBytes)
	if len(source) > syntaxOptions.MaxSourceBytes {
		return &Diagnosis{Diagnostics: []Diagnostic{SourceLimitDiagnostic(syntaxOptions.MaxSourceBytes, len(source))}}, nil
	}
	snapshot, err := ParseSyntax(source, syntaxOptions)
	if err != nil {
		return nil, err
	}
	view, err := Analyze(snapshot, context, options.Semantic)
	if err != nil {
		return nil, err
	}
	return &Diagnosis{Diagnostics: view.Diagnostics(), Syntax: snapshot, View: view}, nil
}

// Diagnostics returns every built-in diagnostic of the view's document, in
// the order MergeDiagnostics defines: the compiler's error, the findings
// against the host contract, the effects an entry forbids and any exhausted
// budget. It is never nil.
//
// The result is computed on each call, which compiles the source, and
// depends only on the view.
func (view *SemanticView) Diagnostics() []Diagnostic {
	compiled := view.snapshot.CompileDiagnostics()
	contract := view.contractDiagnostics()
	// Once a chunk declares its globals the compiler rejects an undeclared
	// name itself, and that error is the one to keep.
	contract = slices.DeleteFunc(contract, func(diagnostic Diagnostic) bool {
		return diagnostic.Code == CodeUnknownGlobal && slices.ContainsFunc(compiled, func(compileError Diagnostic) bool {
			return compileError.Span == diagnostic.Span
		})
	})
	// Every built-in pass over a view is merged here and nowhere else.
	return MergeDiagnostics(compiled, contract, view.effectDiagnostics(), view.limitDiagnostics())
}

// SourceLimitDiagnostic returns the source-limit diagnostic of a source of
// actual bytes under a limit of limit bytes. It is placed at the document
// start, because no position inside unanalyzed source is known.
func SourceLimitDiagnostic(limit, actual int) Diagnostic {
	return Diagnostic{
		Severity: SeverityError, Code: CodeSourceLimit, Source: DiagnosticSource,
		Message: (&SourceTooLargeError{Limit: limit, Actual: actual}).Error(),
		Data:    SourceLimitData{Limit: limit, Actual: actual},
	}
}

// CompileDiagnostics compiles the snapshot's source with the real compiler,
// under the snapshot's ReservedGlobal option, and returns its error as a
// compile-error diagnostic. The compiler stops at its first error, so the
// result holds at most one diagnostic, and none for source that compiles.
// Nothing is executed.
//
// The range is the token at the compiler's location, or a zero-width point
// where no token starts, as at the end of the source. An error with a line
// and no column covers that line. An error without a location is placed at
// the document start.
func (snapshot *SyntaxSnapshot) CompileDiagnostics() []Diagnostic {
	_, err := luascript.Compile(compileChunkName, []byte(snapshot.source), luascript.CompileOptions{
		// The snapshot already admitted the source under the active limit.
		MaxSourceBytes: max(len(snapshot.source), 1),
		ReservedGlobal: snapshot.options.ReservedGlobal,
	})
	if err == nil {
		return nil
	}
	var compileError *luascript.CompileError
	if !errors.As(err, &compileError) {
		compileError = &luascript.CompileError{Message: err.Error()}
	}
	return []Diagnostic{snapshot.compileErrorDiagnostic(compileError)}
}

func (snapshot *SyntaxSnapshot) compileErrorDiagnostic(compileError *luascript.CompileError) Diagnostic {
	data := CompileErrorData{Line: max(compileError.Line, 0), Column: max(compileError.Column, 0)}
	if data.Line == 0 {
		data.Column = 0
	}
	return newDiagnostic(snapshot.sourceMap, snapshot.compileErrorSpan(data), CodeCompileError, compileError.Message, data)
}

func (snapshot *SyntaxSnapshot) compileErrorSpan(location CompileErrorData) Span {
	if location.Line == 0 {
		return Span{}
	}
	if location.Column > 0 {
		offset, err := snapshot.sourceMap.ScannerPositionToOffset(ScannerPosition(location))
		if err == nil {
			if index, found := snapshot.TokenAt(offset); found {
				return snapshot.tokens[index].span
			}
			return Span{Start: offset, End: offset}
		}
	}
	line, err := snapshot.sourceMap.ScannerLineSpan(location.Line)
	if err != nil {
		return Span{}
	}
	return line
}

// limitDiagnostics reports each budget the analysis exhausted. They sit at
// the document start: an exhausted budget is a fact about the whole
// analysis, not about one token.
func (view *SemanticView) limitDiagnostics() []Diagnostic {
	var diagnostics []Diagnostic
	for _, exceeded := range view.limits {
		diagnostic := newDiagnostic(view.snapshot.sourceMap, Span{}, CodeAnalysisLimit,
			fmt.Sprintf("analysis is incomplete: the %s budget of %d is exhausted", exceeded.Limit, exceeded.Maximum),
			ExhaustedLimitData(exceeded))
		diagnostic.Severity = SeverityWarning
		diagnostics = append(diagnostics, diagnostic)
	}
	return diagnostics
}
