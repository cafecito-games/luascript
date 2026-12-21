package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
)

// CodeActionKind is the kind of a code action. The values are the
// protocol's, and they are hierarchical: a request for "quickfix" also
// accepts "quickfix.rename".
type CodeActionKind string

// CodeActionQuickFix is the kind of every built-in action: a fix for one
// diagnostic.
const CodeActionQuickFix CodeActionKind = "quickfix"

// CodeActionOptions is one request for code actions.
type CodeActionOptions struct {
	// URI is the name the client gave the document. It keys the edit of
	// each action and is otherwise opaque: it is never resolved or read.
	URI string
	// Span is the part of the source the request is about, in byte
	// offsets. A diagnostic gets an action only when its own span overlaps
	// or touches it, so a cursor at either end of a token asks about that
	// token.
	Span Span
	// Diagnostics are the diagnostics the client holds for the document
	// and wants fixed. Each is matched against the diagnostics the view
	// reports now, and one that no longer matches is stale and gets no
	// action. Range and Code are compared always. Source, Severity, Message
	// and Data are compared when they are set, with Data compared as a
	// JSON value, so a value decoded from a client and the typed value
	// of Diagnostics are the same.
	Diagnostics []Diagnostic
	// Only lists the kinds wanted. Empty means any kind.
	Only []CodeActionKind
}

// CodeAction is one fix for one diagnostic. It encodes as a protocol
// CodeAction whose edit holds "changes" for the one document asked about.
type CodeAction struct {
	// Title is the text shown to the author.
	Title string
	Kind  CodeActionKind
	// Diagnostics holds the diagnostic the action resolves, as the view
	// reports it now.
	Diagnostics []Diagnostic
	// IsPreferred marks the action a client applies by default.
	IsPreferred bool
	// URI is CodeActionOptions.URI.
	URI string
	// Edits are the changes to the document. They do not overlap.
	Edits []TextEdit
}

// MarshalJSON encodes the action as the protocol does.
func (action CodeAction) MarshalJSON() ([]byte, error) {
	type documentChanges struct {
		Changes map[string][]TextEdit `json:"changes"`
	}
	return json.Marshal(struct {
		Title       string          `json:"title"`
		Kind        CodeActionKind  `json:"kind,omitempty"`
		Diagnostics []Diagnostic    `json:"diagnostics,omitempty"`
		IsPreferred bool            `json:"isPreferred,omitempty"`
		Edit        documentChanges `json:"edit"`
	}{
		Title: action.Title, Kind: action.Kind, Diagnostics: action.Diagnostics, IsPreferred: action.IsPreferred,
		Edit: documentChanges{Changes: map[string][]TextEdit{action.URI: action.Edits}},
	})
}

// CodeActionWithEntrySnippet pairs a quick fix with the snippet form of
// its edit when the fix defines a missing entry.
type CodeActionWithEntrySnippet struct {
	CodeAction
	// EntrySnippet is empty unless the action defines a missing entry.
	// Its text replaces Edits[0].NewText when a client applies snippets.
	EntrySnippet string
}

// CodeActions returns the fixes the view can prove for the diagnostics of
// a request, in the order the view reports those diagnostics. It is never
// nil.
//
// An unknown-global, unknown-member or unknown-symbol that carries a
// suggestion gets an action that replaces the mistaken name, and only the
// name, with it. For a misspelled string in an argument, comparison or
// return, a unique suggestion replaces the literal including its quotes. A
// missing-entry gets an action that inserts an empty definition of the
// entry, as EntryFunctionSnippet writes it, directly before the statement
// that returns the module. That needs one insertion point: the chunk has
// exactly one return statement, at its top level, which returns the module
// through a single plain name. Anything else gets no action, as does an
// entry that is unavailable or that the module may already define.
//
// Every edit is derived from the view, never from what the request says: a
// diagnostic of the request only selects the current diagnostic it equals.
// A diagnostic that equals none is stale and is left out without an error,
// so a request made against older text yields nothing rather than an edit
// for the wrong place. A span outside the source or inside a UTF-8 sequence
// is rejected.
//
// The result depends only on the view and the options.
func (view *SemanticView) CodeActions(options CodeActionOptions) ([]CodeAction, error) {
	actions := []CodeAction{}
	err := view.codeActions(options, false, func(action CodeAction, _ string) {
		actions = append(actions, action)
	})
	if err != nil {
		return nil, err
	}
	return actions, nil
}

// CodeActionsWithEntrySnippets returns CodeActions with the optional snippet
// text for built-in missing-entry fixes. With snippetSupport disabled, all
// EntrySnippet fields are empty.
func (view *SemanticView) CodeActionsWithEntrySnippets(options CodeActionOptions, snippetSupport bool) ([]CodeActionWithEntrySnippet, error) {
	actions := []CodeActionWithEntrySnippet{}
	err := view.codeActions(options, snippetSupport, func(action CodeAction, snippet string) {
		actions = append(actions, CodeActionWithEntrySnippet{CodeAction: action, EntrySnippet: snippet})
	})
	if err != nil {
		return nil, err
	}
	return actions, nil
}

func (view *SemanticView) codeActions(options CodeActionOptions, snippetSupport bool, offer func(CodeAction, string)) error {
	sourceMap := view.snapshot.sourceMap
	if options.Span.End < options.Span.Start {
		return fmt.Errorf("%w: %d to %d", ErrInvalidSpan, options.Span.Start, options.Span.End)
	}
	for _, offset := range [...]int{options.Span.Start, options.Span.End} {
		if err := sourceMap.CheckOffset(offset); err != nil {
			return err
		}
	}
	if !wantsActionKind(options.Only, CodeActionQuickFix) || !slices.ContainsFunc(options.Diagnostics, fixable) {
		return nil
	}
	for _, current := range view.Diagnostics() {
		if !fixable(current) || current.Span.Start > options.Span.End || options.Span.Start > current.Span.End ||
			!slices.ContainsFunc(options.Diagnostics, func(held Diagnostic) bool { return sameDiagnostic(held, current) }) {
			continue
		}
		var title, snippet string
		var edit TextEdit
		var proven bool
		if missing, isMissing := current.Data.(MissingEntryData); isMissing {
			title = "Define entry " + strconv.Quote(missing.Entry)
			edit, snippet, proven = view.entryInsertion(missing.Entry, snippetSupport)
		} else {
			var name, suggestion string
			name, suggestion, edit, proven = view.nameReplacement(current)
			title = "Change " + strconv.Quote(name) + " to " + strconv.Quote(suggestion)
		}
		if proven {
			offer(CodeAction{
				Title: title, Kind: CodeActionQuickFix, Diagnostics: []Diagnostic{current},
				IsPreferred: true, URI: options.URI, Edits: []TextEdit{edit},
			}, snippet)
		}
	}
	return nil
}

// fixable reports whether a diagnostic has a code some action resolves.
func fixable(diagnostic Diagnostic) bool {
	switch diagnostic.Code {
	case CodeUnknownGlobal, CodeUnknownMember, CodeUnknownSymbol, CodeMissingEntry,
		CodeArgumentType, CodeComparisonType, CodeReturnType:
		return true
	}
	return false
}

// wantsActionKind reports whether a request for the kinds in only accepts
// an action of a kind: when it names none, and when the kind is one of
// them or nested under one.
func wantsActionKind(only []CodeActionKind, kind CodeActionKind) bool {
	return len(only) == 0 || slices.ContainsFunc(only, func(wanted CodeActionKind) bool {
		return kind == wanted || wanted != "" && strings.HasPrefix(string(kind), string(wanted)+".")
	})
}

// sameDiagnostic reports whether a diagnostic a client holds is the
// diagnostic the view reports now.
func sameDiagnostic(held, current Diagnostic) bool {
	return held.Code == current.Code && held.Range == current.Range &&
		(held.Source == "" || held.Source == current.Source) &&
		(held.Severity == 0 || held.Severity == current.Severity) &&
		(held.Message == "" || held.Message == current.Message) &&
		sameDiagnosticData(held.Data, current.Data)
}

// sameDiagnosticData compares the data a client holds with current data as
// JSON values. Absent data, which a client that does not keep data sends,
// is no difference. Data that is present and differs is one, a JSON null
// included, and so is data that does not encode or decode.
func sameDiagnosticData(held, current any) bool {
	if held == nil {
		return true
	}
	heldValue, err := jsonValue(held)
	if err != nil {
		return false
	}
	currentValue, err := jsonValue(current)
	return err == nil && reflect.DeepEqual(heldValue, currentValue)
}

func jsonValue(data any) (any, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// nameReplacement builds the edit that replaces the name a typo diagnostic
// underlines with its suggestion. The underlined text must be the name
// itself, or the name as a quoted string key, which keeps its quotes.
func (view *SemanticView) nameReplacement(diagnostic Diagnostic) (name, suggestion string, edit TextEdit, proven bool) {
	switch data := diagnostic.Data.(type) {
	case UnknownGlobalData:
		name, suggestion = data.Name, data.Suggestion
	case UnknownMemberData:
		name, suggestion = data.Name, data.Suggestion
	case UnknownSymbolData:
		name, suggestion = data.Name, data.Suggestion
	case ArgumentTypeData:
		return view.literalReplacement(diagnostic, data.Suggestion)
	case ComparisonTypeData:
		return view.literalReplacement(diagnostic, data.Suggestion)
	case ReturnTypeData:
		return view.literalReplacement(diagnostic, data.Suggestion)
	}
	if name == "" || !isIdentifierName(suggestion) {
		return name, suggestion, TextEdit{}, false
	}
	written := view.snapshot.source[diagnostic.Span.Start:diagnostic.Span.End]
	replacement := suggestion
	if written != name {
		if len(written) != len(name)+2 || written[1:len(written)-1] != name ||
			(written[0] != '"' && written[0] != '\'') || written[len(written)-1] != written[0] {
			return name, suggestion, TextEdit{}, false
		}
		replacement = written[:1] + suggestion + written[:1]
	}
	return name, suggestion, TextEdit{Range: diagnostic.Range, NewText: replacement}, true
}

func (view *SemanticView) literalReplacement(diagnostic Diagnostic, suggestion string) (string, string, TextEdit, bool) {
	index, ok := view.snapshot.TokenAt(diagnostic.Span.Start)
	if suggestion == "" || !ok {
		return "", "", TextEdit{}, false
	}
	token := view.snapshot.tokens[index]
	if token.span != diagnostic.Span || token.decoded == nil {
		return "", "", TextEdit{}, false
	}
	text := luastrings.Quote(suggestion, literalQuote(view.snapshot.source[token.span.Start]))
	return *token.decoded, suggestion, TextEdit{Range: diagnostic.Range, NewText: text}, true
}

// entryInsertion builds the plain edit and optional snippet that define a
// missing entry directly before the statement that returns the module. The
// name that statement returns is still in scope and holds the module table.
func (view *SemanticView) entryInsertion(name string, snippetSupport bool) (TextEdit, string, bool) {
	module := view.module
	if module.Status != ModuleResolved || len(module.Returns) != 1 {
		return TextEdit{}, "", false
	}
	statement := module.Returns[0]
	if statement.incomplete || statement.parent != presentChild(view.snapshot.root, RoleBody) {
		return TextEdit{}, "", false
	}
	var returned *Node
	values := 0
	for value := range statement.ChildrenWithRole(RoleValue) {
		returned = value
		values++
	}
	if values != 1 || returned.kind != NodeNameExpression || returned.Missing() || returned.incomplete ||
		view.ValueOf(returned).table != module.Table {
		return TextEdit{}, "", false
	}
	index := slices.IndexFunc(view.missingEntries(nil), func(entry EntryBinding) bool { return entry.Name == name })
	if index < 0 {
		return TextEdit{}, "", false
	}
	entry := view.missingEntries(nil)[index]
	if entry.Status != EntryMissing {
		return TextEdit{}, "", false
	}

	source := view.snapshot.source
	start := statement.span.Start
	lineStart := strings.LastIndexAny(source[:start], "\r\n") + 1
	// The definition takes the indentation of the return statement. A
	// statement that shares its line with other code gets none, and the
	// definition then starts where the statement did.
	indentation := source[lineStart:start]
	if strings.Trim(indentation, " \t") != "" {
		indentation = ""
	}
	lineEnding := "\n"
	if terminator := strings.IndexByte(source, '\n'); terminator > 0 && source[terminator-1] == '\r' {
		lineEnding = "\r\n"
	}
	linePrefix := lineEnding + indentation
	format := func(definition EntrySnippet) string {
		return strings.ReplaceAll(definition.Text, "\n", linePrefix) + linePrefix
	}
	edit := TextEdit{
		Range:   view.rangeOf(Span{Start: start, End: start}),
		NewText: format(EntryFunctionSnippet(returned.Text(), name, entry.Entry, false)),
	}
	var snippet string
	if snippetSupport {
		snippet = format(EntryFunctionSnippet(returned.Text(), name, entry.Entry, true))
	}
	return edit, snippet, true
}
