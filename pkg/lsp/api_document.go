package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const (
	methodTextDocumentContent = "workspace/textDocumentContent"
	apiDocumentScheme         = "luascript-api"
	apiDocumentPrefix         = apiDocumentScheme + ":/v1/"
	apiDocumentSuffix         = "/api.lua"
	apiDocumentURILength      = len(apiDocumentPrefix) + 2*sha256.Size + len(apiDocumentSuffix)
)

func isAPIDocumentURI(uri string) bool {
	scheme, _, found := strings.Cut(uri, ":")
	return found && strings.EqualFold(scheme, apiDocumentScheme)
}

func apiDocumentFeature() feature {
	return feature{
		advertiseForClient: func(capabilities map[string]any, client clientSettings) {
			if !client.textDocumentContent {
				return
			}
			workspace, _ := capabilities["workspace"].(map[string]any)
			if workspace == nil {
				workspace = make(map[string]any)
				capabilities["workspace"] = workspace
			}
			workspace["textDocumentContent"] = map[string]any{"schemes": []string{apiDocumentScheme}}
		},
		requests: map[string]prepareFunc{methodTextDocumentContent: prepareAPIDocument},
	}
}

func prepareAPIDocument(session *session, params json.RawMessage) (task, error) {
	if !session.clientSettings().textDocumentContent {
		return nil, &ResponseError{Code: CodeMethodNotFound, Message: "text document content was not negotiated"}
	}
	var decoded struct {
		URI string `json:"uri"`
	}
	if failure := decodeParams(params, &decoded); failure != nil {
		return nil, failure
	}
	uri := decoded.URI
	if len(uri) != apiDocumentURILength || len(uri) > session.limits.MaxURIBytes ||
		!strings.HasPrefix(uri, apiDocumentPrefix) || !strings.HasSuffix(uri, apiDocumentSuffix) {
		return nil, invalidParams("uri is not a generated LuaScript API document")
	}
	return func(ctx context.Context) (any, error) {
		api := &session.server.apiDocument
		expected, err := api.uri(ctx)
		if err != nil {
			return nil, err
		}
		if uri != expected {
			return nil, invalidParams("uri does not name the active profile's API document")
		}
		result, err := api.content(ctx)
		if errors.Is(err, analysis.ErrAPIDocumentLimit) {
			return nil, &ResponseError{
				Code:    CodeRequestFailed,
				Message: "the generated API document exceeds the result limit",
				Data:    OverloadData{Limit: LimitResultBytes, Maximum: api.limit},
			}
		}
		if err != nil {
			return nil, err
		}
		return result.encoded, nil
	}, nil
}

func definition(query positionQuery) (any, error) {
	local, err := query.view.Definition(query.offset, query.uri)
	if err != nil || local != nil || !query.client.textDocumentContent ||
		apiDocumentURILength > query.session.limits.MaxURIBytes {
		return local, err
	}
	declaration, ok := query.view.APIDeclarationAt(query.offset)
	if !ok {
		return nil, nil
	}

	api := &query.session.server.apiDocument
	result, err := api.content(query.context)
	if errors.Is(err, analysis.ErrAPIDocumentLimit) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	selected, ok := result.document.RangeOf(declaration)
	if !ok {
		return nil, nil
	}
	uri, err := api.uri(query.context)
	if err != nil {
		return nil, err
	}
	location, err := json.Marshal(analysis.Location{URI: uri, Range: selected})
	if len(location) > query.session.limits.MaxResultBytes {
		return nil, nil
	}
	return json.RawMessage(location), err
}

// virtualAPI caches an immutable profile-only result. A canceled render
// doesn't populate the cache and concurrent requests never wait for it.
type virtualAPI struct {
	profile  *analysis.ValidatedProfile
	limit    int
	identity atomic.Pointer[string]
	rendered atomic.Pointer[apiDocumentResult]
}

type apiDocumentResult struct {
	document *analysis.APIDocument
	encoded  json.RawMessage
	failure  error
}

type textDocumentContentResult struct {
	Text string `json:"text"`
}

const contentResultOverhead = len(`{"text":""}`)

func (api *virtualAPI) uri(ctx context.Context) (string, error) {
	if cached := api.identity.Load(); cached != nil {
		return *cached, nil
	}
	id, err := api.profile.APIDocumentIdentity(ctx)
	if err != nil {
		return "", err
	}
	uri := apiDocumentPrefix + id + apiDocumentSuffix
	if api.identity.CompareAndSwap(nil, &uri) {
		return uri, nil
	}
	return *api.identity.Load(), nil
}

func (api *virtualAPI) content(ctx context.Context) (*apiDocumentResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cached := api.rendered.Load(); cached != nil {
		return cached, cached.failure
	}
	document, err := api.profile.RenderAPIDocument(ctx, api.limit-contentResultOverhead)
	result := &apiDocumentResult{document: document, failure: err}
	if err == nil {
		result.encoded, err = json.Marshal(textDocumentContentResult{Text: document.Text()})
		if err != nil {
			return nil, err
		}
		if len(result.encoded) > api.limit {
			result = &apiDocumentResult{failure: analysis.ErrAPIDocumentLimit}
		}
	} else if !errors.Is(err, analysis.ErrAPIDocumentLimit) {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !api.rendered.CompareAndSwap(nil, result) {
		result = api.rendered.Load()
	}
	return result, result.failure
}
