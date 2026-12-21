package parity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// converseHierarchy keeps a client connected while it waits for a real
// prepared item, then sends that same wire item in the follow-up.
func converseHierarchy(fixture *Case, position map[string]any, serve func(io.Reader, io.Writer) error) (answer json.RawMessage, err error) {
	serverInput, clientOutput := io.Pipe()
	clientInput, serverOutput := io.Pipe()
	client := lsptest.NewClient(clientInput, clientOutput)
	served := make(chan error, 1)
	go func() {
		err := serve(serverInput, serverOutput)
		_ = serverInput.Close()
		_ = serverOutput.Close()
		served <- err
	}()
	defer func() {
		_ = clientOutput.Close()
		err = errors.Join(err, <-served, client.Wait())
		for _, message := range client.Received() {
			if message.Method == "window/showMessage" {
				err = errors.Join(err, fmt.Errorf("the server reported: %s", message.Params))
			}
		}
	}()
	if _, err = client.Initialize(map[string]any{"capabilities": headless.ClientCapabilities()}); err != nil {
		return nil, err
	}
	uri := fixture.URI()
	if err = client.Open(uri, 1, string(fixture.Source)); err != nil {
		return nil, err
	}
	if err = client.SetContext(uri, json.RawMessage(fixture.Context)); err != nil {
		return nil, err
	}
	prepared, err := client.Call(headless.MethodPrepareCallHierarchy, position)
	if err != nil {
		return nil, err
	}
	answer = prepared
	itemField := ""
	if fixture.Query.PrepareMethod != "" {
		var items []json.RawMessage
		if err = json.Unmarshal(prepared, &items); err != nil {
			return nil, err
		}
		switch {
		case len(items) > 1:
			return nil, fmt.Errorf("expected one prepared hierarchy item, received %d", len(items))
		case len(items) == 1:
			answer, err = client.Call(fixture.Query.Method, map[string]json.RawMessage{"item": items[0]})
			if err != nil {
				return nil, err
			}
			switch fixture.Query.Method {
			case "callHierarchy/incomingCalls":
				itemField = "from"
			case "callHierarchy/outgoingCalls":
				itemField = "to"
			default:
				return nil, fmt.Errorf("unknown call hierarchy method %q", fixture.Query.Method)
			}
		}
	}
	if _, err = client.Call("shutdown", nil); err != nil {
		return nil, err
	}
	if err = client.Notify("exit", nil); err != nil {
		return nil, err
	}
	return withoutHierarchyData(answer, itemField)
}

// withoutHierarchyData removes only the opaque session data of each item.
func withoutHierarchyData(answer json.RawMessage, itemField string) (json.RawMessage, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(answer, &rows); err != nil {
		return nil, err
	}
	stripData := func(item json.RawMessage) (json.RawMessage, error) {
		return replaceHierarchyMember(item, "data", func(json.RawMessage) (json.RawMessage, error) {
			return nil, nil
		})
	}
	for index, row := range rows {
		var err error
		if itemField == "" {
			rows[index], err = stripData(row)
		} else {
			rows[index], err = replaceHierarchyMember(row, itemField, stripData)
		}
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(rows)
}

// replaceHierarchyMember retains the other fields and their wire order, so
// the normalized result can be compared byte for byte to the headless result.
func replaceHierarchyMember(object json.RawMessage, member string, replace func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(object))
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return nil, fmt.Errorf("call hierarchy result needs an object: %s", object)
	}
	rewritten := []byte{'{'}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		field, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if field == member {
			value, err = replace(value)
			if err != nil {
				return nil, err
			}
			if value == nil {
				continue
			}
		}
		encoded, err := json.Marshal(field)
		if err != nil {
			return nil, err
		}
		if len(rewritten) > 1 {
			rewritten = append(rewritten, ',')
		}
		rewritten = append(rewritten, encoded...)
		rewritten = append(rewritten, ':')
		rewritten = append(rewritten, value...)
	}
	return append(rewritten, '}'), nil
}
