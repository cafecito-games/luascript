package lsp_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const (
	prepareHierarchy  = "textDocument/prepareCallHierarchy"
	incomingHierarchy = "callHierarchy/incomingCalls"
	outgoingHierarchy = "callHierarchy/outgoingCalls"
)

func hierarchyItem(t testing.TB, client *lsptest.Client, position any) json.RawMessage {
	t.Helper()
	prepared, err := client.Call(prepareHierarchy, position)
	require.NoError(t, err)
	var items []json.RawMessage
	require.NoError(t, json.Unmarshal(prepared, &items))
	require.Len(t, items, 1)
	return items[0]
}

func followHierarchy(item json.RawMessage) map[string]json.RawMessage {
	return map[string]json.RawMessage{"item": item}
}

func TestCallHierarchyGroupsSitesAndReturnsExpandableItems(t *testing.T) {
	source, position := cursor(t, wolfURI, `local function helper() end
local alias = helper
local function ho▮ok()
  helper()
  alias()
end`)
	session := lsptest.Start(newServer(t, lsp.Options{}))
	defer func() { require.NoError(t, session.End()) }()
	initialized, err := session.Initialize(nil)
	require.NoError(t, err)
	assert.Contains(t, string(initialized), `"callHierarchyProvider":true`)
	require.NoError(t, session.Open(wolfURI, 1, source))

	hook := hierarchyItem(t, session.Client, position)
	root := followHierarchy(hook)
	outgoing, err := session.Call(outgoingHierarchy, root)
	require.NoError(t, err)
	var callees []struct {
		To         json.RawMessage  `json:"to"`
		FromRanges []map[string]any `json:"fromRanges"`
	}
	require.NoError(t, json.Unmarshal(outgoing, &callees))
	require.Len(t, callees, 1)
	assert.Contains(t, string(callees[0].To), `"name":"helper"`)
	assert.Len(t, callees[0].FromRanges, 2)

	incoming, err := session.Call(incomingHierarchy, followHierarchy(callees[0].To))
	require.NoError(t, err)
	var callers []struct {
		From       json.RawMessage  `json:"from"`
		FromRanges []map[string]any `json:"fromRanges"`
	}
	require.NoError(t, json.Unmarshal(incoming, &callers))
	require.Len(t, callers, 1)
	assert.JSONEq(t, string(hook), string(callers[0].From))
	assert.Equal(t, callees[0].FromRanges, callers[0].FromRanges)
	retry, err := session.Call(outgoingHierarchy, root)
	require.NoError(t, err)
	assert.Equal(t, outgoing, retry)
}

func TestCallHierarchyRejectsAlteredItems(t *testing.T) {
	server := newServer(t, lsp.Options{})
	session := start(t, server)
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	source, position := cursor(t, wolfURI, "local function he▮lper() end\nlocal function hook() helper() end")
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.Open(bearURI, 1, source))
	otherPosition := lsptest.Position(bearURI, 0, 17)
	other := hierarchyItem(t, session.Client, otherPosition)
	item := hierarchyItem(t, session.Client, position)

	for name, change := range map[string]map[string]any{
		"missing data":      {"data": nil},
		"object data":       {"data": map[string]int{"function": 1}},
		"invalid data":      {"data": strings.Repeat("!", 54)},
		"wrong digest":      {"data": strings.Repeat("A", 54)},
		"other URI":         {"uri": bearURI},
		"closed URI":        {"uri": "closed:/draft"},
		"changed name":      {"name": "hook"},
		"changed kind":      {"kind": 6},
		"changed detail":    {"detail": "(parameter)"},
		"unexpected tags":   {"tags": []int{1}},
		"missing selection": {"selectionRange": nil},
		"missing range coordinate": {"range": map[string]any{
			"start": map[string]int{"character": 0},
			"end":   map[string]int{"line": 0, "character": 27},
		}},
		"changed range":     {"range": protocolRange(0, 1, 0, 27)},
		"invalid selection": {"selectionRange": protocolRange(0, 100, 0, 16)},
	} {
		t.Run(name, func(t *testing.T) {
			var altered map[string]any
			require.NoError(t, json.Unmarshal(item, &altered))
			maps.Copy(altered, change)
			for _, method := range []string{incomingHierarchy, outgoingHierarchy} {
				_, err := session.Call(method, map[string]any{"item": altered})
				assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
			}
		})
	}

	// A token from another open document cannot be inserted into this item.
	var altered, otherFields map[string]any
	require.NoError(t, json.Unmarshal(item, &altered))
	require.NoError(t, json.Unmarshal(other, &otherFields))
	altered["data"] = otherFields["data"]
	_, err = session.Call(outgoingHierarchy, map[string]any{"item": altered})
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	_, err = session.Call(incomingHierarchy, followHierarchy(item))
	require.NoError(t, err)
	_, err = session.Call(prepareHierarchy, lsptest.Position(wolfURI, 9, 0))
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
}

func TestCallHierarchyRejectsDifferentSessionsAndStaleSnapshots(t *testing.T) {
	server := newServer(t, lsp.Options{})
	first, second := start(t, server), start(t, server)
	source, position := cursor(t, wolfURI, "local function he▮lper() end\nlocal function hook() helper() end")
	for _, session := range []*lsptest.Session{first, second} {
		_, err := session.Initialize(nil)
		require.NoError(t, err)
		require.NoError(t, session.Open(wolfURI, 1, source))
	}
	item := hierarchyItem(t, first.Client, position)
	rejected := func(client *lsptest.Client, oldItem json.RawMessage) {
		t.Helper()
		_, err := client.Call(incomingHierarchy, followHierarchy(oldItem))
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	}
	// Both sessions opened identical drafts under the same URI and version,
	// so their snapshot keys match. The item belongs only to the first.
	secondItem := hierarchyItem(t, second.Client, position)
	rejected(second.Client, item)
	rejected(first.Client, secondItem)
	_, err := second.Call(incomingHierarchy, followHierarchy(secondItem))
	require.NoError(t, err)

	require.NoError(t, first.SetContext(wolfURI, json.RawMessage(`{"schema_version":1,"conditions":{"changed":true}}`)))
	rejected(first.Client, item)
	item = hierarchyItem(t, first.Client, position)
	_, err = first.Call(incomingHierarchy, followHierarchy(item))
	require.NoError(t, err)

	require.NoError(t, first.Change(wolfURI, 2, source+"\n"))
	rejected(first.Client, item)
	item = hierarchyItem(t, first.Client, position)
	require.NoError(t, first.CloseDocument(wolfURI))
	rejected(first.Client, item)
	require.NoError(t, first.Open(wolfURI, 2, source+"\n"))
	rejected(first.Client, item)
	fresh := hierarchyItem(t, first.Client, position)
	_, err = first.Call(incomingHierarchy, followHierarchy(fresh))
	require.NoError(t, err)
}

func TestCallHierarchyReportsTheByteLimit(t *testing.T) {
	limits := lsp.DefaultLimits()
	limits.MaxResultBytes = 512
	session := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	source, position := cursor(t, wolfURI, "local function helper() end\nlocal function ho▮ok()\n"+strings.Repeat("helper()\n", 30)+"end")
	require.NoError(t, session.Open(wolfURI, 1, source))
	item := hierarchyItem(t, session.Client, position)
	_, err = session.Call(outgoingHierarchy, followHierarchy(item))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.JSONEq(t, `{"limit":"result-bytes","maximum":512}`, string(failure.Data))
}

func TestCallHierarchyFollowUpCanBeCanceled(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 1})
	defer close(blocker.release)
	source, position := cursor(t, wolfURI, "local function he▮lper() end")
	require.NoError(t, session.Open(wolfURI, 1, source))
	item := hierarchyItem(t, session.Client, position)
	_, err := session.Request(blockMethod, map[string]int{})
	require.NoError(t, err)
	<-blocker.started
	waiting, err := session.Request(incomingHierarchy, followHierarchy(item))
	require.NoError(t, err)
	require.NoError(t, session.Cancel(waiting))
	_, err = waiting.Await()
	assert.Equal(t, int(lsp.CodeRequestCancelled), responseError(t, err).Code)
}
