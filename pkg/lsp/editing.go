package lsp

import (
	"errors"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const (
	methodFoldingRange     = "textDocument/foldingRange"
	methodSelectionRange   = "textDocument/selectionRange"
	methodInlayHint        = "textDocument/inlayHint"
	methodFormatting       = "textDocument/formatting"
	methodRangeFormatting  = "textDocument/rangeFormatting"
	methodRangesFormatting = "textDocument/rangesFormatting"
	methodOnTypeFormatting = "textDocument/onTypeFormatting"
)

// editingFeatures are the requests that help with the shape of the text:
// what folds, what a selection grows to, which parameter an argument is,
// and how the text is laid out.
func editingFeatures() []feature {
	return []feature{
		foldingRangeFeature(), selectionRangeFeature(), inlayHintFeature(),
		formattingFeature(), rangeFormattingFeature(), onTypeFormattingFeature(),
	}
}

func foldingRangeFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["foldingRangeProvider"] = true },
		requests: map[string]prepareFunc{methodFoldingRange: atDocument(textDocumentURI,
			func(query documentQuery, _ *documentParams) (any, error) {
				return query.view.Syntax().FoldingRanges(), nil
			})},
	}
}

type selectionRangeParams struct {
	TextDocument textDocumentItem    `json:"textDocument"`
	Positions    *[]protocolPosition `json:"positions"`
}

func selectionRangeFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["selectionRangeProvider"] = true },
		requests: map[string]prepareFunc{methodSelectionRange: atDocument(
			func(params *selectionRangeParams) (string, *ResponseError) {
				if params.TextDocument.URI == nil || params.Positions == nil {
					return "", invalidParams("params need textDocument.uri and positions")
				}
				if count := len(*params.Positions); count > analysis.MaxSelectionRangePositions {
					return "", invalidParams("%d positions are over the limit of %d", count, analysis.MaxSelectionRangePositions)
				}
				for _, position := range *params.Positions {
					if _, complete := position.value(); !complete {
						return "", invalidParams("every position needs line and character")
					}
				}
				return *params.TextDocument.URI, nil
			},
			func(query documentQuery, params *selectionRangeParams) (any, error) {
				snapshot := query.view.Syntax()
				offsets := make([]int, len(*params.Positions))
				for index, requested := range *params.Positions {
					position, _ := requested.value()
					offset, err := positionOffset(snapshot.SourceMap(), position)
					if err != nil {
						return nil, invalidParams("invalid position: %v", err)
					}
					offsets[index] = offset
				}
				ranges, err := snapshot.SelectionRanges(offsets)
				var tooDeep *analysis.SelectionTooDeepError
				if errors.As(err, &tooDeep) {
					// The chain is never shortened to fit: the request
					// fails and names the limit.
					return nil, &ResponseError{
						Code:    CodeRequestFailed,
						Message: tooDeep.Error(),
						Data:    OverloadData{Limit: LimitSelectionRangeDepth, Maximum: tooDeep.Limit},
					}
				}
				return ranges, err
			})},
	}
}

type rangeParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
	Range        protocolRange    `json:"range"`
}

// span returns the byte span of the requested range in a document.
func (params *rangeParams) span(snapshot *analysis.SyntaxSnapshot) (analysis.Span, *ResponseError) {
	requested, _ := params.Range.value()
	span, err := rangeSpan(snapshot.SourceMap(), requested.Start, requested.End)
	if err != nil {
		return analysis.Span{}, invalidParams("invalid range: %v", err)
	}
	return span, nil
}

func rangeDocumentURI(params *rangeParams) (string, *ResponseError) {
	if _, complete := params.Range.value(); params.TextDocument.URI == nil || !complete {
		return "", invalidParams("params need textDocument.uri and a range with start and end positions")
	}
	return *params.TextDocument.URI, nil
}

func inlayHintFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["inlayHintProvider"] = true },
		requests: map[string]prepareFunc{methodInlayHint: atDocument(rangeDocumentURI,
			func(query documentQuery, params *rangeParams) (any, error) {
				span, failure := params.span(query.view.Syntax())
				if failure != nil {
					return nil, failure
				}
				return query.view.InlayHintsWithOptions(span, query.client.inlayHints)
			})},
	}
}

// formattingOptions are the members of the protocol's FormattingOptions
// the one style reads. Both are required by the protocol, and a missing one
// is told from zero.
type formattingOptions struct {
	TabSize      *int  `json:"tabSize"`
	InsertSpaces *bool `json:"insertSpaces"`
}

// value returns the options of the analysis, or a failure for options the
// request does not state in full.
func (options *formattingOptions) value() (analysis.FormatOptions, *ResponseError) {
	if options == nil || options.TabSize == nil || options.InsertSpaces == nil {
		return analysis.FormatOptions{}, invalidParams("params need options.tabSize and options.insertSpaces")
	}
	return analysis.FormatOptions{TabSize: *options.TabSize, InsertSpaces: *options.InsertSpaces}, nil
}

// formatted maps the failures of a format request: options the style
// cannot honor are the client's to fix, and text that would grow over the
// source limit is a request the server declines.
func formatted(edits []analysis.TextEdit, err error) (any, error) {
	var tooLarge *analysis.SourceTooLargeError
	switch {
	case errors.Is(err, analysis.ErrInvalidQueryOptions):
		return nil, invalidParams("%s", boundText(err.Error(), maxShowMessageBytes))
	case errors.As(err, &tooLarge):
		return nil, &ResponseError{
			Code:    CodeRequestFailed,
			Message: "the formatted " + tooLarge.Error(),
			Data:    OverloadData{Limit: LimitSourceBytes, Maximum: tooLarge.Limit},
		}
	case err != nil:
		return nil, err
	}
	return edits, nil
}

type formattingParams struct {
	TextDocument textDocumentItem   `json:"textDocument"`
	Options      *formattingOptions `json:"options"`
}

func formattingFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["documentFormattingProvider"] = true },
		requests: map[string]prepareFunc{methodFormatting: withParams(func(extra *formattingParams) (prepareFunc, *ResponseError) {
			options, failure := extra.Options.value()
			if failure != nil {
				return nil, failure
			}
			return atDocument(textDocumentURI, func(query documentQuery, _ *documentParams) (any, error) {
				return formatted(query.view.Syntax().Format(options))
			}), nil
		})},
	}
}

func rangeFormattingFeature() feature {
	return feature{
		advertiseForClient: func(capabilities map[string]any, client clientSettings) {
			if client.rangesFormatting {
				capabilities["documentRangeFormattingProvider"] = map[string]any{"rangesSupport": true}
				return
			}
			capabilities["documentRangeFormattingProvider"] = true
		},
		requests: map[string]prepareFunc{
			methodRangesFormatting: prepareRangesFormatting(),
			methodRangeFormatting: withParams(func(extra *formattingParams) (prepareFunc, *ResponseError) {
				options, failure := extra.Options.value()
				if failure != nil {
					return nil, failure
				}
				return atDocument(rangeDocumentURI, func(query documentQuery, params *rangeParams) (any, error) {
					span, failure := params.span(query.view.Syntax())
					if failure != nil {
						return nil, failure
					}
					return formatted(query.view.Syntax().FormatRange(span, options))
				}), nil
			}),
		},
	}
}

type rangesFormattingParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
	Ranges       *[]protocolRange `json:"ranges"`
}

func rangesFormattingURI(params *rangesFormattingParams) (string, *ResponseError) {
	if params.TextDocument.URI == nil || params.Ranges == nil {
		return "", invalidParams("params need textDocument.uri and ranges")
	}
	if count := len(*params.Ranges); count > analysis.MaxFormatRanges {
		return "", invalidParams("%d ranges are over the limit of %d", count, analysis.MaxFormatRanges)
	}
	for _, protocol := range *params.Ranges {
		requested, complete := protocol.value()
		if !complete {
			return "", invalidParams("every range needs start and end positions")
		}
		// Check the protocol order before mapping columns past the end of
		// a line to its end, which could otherwise hide a reversed range.
		start, end := requested.Start, requested.End
		if end.Line < start.Line || (end.Line == start.Line && end.Character < start.Character) {
			return "", invalidParams("the range ends before it starts")
		}
	}
	return *params.TextDocument.URI, nil
}

func prepareRangesFormatting() prepareFunc {
	return withParams(func(extra *formattingParams) (prepareFunc, *ResponseError) {
		options, failure := extra.Options.value()
		if failure != nil {
			return nil, failure
		}
		return atDocument(rangesFormattingURI, func(query documentQuery, params *rangesFormattingParams) (any, error) {
			snapshot := query.view.Syntax()
			spans := make([]analysis.Span, 0, len(*params.Ranges))
			for _, protocol := range *params.Ranges {
				requested, _ := protocol.value()
				span, err := rangeSpan(snapshot.SourceMap(), requested.Start, requested.End)
				if err != nil {
					return nil, invalidParams("invalid range: %v", err)
				}
				spans = append(spans, span)
			}
			return formatted(snapshot.FormatRanges(spans, options))
		}), nil
	})
}

type onTypeFormattingParams struct {
	Character *string            `json:"ch"`
	Options   *formattingOptions `json:"options"`
}

func onTypeFormattingFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			capabilities["documentOnTypeFormattingProvider"] = map[string]any{"firstTriggerCharacter": analysis.OnTypeFormatTrigger}
		},
		requests: map[string]prepareFunc{methodOnTypeFormatting: withParams(func(extra *onTypeFormattingParams) (prepareFunc, *ResponseError) {
			if extra.Character == nil {
				return nil, invalidParams("params need ch")
			}
			options, failure := extra.Options.value()
			if failure != nil {
				return nil, failure
			}
			typed := *extra.Character
			return atPosition(func(query positionQuery) (any, error) {
				return formatted(query.view.Syntax().FormatOnType(query.offset, typed, options))
			}), nil
		})},
	}
}
