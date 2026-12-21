package analysis

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const actionURI = "luascript-test:/hook"

// requiredEntries makes both entries of the example profile required.
func requiredEntries(t testing.TB) *ValidatedContext {
	t.Helper()
	return variantContext(t, func(profile *Profile) {
		for name, entry := range profile.Chunk.Entries {
			entry.Required = true
			profile.Chunk.Entries[name] = entry
		}
	}, nil)
}

func diagnoseView(t testing.TB, context *ValidatedContext, source string) *Diagnosis {
	t.Helper()
	diagnosis, err := Diagnose([]byte(source), context, DiagnoseOptions{})
	require.NoError(t, err)
	require.NotNil(t, diagnosis.View)
	return diagnosis
}

// actionsFor asks for the actions of every current diagnostic of source over
// the whole document.
func actionsFor(t testing.TB, context *ValidatedContext, source string) ([]CodeAction, []Diagnostic) {
	t.Helper()
	diagnosis := diagnoseView(t, context, source)
	actions, err := diagnosis.View.CodeActions(CodeActionOptions{
		URI: actionURI, Span: Span{End: len(source)}, Diagnostics: diagnosis.Diagnostics,
	})
	require.NoError(t, err)
	require.NotNil(t, actions)
	return actions, diagnosis.Diagnostics
}

// applyEdits applies edits to source through the protocol coordinates a
// client applies them with.
func applyEdits(t testing.TB, source string, edits []TextEdit) string {
	t.Helper()
	sourceMap, err := NewSourceMap([]byte(source))
	require.NoError(t, err)
	spans := make([]Span, len(edits))
	order := make([]int, len(edits))
	for index, edit := range edits {
		spans[index], err = sourceMap.RangeToSpan(edit.Range)
		require.NoError(t, err)
		order[index] = index
	}
	slices.SortFunc(order, func(left, right int) int { return spans[right].Start - spans[left].Start })
	for _, index := range order {
		source = source[:spans[index].Start] + edits[index].NewText + source[spans[index].End:]
	}
	return source
}

// requireFixed applies an action and reanalyzes: the finding the action
// names must be gone, and nothing but the listed codes may have appeared.
func requireFixed(t testing.TB, context *ValidatedContext, source string, action CodeAction, allowedNew ...DiagnosticCode) string {
	t.Helper()
	require.Len(t, action.Diagnostics, 1)
	before := renderDiagnostics(diagnose(t, context, source))
	target := renderDiagnostics(action.Diagnostics)[0]
	require.Contains(t, before, target)
	fixed := applyEdits(t, source, action.Edits)
	for _, diagnostic := range diagnose(t, context, fixed) {
		assert.NotEqual(t, action.Diagnostics[0].Code, diagnostic.Code, "finding still reported after the fix: %v\n%s", diagnostic, fixed)
		if diagnostic.Code != action.Diagnostics[0].Code {
			known := slices.Contains(allowedNew, diagnostic.Code) || slices.ContainsFunc(before, func(rendered string) bool {
				return strings.HasPrefix(rendered, string(diagnostic.Code)+" ")
			})
			assert.True(t, known, "the fix introduced %v\n%s", diagnostic, fixed)
		}
	}
	return fixed
}

func TestTypoActionsReplaceOnlyTheMistakenToken(t *testing.T) {
	context := exampleContext(t)
	tests := []struct {
		name, source, title, fixed string
	}{
		{
			name:   "symbol",
			source: hook("  ctx.player.bag:take(items.pelte, 1)\n  return pages.thanks"),
			title:  `Change "pelte" to "pelt"`,
			fixed:  hook("  ctx.player.bag:take(items.pelt, 1)\n  return pages.thanks"),
		},
		{
			name:   "symbol after non-BMP text",
			source: hook("  local note = \"🐺𝄞\"; ctx.player.bag:take(items.pelte, 1) -- 🐺\n  return pages.thanks"),
			title:  `Change "pelte" to "pelt"`,
			fixed:  hook("  local note = \"🐺𝄞\"; ctx.player.bag:take(items.pelt, 1) -- 🐺\n  return pages.thanks"),
		},
		{
			name:   "member",
			source: hook("  local bag = ctx.plaier.bag\n  return pages.thanks"),
			title:  `Change "plaier" to "player"`,
			fixed:  hook("  local bag = ctx.player.bag\n  return pages.thanks"),
		},
		{
			name:   "method after non-BMP text on a CRLF line",
			source: strings.ReplaceAll(hook("  local s = '😀' ctx.player.bag:tke(items.pelt, 1)\n  return pages.thanks"), "\n", "\r\n"),
			title:  `Change "tke" to "take"`,
			fixed:  strings.ReplaceAll(hook("  local s = '😀' ctx.player.bag:take(items.pelt, 1)\n  return pages.thanks"), "\n", "\r\n"),
		},
		{
			name:   "global",
			source: hook("  local count = 1\n  local other = coutn\n  return pages.thanks"),
			title:  `Change "coutn" to "count"`,
			fixed:  hook("  local count = 1\n  local other = count\n  return pages.thanks"),
		},
		{
			name:   "string key keeps its quotes",
			source: hook("  ctx.player.bag:take(items['pelte'], 1)\n  return pages.thanks"),
			title:  `Change "pelte" to "pelt"`,
			fixed:  hook("  ctx.player.bag:take(items['pelt'], 1)\n  return pages.thanks"),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actions, diagnostics := actionsFor(t, context, test.source)
			require.Len(t, diagnostics, 1)
			require.Len(t, actions, 1)
			action := actions[0]
			assert.Equal(t, test.title, action.Title)
			assert.Equal(t, CodeActionQuickFix, action.Kind)
			assert.True(t, action.IsPreferred)
			assert.Equal(t, diagnostics, action.Diagnostics)
			require.Len(t, action.Edits, 1)
			assert.Equal(t, test.fixed, requireFixed(t, context, test.source, action))
		})
	}
}

func TestNoSuggestionMeansNoReplacement(t *testing.T) {
	context := exampleContext(t)
	for _, source := range []string{
		hook("  ctx.player.bag:take(items.zzzzzzzz, 1)\n  return pages.thanks"),
		hook("  local value = qqqqqqqqqqq\n  return pages.thanks"),
		hook("  local value = ctx.xxxxxxxxxxxxx\n  return pages.thanks"),
	} {
		actions, diagnostics := actionsFor(t, context, source)
		require.Len(t, diagnostics, 1, source)
		assert.Empty(t, actions, source)
	}
}

func TestMissingEntryActionInsertsTheHookBeforeTheModuleReturn(t *testing.T) {
	context := requiredEntries(t)
	source := "local npc = {}\nfunction npc.on_notice(ctx)\nend\nreturn npc\n"
	actions, diagnostics := actionsFor(t, context, source)
	require.Equal(t, []string{`missing-entry 3:7-3:10 {"entry":"on_option_chosen"}`}, renderDiagnostics(diagnostics))
	require.Len(t, actions, 1)
	action := actions[0]
	assert.Equal(t, `Define entry "on_option_chosen"`, action.Title)
	assert.Equal(t, CodeActionQuickFix, action.Kind)
	assert.True(t, action.IsPreferred)
	assert.Equal(t, diagnostics, action.Diagnostics)
	assert.Equal(t, []TextEdit{{
		Range:   Range{Start: Position{Line: 3}, End: Position{Line: 3}},
		NewText: "function npc.on_option_chosen(ctx, option)\n\t\nend\n",
	}}, action.Edits)
	fixed := requireFixed(t, context, source, action, CodeReturnType)
	assert.Equal(t, "local npc = {}\nfunction npc.on_notice(ctx)\nend\nfunction npc.on_option_chosen(ctx, option)\n\t\nend\nreturn npc\n", fixed)

	again, _ := actionsFor(t, context, fixed)
	assert.Empty(t, again, "a defined entry is not offered again")
}

func TestMissingEntryActionsFollowTheDocument(t *testing.T) {
	context := requiredEntries(t)
	t.Run("one action per missing entry in diagnostic order", func(t *testing.T) {
		source := "local npc = {}\nreturn npc"
		actions, diagnostics := actionsFor(t, context, source)
		require.Len(t, diagnostics, 2)
		require.Len(t, actions, 2)
		assert.Equal(t, `Define entry "on_notice"`, actions[0].Title)
		assert.Equal(t, `Define entry "on_option_chosen"`, actions[1].Title)
		fixed := requireFixedEntry(t, context, source, actions[0], "on_notice")
		assert.Equal(t, "local npc = {}\nfunction npc.on_notice(ctx)\n\t\nend\nreturn npc", fixed)
		next, remaining := actionsFor(t, context, fixed)
		require.Len(t, remaining, 1)
		require.Len(t, next, 1)
		fixed = requireFixed(t, context, fixed, next[0], CodeReturnType)
		assert.Equal(t, 1, strings.Count(fixed, "function npc.on_notice("))
		assert.Equal(t, 1, strings.Count(fixed, "function npc.on_option_chosen("))
	})
	t.Run("CRLF and an indented return after non-BMP text", func(t *testing.T) {
		source := "local hooks = {} -- 🐺\r\nhooks.label = \"𝄞\"\r\n  return hooks\r\n"
		actions, _ := actionsFor(t, context, source)
		require.Len(t, actions, 2)
		fixed := requireFixedEntry(t, context, source, actions[0], "on_notice")
		assert.Equal(t, "local hooks = {} -- 🐺\r\nhooks.label = \"𝄞\"\r\n  function hooks.on_notice(ctx)\r\n  \t\r\n  end\r\n  return hooks\r\n", fixed)
	})
	t.Run("a return that shares its line", func(t *testing.T) {
		source := "local npc = {} --[[🐺]] return npc"
		actions, _ := actionsFor(t, context, source)
		require.Len(t, actions, 2)
		fixed := requireFixedEntry(t, context, source, actions[0], "on_notice")
		assert.Equal(t, "local npc = {} --[[🐺]] function npc.on_notice(ctx)\n\t\nend\nreturn npc", fixed)
	})
}

// requireFixedEntry applies an action for one of several missing entries and
// checks that exactly that entry's finding is gone.
func requireFixedEntry(t testing.TB, context *ValidatedContext, source string, action CodeAction, entry string) string {
	t.Helper()
	require.Len(t, action.Diagnostics, 1)
	require.Equal(t, MissingEntryData{Entry: entry}, action.Diagnostics[0].Data)
	fixed := applyEdits(t, source, action.Edits)
	for _, diagnostic := range diagnose(t, context, fixed) {
		assert.NotEqual(t, action.Diagnostics[0].Data, diagnostic.Data, fixed)
		assert.NotEqual(t, CodeCompileError, diagnostic.Code, fixed)
	}
	return fixed
}

func TestMissingEntryActionNeedsOneUnambiguousInsertionPoint(t *testing.T) {
	context := requiredEntries(t)
	for name, source := range map[string]string{
		"two returns of the module":  "local npc = {}\nif ready then return npc end\nreturn npc\n",
		"a return in a nested block": "local npc = {}\ndo return npc end\n",
		"a constructor is returned":  "return {}\n",
		"a member is returned":       "local all = {}\nall.npc = {}\nreturn all.npc\n",
		"a parenthesized module":     "local npc = {}\nreturn (npc)\n",
		"several values returned":    "local npc = {}\nreturn npc, 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			actions, diagnostics := actionsFor(t, context, source)
			require.True(t, slices.ContainsFunc(diagnostics, func(diagnostic Diagnostic) bool {
				return diagnostic.Code == CodeMissingEntry
			}))
			assert.Empty(t, actions)
		})
	}
}

func TestStaleDiagnosticsGetNoAction(t *testing.T) {
	context := requiredEntries(t)
	source := "local npc = {}\nfunction npc.on_notice(ctx)\n  local bag = ctx.plaier.bag\nend\nreturn npc\n"
	diagnosis := diagnoseView(t, context, source)
	require.Len(t, diagnosis.Diagnostics, 2)
	member, missing := diagnosis.Diagnostics[0], diagnosis.Diagnostics[1]
	require.Equal(t, CodeUnknownMember, member.Code)
	require.Equal(t, CodeMissingEntry, missing.Code)
	whole := Span{End: len(source)}
	ask := func(diagnostics ...Diagnostic) []CodeAction {
		actions, err := diagnosis.View.CodeActions(CodeActionOptions{URI: actionURI, Span: whole, Diagnostics: diagnostics})
		require.NoError(t, err)
		return actions
	}
	require.Len(t, ask(member, missing), 2)

	moved := member
	moved.Range.Start.Character++
	moved.Range.End.Character++
	otherSuggestion := member
	otherSuggestion.Data = UnknownMemberData{Name: "plaier", Receiver: "Context", Suggestion: "params"}
	otherMessage := member
	otherMessage.Message = `"plaier" is not a member of Context`
	otherCode := member
	otherCode.Code = CodeUnknownGlobal
	foreign := member
	foreign.Source = "host"
	unavailable := missing
	unavailable.Data = MissingEntryData{Entry: "on_notice"}
	undeclared := missing
	undeclared.Data = MissingEntryData{Entry: "on_nothing"}
	for name, stale := range map[string]Diagnostic{
		"moved range": moved, "other suggestion": otherSuggestion, "other message": otherMessage,
		"other code": otherCode, "other source": foreign,
		"defined entry": unavailable, "undeclared entry": undeclared,
	} {
		assert.Empty(t, ask(stale), name)
	}

	t.Run("data as a client sends it back", func(t *testing.T) {
		echoed := member
		echoed.Data = json.RawMessage(`{"suggestion":"player","receiver":"Context","name":"plaier"}`)
		assert.Len(t, ask(echoed), 1)
		echoed.Data = json.RawMessage(`{"name":"plaier","receiver":"Context","suggestion":"params"}`)
		assert.Empty(t, ask(echoed))
		echoed.Data = json.RawMessage(`null`)
		assert.Empty(t, ask(echoed), "null is data that differs, not absent data")
		echoed.Data = json.RawMessage(`{"name":"plaier"`)
		assert.Empty(t, ask(echoed))
	})
	t.Run("a diagnostic without data is matched by code and range", func(t *testing.T) {
		bare := Diagnostic{Range: member.Range, Code: member.Code}
		actions := ask(bare)
		require.Len(t, actions, 1)
		assert.Equal(t, []Diagnostic{member}, actions[0].Diagnostics, "the action names the current diagnostic")
	})
	t.Run("the edit comes from the current analysis after the text changed", func(t *testing.T) {
		edited := diagnoseView(t, context, strings.Replace(source, "ctx.plaier", "ctx.player", 1))
		actions, err := edited.View.CodeActions(CodeActionOptions{URI: actionURI, Span: whole, Diagnostics: []Diagnostic{member}})
		require.NoError(t, err)
		assert.Empty(t, actions)
	})
	t.Run("repeated diagnostics give one action", func(t *testing.T) {
		assert.Len(t, ask(member, member), 1)
	})
}

func TestUnavailableEntriesGetNoAction(t *testing.T) {
	required := requiredEntries(t)
	source := "local npc = {}\nfunction npc.on_notice(ctx)\nend\nreturn npc\n"
	offered := diagnoseView(t, required, source)
	require.Len(t, offered.Diagnostics, 1)

	gated := variantContext(t, func(profile *Profile) {
		for name, entry := range profile.Chunk.Entries {
			entry.Required = true
			profile.Chunk.Entries[name] = entry
		}
	}, func(document *DocumentContext) { document.Conditions["kind"] = StringScalar("item") })
	view := diagnoseView(t, gated, source)
	assert.Empty(t, view.Diagnostics)
	actions, err := view.View.CodeActions(CodeActionOptions{URI: actionURI, Span: Span{End: len(source)}, Diagnostics: offered.Diagnostics})
	require.NoError(t, err)
	assert.Empty(t, actions, "an entry whose gate fails is never inserted")

	dynamic := "local npc = {}\nfunction npc.on_notice(ctx)\nend\nnpc[name] = function() end\nreturn npc\n"
	actions, _ = actionsFor(t, required, dynamic)
	assert.Empty(t, actions, "a computed key may already define the entry")
}

func TestCodeActionsRespectTheRangeAndKinds(t *testing.T) {
	context := exampleContext(t)
	source := hook("  ctx.player.bag:take(items.pelte, 1)\n  return pages.thanks")
	diagnosis := diagnoseView(t, context, source)
	require.Len(t, diagnosis.Diagnostics, 1)
	token := diagnosis.Diagnostics[0].Span
	ask := func(span Span, only ...CodeActionKind) []CodeAction {
		actions, err := diagnosis.View.CodeActions(CodeActionOptions{URI: actionURI, Span: span, Diagnostics: diagnosis.Diagnostics, Only: only})
		require.NoError(t, err)
		require.NotNil(t, actions)
		return actions
	}
	assert.Len(t, ask(Span{Start: token.Start, End: token.Start}), 1, "a cursor at the token start")
	assert.Len(t, ask(Span{Start: token.End, End: token.End}), 1, "a cursor at the token end")
	assert.Empty(t, ask(Span{Start: token.End + 1, End: token.End + 3}))
	assert.Empty(t, ask(Span{Start: 0, End: token.Start - 1}))

	assert.Len(t, ask(token, CodeActionQuickFix), 1)
	assert.Len(t, ask(token, "refactor", "quickfix"), 1)
	assert.Empty(t, ask(token, "refactor"))
	assert.Empty(t, ask(token, "quickfix.other"))
	assert.Empty(t, ask(token, "quick"))

	for _, invalid := range []Span{{Start: -1, End: 2}, {Start: 3, End: 2}, {Start: 0, End: len(source) + 1}} {
		_, err := diagnosis.View.CodeActions(CodeActionOptions{URI: actionURI, Span: invalid, Diagnostics: diagnosis.Diagnostics})
		require.Error(t, err, "%v", invalid)
	}
	inside := strings.Index("local s = '😀'", "😀") + 1
	emoji := diagnoseView(t, context, "local s = '😀'\nreturn {}\n")
	_, err := emoji.View.CodeActions(CodeActionOptions{URI: actionURI, Span: Span{Start: inside, End: inside}})
	assert.Error(t, err)
}

func TestCodeActionsEncodeAsProtocolActions(t *testing.T) {
	context := exampleContext(t)
	source := hook("  local s = '😀' ctx.player.bag:take(items.pelte, 1)\n  return pages.thanks")
	actions, _ := actionsFor(t, context, source)
	require.Len(t, actions, 1)
	encoded, err := json.Marshal(actions)
	require.NoError(t, err)
	assert.JSONEq(t, `[{
		"title": "Change \"pelte\" to \"pelt\"",
		"kind": "quickfix",
		"diagnostics": [{
			"range": {"start": {"line": 2, "character": 43}, "end": {"line": 2, "character": 48}},
			"severity": 1, "code": "unknown-symbol", "source": "luascript",
			"message": "\"pelte\" is not a symbol of set \"items\"; did you mean \"pelt\"?",
			"data": {"set": "items", "name": "pelte", "suggestion": "pelt"}
		}],
		"isPreferred": true,
		"edit": {"changes": {"luascript-test:/hook": [{
			"range": {"start": {"line": 2, "character": 43}, "end": {"line": 2, "character": 48}},
			"newText": "pelt"
		}]}}
	}]`, string(encoded))

	none, err := diagnoseView(t, context, source).View.CodeActions(CodeActionOptions{URI: actionURI, Span: Span{End: len(source)}})
	require.NoError(t, err)
	encoded, err = json.Marshal(none)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(encoded))

	repeated, _ := actionsFor(t, context, source)
	assert.Equal(t, actions, repeated)
}
