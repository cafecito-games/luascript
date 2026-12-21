package lsp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// feature is one capability of the server: what it advertises at initialize
// and the requests that implement it. Registering a feature in
// builtinFeatures is all it takes to serve it.
type feature struct {
	// advertise adds the feature to the capabilities of the initialize
	// result.
	advertise func(capabilities map[string]any)
	// advertiseForClient adds capabilities for the negotiated client.
	advertiseForClient func(capabilities map[string]any, client clientSettings)
	// requests maps each method to its handler.
	requests map[string]prepareFunc
}

// prepareFunc is the first half of a request handler. It runs on the
// dispatcher, in receive order, so whatever it reads from the session is
// the state the request arrived in, whenever a worker gets to it. It must
// not analyze: it decodes params, captures a snapshot and returns the task
// that does the work. A *ResponseError it returns answers the request.
type prepareFunc func(session *session, params json.RawMessage) (task, error)

func builtinFeatures() []feature {
	features := append([]feature{completionFeature(), inlineCompletionFeature(), hoverFeature(), signatureHelpFeature()}, navigationFeatures()...)
	return append(features, editingFeatures()...)
}

type positionParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
	// Both coordinates are pointers so that a missing one is told from zero.
	Position struct {
		Line      *int `json:"line"`
		Character *int `json:"character"`
	} `json:"position"`
}

// positionQuery is a request about one position of one open document, as a
// worker sees it.
type positionQuery struct {
	// context ends when the request is canceled.
	context context.Context
	session *session
	client  clientSettings
	uri     string
	// version is the text version of the snapshot the query is answered
	// from.
	version     int
	snapshotKey snapshotKey
	view        *analysis.SemanticView
	// offset is the position as a byte offset into the view's source.
	offset int
}

// atPosition builds the handler of a request whose params are a text
// document position. The answer runs on a worker against the snapshot the
// document had when the request arrived. A document whose text is over the
// active limit has no view, and the request answers null without calling
// answer.
func atPosition(answer func(query positionQuery) (any, error)) prepareFunc {
	return func(session *session, params json.RawMessage) (task, error) {
		var decoded positionParams
		if failure := decodeParams(params, &decoded); failure != nil {
			return nil, failure
		}
		if decoded.TextDocument.URI == nil || decoded.Position.Line == nil || decoded.Position.Character == nil {
			return nil, invalidParams("params need textDocument.uri, position.line and position.character")
		}
		position := analysis.Position{Line: *decoded.Position.Line, Character: *decoded.Position.Character}
		uri := *decoded.TextDocument.URI
		captured, open := session.currentSnapshot(uri)
		if !open {
			return nil, invalidParams("%q is not open", boundText(uri, 256))
		}
		client := session.clientSettings()
		return func(ctx context.Context) (any, error) {
			diagnosis, err := captured.analyze()
			if err != nil {
				return nil, err
			}
			if diagnosis.View == nil {
				return nil, nil
			}
			offset, err := positionOffset(diagnosis.Syntax.SourceMap(), position)
			if err != nil {
				return nil, invalidParams("invalid position: %v", err)
			}
			return answer(positionQuery{context: ctx, session: session, client: client, uri: uri, version: captured.key.version, snapshotKey: captured.key, view: diagnosis.View, offset: offset})
		}, nil
	}
}

// positionOffset converts a protocol position to a byte offset. A character
// past the end of its line means the end of that line, as the protocol
// defines. A line that does not exist and a character inside a surrogate
// pair are errors.
func positionOffset(sourceMap *analysis.SourceMap, position analysis.Position) (int, error) {
	offset, err := sourceMap.PositionToOffset(position)
	if err == nil || !errors.Is(err, analysis.ErrPositionOutOfBounds) ||
		position.Line < 0 || position.Line >= sourceMap.LineCount() || position.Character < 0 {
		return offset, err
	}
	if position.Line+1 == sourceMap.LineCount() {
		return sourceMap.Len(), nil
	}
	next, err := sourceMap.PositionToOffset(analysis.Position{Line: position.Line + 1})
	if err != nil {
		return 0, err
	}
	// The byte before the next line belongs to this line's terminator, and
	// the source map places every offset of a terminator at the line's end.
	end, err := sourceMap.OffsetToPosition(next - 1)
	if err != nil {
		return 0, err
	}
	return sourceMap.PositionToOffset(end)
}

func completionFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			capabilities["completionProvider"] = map[string]any{"triggerCharacters": []string{".", ":", `"`, "'"}}
		},
		requests: map[string]prepareFunc{"textDocument/completion": atPosition(completion)},
	}
}

// completion answers with the list of the analysis. A list whose encoding
// is over the result limit is asked for again with fewer items, which the
// analysis marks incomplete.
func completion(query positionQuery) (any, error) {
	if query.session.server.contributes(func(contributor Contributor) bool { return contributor.Completion != nil }) {
		return completionWithContributors(query)
	}
	options := query.client.completion
	for {
		list, err := query.view.Completion(query.offset, options)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= query.session.limits.MaxResultBytes || len(list.Items) <= 1 {
			return json.RawMessage(encoded), nil
		}
		options.MaxItems = len(list.Items) / 2
	}
}

func hoverFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["hoverProvider"] = true },
		requests: map[string]prepareFunc{"textDocument/hover": atPosition(func(query positionQuery) (any, error) {
			if query.session.server.contributes(func(contributor Contributor) bool { return contributor.Hover != nil }) {
				return hoverWithContributors(query)
			}
			return query.view.Hover(query.offset, query.client.hover)
		})},
	}
}

func signatureHelpFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			capabilities["signatureHelpProvider"] = map[string]any{"triggerCharacters": []string{"(", ","}}
		},
		requests: map[string]prepareFunc{"textDocument/signatureHelp": atPosition(signatureHelp)},
	}
}

// signatureHelpWithoutActiveParameter is a SignatureHelp whose cursor is at
// an argument the signature does not declare, for a client that reads a null
// activeParameter as none.
type signatureHelpWithoutActiveParameter struct {
	Signatures      []analysis.SignatureInformation `json:"signatures"`
	ActiveSignature int                             `json:"activeSignature"`
	ActiveParameter *int                            `json:"activeParameter"`
}

// signatureHelp answers with the value of the analysis. That value sets
// activeParameter to the parameter count when the cursor is past the
// declared parameters, which LSP 3.17 gives a client no way to tell from
// the first parameter. A client that announced noActiveParameterSupport
// gets the null the newer protocol defines for it.
func signatureHelp(query positionQuery) (any, error) {
	help, err := query.view.SignatureHelp(query.offset, query.client.signatureHelp)
	if err != nil || help == nil {
		return help, err
	}
	if query.client.noActiveParameter && help.ActiveSignature < len(help.Signatures) &&
		help.ActiveParameter >= len(help.Signatures[help.ActiveSignature].Parameters) {
		return signatureHelpWithoutActiveParameter{Signatures: help.Signatures, ActiveSignature: help.ActiveSignature}, nil
	}
	return help, nil
}
