package headless

import (
	"errors"
	"fmt"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const (
	inlineTriggerKind   = "triggerKind"
	inlineSelectedStart = "selectedStart"
	inlineSelectedEnd   = "selectedEnd"
	inlineSelectedText  = "selectedText"
)

func inlineCompletionQuery() Query {
	return Query{
		Name:    "inline-completion",
		Summary: "Print the inline completion previews at a byte offset.",
		Method:  "textDocument/inlineCompletion",
		Cursor:  true,
		Arguments: []Argument{
			{Name: inlineTriggerKind, Flag: "trigger-kind", Kind: ArgumentInteger, Required: true, Summary: "Trigger kind: 1 for explicit, 2 for automatic"},
			{Name: inlineSelectedStart, Flag: "selected-start", Kind: ArgumentOffset, Summary: "Start byte offset of the selected completion range"},
			{Name: inlineSelectedEnd, Flag: "selected-end", Kind: ArgumentOffset, Summary: "End byte offset of the selected completion range"},
			{Name: inlineSelectedText, Flag: "selected-text", Kind: ArgumentString, Summary: "Selected completion text, supplied together with its start and end offsets"},
		},
		check: checkInlineArguments,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			items, err := diagnosis.View.InlineCompletion(input.Offset, inlineOptions(input.Arguments))
			if errors.Is(err, analysis.ErrInvalidSpan) || errors.Is(err, analysis.ErrInvalidQueryOptions) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			return items, err
		},
		params: func(asked request) map[string]any {
			options := inlineOptions(asked.arguments)
			context := map[string]any{"triggerKind": options.TriggerKind}
			if selected := options.Selected; selected != nil {
				context["selectedCompletionInfo"] = map[string]any{
					"range": analysis.Range{Start: asked.position(selected.Span.Start), End: asked.position(selected.Span.End)},
					"text":  selected.Text,
				}
			}
			return map[string]any{"context": context}
		},
	}
}

func checkInlineArguments(arguments Arguments) error {
	options := inlineOptions(arguments)
	if !options.TriggerKind.Valid() {
		return fmt.Errorf("%w: --trigger-kind must be %d or %d", ErrInvalidInput, analysis.InlineCompletionInvoked, analysis.InlineCompletionAutomatic)
	}
	_, start := arguments[inlineSelectedStart]
	_, end := arguments[inlineSelectedEnd]
	_, text := arguments[inlineSelectedText]
	if start != end || start != text {
		return fmt.Errorf("%w: --selected-start, --selected-end and --selected-text must be given together", ErrInvalidInput)
	}
	if start && options.Selected.Span.End < options.Selected.Span.Start {
		return fmt.Errorf("%w: %w", ErrInvalidInput, analysis.ErrInvalidSpan)
	}
	return nil
}

func inlineOptions(arguments Arguments) analysis.InlineCompletionOptions {
	options := analysis.InlineCompletionOptions{TriggerKind: analysis.InlineCompletionTriggerKind(arguments.Integer(inlineTriggerKind))}
	if _, given := arguments[inlineSelectedText]; given {
		options.Selected = &analysis.InlineCompletionSelection{
			Span: analysis.Span{Start: arguments.Integer(inlineSelectedStart), End: arguments.Integer(inlineSelectedEnd)},
			Text: arguments.String(inlineSelectedText),
		}
	}
	return options
}
