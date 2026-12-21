package lsp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// MethodSymbolReferences is the request with params {uri, set, name} that
// returns, as a Location array in source order, every place the open
// document uri reads name from the symbol set. The locations name the
// document by the uri of the request. The server advertises it as
// capabilities.experimental.luascript.symbolReferencesProvider.
const MethodSymbolReferences = "luascript/symbolReferences"

// MethodSymbolAtPosition takes textDocument and position params. It returns
// the symbol identity, name range and declaration status, or null when the
// cursor has no symbol identity. The server advertises it as
// capabilities.experimental.luascript.symbolAtPositionProvider.
const MethodSymbolAtPosition = "luascript/symbolAtPosition"

const (
	methodSemanticTokensFull = "textDocument/semanticTokens/full"
	methodDocumentSymbol     = "textDocument/documentSymbol"
	methodDefinition         = "textDocument/definition"
	methodReferences         = "textDocument/references"
	methodDocumentHighlight  = "textDocument/documentHighlight"
	methodPrepareRename      = "textDocument/prepareRename"
	methodRename             = "textDocument/rename"
)

// navigationFeatures are the requests that color a document, outline it and
// follow its names.
func navigationFeatures() []feature {
	return []feature{
		semanticTokensFeature(), documentSymbolFeature(), definitionFeature(), referencesFeature(),
		documentHighlightFeature(), renameFeature(), symbolReferencesFeature(), symbolAtPositionFeature(),
	}
}

// documentQuery is a request about one open document as a whole, as a
// worker sees it.
type documentQuery struct {
	client clientSettings
	uri    string
	view   *analysis.SemanticView
}

// atDocument builds the handler of a request about a whole document. uriOf
// decodes the params and returns the document's URI. The answer runs on a
// worker against the snapshot the document had when the request arrived. A
// document whose text is over the active limit has no view, and the request
// answers null without calling answer.
func atDocument[Params any](uriOf func(params *Params) (string, *ResponseError), answer func(query documentQuery, params *Params) (any, error)) prepareFunc {
	return func(session *session, params json.RawMessage) (task, error) {
		decoded := new(Params)
		if failure := decodeParams(params, decoded); failure != nil {
			return nil, failure
		}
		uri, failure := uriOf(decoded)
		if failure != nil {
			return nil, failure
		}
		captured, open := session.currentSnapshot(uri)
		if !open {
			return nil, invalidParams("%q is not open", boundText(uri, 256))
		}
		client := session.clientSettings()
		return func(context.Context) (any, error) {
			diagnosis, err := captured.analyze()
			if err != nil {
				return nil, err
			}
			if diagnosis.View == nil {
				return nil, nil
			}
			return answer(documentQuery{client: client, uri: uri, view: diagnosis.View}, decoded)
		}, nil
	}
}

type documentParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

func textDocumentURI(params *documentParams) (string, *ResponseError) {
	if params.TextDocument.URI == nil {
		return "", invalidParams("params need textDocument.uri")
	}
	return *params.TextDocument.URI, nil
}

// withParams builds the handler of a request that reads more of its params
// than the handler it wraps does. It decodes them a second time into Extra
// and hands the result to build, which rejects what it cannot use.
func withParams[Extra any](build func(extra *Extra) (prepareFunc, *ResponseError)) prepareFunc {
	return func(session *session, params json.RawMessage) (task, error) {
		extra := new(Extra)
		if failure := decodeParams(params, extra); failure != nil {
			return nil, failure
		}
		prepare, failure := build(extra)
		if failure != nil {
			return nil, failure
		}
		return prepare(session, params)
	}
}

func semanticTokensFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			capabilities["semanticTokensProvider"] = map[string]any{
				"legend": analysis.SemanticTokenLegend(),
				"full":   true,
			}
		},
		requests: map[string]prepareFunc{methodSemanticTokensFull: atDocument(textDocumentURI,
			func(query documentQuery, _ *documentParams) (any, error) {
				return query.view.SemanticTokens(), nil
			})},
	}
}

// symbolInformation is one entry of the flat outline a client without
// hierarchical symbol support reads.
type symbolInformation struct {
	Name          string              `json:"name"`
	Kind          analysis.SymbolKind `json:"kind"`
	Location      analysis.Location   `json:"location"`
	ContainerName string              `json:"containerName,omitempty"`
}

// flatSymbols lists an outline depth first, each symbol before its
// children, naming the symbol around it as its container. An outline nests
// only as deep as the document's functions do, which the syntax depth
// limit bounds.
func flatSymbols(uri, container string, symbols []analysis.DocumentSymbol, flat []symbolInformation) []symbolInformation {
	for _, symbol := range symbols {
		flat = append(flat, symbolInformation{
			Name: symbol.Name, Kind: symbol.Kind, ContainerName: container,
			Location: analysis.Location{URI: uri, Range: symbol.Range},
		})
		flat = flatSymbols(uri, symbol.Name, symbol.Children, flat)
	}
	return flat
}

func documentSymbolFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["documentSymbolProvider"] = true },
		requests: map[string]prepareFunc{methodDocumentSymbol: atDocument(textDocumentURI,
			func(query documentQuery, _ *documentParams) (any, error) {
				symbols := query.view.DocumentSymbols()
				if query.client.hierarchicalSymbols {
					return symbols, nil
				}
				return flatSymbols(query.uri, "", symbols, []symbolInformation{}), nil
			})},
	}
}

func definitionFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["definitionProvider"] = true },
		requests: map[string]prepareFunc{methodDefinition: atPosition(func(query positionQuery) (any, error) {
			return query.view.Definition(query.offset, query.uri)
		})},
	}
}

type referenceParams struct {
	Context *struct {
		IncludeDeclaration *bool `json:"includeDeclaration"`
	} `json:"context"`
}

func referencesFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["referencesProvider"] = true },
		requests: map[string]prepareFunc{methodReferences: withParams(func(extra *referenceParams) (prepareFunc, *ResponseError) {
			if extra.Context == nil || extra.Context.IncludeDeclaration == nil {
				return nil, invalidParams("params need context.includeDeclaration")
			}
			includeDeclaration := *extra.Context.IncludeDeclaration
			return atPosition(func(query positionQuery) (any, error) {
				return query.view.References(query.offset, analysis.ReferenceOptions{URI: query.uri, IncludeDeclaration: includeDeclaration})
			}), nil
		})},
	}
}

func documentHighlightFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["documentHighlightProvider"] = true },
		requests: map[string]prepareFunc{methodDocumentHighlight: atPosition(func(query positionQuery) (any, error) {
			return query.view.DocumentHighlights(query.offset)
		})},
	}
}

type renameParams struct {
	NewName *string `json:"newName"`
}

func renameFeature() feature {
	return feature{
		advertiseForClient: func(capabilities map[string]any, client clientSettings) {
			if client.prepareRename {
				capabilities["renameProvider"] = map[string]any{"prepareProvider": true}
				return
			}
			capabilities["renameProvider"] = true
		},
		requests: map[string]prepareFunc{
			methodPrepareRename: atPosition(func(query positionQuery) (any, error) {
				return query.view.PrepareRename(query.offset)
			}),
			methodRename: withParams(func(extra *renameParams) (prepareFunc, *ResponseError) {
				if extra.NewName == nil {
					return nil, invalidParams("params need newName")
				}
				newName := *extra.NewName
				return atPosition(func(query positionQuery) (any, error) {
					options := analysis.RenameOptions{URI: query.uri, NewName: newName}
					if query.client.versionedEdits {
						options.DocumentVersion = &query.version
					}
					edit, err := query.view.Rename(query.offset, options)
					if errors.Is(err, analysis.ErrRenameRejected) {
						// The reason quotes the names involved, which the
						// client chose.
						return nil, &ResponseError{Code: CodeRequestFailed, Message: boundText(err.Error(), maxShowMessageBytes)}
					}
					if err == nil && query.client.annotateRename {
						return annotateWorkspaceEdit(edit, protocolChangeAnnotation{
							Label: "Rename local", Description: "Rename the declaration and all references to this local.",
						}), nil
					}
					return edit, err
				}), nil
			}),
		},
	}
}

type symbolReferencesParams struct {
	URI  *string `json:"uri"`
	Set  *string `json:"set"`
	Name *string `json:"name"`
}

func symbolReferencesFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			experimental := capabilities["experimental"].(map[string]any)
			extension := experimental["luascript"].(ExperimentalCapabilities)
			extension.SymbolReferencesProvider = true
			experimental["luascript"] = extension
		},
		requests: map[string]prepareFunc{MethodSymbolReferences: atDocument(
			func(params *symbolReferencesParams) (string, *ResponseError) {
				if params.URI == nil || params.Set == nil || params.Name == nil {
					return "", invalidParams("params need uri, set and name")
				}
				return *params.URI, nil
			},
			func(query documentQuery, params *symbolReferencesParams) (any, error) {
				locations, err := query.view.SymbolReferences(query.uri, *params.Set, *params.Name)
				if errors.Is(err, analysis.ErrUnknownSymbolSet) || errors.Is(err, analysis.ErrInvalidQueryOptions) {
					return nil, invalidParams("%s", boundText(err.Error(), maxShowMessageBytes))
				}
				return locations, err
			})},
	}
}

func symbolAtPositionFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) {
			experimental := capabilities["experimental"].(map[string]any)
			extension := experimental["luascript"].(ExperimentalCapabilities)
			extension.SymbolAtPositionProvider = true
			experimental["luascript"] = extension
		},
		requests: map[string]prepareFunc{MethodSymbolAtPosition: atPosition(func(query positionQuery) (any, error) {
			return query.view.SymbolAtPosition(query.offset)
		})},
	}
}
