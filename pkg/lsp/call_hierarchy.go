package lsp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

const (
	methodPrepareCallHierarchy = "textDocument/prepareCallHierarchy"
	methodIncomingCalls        = "callHierarchy/incomingCalls"
	methodOutgoingCalls        = "callHierarchy/outgoingCalls"
)

func callHierarchyFeature() feature {
	return feature{
		advertise: func(capabilities map[string]any) { capabilities["callHierarchyProvider"] = true },
		requests: map[string]prepareFunc{
			methodPrepareCallHierarchy: atPosition(prepareCallHierarchy),
			methodIncomingCalls:        followCallHierarchy(true),
			methodOutgoingCalls:        followCallHierarchy(false),
		},
	}
}

type callHierarchyItem struct {
	analysis.CallHierarchyItem
	Data string `json:"data"`
}

// hierarchyKey makes a snapshot-specific key. The session secret keeps items
// from independent connections distinct, including when all snapshot fields
// match. The key is derived once per request so a URI is hashed only once.
func (session *session) hierarchyKey(snapshot snapshotKey) []byte {
	mac := hmac.New(sha256.New, session.hierarchySecret())
	var identity [24]byte
	binary.BigEndian.PutUint64(identity[0:8], snapshot.generation)
	binary.BigEndian.PutUint64(identity[8:16], uint64(snapshot.version))
	binary.BigEndian.PutUint64(identity[16:24], snapshot.contextRevision)
	_, _ = mac.Write(identity[:])
	_, _ = mac.Write([]byte(snapshot.uri))
	return mac.Sum(nil)
}

func newHierarchySecret() []byte {
	secret := make([]byte, sha256.Size)
	_, _ = rand.Read(secret)
	return secret
}

func hierarchyData(key []byte, index int) []byte {
	var payload [8 + sha256.Size]byte
	binary.BigEndian.PutUint64(payload[:8], uint64(index))
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload[:8])
	return mac.Sum(payload[:8])
}

func encodeHierarchyItem(key []byte, item analysis.CallHierarchyItem) callHierarchyItem {
	return callHierarchyItem{
		CallHierarchyItem: item,
		Data:              base64.RawURLEncoding.EncodeToString(hierarchyData(key, item.FunctionIndex)),
	}
}

func decodeHierarchyIndex(key []byte, data string) (int, bool) {
	if len(data) != base64.RawURLEncoding.EncodedLen(8+sha256.Size) {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(data)
	if err != nil || len(payload) != 8+sha256.Size {
		return 0, false
	}
	wideIndex := binary.BigEndian.Uint64(payload[:8])
	index := int(wideIndex)
	if index <= 0 || uint64(index) != wideIndex || !hmac.Equal(payload, hierarchyData(key, index)) {
		return 0, false
	}
	return index, true
}

func prepareCallHierarchy(query positionQuery) (any, error) {
	if err := query.context.Err(); err != nil {
		return nil, err
	}
	prepared, err := query.view.PrepareCallHierarchy(query.offset, query.uri)
	if len(prepared) == 0 || err != nil {
		return nil, err
	}
	key := query.session.hierarchyKey(query.snapshotKey)
	return []callHierarchyItem{encodeHierarchyItem(key, prepared[0])}, nil
}

type requestedHierarchyItem struct {
	Name           string              `json:"name"`
	Kind           analysis.SymbolKind `json:"kind"`
	Detail         string              `json:"detail"`
	Tags           json.RawMessage     `json:"tags"`
	URI            *string             `json:"uri"`
	Range          protocolRange       `json:"range"`
	SelectionRange protocolRange       `json:"selectionRange"`
	Data           string              `json:"data"`
}

func followCallHierarchy(incoming bool) prepareFunc {
	return func(session *session, params json.RawMessage) (task, error) {
		var decoded struct {
			Item requestedHierarchyItem `json:"item"`
		}
		if failure := decodeParams(params, &decoded); failure != nil {
			return nil, failure
		}
		item := decoded.Item
		itemRange, rangeComplete := item.Range.value()
		selection, selectionComplete := item.SelectionRange.value()
		if item.URI == nil || !rangeComplete || !selectionComplete || len(item.Tags) > 0 {
			return nil, invalidParams("invalid call hierarchy item")
		}
		captured, open := session.currentSnapshot(*item.URI)
		if !open {
			return nil, invalidParams("call hierarchy item does not name an open document")
		}
		key := session.hierarchyKey(captured.key)
		index, valid := decodeHierarchyIndex(key, item.Data)
		if !valid {
			return nil, invalidParams("invalid or stale call hierarchy item; prepare again")
		}
		return func(ctx context.Context) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			diagnosis, err := captured.analyze()
			if err != nil {
				return nil, err
			}
			view := diagnosis.View
			if view == nil {
				return nil, invalidParams("call hierarchy item has no analyzed document")
			}
			canonical := view.CallHierarchyItem(index, captured.key.uri)
			if canonical == nil || canonical.Name != item.Name || canonical.Kind != item.Kind ||
				canonical.Detail != item.Detail || canonical.Range != itemRange || canonical.SelectionRange != selection {
				return nil, invalidParams("call hierarchy item does not match its declaration")
			}
			return callHierarchyResult(ctx, view, key, index, captured.key.uri, incoming, session.limits.MaxResultBytes)
		}, nil
	}
}

type incomingHierarchyCall struct {
	From       callHierarchyItem `json:"from"`
	FromRanges []analysis.Range  `json:"fromRanges"`
}

type outgoingHierarchyCall struct {
	To         callHierarchyItem `json:"to"`
	FromRanges []analysis.Range  `json:"fromRanges"`
}

func callHierarchyResult(ctx context.Context, view *analysis.SemanticView, key []byte, index int, uri string, incoming bool, maximum int) (json.RawMessage, error) {
	if incoming {
		calls, err := view.IncomingCalls(ctx, index, uri)
		if err != nil {
			return nil, err
		}
		return encodeHierarchyCalls(ctx, calls, maximum, func(call analysis.IncomingCall) incomingHierarchyCall {
			return incomingHierarchyCall{From: encodeHierarchyItem(key, call.From), FromRanges: call.FromRanges}
		})
	}
	calls, err := view.OutgoingCalls(ctx, index, uri)
	if err != nil {
		return nil, err
	}
	return encodeHierarchyCalls(ctx, calls, maximum, func(call analysis.OutgoingCall) outgoingHierarchyCall {
		return outgoingHierarchyCall{To: encodeHierarchyItem(key, call.To), FromRanges: call.FromRanges}
	})
}

// Encode one group at a time since every item repeats the document URI. The
// result can exceed the byte limit even when the source fits its own limit.
func encodeHierarchyCalls[T, Wire any](ctx context.Context, calls []T, maximum int, encode func(T) Wire) (json.RawMessage, error) {
	result := []byte{'['}
	for index, call := range calls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		group, err := json.Marshal(encode(call))
		if err != nil {
			return nil, err
		}
		if index > 0 {
			result = append(result, ',')
		}
		if len(result)+len(group)+1 > maximum {
			return nil, &ResponseError{
				Code:    CodeRequestFailed,
				Message: "the call hierarchy result is over the byte limit",
				Data:    OverloadData{Limit: LimitResultBytes, Maximum: maximum},
			}
		}
		result = append(result, group...)
	}
	return append(result, ']'), ctx.Err()
}
