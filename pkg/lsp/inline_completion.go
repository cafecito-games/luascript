package lsp

import (
	"encoding/json"
	"errors"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const methodInlineCompletion = "textDocument/inlineCompletion"

type inlineCompletionClientCapabilities struct {
	DynamicRegistration bool `json:"dynamicRegistration"`
}

type inlineCompletionParams struct {
	Context struct {
		TriggerKind            analysis.InlineCompletionTriggerKind `json:"triggerKind"`
		SelectedCompletionInfo json.RawMessage                      `json:"selectedCompletionInfo"`
	} `json:"context"`
}

type selectedCompletionInfo struct {
	Range protocolRange `json:"range"`
	Text  *string       `json:"text"`
}

func inlineCompletionFeature() feature {
	prepare := withParams(prepareInlineCompletion)
	return feature{
		advertiseForClient: func(capabilities map[string]any, client clientSettings) {
			if client.inlineCompletion {
				capabilities["inlineCompletionProvider"] = struct{}{}
			}
		},
		requests: map[string]prepareFunc{methodInlineCompletion: func(session *session, params json.RawMessage) (task, error) {
			if !session.clientSettings().inlineCompletion {
				return nil, &ResponseError{Code: CodeMethodNotFound, Message: "inline completion is unavailable in this session"}
			}
			return prepare(session, params)
		}},
	}
}

func prepareInlineCompletion(params *inlineCompletionParams) (prepareFunc, *ResponseError) {
	trigger := params.Context.TriggerKind
	if !trigger.Valid() {
		return nil, invalidParams("context.triggerKind must be %d or %d", analysis.InlineCompletionInvoked, analysis.InlineCompletionAutomatic)
	}
	var selectedRange analysis.Range
	var selected *selectedCompletionInfo
	if raw := params.Context.SelectedCompletionInfo; len(raw) > 0 {
		selected = new(selectedCompletionInfo)
		if failure := decodeParams(raw, selected); failure != nil {
			return nil, failure
		}
		taken, complete := selected.Range.value()
		if !complete || selected.Text == nil {
			return nil, invalidParams("selectedCompletionInfo needs text and a range with start and end positions")
		}
		if taken.Start.Line != taken.End.Line {
			return nil, invalidParams("the selected completion range must be on one line")
		}
		selectedRange = taken
	}
	return atPosition(func(query positionQuery) (any, error) {
		if err := query.context.Err(); err != nil {
			return nil, err
		}
		options := analysis.InlineCompletionOptions{
			TriggerKind: trigger,
			MaxItems:    query.client.completion.MaxItems,
		}
		if selected != nil {
			span, err := query.view.Syntax().SourceMap().RangeToSpan(selectedRange)
			if err != nil {
				return nil, invalidParams("invalid selected completion range: %v", err)
			}
			options.Selected = &analysis.InlineCompletionSelection{Span: span, Text: *selected.Text}
		}
		items, err := query.view.InlineCompletion(query.offset, options)
		if errors.Is(err, analysis.ErrInvalidQueryOptions) {
			return nil, invalidParams("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return encodeInlineCompletions(query, items)
	}), nil
}

// encodeInlineCompletions keeps the longest prefix whose JSON fits. When
// even the first item is too large, the scheduler reports the result limit
// as it does for other oversized single results.
func encodeInlineCompletions(query positionQuery, items []analysis.InlineCompletionItem) (json.RawMessage, error) {
	encoded := []byte{'['}
	for index, item := range items {
		if err := query.context.Err(); err != nil {
			return nil, err
		}
		next, err := item.MarshalJSON()
		if err != nil {
			return nil, err
		}
		if index > 0 {
			if len(encoded)+len(next)+2 > query.session.limits.MaxResultBytes {
				break
			}
			encoded = append(encoded, ',')
		}
		encoded = append(encoded, next...)
	}
	return append(encoded, ']'), nil
}
