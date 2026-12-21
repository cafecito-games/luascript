package lsp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// tokenRanges returns the range of every token of a document with a text.
func tokenRanges(document lsp.Document, text string) []analysis.Range {
	syntax := document.View.Syntax()
	var ranges []analysis.Range
	for _, token := range syntax.Tokens() {
		if token.Text != text {
			continue
		}
		found, err := syntax.SourceMap().SpanToRange(token.Span)
		if err != nil {
			panic(err)
		}
		ranges = append(ranges, found)
	}
	return ranges
}

// marker is a contributor that reports every token with a text, offers one
// completion item, describes the marked token under a cursor and offers to
// delete each marked token of a requested range.
func marker(name, text string) lsp.Contributor {
	touched := func(document lsp.Document, offset int) (analysis.Range, bool) {
		sourceMap := document.View.Syntax().SourceMap()
		for _, candidate := range tokenRanges(document, text) {
			span, err := sourceMap.RangeToSpan(candidate)
			if err == nil && span.Start <= offset && offset <= span.End {
				return candidate, true
			}
		}
		return analysis.Range{}, false
	}
	return lsp.Contributor{
		Name: name,
		Diagnostics: func(_ context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
			var diagnostics []analysis.Diagnostic
			for _, found := range tokenRanges(document, text) {
				diagnostics = append(diagnostics, analysis.Diagnostic{
					Range: found, Severity: analysis.SeverityWarning, Code: analysis.DiagnosticCode(name + ".marked"),
					Message: name + " marks " + text, Data: map[string]string{"text": text},
				})
			}
			return diagnostics, nil
		},
		Completion: func(_ context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
			return []analysis.CompletionItem{{
				Label: name + "_item", Kind: analysis.CompletionKindConstant, InsertTextFormat: analysis.InsertTextPlain,
				SortText: "ignored", TextEdit: analysis.TextEdit{Range: request.Replace, NewText: name + "_item"},
			}}, nil
		},
		Hover: func(_ context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
			found, ok := touched(request.Document, request.Offset)
			if !ok {
				return nil, nil
			}
			return &analysis.Hover{
				Contents: analysis.MarkupContent{Kind: request.Options.ContentFormat, Value: name + " knows " + text},
				Range:    found,
			}, nil
		},
		CodeActions: func(_ context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
			sourceMap := request.Document.View.Syntax().SourceMap()
			var actions []lsp.CodeAction
			for _, found := range tokenRanges(request.Document, text) {
				span, err := sourceMap.RangeToSpan(found)
				if err != nil || span.End < request.Span.Start || span.Start > request.Span.End {
					continue
				}
				actions = append(actions, lsp.CodeAction{
					Title: name + " removes " + text, Kind: lsp.CodeActionQuickFix,
					Diagnostics: request.Diagnostics,
					Edits:       []analysis.TextEdit{{Range: found}},
				})
			}
			return actions, nil
		},
	}
}

func startContributing(t testing.TB, limits lsp.Limits, contributors ...lsp.Contributor) (*lsptest.Session, *strings.Builder) {
	t.Helper()
	limits.DiagnosticDelay = -1
	log := &lockedLog{}
	session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits, Contributors: contributors, Log: log}))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	return session, &log.text
}

// lockedLog is a log the server's workers may write from several
// goroutines. Its text is read after the session ended.
type lockedLog struct {
	mutex sync.Mutex
	text  strings.Builder
}

func (log *lockedLog) Write(data []byte) (int, error) {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.text.Write(data)
}

func wholeLine(line int) map[string]any {
	return map[string]any{
		"start": map[string]any{"line": line, "character": 0},
		"end":   map[string]any{"line": line, "character": 1000},
	}
}

func codeActionParams(uri string, selected map[string]any, diagnostics []json.RawMessage, only ...string) map[string]any {
	requestContext := map[string]any{"diagnostics": diagnostics}
	if diagnostics == nil {
		requestContext["diagnostics"] = []any{}
	}
	if len(only) > 0 {
		requestContext["only"] = only
	}
	return map[string]any{"textDocument": map[string]any{"uri": uri}, "range": selected, "context": requestContext}
}

func actionTitles(t testing.TB, result json.RawMessage) []string {
	t.Helper()
	var actions []struct {
		Title string `json:"title"`
	}
	require.NoError(t, json.Unmarshal(result, &actions))
	titles := make([]string, len(actions))
	for index, action := range actions {
		titles[index] = action.Title
	}
	return titles
}

func TestContributorsAddToEveryResultAfterTheBuiltins(t *testing.T) {
	// Registered against the order of their names, so that registration
	// order and not the name decides.
	session, _ := startContributing(t, lsp.Limits{}, marker("zeta", "take"), marker("alpha", "take"))
	plain := startExample(t)
	marked := optionHook("ctx.player.bag:ta▮ke(items.pelte, 1)\nreturn pages.thanks")
	source, position := cursor(t, wolfURI, marked)
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, plain.Open(wolfURI, 1, source))

	t.Run("diagnostics", func(t *testing.T) {
		builtin, err := plain.DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		require.Len(t, builtin.Diagnostics, 1, "items.pelte is unknown")
		published, err := session.DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		taken := `{"start":{"line":2,"character":15},"end":{"line":2,"character":19}}`
		assert.Equal(t, []string{
			// Ordered by range, then code, whoever reported it: take comes
			// before pelte, and alpha's code before zeta's.
			`{"range":` + taken + `,"severity":2,"code":"alpha.marked","source":"alpha","message":"alpha marks take","data":{"text":"take"}}`,
			`{"range":` + taken + `,"severity":2,"code":"zeta.marked","source":"zeta","message":"zeta marks take","data":{"text":"take"}}`,
			string(builtin.Diagnostics[0]),
		}, rawStrings(published.Diagnostics))
	})

	t.Run("completion", func(t *testing.T) {
		expected, err := plain.Call("textDocument/completion", position)
		require.NoError(t, err)
		var builtin analysis.CompletionList
		require.NoError(t, json.Unmarshal(expected, &builtin))
		require.NotEmpty(t, builtin.Items)
		replaced := builtin.Items[0].TextEdit.Range
		for _, name := range []string{"zeta", "alpha"} {
			builtin.Items = append(builtin.Items, analysis.CompletionItem{
				Label: name + "_item", Kind: analysis.CompletionKindConstant, InsertTextFormat: analysis.InsertTextPlain,
				SortText: fmt.Sprintf("%05d", len(builtin.Items)), TextEdit: analysis.TextEdit{Range: replaced, NewText: name + "_item"},
			})
		}
		result, err := session.Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Equal(t, encode(t, builtin), string(result))
	})

	t.Run("hover", func(t *testing.T) {
		expected, err := plain.Call("textDocument/hover", position)
		require.NoError(t, err)
		var builtin analysis.Hover
		require.NoError(t, json.Unmarshal(expected, &builtin))
		builtin.Contents.Value += "\n\n---\n\nzeta knows take\n\n---\n\nalpha knows take"
		result, err := session.Call("textDocument/hover", position)
		require.NoError(t, err)
		assert.Equal(t, encode(t, builtin), string(result))
	})

	t.Run("code actions", func(t *testing.T) {
		published := json.RawMessage(`{"range":{"start":{"line":2,"character":15},"end":{"line":2,"character":19}},"severity":2,"code":"zeta.marked","source":"zeta","message":"zeta marks take","data":{"text":"take"}}`)
		result, err := session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(2), []json.RawMessage{published}))
		require.NoError(t, err)
		action := func(name string) string {
			return `{"title":"` + name + ` removes take","kind":"quickfix","diagnostics":[` + string(published) + `],` +
				`"edit":{"changes":{"` + wolfURI + `":[{"range":{"start":{"line":2,"character":15},"end":{"line":2,"character":19}},"newText":""}]}}}`
		}
		assert.Equal(t, "["+action("zeta")+","+action("alpha")+"]", string(result))
	})
}

func TestHoverOfAContributorAloneKeepsItsRange(t *testing.T) {
	session, _ := startContributing(t, lsp.Limits{}, marker("zeta", "local"), marker("alpha", "local"))
	source, position := cursor(t, wolfURI, "lo▮cal npc = {}\nreturn npc")
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/hover", position)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"contents": {"kind": "markdown", "value": "zeta knows local\n\n---\n\nalpha knows local"},
		"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 5}}
	}`, string(result))

	_, elsewhere := cursor(t, wolfURI, "local npc = {}\nret▮urn npc")
	result, err = session.Call("textDocument/hover", elsewhere)
	require.NoError(t, err)
	assert.Equal(t, "null", string(result), "no source has anything to say")

	textOnly := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: immediate(), Contributors: []lsp.Contributor{marker("zeta", "local"), marker("alpha", "local")}}))
	_, err = textOnly.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, textOnly.Open(wolfURI, 1, source))
	result, err = textOnly.Call("textDocument/hover", position)
	require.NoError(t, err)
	assert.JSONEq(t, `"zeta knows local\n\nalpha knows local"`, string(mustField(t, mustField(t, result, "contents"), "value")))
}

func TestEveryServerAdvertisesCodeActions(t *testing.T) {
	capabilities := func(contributors ...lsp.Contributor) (map[string]json.RawMessage, *lsptest.Session) {
		session := start(t, newServer(t, lsp.Options{Limits: immediate(), Contributors: contributors}))
		result, err := session.Initialize(nil)
		require.NoError(t, err)
		var advertised map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(mustField(t, result, "capabilities"), &advertised))
		return advertised, session
	}
	params := codeActionParams(wolfURI, wholeLine(0), nil)

	// The quick fixes of the server itself need no contributor.
	onlyHover := marker("alpha", "local")
	onlyHover.CodeActions = nil
	for _, contributors := range [][]lsp.Contributor{nil, {onlyHover}} {
		advertised, session := capabilities(contributors...)
		assert.Equal(t, "true", string(advertised["codeActionProvider"]))
		require.NoError(t, session.Open(wolfURI, 1, clean))
		result, err := session.Call("textDocument/codeAction", params)
		require.NoError(t, err)
		assert.Equal(t, "[]", string(result), "nothing to offer is an empty list")
	}

	advertised, session := capabilities(marker("alpha", "local"))
	assert.Equal(t, "true", string(advertised["codeActionProvider"]))
	require.NoError(t, session.Open(wolfURI, 1, clean))
	result, err := session.Call("textDocument/codeAction", params)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha removes local"}, actionTitles(t, result))
	result, err = session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(1), nil))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result), "nothing to offer is an empty list")
}

func TestNewServerRejectsInvalidContributors(t *testing.T) {
	hover := func(context.Context, lsp.HoverRequest) (*analysis.Hover, error) { return nil, nil }
	for name, testCase := range map[string]struct {
		contributors []lsp.Contributor
		reason       string
	}{
		"empty name":     {[]lsp.Contributor{{Hover: hover}}, "Options.Contributors[0] has the name"},
		"uppercase name": {[]lsp.Contributor{{Name: "World", Hover: hover}}, `the name "World"`},
		"leading digit":  {[]lsp.Contributor{{Name: "9lives", Hover: hover}}, `the name "9lives"`},
		"dotted name":    {[]lsp.Contributor{{Name: "world.script", Hover: hover}}, `the name "world.script"`},
		"builtin name":   {[]lsp.Contributor{{Name: "luascript", Hover: hover}}, "belongs to the built-in analysis"},
		"repeated name":  {[]lsp.Contributor{{Name: "world", Hover: hover}, {Name: "world", Hover: hover}}, `two contributors named "world"`},
		"no callback":    {[]lsp.Contributor{{Name: "world-script2", Hover: hover}, {Name: "idle"}}, `the contributor "idle" has no callback`},
	} {
		_, err := lsp.NewServer(lsp.Options{Contributors: testCase.contributors})
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), testCase.reason, name)
	}
}

// switchable is a contributor whose callbacks misbehave on demand.
type switchable struct {
	mode  atomic.Value
	calls atomic.Int32
}

func (contributor *switchable) set(mode string) { contributor.mode.Store(mode) }

func (contributor *switchable) current() string {
	contributor.calls.Add(1)
	mode, _ := contributor.mode.Load().(string)
	return mode
}

// spoiler makes a valid value of a contributor invalid on demand.
type spoiler[Value any] struct {
	mutex sync.Mutex
	spoil func(*Value)
}

func (spoiler *spoiler[Value]) set(spoil func(*Value)) {
	spoiler.mutex.Lock()
	defer spoiler.mutex.Unlock()
	spoiler.spoil = spoil
}

func (spoiler *spoiler[Value]) apply(value *Value) {
	spoiler.mutex.Lock()
	defer spoiler.mutex.Unlock()
	if spoiler.spoil != nil {
		spoiler.spoil(value)
	}
}

func TestInvalidDiagnosticsFailTheWholePass(t *testing.T) {
	valid := func(document lsp.Document) analysis.Diagnostic {
		return analysis.Diagnostic{
			Range: tokenRanges(document, "local")[0], Severity: analysis.SeverityHint,
			Code: "world.local", Message: "a local",
		}
	}
	outside := analysis.Range{Start: analysis.Position{Line: 90}, End: analysis.Position{Line: 90, Character: 1}}
	backwards := analysis.Range{Start: analysis.Position{Character: 3}, End: analysis.Position{Character: 1}}
	cases := map[string]struct {
		spoil  func(diagnostic *analysis.Diagnostic)
		reason string
	}{
		"range outside":      {func(diagnostic *analysis.Diagnostic) { diagnostic.Range = outside }, "diagnostic 1 has a range outside the document"},
		"range backwards":    {func(diagnostic *analysis.Diagnostic) { diagnostic.Range = backwards }, "diagnostic 1 has a range outside the document"},
		"builtin code":       {func(diagnostic *analysis.Diagnostic) { diagnostic.Code = analysis.CodeUnknownGlobal }, `the code "unknown-global", which is not of the form "world.<code>"`},
		"foreign namespace":  {func(diagnostic *analysis.Diagnostic) { diagnostic.Code = "worlds.local" }, `not of the form "world.<code>"`},
		"bare namespace":     {func(diagnostic *analysis.Diagnostic) { diagnostic.Code = "world." }, `not of the form "world.<code>"`},
		"builtin source":     {func(diagnostic *analysis.Diagnostic) { diagnostic.Source = analysis.DiagnosticSource }, `the source "luascript" instead of "world"`},
		"undefined severity": {func(diagnostic *analysis.Diagnostic) { diagnostic.Severity = 0 }, "the severity 0"},
		"no message":         {func(diagnostic *analysis.Diagnostic) { diagnostic.Message = "" }, "has no message"},
		"unencodable data":   {func(diagnostic *analysis.Diagnostic) { diagnostic.Data = func() {} }, "data that does not encode"},
		"related outside": {func(diagnostic *analysis.Diagnostic) {
			diagnostic.Related = []analysis.DiagnosticRelated{{Range: outside, Message: "there"}}
		}, "a related range outside the document"},
		"related unexplained": {func(diagnostic *analysis.Diagnostic) { diagnostic.Related = []analysis.DiagnosticRelated{{}} }, "a related place without a message"},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			var spoiled spoiler[analysis.Diagnostic]
			spoiled.set(testCase.spoil)
			world := lsp.Contributor{Name: "world", Diagnostics: func(_ context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
				diagnostics := []analysis.Diagnostic{valid(document), valid(document)}
				diagnostics[0].Code = "world.first"
				spoiled.apply(&diagnostics[1])
				return diagnostics, nil
			}}
			// The first contributor is valid, and still nothing of the
			// pass may show.
			session, log := startContributing(t, lsp.Limits{}, marker("first", "local"), world)
			require.NoError(t, session.Open(wolfURI, 1, "local npc = {}\nreturn nope"))
			shown, err := session.Await("window/showMessage", nil)
			require.NoError(t, err)
			assert.Contains(t, string(shown), `contributor \"world\" failed to contribute diagnostics`)

			spoiled.set(nil)
			require.NoError(t, session.Change(wolfURI, 2, "local npc = {}\nreturn nope"))
			published, err := session.DiagnosticsAt(wolfURI, 2)
			require.NoError(t, err)
			assert.Equal(t, []string{"first.marked", "world.first", "world.local", "unknown-global"}, diagnosticCodes(t, published))
			assert.Equal(t, `"world"`, string(mustField(t, published.Diagnostics[1], "source")), "an empty source is the contributor's name")

			require.NoError(t, session.End())
			assert.Len(t, publications(t, session.Received(), wolfURI), 1, "the failed pass published nothing, not even the built-in findings")
			assert.Contains(t, log.String(), testCase.reason)
		})
	}
}

func TestInvalidContributedResultsFailTheRequest(t *testing.T) {
	outside := analysis.Range{Start: analysis.Position{Line: 90}, End: analysis.Position{Line: 90}}
	firstLine := analysis.Range{End: analysis.Position{Character: 5}}
	twoLines := analysis.Range{End: analysis.Position{Line: 1, Character: 2}}
	item := func(request lsp.CompletionRequest) analysis.CompletionItem {
		return analysis.CompletionItem{
			Label: "label", Kind: analysis.CompletionKindField, InsertTextFormat: analysis.InsertTextPlain,
			TextEdit: analysis.TextEdit{Range: request.Replace, NewText: "label"},
		}
	}
	completions := map[string]struct {
		spoil  func(item *analysis.CompletionItem)
		reason string
	}{
		"no label":            {func(item *analysis.CompletionItem) { item.Label = "" }, "item 1 has no label"},
		"undefined kind":      {func(item *analysis.CompletionItem) { item.Kind = 26 }, "the kind 26"},
		"no kind":             {func(item *analysis.CompletionItem) { item.Kind = 0 }, "the kind 0"},
		"no format":           {func(item *analysis.CompletionItem) { item.InsertTextFormat = 0 }, "the insert text format 0"},
		"unsupported snippet": {func(item *analysis.CompletionItem) { item.InsertTextFormat = analysis.InsertTextSnippet }, "is a snippet, which the client does not insert"},
		"markdown for a plain": {func(item *analysis.CompletionItem) {
			item.Documentation = &analysis.MarkupContent{Kind: analysis.MarkupMarkdown, Value: "*x*"}
		}, `"markdown" documentation where the client reads "plaintext"`},
		"range outside":    {func(item *analysis.CompletionItem) { item.TextEdit.Range = outside }, "an edit range outside the document"},
		"range elsewhere":  {func(item *analysis.CompletionItem) { item.TextEdit.Range = firstLine }, "an edit range that does not touch the cursor"},
		"range over lines": {func(item *analysis.CompletionItem) { item.TextEdit.Range = twoLines }, "an edit range over several lines"},
	}
	hovers := map[string]struct {
		spoil  func(hover *analysis.Hover)
		reason string
	}{
		"no text":         {func(hover *analysis.Hover) { hover.Contents.Value = "" }, "the hover has no text"},
		"wrong format":    {func(hover *analysis.Hover) { hover.Contents.Kind = analysis.MarkupMarkdown }, `the hover is "markdown" where the client reads "plaintext"`},
		"range outside":   {func(hover *analysis.Hover) { hover.Range = outside }, "the hover has a range outside the document"},
		"range elsewhere": {func(hover *analysis.Hover) { hover.Range = firstLine }, "the hover has a range that does not touch the cursor"},
	}
	action := func(request lsp.CodeActionRequest) lsp.CodeAction {
		return lsp.CodeAction{Title: "fix", Kind: lsp.CodeActionQuickFix, Edits: []analysis.TextEdit{{Range: request.Range, NewText: "x"}}}
	}
	actions := map[string]struct {
		spoil  func(action *lsp.CodeAction)
		reason string
	}{
		"no title":           {func(action *lsp.CodeAction) { action.Title = "" }, "action 1 has no title"},
		"nothing to do":      {func(action *lsp.CodeAction) { action.Edits = nil }, "has neither an edit nor a command"},
		"edit outside":       {func(action *lsp.CodeAction) { action.Edits[0].Range = outside }, "has edit 0 with a range outside the document"},
		"overlapping edits":  {func(action *lsp.CodeAction) { action.Edits = append(action.Edits, analysis.TextEdit{Range: firstLine}) }, "has edits that overlap"},
		"diagnostic outside": {func(action *lsp.CodeAction) { action.Diagnostics = []analysis.Diagnostic{{Range: outside}} }, "names diagnostic 0 with a range outside the document"},
		"unencodable data":   {func(action *lsp.CodeAction) { action.Diagnostics = []analysis.Diagnostic{{Data: func() {}}} }, "names diagnostic 0 with data that does not encode"},
		"anonymous command":  {func(action *lsp.CodeAction) { action.Command = &lsp.Command{Title: "run"} }, "a command without a title or an identifier"},
		"unencodable argument": {func(action *lsp.CodeAction) {
			action.Command = &lsp.Command{Title: "run", Command: "world.run", Arguments: []any{func() {}}}
		}, "command arguments that do not encode"},
	}

	var spoiledItem spoiler[analysis.CompletionItem]
	var spoiledHover spoiler[analysis.Hover]
	var spoiledAction spoiler[lsp.CodeAction]
	world := lsp.Contributor{
		Name: "world",
		Completion: func(_ context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
			items := []analysis.CompletionItem{item(request), item(request)}
			spoiledItem.apply(&items[1])
			return items, nil
		},
		Hover: func(_ context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
			position, err := request.Document.View.Syntax().SourceMap().OffsetToPosition(request.Offset)
			if err != nil {
				return nil, err
			}
			hover := &analysis.Hover{Contents: analysis.MarkupContent{Kind: analysis.MarkupPlainText, Value: "text"}, Range: analysis.Range{Start: position, End: position}}
			spoiledHover.apply(hover)
			return hover, nil
		},
		CodeActions: func(_ context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
			actions := []lsp.CodeAction{action(request), action(request)}
			spoiledAction.apply(&actions[1])
			return actions, nil
		},
	}
	log := &lockedLog{}
	session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: immediate(), Contributors: []lsp.Contributor{marker("first", "local"), world}, Log: log}))
	_, err := session.Initialize(map[string]any{
		"capabilities": map[string]any{"workspace": map[string]any{"workspaceEdit": map[string]any{"documentChanges": true}}},
	})
	require.NoError(t, err)
	source, position := cursor(t, wolfURI, "local npc = {}\nreturn n▮pc")
	require.NoError(t, session.Open(wolfURI, 1, source))
	selected := map[string]any{
		"start": map[string]any{"line": 0, "character": 0},
		"end":   map[string]any{"line": 0, "character": 5},
	}

	// Each request fails as a whole and the same request then succeeds, so
	// nothing of a rejected result is kept or shown.
	check := func(t *testing.T, method string, params any, reason string, repair func()) {
		t.Helper()
		_, err := session.Call(method, params)
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeInternalError), failure.Code)
		assert.Contains(t, failure.Message, `contributor "world" failed to contribute`)
		assert.Contains(t, failure.Message, reason)
		repair()
		_, err = session.Call(method, params)
		require.NoError(t, err)
	}
	for name, testCase := range completions {
		t.Run("completion/"+name, func(t *testing.T) {
			spoiledItem.set(testCase.spoil)
			check(t, "textDocument/completion", position, testCase.reason, func() { spoiledItem.set(nil) })
		})
	}
	for name, testCase := range hovers {
		t.Run("hover/"+name, func(t *testing.T) {
			spoiledHover.set(testCase.spoil)
			check(t, "textDocument/hover", position, testCase.reason, func() { spoiledHover.set(nil) })
		})
	}
	for name, testCase := range actions {
		t.Run("code action/"+name, func(t *testing.T) {
			spoiledAction.set(testCase.spoil)
			check(t, "textDocument/codeAction", codeActionParams(wolfURI, selected, nil), testCase.reason, func() { spoiledAction.set(nil) })
		})
	}
	require.NoError(t, session.End())
	for _, message := range session.Received() {
		if message.Error != nil {
			assert.Empty(t, message.Result, "a failed request must not return partial results")
		}
	}
	assert.Contains(t, log.text.String(), `contributor "world" failed to contribute completion: item 1 has no label`)
	assert.Contains(t, log.text.String(), `contributor "world" failed to contribute code actions: action 1 has no title`)
}

func TestAContributorFailureFailsOnlyTheAffectedWork(t *testing.T) {
	for _, how := range []string{"panic", "error"} {
		t.Run(how, func(t *testing.T) {
			var behavior switchable
			misbehave := func(document lsp.Document) error {
				if document.URI != wolfURI || behavior.current() != "fail" {
					return nil
				}
				if how == "panic" {
					panic("boom")
				}
				return errors.New("no luck")
			}
			fragile := marker("fragile", "local")
			steady := fragile
			fragile.Diagnostics = func(ctx context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
				if err := misbehave(document); err != nil {
					return nil, err
				}
				return steady.Diagnostics(ctx, document)
			}
			fragile.Completion = func(ctx context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
				if err := misbehave(request.Document); err != nil {
					return nil, err
				}
				return steady.Completion(ctx, request)
			}
			fragile.Hover = func(ctx context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
				if err := misbehave(request.Document); err != nil {
					return nil, err
				}
				return steady.Hover(ctx, request)
			}
			fragile.CodeActions = func(ctx context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
				if err := misbehave(request.Document); err != nil {
					return nil, err
				}
				return steady.CodeActions(ctx, request)
			}
			behavior.set("fail")
			session, log := startContributing(t, lsp.Limits{}, fragile)
			source, position := cursor(t, wolfURI, "lo▮cal npc = {}\nreturn nope")
			_, bearPosition := cursor(t, bearURI, "lo▮cal npc = {}\nreturn nope")

			require.NoError(t, session.Open(wolfURI, 1, source))
			shown, err := session.Await("window/showMessage", nil)
			require.NoError(t, err)
			assert.Contains(t, string(shown), `contributor \"fragile\" failed to contribute diagnostics`)
			// Another document is diagnosed with contributions while the
			// first keeps failing.
			require.NoError(t, session.Open(bearURI, 1, source))
			published, err := session.DiagnosticsAt(bearURI, 1)
			require.NoError(t, err)
			assert.Equal(t, []string{"fragile.marked", "unknown-global"}, diagnosticCodes(t, published))

			requests := map[string]func(uri string, position map[string]any) any{
				"textDocument/completion": func(_ string, position map[string]any) any { return position },
				"textDocument/hover":      func(_ string, position map[string]any) any { return position },
				"textDocument/codeAction": func(uri string, _ map[string]any) any { return codeActionParams(uri, wholeLine(0), nil) },
			}
			for method, params := range requests {
				_, err := session.Call(method, params(wolfURI, position))
				failure := responseError(t, err)
				assert.Equal(t, int(lsp.CodeInternalError), failure.Code, method)
				assert.Contains(t, failure.Message, `contributor "fragile" failed to contribute`, method)
				_, err = session.Call(method, params(bearURI, bearPosition))
				require.NoError(t, err, method)
			}
			// Signature help has no contributors and is not affected.
			_, err = session.Call("textDocument/signatureHelp", position)
			require.NoError(t, err)

			behavior.set("work")
			for method, params := range requests {
				_, err := session.Call(method, params(wolfURI, position))
				require.NoError(t, err, method)
			}
			require.NoError(t, session.Change(wolfURI, 2, source))
			published, err = session.DiagnosticsAt(wolfURI, 2)
			require.NoError(t, err)
			assert.Equal(t, []string{"fragile.marked", "unknown-global"}, diagnosticCodes(t, published))

			require.NoError(t, session.End())
			assert.Len(t, publications(t, session.Received(), wolfURI), 1, "the failed pass published nothing")
			if how == "panic" {
				assert.Contains(t, log.String(), `contributor "fragile" failed to contribute diagnostics: it panicked: boom`)
				assert.Contains(t, log.String(), `contributor "fragile" failed to contribute hover: it panicked: boom`)
			} else {
				assert.Contains(t, log.String(), `contributor "fragile" failed to contribute completion: no luck`)
			}
		})
	}
}

func TestCancelingARequestEndsTheContextOfItsContributor(t *testing.T) {
	for _, method := range []string{"textDocument/completion", "textDocument/hover", "textDocument/codeAction"} {
		t.Run(method, func(t *testing.T) {
			started := make(chan struct{}, 1)
			var block atomic.Bool
			var canceled atomic.Int32
			block.Store(true)
			wait := func(ctx context.Context) error {
				if !block.Load() {
					return nil
				}
				started <- struct{}{}
				<-ctx.Done()
				canceled.Add(1)
				return nil
			}
			slow := marker("slow", "local")
			quick := slow
			slow.Completion = func(ctx context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
				if err := wait(ctx); err != nil {
					return nil, err
				}
				return quick.Completion(ctx, request)
			}
			slow.Hover = func(ctx context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
				if err := wait(ctx); err != nil {
					return nil, err
				}
				return quick.Hover(ctx, request)
			}
			slow.CodeActions = func(ctx context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
				if err := wait(ctx); err != nil {
					return nil, err
				}
				return quick.CodeActions(ctx, request)
			}
			var afterCancel atomic.Int32
			later := lsp.Contributor{Name: "later", Completion: func(context.Context, lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
				afterCancel.Add(1)
				return nil, nil
			}}
			// One worker: the next request is only answered if the canceled
			// contributor gave the worker back.
			session, _ := startContributing(t, lsp.Limits{MaxWorkers: 1}, slow, later)
			source, position := cursor(t, wolfURI, "lo▮cal npc = {}\nreturn npc")
			require.NoError(t, session.Open(wolfURI, 1, source))
			var params any = position
			if method == "textDocument/codeAction" {
				params = codeActionParams(wolfURI, wholeLine(0), nil)
			}

			pending, err := session.Request(method, params)
			require.NoError(t, err)
			<-started
			require.NoError(t, session.Cancel(pending))
			_, err = pending.Await()
			assert.Equal(t, int(lsp.CodeRequestCancelled), responseError(t, err).Code)

			block.Store(false)
			result, err := session.Call(method, params)
			require.NoError(t, err)
			assert.Contains(t, string(result), "slow")
			require.NoError(t, session.End())
			assert.EqualValues(t, 1, canceled.Load(), "the contributor saw its context end")
			if method == "textDocument/completion" {
				assert.EqualValues(t, 1, afterCancel.Load(), "no later contributor is called for a canceled request")
			}
			assertOneResponseEach(t, session.Received())
		})
	}
}

func TestAnEditEndsTheContextOfADiagnosticPass(t *testing.T) {
	for _, how := range []string{"edit", "context", "close"} {
		t.Run(how, func(t *testing.T) {
			started := make(chan struct{}, 1)
			var canceled atomic.Int32
			steady := marker("slow", "local")
			var passes atomic.Int32
			slow := lsp.Contributor{Name: "slow", Diagnostics: func(ctx context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
				if passes.Add(1) == 1 {
					started <- struct{}{}
					<-ctx.Done()
					canceled.Add(1)
					// What a contributor returns after its context ended is
					// discarded, valid or not.
					return []analysis.Diagnostic{{Code: "not-namespaced"}}, nil
				}
				return steady.Diagnostics(ctx, document)
			}}
			session, log := startContributing(t, lsp.Limits{}, slow)
			require.NoError(t, session.Open(wolfURI, 1, clean))
			<-started
			switch how {
			case "edit":
				require.NoError(t, session.Change(wolfURI, 2, clean))
				published, err := session.DiagnosticsAt(wolfURI, 2)
				require.NoError(t, err)
				assert.Equal(t, []string{"slow.marked"}, diagnosticCodes(t, published))
			case "context":
				require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
				published, err := session.DiagnosticsAt(wolfURI, 1)
				require.NoError(t, err)
				assert.Equal(t, []string{"slow.marked"}, diagnosticCodes(t, published))
			case "close":
				require.NoError(t, session.CloseDocument(wolfURI))
				published, err := session.Diagnostics(wolfURI)
				require.NoError(t, err)
				assert.Nil(t, published.Version)
				assert.Empty(t, published.Diagnostics)
			}
			require.NoError(t, session.End())
			assert.EqualValues(t, 1, canceled.Load())
			assert.Len(t, publications(t, session.Received(), wolfURI), 1, "the superseded pass published nothing")
			for _, message := range session.Received() {
				assert.NotEqual(t, "window/showMessage", message.Method, "a superseded pass is not a failure")
			}
			assert.NotContains(t, log.String(), "not-namespaced")
		})
	}
}

func TestEndingTheSessionEndsEveryContributorContext(t *testing.T) {
	started := make(chan string, 2)
	var canceled atomic.Int32
	wait := func(ctx context.Context, work string) {
		started <- work
		<-ctx.Done()
		canceled.Add(1)
	}
	slow := lsp.Contributor{
		Name: "slow",
		Diagnostics: func(ctx context.Context, _ lsp.Document) ([]analysis.Diagnostic, error) {
			wait(ctx, "diagnostics")
			return nil, nil
		},
		Hover: func(ctx context.Context, _ lsp.HoverRequest) (*analysis.Hover, error) {
			wait(ctx, "hover")
			return nil, nil
		},
	}
	session, _ := startContributing(t, lsp.Limits{}, slow)
	source, position := cursor(t, wolfURI, "lo▮cal npc = {}\nreturn npc")
	require.NoError(t, session.Open(wolfURI, 1, source))
	_, err := session.Request("textDocument/hover", position)
	require.NoError(t, err)
	<-started
	<-started
	require.ErrorIs(t, session.Abort(), context.Canceled)
	assert.EqualValues(t, 2, canceled.Load(), "Serve returned only after both callbacks did")
}

func TestContributedResultsStayWithinTheLimits(t *testing.T) {
	many := func(name string, count int) lsp.Contributor {
		return lsp.Contributor{
			Name: name,
			Diagnostics: func(_ context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
				diagnostics := make([]analysis.Diagnostic, count)
				for index := range diagnostics {
					diagnostics[index] = analysis.Diagnostic{
						Range: tokenRanges(document, "return")[0], Severity: analysis.SeverityInformation,
						Code: analysis.DiagnosticCode(fmt.Sprintf("%s.finding-%02d", name, index)), Message: "found",
					}
				}
				return diagnostics, nil
			},
			Completion: func(_ context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
				items := make([]analysis.CompletionItem, count)
				for index := range items {
					label := fmt.Sprintf("%s_%02d", name, index)
					items[index] = analysis.CompletionItem{
						Label: label, Kind: analysis.CompletionKindConstant, InsertTextFormat: analysis.InsertTextPlain,
						TextEdit: analysis.TextEdit{Range: request.Replace, NewText: label},
					}
				}
				return items, nil
			},
			Hover: func(_ context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
				position, err := request.Document.View.Syntax().SourceMap().OffsetToPosition(request.Offset)
				if err != nil {
					return nil, err
				}
				return &analysis.Hover{
					Contents: analysis.MarkupContent{Kind: request.Options.ContentFormat, Value: strings.Repeat("long ", count*100)},
					Range:    analysis.Range{Start: position, End: position},
				}, nil
			},
		}
	}
	marked := "local npc = {}\nnpc.▮\nreturn npc"
	source, position := cursor(t, wolfURI, marked)
	open := func(t *testing.T, limits lsp.Limits) *lsptest.Session {
		session, _ := startContributing(t, limits, many("first", 4), many("second", 4))
		require.NoError(t, session.Open(wolfURI, 1, source))
		return session
	}

	t.Run("completion items", func(t *testing.T) {
		result, err := open(t, lsp.Limits{MaxCompletionItems: 6}).Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Equal(t, []string{"first_00", "first_01", "first_02", "first_03", "second_00", "second_01"}, completionLabels(t, result))
		assert.Equal(t, "true", string(mustField(t, result, "isIncomplete")))

		result, err = open(t, lsp.Limits{MaxCompletionItems: 8}).Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Len(t, completionLabels(t, result), 8)
		assert.Equal(t, "false", string(mustField(t, result, "isIncomplete")), "a list of exactly the limit is whole")
	})

	t.Run("built-in completion items are kept first", func(t *testing.T) {
		member, memberPosition := cursor(t, wolfURI, optionHook("ctx.player.▮"))
		for limit, labels := range map[int][]string{1: {"bag"}, 3: {"bag", "first_00", "first_01"}} {
			session, _ := startContributing(t, lsp.Limits{MaxCompletionItems: limit}, many("first", 4))
			require.NoError(t, session.Open(wolfURI, 1, member))
			result, err := session.Call("textDocument/completion", memberPosition)
			require.NoError(t, err)
			assert.Equal(t, labels, completionLabels(t, result))
			assert.Equal(t, "true", string(mustField(t, result, "isIncomplete")))
		}
	})

	t.Run("completion bytes", func(t *testing.T) {
		whole, err := open(t, lsp.Limits{}).Call("textDocument/completion", position)
		require.NoError(t, err)
		require.Len(t, completionLabels(t, whole), 8)
		result, err := open(t, lsp.Limits{MaxResultBytes: len(whole) - 1}).Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Equal(t, []string{"first_00", "first_01", "first_02", "first_03"}, completionLabels(t, result))
		assert.Equal(t, "true", string(mustField(t, result, "isIncomplete")))
	})

	t.Run("diagnostics", func(t *testing.T) {
		published, err := open(t, lsp.Limits{MaxDiagnostics: 5}).DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		codes := diagnosticCodes(t, published)
		require.Len(t, codes, 5)
		assert.Equal(t, "analysis-limit", codes[0])
		assert.JSONEq(t, `{"limit": "diagnostics", "maximum": 5}`, string(mustField(t, published.Diagnostics[0], "data")))
	})

	t.Run("hover bytes", func(t *testing.T) {
		_, err := open(t, lsp.Limits{MaxResultBytes: 2000}).Call("textDocument/hover", position)
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
		assert.JSONEq(t, `{"limit": "result-bytes", "maximum": 2000}`, string(failure.Data))
	})
}

func TestContributorsAreNotAskedAboutTextOverTheLimit(t *testing.T) {
	var calls atomic.Int32
	counted := func() { calls.Add(1) }
	counting := lsp.Contributor{
		Name: "counting",
		Diagnostics: func(context.Context, lsp.Document) ([]analysis.Diagnostic, error) {
			counted()
			return nil, nil
		},
		Completion: func(context.Context, lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
			counted()
			return nil, nil
		},
		Hover: func(context.Context, lsp.HoverRequest) (*analysis.Hover, error) {
			counted()
			return nil, nil
		},
		CodeActions: func(context.Context, lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
			counted()
			return nil, nil
		},
	}
	session, _ := startContributing(t, lsp.Limits{MaxSourceBytes: 16}, counting)
	require.NoError(t, session.Open(wolfURI, 1, "local npc = {}\nreturn npc"))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"source-limit"}, diagnosticCodes(t, published))
	for method, params := range map[string]any{
		"textDocument/completion": lsptest.Position(wolfURI, 0, 0),
		"textDocument/hover":      lsptest.Position(wolfURI, 0, 0),
		"textDocument/codeAction": codeActionParams(wolfURI, wholeLine(0), nil),
	} {
		result, err := session.Call(method, params)
		require.NoError(t, err, method)
		assert.Equal(t, "null", string(result), method)
	}
	assert.Zero(t, calls.Load())
}

func TestCodeActionRequestsAreValidatedAndFiltered(t *testing.T) {
	var seen atomic.Value
	world := lsp.Contributor{Name: "world", CodeActions: func(_ context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
		seen.Store(request)
		// A provider that changes the request does not change what the
		// next one sees.
		if len(request.Only) > 0 {
			request.Only[0] = "changed"
		}
		for _, diagnostic := range request.Diagnostics {
			copy(diagnostic.Data.(json.RawMessage), `{"name":"xyz"}`)
		}
		edit := []analysis.TextEdit{{Range: request.Range, NewText: "x"}}
		return []lsp.CodeAction{
			{Title: "fix", Kind: lsp.CodeActionQuickFix, IsPreferred: true, Edits: edit},
			{Title: "fix deeply", Kind: "quickfix.deep", Edits: edit},
			{Title: "rewrite", Kind: lsp.CodeActionRefactor, Edits: edit},
			{Title: "declare", Command: &lsp.Command{Title: "Declare", Command: "world.declare", Arguments: []any{"wolf", 2}}},
			{Title: "quickfixes are not prefixes", Kind: "quickfixes", Edits: edit},
		}, nil
	}}
	var second atomic.Value
	other := lsp.Contributor{Name: "other", CodeActions: func(_ context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
		second.Store(request)
		return nil, nil
	}}
	session, _ := startContributing(t, lsp.Limits{}, world, other)
	require.NoError(t, session.Open(wolfURI, 1, "local npc = {}\r\nreturn npc"))

	sent := []json.RawMessage{
		json.RawMessage(`{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":9}},"severity":2,"code":"world.name","source":"world","message":"named","data":{"name":"npc"}}`),
		json.RawMessage(`{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":5}},"severity":1,"code":7,"source":"another server","message":"numbered"}`),
		json.RawMessage(`{"range":{"start":{"line":40,"character":0},"end":{"line":40,"character":5}},"code":"world.stale","message":"outside the text"}`),
		json.RawMessage(`{"code":"world.nowhere","message":"no range"}`),
		json.RawMessage(`{"range":{"end":{"line":0,"character":5}},"code":"world.endless","message":"no start"}`),
		json.RawMessage(`{"range":{"start":{"line":0},"end":{"line":0,"character":5}},"code":"world.half","message":"no character"}`),
		json.RawMessage(`"not a diagnostic"`),
	}
	result, err := session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(0), sent))
	require.NoError(t, err)
	assert.Equal(t, []string{"fix", "fix deeply", "rewrite", "declare", "quickfixes are not prefixes"}, actionTitles(t, result))
	var actions []json.RawMessage
	require.NoError(t, json.Unmarshal(result, &actions))
	assert.JSONEq(t, `{
		"title": "fix", "kind": "quickfix", "isPreferred": true,
		"edit": {"changes": {"`+wolfURI+`": [{"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 14}}, "newText": "x"}]}}
	}`, string(actions[0]))
	assert.JSONEq(t, `{"title": "declare", "command": {"title": "Declare", "command": "world.declare", "arguments": ["wolf", 2]}}`, string(actions[3]))

	request := seen.Load().(lsp.CodeActionRequest)
	assert.Equal(t, wolfURI, request.Document.URI)
	assert.Equal(t, 1, request.Document.Version)
	assert.Equal(t, analysis.Span{Start: 0, End: 14}, request.Span, "a character past the end of the line is the end of the line")
	assert.Equal(t, analysis.Range{End: analysis.Position{Character: 14}}, request.Range)
	assert.Empty(t, request.Only)
	// The first provider overwrote the data of its copy, and the second
	// still got what the client sent.
	later := second.Load().(lsp.CodeActionRequest)
	require.Len(t, request.Diagnostics, 1, "only a diagnostic this server can have published is passed on")
	assert.JSONEq(t, `{"name":"xyz"}`, string(request.Diagnostics[0].Data.(json.RawMessage)))
	require.Len(t, later.Diagnostics, 1)
	assert.Equal(t, analysis.Diagnostic{
		Range:    analysis.Range{Start: analysis.Position{Character: 6}, End: analysis.Position{Character: 9}},
		Severity: analysis.SeverityWarning, Code: "world.name", Source: "world", Message: "named",
		Data: json.RawMessage(`{"name":"npc"}`), Span: analysis.Span{Start: 6, End: 9},
	}, later.Diagnostics[0])

	result, err = session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(0), nil, "quickfix", "source"))
	require.NoError(t, err)
	assert.Equal(t, []string{"fix", "fix deeply"}, actionTitles(t, result), "a kind matches itself and what is nested under it")
	assert.Equal(t, []lsp.CodeActionKind{"quickfix", "source"}, second.Load().(lsp.CodeActionRequest).Only)

	for name, params := range map[string]any{
		"no range":       map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "context": map[string]any{}},
		"half a range":   map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "range": map[string]any{"start": map[string]any{"line": 0, "character": 0}}},
		"no document":    map[string]any{"range": wholeLine(0)},
		"not open":       codeActionParams(bearURI, wholeLine(0), nil),
		"line outside":   codeActionParams(wolfURI, wholeLine(7), nil),
		"backwards":      codeActionParams(wolfURI, map[string]any{"start": map[string]any{"line": 1, "character": 0}, "end": map[string]any{"line": 0, "character": 0}}, nil),
		"mistyped range": map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "range": "everything"},
	} {
		_, err := session.Call("textDocument/codeAction", params)
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, name)
	}
}

// The same inputs yield the same bytes whatever the scheduling: every
// worker of a busy session and every later session answer alike.
func TestContributedResultsAreDeterministic(t *testing.T) {
	marked := optionHook("ctx.player.bag:ta▮ke(items.pelte, 1)\nreturn pages.thanks")
	source, position := cursor(t, wolfURI, marked)
	requests := map[string]any{
		"textDocument/completion": position,
		"textDocument/hover":      position,
		"textDocument/codeAction": codeActionParams(wolfURI, wholeLine(2), nil),
	}
	run := func(t *testing.T, workers int) map[string]string {
		session, _ := startContributing(t, lsp.Limits{MaxWorkers: workers}, marker("zeta", "take"), marker("alpha", "take"), marker("mid", "pelte"))
		require.NoError(t, session.Open(wolfURI, 1, source))
		published, err := session.DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		results := map[string]string{"diagnostics": strings.Join(rawStrings(published.Diagnostics), "\n")}
		type sent struct {
			method  string
			pending *lsptest.Pending
		}
		var waiting []sent
		for range 8 {
			for method, params := range requests {
				pending, err := session.Request(method, params)
				require.NoError(t, err)
				waiting = append(waiting, sent{method, pending})
			}
		}
		for _, request := range waiting {
			result, err := request.pending.Await()
			require.NoError(t, err)
			if previous, seen := results[request.method]; seen {
				assert.Equal(t, previous, string(result), request.method)
			}
			results[request.method] = string(result)
		}
		require.NoError(t, session.End())
		return results
	}
	expected := run(t, 1)
	require.Len(t, expected, 4)
	for _, workers := range []int{1, 4, 16} {
		assert.Equal(t, expected, run(t, workers))
	}
}
