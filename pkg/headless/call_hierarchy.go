package headless

import (
	"context"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

func prepareHierarchyQuery() Query {
	return Query{
		Name: "prepare-call-hierarchy", Summary: "Find the named function at a byte offset, or null.",
		Method: MethodPrepareCallHierarchy, Cursor: true, URI: true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			return diagnosis.View.PrepareCallHierarchy(input.Offset, input.URI)
		},
	}
}

func followHierarchyQuery(incoming bool) Query {
	name, method, summary := "outgoing-calls", "callHierarchy/outgoingCalls", "Print the direct callees of the named function at a byte offset."
	if incoming {
		name, method, summary = "incoming-calls", "callHierarchy/incomingCalls", "Print the direct callers of the named function at a byte offset."
	}
	return Query{
		Name: name, Summary: summary, Method: method, PrepareMethod: MethodPrepareCallHierarchy, Cursor: true, URI: true,
		answer: func(diagnosis *analysis.Diagnosis, input Input) (any, error) {
			prepared, err := diagnosis.View.PrepareCallHierarchy(input.Offset, input.URI)
			if err != nil || len(prepared) == 0 {
				return nil, err
			}
			index := prepared[0].FunctionIndex
			if incoming {
				return diagnosis.View.IncomingCalls(context.Background(), index, input.URI)
			}
			return diagnosis.View.OutgoingCalls(context.Background(), index, input.URI)
		},
	}
}
