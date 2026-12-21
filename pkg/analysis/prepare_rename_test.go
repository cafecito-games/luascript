package analysis

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareRenameSelectsTheOccurrenceAtTheCursor(t *testing.T) {
	for _, testCase := range []struct {
		marked, placeholder string
		start, end          Position
	}{
		{"local clef = \"𝄞\" local ▮count = 1", "count", Position{0, 24}, Position{0, 29}},
		{"local count▮ <const> = 1\nreturn count", "count", Position{0, 6}, Position{0, 11}},
		{"local count = 1\r\nreturn \"𝄞\", cou▮nt", "count", Position{1, 13}, Position{1, 18}},
		{"local function f(pa▮ram) return param end", "param", Position{0, 17}, Position{0, 22}},
		{"local function f(param) return pa▮ram end", "param", Position{0, 31}, Position{0, 36}},
		{"for in▮dex = 1, 3 do print(index) end", "index", Position{0, 4}, Position{0, 9}},
		{"for index = 1, 3 do print(in▮dex) end", "index", Position{0, 26}, Position{0, 31}},
		{"local count = 1\nreturn function() return cou▮nt end", "count", Position{1, 25}, Position{1, 30}},
		{"local npc = {}\nfunction npc:tick() local self = 1 return se▮lf end", "self", Position{1, 42}, Position{1, 46}},
	} {
		view, offset := analyzeSource(t, mustDefaultContext(t), testCase.marked)
		prepared, err := view.PrepareRename(offset)
		require.NoError(t, err, testCase.marked)
		assert.Equal(t, &PrepareRenameResult{Range: Range{Start: testCase.start, End: testCase.end}, Placeholder: testCase.placeholder}, prepared, testCase.marked)

		edit, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "renamed"})
		require.NoError(t, err, testCase.marked)
		require.NotNil(t, prepared)
		assert.Contains(t, edit.Changes[scriptURI], TextEdit{Range: prepared.Range, NewText: "renamed"}, testCase.marked)
	}
}

func TestPrepareRenameRejectsTargetsThatNeedMoreScopeInformation(t *testing.T) {
	for _, marked := range []string{
		"local _E▮NV = {}\nreturn _ENV",
		"local co▮unt = 1\nglobal count\nreturn count",
	} {
		view, offset := analyzeSource(t, mustDefaultContext(t), marked)
		target, err := view.PrepareRename(offset)
		require.NoError(t, err, marked)
		assert.Nil(t, target, marked)
		_, err = view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "renamed"})
		require.ErrorIs(t, err, ErrRenameRejected, marked)

		// Direct rename still treats the current name as a no-op and checks
		// an invalid replacement before checking whether scope is known.
		name, _ := view.identifierAt(offset)
		edit, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: name.Text()})
		require.NoError(t, err, marked)
		assert.Nil(t, edit)
		_, err = view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "for"})
		require.ErrorContains(t, err, `"for" is a reserved word`)
	}
}

func TestPrepareRenameDistinguishesWhitespaceFromInvalidOffsets(t *testing.T) {
	marked := "local count ▮ = \"𝄞\""
	view, offset := analyzeSource(t, mustDefaultContext(t), marked)
	prepared, err := view.PrepareRename(offset)
	require.NoError(t, err)
	assert.Nil(t, prepared)
	_, err = view.PrepareRename(-1)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = view.PrepareRename(len(view.Syntax().Source()) + 1)
	require.ErrorIs(t, err, ErrOffsetOutOfBounds)
	_, err = view.PrepareRename(strings.Index(view.Syntax().Source(), "𝄞") + 1)
	require.ErrorIs(t, err, ErrOffsetInsideRune)
}
