package analysis

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// InlineCompletionTriggerKind reports how an inline completion was
// triggered. Its values are the protocol's.
type InlineCompletionTriggerKind int

const (
	// InlineCompletionInvoked is a request made explicitly by the user.
	InlineCompletionInvoked InlineCompletionTriggerKind = 1
	// InlineCompletionAutomatic is a request made while editing.
	InlineCompletionAutomatic InlineCompletionTriggerKind = 2
)

// Valid reports whether kind is a supported trigger.
func (kind InlineCompletionTriggerKind) Valid() bool {
	return kind == InlineCompletionInvoked || kind == InlineCompletionAutomatic
}

// InlineCompletionSelection is the completion selected in the client's
// completion list. Span is the single-line byte range it replaces.
type InlineCompletionSelection struct {
	Span Span
	Text string
}

// InlineCompletionOptions carries the trigger, optional selection and size
// bound for a preview.
type InlineCompletionOptions struct {
	TriggerKind InlineCompletionTriggerKind
	Selected    *InlineCompletionSelection
	// MaxItems uses DefaultMaxCompletionItems when zero and accepts up to
	// MaxCompletionItems.
	MaxItems int
}

// InlineCompletionItem replaces Range (on one line) with Text in Format.
type InlineCompletionItem struct {
	Text   string
	Format InsertTextFormat
	Range  Range
}

// MarshalJSON encodes insertText as a string or the protocol's StringValue.
func (item InlineCompletionItem) MarshalJSON() ([]byte, error) {
	var insertText any = item.Text
	if item.Format == InsertTextSnippet {
		insertText = struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}{Kind: "snippet", Value: item.Text}
	}
	return json.Marshal(struct {
		InsertText any   `json:"insertText"`
		Range      Range `json:"range"`
	}{InsertText: insertText, Range: item.Range})
}

// InlineCompletion previews eligible continuations at a byte offset.
// The existing identifier, including any suffix after the cursor, must be
// a prefix of the inserted text. An invoked request returns up to MaxItems
// in completion order. An automatic request returns a preview only when
// exactly one candidate matches, counting an exact match as a candidate. With a selection, the replacement
// must use its range and strictly extend its text.
func (view *SemanticView) InlineCompletion(offset int, options InlineCompletionOptions) ([]InlineCompletionItem, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	if !options.TriggerKind.Valid() {
		return nil, fmt.Errorf("%w: unsupported inline completion trigger %d", ErrInvalidQueryOptions, options.TriggerKind)
	}
	limit := options.MaxItems
	switch {
	case limit < 0 || limit > MaxCompletionItems:
		return nil, fmt.Errorf("%w: MaxItems %d is outside 0 to %d", ErrInvalidQueryOptions, limit, MaxCompletionItems)
	case limit == 0:
		limit = DefaultMaxCompletionItems
	}
	if selected := options.Selected; selected != nil {
		replaced, err := view.snapshot.sourceMap.SpanToRange(selected.Span)
		if err != nil {
			return nil, err
		}
		if replaced.Start.Line != replaced.End.Line {
			return nil, fmt.Errorf("%w: selected completion range must be on one line", ErrInvalidQueryOptions)
		}
	}

	items := []InlineCompletionItem{}
	cursor := view.cursorWord(offset)
	automatic := options.TriggerKind == InlineCompletionAutomatic
	if cursor.inert || automatic && !view.Complete() {
		return items, nil
	}
	selected := options.Selected
	if selected != nil && selected.Span != cursor.replace {
		return items, nil
	}
	preview := inlinePreview{
		hasArguments: view.hasFollowingArguments(cursor.replace.End),
		snippets:     make(map[string]string),
	}
	request := completionRequest{view: view, offset: offset, cursor: cursor, inline: &preview}
	existing := view.snapshot.source[cursor.replace.Start:cursor.replace.End]
	replaced := view.rangeOf(cursor.replace)
	matched := false
	for _, candidate := range request.candidates() {
		suggested := candidate.TextEdit.NewText
		if !strings.HasPrefix(suggested, existing) || selected != nil && !strictExtension(suggested, selected.Text) {
			continue
		}
		if automatic && matched {
			return items[:0], nil
		}
		matched = true
		if suggested == existing {
			continue
		}
		item := InlineCompletionItem{Text: suggested, Format: InsertTextPlain, Range: replaced}
		if snippet, ok := preview.snippets[candidate.Label]; ok {
			item.Text, item.Format = snippet, InsertTextSnippet
		}
		items = append(items, item)
		if !automatic && len(items) == limit {
			break
		}
	}
	return items, nil
}

func strictExtension(text, prefix string) bool {
	return len(text) > len(prefix) && strings.HasPrefix(text, prefix)
}

// hasFollowingArguments recognizes all three Lua call forms after the word.
// Significant tokens skip whitespace and comments.
func (view *SemanticView) hasFollowingArguments(offset int) bool {
	snapshot := view.snapshot
	index := sort.Search(snapshot.significantCount, func(index int) bool {
		return snapshot.tokens[index].span.Start >= offset
	})
	if index == snapshot.significantCount {
		return false
	}
	token := snapshot.Token(index)
	return token.Text == "(" || token.Text == "{" || token.Kind == TokenString
}

// inlinePreview holds snippets alongside the literal candidate text used
// for matching a prefix, independent of snippet escapes and tab stops.
type inlinePreview struct {
	hasArguments bool
	snippets     map[string]string
}

func (preview *inlinePreview) memberItem(item CompletionItem, signature *Signature) CompletionItem {
	if signature == nil || preview.hasArguments {
		return item
	}
	parameters := parameterNames(signature.Params)
	item.TextEdit.NewText = item.Label + bareParameterList(parameters)
	if len(parameters) > 0 {
		preview.snippets[item.Label] = inlineCallSnippet(item.Label, parameters)
	}
	return item
}

func inlineCallSnippet(name string, parameters []string) string {
	var snippet strings.Builder
	snippet.WriteString(snippetEscaper.Replace(name))
	snippet.WriteByte('(')
	for index, parameter := range parameters {
		if index > 0 {
			snippet.WriteString(", ")
		}
		snippet.WriteString("${")
		snippet.WriteString(strconv.Itoa(index + 1))
		snippet.WriteByte(':')
		snippet.WriteString(snippetEscaper.Replace(parameter))
		snippet.WriteByte('}')
	}
	snippet.WriteByte(')')
	return snippet.String()
}
