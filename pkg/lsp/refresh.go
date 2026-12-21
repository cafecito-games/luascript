package lsp

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// refreshSlot tracks one workspace refresh method. While the client owes a
// reply, any number of context replacements set the same dirty bit.
type refreshSlot struct {
	method  string
	enabled bool
	id      string
	dirty   bool
}

func (session *session) refreshDocumentViews() {
	for index := range session.refreshes {
		slot := &session.refreshes[index]
		if !slot.enabled {
			continue
		}
		if slot.id != "" {
			slot.dirty = true
			continue
		}
		session.sendRefresh(slot)
	}
}

func (session *session) sendRefresh(slot *refreshSlot) {
	session.refreshSequence++
	slot.id = "luascript-refresh-" + strconv.FormatUint(session.refreshSequence, 10)
	// This request has no params. All fields are strings so marshaling succeeds.
	encoded, _ := json.Marshal(struct {
		Version string `json:"jsonrpc"`
		ID      string `json:"id"`
		Method  string `json:"method"`
	}{protocolVersion, slot.id, slot.method})
	session.outbox.send(outgoing{payload: encoded})
}

func (session *session) completeRefresh(id string) {
	for index := range session.refreshes {
		slot := &session.refreshes[index]
		if slot.id != id {
			continue
		}
		slot.id = ""
		if slot.dirty {
			// The trailing request represents newer changes, even if the
			// client declined the earlier request.
			slot.dirty = false
			session.sendRefresh(slot)
		}
		return
	}
}

// decodeRefreshReply accepts only the JSON-RPC response shape for a
// parameterless refresh, with a string ID from the server's request direction.
func decodeRefreshReply(body []byte, maxNestingDepth int) string {
	if nestingDepth(body) > maxNestingDepth {
		return ""
	}
	fields := replyFields(body)
	if fields == nil || fields["method"] != nil || fields["params"] != nil {
		return ""
	}
	var version, id string
	if json.Unmarshal(fields["jsonrpc"], &version) != nil || version != protocolVersion ||
		json.Unmarshal(fields["id"], &id) != nil || id == "" {
		return ""
	}
	switch {
	case fields["error"] == nil && bytes.Equal(fields["result"], nullJSON):
		return id
	case fields["result"] == nil:
		failure := replyFields(fields["error"])
		var code *int32
		var message *string
		if json.Unmarshal(failure["code"], &code) == nil && code != nil &&
			json.Unmarshal(failure["message"], &message) == nil && message != nil {
			return id
		}
	}
	return ""
}

// replyFields reads an object from a message already checked by json.Valid.
// Reject repeated members so there is no ambiguity about the response or
// the error that completes an outstanding request.
func replyFields(raw []byte) map[string]json.RawMessage {
	reader := json.NewDecoder(bytes.NewReader(raw))
	if token, err := reader.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for reader.More() {
		key, err := reader.Token()
		if err != nil {
			return nil
		}
		name, ok := key.(string)
		if !ok || fields[name] != nil {
			return nil
		}
		var value json.RawMessage
		if reader.Decode(&value) != nil {
			return nil
		}
		fields[name] = value
	}
	return fields
}
