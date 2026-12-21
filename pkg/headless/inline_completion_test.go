package headless_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
)

func TestInlineCompletionChecksItsArguments(t *testing.T) {
	inline := query(t, "inline-completion")
	context := exampleContext(t)
	source := []byte("local x = '🐺'\nreturn x")
	sourceMap, err := analysis.NewSourceMap(source)
	require.NoError(t, err)
	for name, args := range map[string]headless.Arguments{
		"missing trigger":    {},
		"unknown trigger":    {"triggerKind": 3},
		"wrong trigger type": {"triggerKind": "1"},
		"missing text":       {"triggerKind": 1, "selectedStart": 0, "selectedEnd": 0},
		"missing endpoints":  {"triggerKind": 1, "selectedText": "x"},
		"reversed":           {"triggerKind": 2, "selectedStart": 1, "selectedEnd": 0, "selectedText": "x"},
		"past end":           {"triggerKind": 2, "selectedStart": 0, "selectedEnd": len(source) + 1, "selectedText": "x"},
		"inside emoji":       {"triggerKind": 2, "selectedStart": 12, "selectedEnd": 12, "selectedText": "x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := inline.Answer(headless.Input{Source: source, Context: context, Arguments: args})
			require.ErrorIs(t, err, headless.ErrInvalidInput)
			_, err = inline.RequestParams("test:/source", sourceMap, 0, args)
			require.ErrorIs(t, err, headless.ErrInvalidInput)
		})
	}
	_, err = inline.Answer(headless.Input{Source: source, Context: context, Arguments: headless.Arguments{
		"triggerKind": 2, "selectedStart": 0, "selectedEnd": len(source), "selectedText": "x",
	}})
	require.ErrorIs(t, err, headless.ErrInvalidInput)
}
