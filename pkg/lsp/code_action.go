package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const methodCodeAction = "textDocument/codeAction"

// codeActionProvider is one source of code actions. A request asks every
// provider in order and answers with their actions in that order.
type codeActionProvider struct {
	// contributor names the contributor behind the provider. It is empty
	// for a provider of the server itself.
	contributor string
	actions     func(ctx context.Context, server *Server, request CodeActionRequest, snippets bool) ([]offeredCodeAction, error)
}

// offeredCodeAction carries previews for built-in fixes and a snippet for a
// built-in missing-entry fix. Contributors return the public CodeAction.
type offeredCodeAction struct {
	CodeAction
	entrySnippet string
	annotation   protocolChangeAnnotation
}

// builtinCodeActionProviders returns the providers of the server itself.
// They come before every contributor, so their actions are listed first,
// and a server with at least one advertises codeActionProvider whatever its
// contributors.
func builtinCodeActionProviders() []codeActionProvider {
	return []codeActionProvider{{actions: quickFixes}}
}

// quickFixes offers the fixes of the analysis for the diagnostics of the
// request that the snapshot still reports: a suggested name for a typo and
// a definition for a missing entry. A diagnostic the client holds from
// older text or another context matches nothing and gets no action.
func quickFixes(_ context.Context, _ *Server, request CodeActionRequest, snippets bool) ([]offeredCodeAction, error) {
	only := make([]analysis.CodeActionKind, len(request.Only))
	for index, kind := range request.Only {
		only[index] = analysis.CodeActionKind(kind)
	}
	fixes, err := request.Document.View.CodeActionsWithEntrySnippets(analysis.CodeActionOptions{
		URI: request.Document.URI, Span: request.Span, Diagnostics: request.Diagnostics, Only: only,
	}, snippets)
	if err != nil {
		return nil, err
	}
	actions := make([]offeredCodeAction, len(fixes))
	for index, fix := range fixes {
		actions[index] = offeredCodeAction{
			CodeAction: CodeAction{
				Title: fix.Title, Kind: CodeActionKind(fix.Kind), Diagnostics: fix.Diagnostics,
				IsPreferred: fix.IsPreferred, Edits: fix.Edits,
			},
			entrySnippet: fix.EntrySnippet,
			annotation:   quickFixAnnotation(fix.Diagnostics[0].Code),
		}
	}
	return actions, nil
}

// quickFixAnnotation takes the code from the finding the built-in fix
// resolved in the current view.
func quickFixAnnotation(code analysis.DiagnosticCode) protocolChangeAnnotation {
	switch code {
	case analysis.CodeMissingEntry:
		return protocolChangeAnnotation{
			Label: "Insert missing hook", Description: "Insert an empty hook with the parameters declared by the host profile.",
		}
	case analysis.CodeUnknownGlobal, analysis.CodeUnknownMember, analysis.CodeUnknownSymbol:
		return protocolChangeAnnotation{
			Label: "Correct typo", Description: "Replace the mistaken name with the suggested name.",
		}
	default:
		return protocolChangeAnnotation{}
	}
}

// codeActionProviders returns the providers of a server: its own, then one
// per contributor with a CodeActions callback, in registration order.
func codeActionProviders(contributors []Contributor) []codeActionProvider {
	providers := builtinCodeActionProviders()
	for _, contributor := range contributors {
		if contributor.CodeActions != nil {
			providers = append(providers, codeActionProvider{
				contributor: contributor.Name,
				actions: func(ctx context.Context, server *Server, request CodeActionRequest, _ bool) ([]offeredCodeAction, error) {
					actions, err := invoke(ctx, server, contributor.Name, "code actions", func() ([]CodeAction, error) {
						return contributor.CodeActions(ctx, request)
					})
					if err != nil {
						return nil, err
					}
					offered := make([]offeredCodeAction, len(actions))
					for index, action := range actions {
						offered[index] = offeredCodeAction{CodeAction: action}
					}
					return offered, nil
				},
			})
		}
	}
	return providers
}

type protocolCodeActionDocumentation struct {
	Kind    CodeActionKind  `json:"kind"`
	Command protocolCommand `json:"command"`
}

// encodeCodeActionDocumentation validates registrations and makes an
// independent snapshot, including the JSON of nested command arguments.
func encodeCodeActionDocumentation(entries []CodeActionDocumentation) ([]protocolCodeActionDocumentation, error) {
	documentation := make([]protocolCodeActionDocumentation, 0, len(entries))
	seen := make(map[CodeActionKind]bool, len(entries))
	for index, entry := range entries {
		switch {
		case strings.TrimSpace(string(entry.Kind)) == "":
			return nil, fmt.Errorf("lsp: Options.CodeActionDocumentation[%d] has no kind", index)
		case seen[entry.Kind]:
			return nil, fmt.Errorf("lsp: Options.CodeActionDocumentation[%d] duplicates kind %q", index, entry.Kind)
		case strings.TrimSpace(entry.Command.Title) == "" || strings.TrimSpace(entry.Command.Command) == "":
			return nil, fmt.Errorf("lsp: Options.CodeActionDocumentation[%d] has a blank command title or identifier", index)
		}
		command, err := encodeCommand(entry.Command)
		if err != nil {
			return nil, fmt.Errorf("lsp: Options.CodeActionDocumentation[%d] %w", index, err)
		}
		seen[entry.Kind] = true
		documentation = append(documentation, protocolCodeActionDocumentation{Kind: entry.Kind, Command: command})
	}
	return documentation, nil
}

func codeActionFeature(documentation []protocolCodeActionDocumentation) feature {
	return feature{
		advertiseForClient: func(capabilities map[string]any, client clientSettings) {
			if len(documentation) > 0 && client.codeActionDocumentation {
				capabilities["codeActionProvider"] = map[string]any{"documentation": documentation}
			} else {
				capabilities["codeActionProvider"] = true
			}
		},
		requests: map[string]prepareFunc{methodCodeAction: prepareCodeAction},
	}
}

type protocolPosition struct {
	Line      *int `json:"line"`
	Character *int `json:"character"`
}

func (position protocolPosition) value() (analysis.Position, bool) {
	if position.Line == nil || position.Character == nil {
		return analysis.Position{}, false
	}
	return analysis.Position{Line: *position.Line, Character: *position.Character}, true
}

type protocolRange struct {
	Start protocolPosition `json:"start"`
	End   protocolPosition `json:"end"`
}

// value returns the range when both of its positions are complete.
func (protocolRange protocolRange) value() (analysis.Range, bool) {
	start, hasStart := protocolRange.Start.value()
	end, hasEnd := protocolRange.End.value()
	return analysis.Range{Start: start, End: end}, hasStart && hasEnd
}

type codeActionParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
	Range        protocolRange    `json:"range"`
	Context      struct {
		Diagnostics []json.RawMessage `json:"diagnostics"`
		Only        []CodeActionKind  `json:"only"`
	} `json:"context"`
}

// prepareCodeAction is the handler of textDocument/codeAction. The answer
// runs on a worker against the snapshot the document had when the request
// arrived. A document whose text is over the active limit has no view, and
// the request answers null.
func prepareCodeAction(session *session, params json.RawMessage) (task, error) {
	var decoded codeActionParams
	if failure := decodeParams(params, &decoded); failure != nil {
		return nil, failure
	}
	requested, complete := decoded.Range.value()
	if decoded.TextDocument.URI == nil || !complete {
		return nil, invalidParams("params need textDocument.uri and a range with start and end positions")
	}
	uri := *decoded.TextDocument.URI
	captured, open := session.currentSnapshot(uri)
	if !open {
		return nil, invalidParams("%q is not open", boundText(uri, 256))
	}
	return func(ctx context.Context) (any, error) {
		diagnosis, err := captured.analyze()
		if err != nil {
			return nil, err
		}
		if diagnosis.View == nil {
			return nil, nil
		}
		sourceMap := diagnosis.Syntax.SourceMap()
		span, err := rangeSpan(sourceMap, requested.Start, requested.End)
		if err != nil {
			return nil, invalidParams("invalid range: %v", err)
		}
		normalized, err := sourceMap.SpanToRange(span)
		if err != nil {
			return nil, err
		}
		return session.codeActions(ctx, CodeActionRequest{
			Document:    Document{URI: uri, Version: captured.key.version, View: diagnosis.View},
			Range:       normalized,
			Span:        span,
			Diagnostics: contextDiagnostics(sourceMap, decoded.Context.Diagnostics),
			Only:        decoded.Context.Only,
		})
	}, nil
}

// rangeSpan converts a range of a request to a byte span, reading each end
// as positionOffset does.
func rangeSpan(sourceMap *analysis.SourceMap, start, end analysis.Position) (analysis.Span, error) {
	first, err := positionOffset(sourceMap, start)
	if err != nil {
		return analysis.Span{}, err
	}
	last, err := positionOffset(sourceMap, end)
	if err != nil {
		return analysis.Span{}, err
	}
	if last < first {
		return analysis.Span{}, errors.New("the range ends before it starts")
	}
	return analysis.Span{Start: first, End: last}, nil
}

type contextDiagnostic struct {
	Range    protocolRange               `json:"range"`
	Severity analysis.DiagnosticSeverity `json:"severity"`
	Code     json.RawMessage             `json:"code"`
	Source   string                      `json:"source"`
	Message  string                      `json:"message"`
	Data     json.RawMessage             `json:"data"`
}

// contextDiagnostics decodes the diagnostics a client sent with a code
// action request. A client lists whatever overlaps the range, whoever
// published it, so a diagnostic this server cannot have published is left
// out instead of failing the request: one that does not decode, has no
// string code, has an incomplete range or lies outside the text.
func contextDiagnostics(sourceMap *analysis.SourceMap, sent []json.RawMessage) []analysis.Diagnostic {
	var diagnostics []analysis.Diagnostic
	for _, raw := range sent {
		var decoded contextDiagnostic
		var code string
		if json.Unmarshal(raw, &decoded) != nil ||
			len(decoded.Code) == 0 || decoded.Code[0] != '"' || json.Unmarshal(decoded.Code, &code) != nil {
			continue
		}
		reported, complete := decoded.Range.value()
		if !complete {
			continue
		}
		span, err := sourceMap.RangeToSpan(reported)
		if err != nil {
			continue
		}
		diagnostic := analysis.Diagnostic{
			Range: reported, Severity: decoded.Severity, Code: analysis.DiagnosticCode(code),
			Source: decoded.Source, Message: decoded.Message, Span: span,
		}
		if decoded.Data != nil {
			diagnostic.Data = decoded.Data
		}
		diagnostics = append(diagnostics, diagnostic)
	}
	return diagnostics
}

type protocolCommand struct {
	Title     string          `json:"title"`
	Command   string          `json:"command"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type protocolCodeAction struct {
	Title       string                `json:"title"`
	Kind        CodeActionKind        `json:"kind,omitempty"`
	Diagnostics []analysis.Diagnostic `json:"diagnostics,omitempty"`
	IsPreferred bool                  `json:"isPreferred,omitempty"`
	// Edit holds an analysis workspace edit or a versioned protocol edit
	// with annotated text or snippets.
	Edit    any              `json:"edit,omitempty"`
	Command *protocolCommand `json:"command,omitempty"`
}

type protocolSnippetTextEdit struct {
	Range        analysis.Range  `json:"range"`
	Snippet      protocolSnippet `json:"snippet"`
	AnnotationID string          `json:"annotationId,omitempty"`
}

type protocolSnippet struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// codeActions asks every provider in order and returns their validated
// actions in that order, without those of a kind the client did not ask
// for. The result is never nil, so a request with nothing to offer answers
// with an empty list.
func (session *session) codeActions(ctx context.Context, request CodeActionRequest) ([]protocolCodeAction, error) {
	server := session.server
	sourceMap := request.Document.View.Syntax().SourceMap()
	settings := session.clientSettings()
	snippets := settings.versionedEdits && settings.snippetEdits
	offered := []protocolCodeAction{}
	for _, provider := range server.codeActionProviders {
		// Each provider gets its own copies, so none sees what another did
		// to the slices of the request.
		scoped := request
		scoped.Diagnostics = slices.Clone(request.Diagnostics)
		for index := range scoped.Diagnostics {
			if data, sent := scoped.Diagnostics[index].Data.(json.RawMessage); sent {
				scoped.Diagnostics[index].Data = slices.Clone(data)
			}
		}
		scoped.Only = slices.Clone(request.Only)
		actions, err := provider.actions(ctx, server, scoped, snippets)
		if err != nil {
			return nil, err
		}
		for index, action := range actions {
			encoded, err := encodeCodeAction(request.Document, sourceMap, settings, action)
			if err != nil {
				err = fmt.Errorf("action %d %w", index, err)
				if provider.contributor != "" {
					err = server.contributorFailure(provider.contributor, "code actions", err)
				}
				return nil, err
			}
			if wantsKind(request.Only, action.Kind) {
				offered = append(offered, encoded)
			}
		}
	}
	return offered, nil
}

// wantsKind reports whether a client that asked for the kinds in only gets
// an action of a kind: when it asked for none in particular, and when the
// kind is one of them or nested under one.
func wantsKind(only []CodeActionKind, kind CodeActionKind) bool {
	return len(only) == 0 || slices.ContainsFunc(only, func(wanted CodeActionKind) bool {
		return kind == wanted || wanted != "" && strings.HasPrefix(string(kind), string(wanted)+".")
	})
}

// encodeCodeAction validates one action and returns its protocol form,
// whose edit names the captured document and, if supported, its version.
func encodeCodeAction(document Document, sourceMap *analysis.SourceMap, settings clientSettings, action offeredCodeAction) (protocolCodeAction, error) {
	encoded := protocolCodeAction{Title: action.Title, Kind: action.Kind, IsPreferred: action.IsPreferred}
	switch {
	case action.Title == "":
		return encoded, errors.New("has no title")
	case len(action.Edits) == 0 && action.Command == nil:
		return encoded, errors.New("has neither an edit nor a command")
	}
	for index, diagnostic := range action.Diagnostics {
		if _, err := sourceMap.RangeToSpan(diagnostic.Range); err != nil {
			return encoded, fmt.Errorf("names diagnostic %d with a range outside the document: %w", index, err)
		}
		data, err := encodedValue(diagnostic.Data)
		if err != nil {
			return encoded, fmt.Errorf("names diagnostic %d with data that does not encode: %w", index, err)
		}
		diagnostic.Data = data
		encoded.Diagnostics = append(encoded.Diagnostics, diagnostic)
	}
	if len(action.Edits) > 0 {
		spans := make([]analysis.Span, len(action.Edits))
		for index, edit := range action.Edits {
			span, err := sourceMap.RangeToSpan(edit.Range)
			if err != nil {
				return encoded, fmt.Errorf("has edit %d with a range outside the document: %w", index, err)
			}
			spans[index] = span
		}
		slices.SortFunc(spans, func(left, right analysis.Span) int {
			return cmp.Or(cmp.Compare(left.Start, right.Start), cmp.Compare(left.End, right.End))
		})
		for index := 1; index < len(spans); index++ {
			if spans[index].Start < spans[index-1].End {
				return encoded, errors.New("has edits that overlap")
			}
		}
		if settings.versionedEdits && action.entrySnippet != "" {
			if len(action.Edits) != 1 {
				return encoded, errors.New("has a missing-entry snippet with more than one edit")
			}
			snippetEdit := protocolSnippetTextEdit{
				Range: action.Edits[0].Range, Snippet: protocolSnippet{Kind: "snippet", Value: action.entrySnippet},
			}
			var annotations map[string]protocolChangeAnnotation
			if settings.annotateCodeAction && action.annotation.Label != "" {
				snippetEdit.AnnotationID = operationAnnotationID
				annotations = map[string]protocolChangeAnnotation{operationAnnotationID: action.annotation}
			}
			encoded.Edit = protocolVersionedWorkspaceEdit[protocolSnippetTextEdit]{
				DocumentChanges: []protocolDocumentEdit[protocolSnippetTextEdit]{{
					TextDocument: analysis.VersionedTextDocumentIdentifier{URI: document.URI, Version: document.Version},
					Edits:        []protocolSnippetTextEdit{snippetEdit},
				}},
				ChangeAnnotations: annotations,
			}
		} else {
			var version *int
			if settings.versionedEdits {
				version = &document.Version
			}
			edit := analysis.NewWorkspaceEdit(document.URI, slices.Clone(action.Edits), version)
			encoded.Edit = edit
			if settings.annotateCodeAction {
				encoded.Edit = annotateWorkspaceEdit(edit, action.annotation)
			}
		}
	}
	if action.Command != nil {
		command, err := encodeCommand(*action.Command)
		if err != nil {
			return encoded, err
		}
		encoded.Command = &command
	}
	return encoded, nil
}

func encodeCommand(command Command) (protocolCommand, error) {
	if command.Title == "" || command.Command == "" {
		return protocolCommand{}, errors.New("has a command without a title or an identifier")
	}
	encoded := protocolCommand{Title: command.Title, Command: command.Command}
	if len(command.Arguments) > 0 {
		arguments, err := json.Marshal(command.Arguments)
		if err != nil {
			return protocolCommand{}, fmt.Errorf("has command arguments that do not encode: %w", err)
		}
		encoded.Arguments = arguments
	}
	return encoded, nil
}
