package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// applyWorkspaceEdit applies the edits of a rename to the view's source.
func applyWorkspaceEdit(t testing.TB, view *SemanticView, edits []TextEdit) string {
	t.Helper()
	source := view.Syntax().Source()
	var builder strings.Builder
	copied := 0
	for _, edit := range edits {
		span, err := view.Syntax().SourceMap().RangeToSpan(edit.Range)
		require.NoError(t, err)
		require.GreaterOrEqual(t, span.Start, copied, "edits are ordered and do not overlap")
		builder.WriteString(source[copied:span.Start])
		builder.WriteString(edit.NewText)
		copied = span.End
	}
	builder.WriteString(source[copied:])
	return builder.String()
}

func renameAt(t testing.TB, context *ValidatedContext, marked, newName string) (string, error) {
	t.Helper()
	view, offset := analyzeSource(t, context, marked)
	require.GreaterOrEqual(t, offset, 0, "source has no cursor marker")
	edit, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: newName})
	if err != nil {
		assert.Nil(t, edit)
		return "", err
	}
	require.NotNil(t, edit)
	require.Len(t, edit.Changes, 1)
	require.Empty(t, edit.DocumentChanges)
	return applyWorkspaceEdit(t, view, edit.Changes[scriptURI]), nil
}

func TestRenameEditsOneBindingOnly(t *testing.T) {
	renamed, err := renameAt(t, mustDefaultContext(t), strings.Replace(shadowed, "count = count + add", "co▮unt = count + add", 1), "total")
	require.NoError(t, err)
	// The parameter, the inner local, the field, the string and the comment
	// of the same spelling keep their text.
	assert.Equal(t, `local total = 1 -- count in a comment
local text = "count"
local function add(count)
  count = count + 1
  return count
end
do
  local count <const> = add(total)
  print(count, text.count)
end
total = total + add(total)
return total`, renamed)

	// The shadowing local, renamed from its declaration, keeps its
	// attribute and leaves the shadowed one alone.
	renamed, err = renameAt(t, mustDefaultContext(t), strings.Replace(shadowed, "local count <const>", "local ▮count <const>", 1), "sum")
	require.NoError(t, err)
	assert.Contains(t, renamed, "  local sum <const> = add(count)\n  print(sum, text.count)\n")
	assert.Equal(t, 2, strings.Count(renamed, "sum"))

	// A parameter.
	renamed, err = renameAt(t, mustDefaultContext(t), strings.Replace(shadowed, "add(count)\n  count", "add(▮count)\n  count", 1), "value")
	require.NoError(t, err)
	assert.Contains(t, renamed, "local function add(value)\n  value = value + 1\n  return value\nend")
	assert.Equal(t, 4, strings.Count(renamed, "value"))
}

func TestRenameReachesUpvaluesAndNonBMPText(t *testing.T) {
	marked := "local total = 0 local clef = \"𝄞\" local function add(amount)\r\n  return function() total = to▮tal + amount end\r\nend"
	view, offset := analyzeSource(t, mustDefaultContext(t), marked)
	version := 7
	edit, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "sum", DocumentVersion: &version})
	require.NoError(t, err)
	require.Empty(t, edit.Changes)
	encoded, err := json.Marshal(edit)
	require.NoError(t, err)
	assert.JSONEq(t, `{"documentChanges":[{"textDocument":{"uri":"uzirworld-script:/wolf-hunt","version":7},"edits":[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"sum"},
		{"range":{"start":{"line":1,"character":20},"end":{"line":1,"character":25}},"newText":"sum"},
		{"range":{"start":{"line":1,"character":28},"end":{"line":1,"character":33}},"newText":"sum"}
	]}]}`, string(encoded))
	assert.Equal(t, "local sum = 0 local clef = \"𝄞\" local function add(amount)\r\n  return function() sum = sum + amount end\r\nend",
		applyWorkspaceEdit(t, view, edit.DocumentChanges[0].Edits))

	unversioned, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "sum"})
	require.NoError(t, err)
	encoded, err = json.Marshal(unversioned)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `{"changes":{"uzirworld-script:/wolf-hunt":[{"range"`)
}

func TestRenameRejectsWhatIsNotALocal(t *testing.T) {
	for name, marked := range map[string]string{
		"a host global":     optionHook("return pa▮ges.thanks"),
		"a symbol":          optionHook("return pages.tha▮nks"),
		"a host member":     optionHook("return ctx.pla▮yer"),
		"a builtin":         optionHook("return ma▮th.pi"),
		"a script global":   "counter = 1\nreturn cou▮nter",
		"an unknown name":   "return mys▮tery",
		"a table field":     "local npc = { size = 1 }\nreturn npc.si▮ze",
		"a local attribute": "local count <co▮nst> = 1",
		"an entry name":     "local npc = {}\nfunction npc.on_no▮tice(ctx) end\nreturn npc",
		"an implicit self":  "local npc = {}\nfunction npc:tick() return se▮lf end",
		"a keyword":         "ret▮urn 1",
		"a string":          "local count = 1\nreturn \"cou▮nt\"",
		"a comment":         "local count = 1 -- cou▮nt\nreturn count",
		"white space":       "local count = 1\n▮\nreturn count",
		"a label":           "::cou▮nt::\ngoto count",
	} {
		view, offset := analyzeSource(t, exampleContext(t), marked)
		prepared, err := view.PrepareRename(offset)
		require.NoError(t, err, name)
		assert.Nil(t, prepared, name)

		_, err = view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "renamed"})
		require.ErrorIs(t, err, ErrRenameRejected, name)
	}
}

func TestRenameRejectsInvalidNames(t *testing.T) {
	marked := "local count = 1\nreturn cou▮nt"
	for _, newName := range []string{
		"", " ", "1st", "two words", "a.b", "a-b", "with\nline", "count ", " count", "end", "nil", "function",
		"--x", "\"quoted\"", "naïve", "x--", "a,b", "...", "[[x]]",
	} {
		_, err := renameAt(t, mustDefaultContext(t), marked, newName)
		require.ErrorIs(t, err, ErrRenameRejected, "%q", newName)
	}
	for _, newName := range []string{"_", "_count2", "Count", "global"} {
		renamed, err := renameAt(t, mustDefaultContext(t), marked, newName)
		require.NoError(t, err, newName)
		assert.Equal(t, "local "+newName+" = 1\nreturn "+newName, renamed)
	}

	// "global" is a reserved word where the profile reserves it.
	profile, err := ValidateProfile(Profile{SchemaVersion: 1, Compile: ProfileCompile{ReservedGlobal: true}})
	require.NoError(t, err)
	reserved, err := profile.ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	snapshot, err := ParseSyntax([]byte("local count = 1\nreturn count"), SyntaxOptions{ReservedGlobal: true})
	require.NoError(t, err)
	view, err := Analyze(snapshot, reserved, SemanticOptions{})
	require.NoError(t, err)
	_, err = view.Rename(6, RenameOptions{URI: scriptURI, NewName: "global"})
	require.ErrorIs(t, err, ErrRenameRejected)
	assert.Contains(t, err.Error(), "reserved word")
}

func TestRenameRejectsCapture(t *testing.T) {
	for name, testCase := range map[string]struct{ marked, newName string }{
		"a later local of the new name captures a reference": {
			"local first = 1\nlocal second = 2\nreturn fir▮st + second", "second"},
		"an inner local of the new name captures a reference": {
			"local outer = 1\ndo\n  local inner = 2\n  print(ou▮ter, inner)\nend", "inner"},
		"a parameter of the new name captures an upvalue": {
			"local total = 0\nlocal function add(amount) return to▮tal + amount end", "amount"},
		"the renamed local captures a reference to an outer local": {
			"local outer = 1\ndo\n  local in▮ner = 2\n  print(outer, inner)\nend", "outer"},
		"the renamed local captures a global": {
			"local count = 1\nprint(cou▮nt, limit)", "limit"},
		"the renamed local captures a builtin": {
			"local count = 1\nreturn math.floor(cou▮nt)", "math"},
		"the renamed parameter captures a host global": {
			optionHook("return items.pelt, op▮tion"), "items"},
		"the renamed loop variable captures an upvalue": {
			"local total = 0\nfor in▮dex = 1, 3 do total = total + index end", "total"},
		"the renamed local captures an assignment to a global": {
			"local count = 1\ncounter = cou▮nt", "counter"},
	} {
		_, err := renameAt(t, exampleContext(t), testCase.marked, testCase.newName)
		require.ErrorIs(t, err, ErrRenameRejected, name)
		assert.Contains(t, err.Error(), "would change what the name at line", name)
	}

	// Shadowing that changes no binding is not capture.
	for name, testCase := range map[string]struct{ marked, newName, expected string }{
		"an unused outer local of the new name": {
			"local outer = 1\ndo\n  local in▮ner = 2\n  print(inner)\nend", "outer",
			"local outer = 1\ndo\n  local outer = 2\n  print(outer)\nend"},
		"a sibling scope declares the new name": {
			"do local first = 1 print(fir▮st) end\ndo local second = 2 print(second) end", "second",
			"do local second = 1 print(second) end\ndo local second = 2 print(second) end"},
		"a field of the new name": {
			"local count = 1\nlocal box = { limit = cou▮nt }\nreturn box.limit", "limit",
			"local limit = 1\nlocal box = { limit = limit }\nreturn box.limit"},
		"its own initializer reads the outer name": {
			"local limit = 1\ndo\n  local co▮unt = limit\nend", "limit",
			"local limit = 1\ndo\n  local limit = limit\nend"},
	} {
		renamed, err := renameAt(t, mustDefaultContext(t), testCase.marked, testCase.newName)
		require.NoError(t, err, name)
		assert.Equal(t, testCase.expected, renamed, name)
	}
}

func TestRenameToTheSameNameChangesNothing(t *testing.T) {
	view, offset := analyzeSource(t, mustDefaultContext(t), "local count = 1\nreturn cou▮nt")
	edit, err := view.Rename(offset, RenameOptions{URI: scriptURI, NewName: "count"})
	require.NoError(t, err)
	assert.Nil(t, edit)
	encoded, err := json.Marshal(edit)
	require.NoError(t, err)
	assert.Equal(t, "null", string(encoded))
}

func TestRenameRefusesWhenNotEveryUseIsKnown(t *testing.T) {
	// Past the depth limit the parser reads the rest of a construct as
	// loose statements, so names there are not reliably resolved.
	snapshot, err := ParseSyntax([]byte("local count = 1\nreturn ((((count))))"), SyntaxOptions{MaxDepth: 3})
	require.NoError(t, err)
	require.True(t, snapshot.DepthLimitExceeded())
	view, err := Analyze(snapshot, mustDefaultContext(t), SemanticOptions{})
	require.NoError(t, err)
	prepared, err := view.PrepareRename(6)
	require.NoError(t, err)
	assert.Nil(t, prepared)
	_, err = view.Rename(6, RenameOptions{URI: scriptURI, NewName: "total"})
	require.ErrorIs(t, err, ErrRenameRejected)
	assert.Contains(t, err.Error(), "deeper than 3 syntax levels")
	edit, err := view.Rename(6, RenameOptions{URI: scriptURI, NewName: "count"})
	require.NoError(t, err)
	assert.Nil(t, edit)

	// Locals are resolved without regard to global declarations, so a name
	// one of them declares is not renamed from or to.
	_, err = renameAt(t, mustDefaultContext(t), "local co▮unt = 1\nglobal count\nreturn count", "total")
	require.ErrorIs(t, err, ErrRenameRejected)
	assert.Contains(t, err.Error(), "declared global")
	_, err = renameAt(t, mustDefaultContext(t), "local co▮unt = 1\nglobal function total() end\nreturn count", "total")
	require.ErrorIs(t, err, ErrRenameRejected)

	// Incomplete source whose names are all resolved is renamed.
	renamed, err := renameAt(t, mustDefaultContext(t), "local co▮unt = 1\nif ) count then\nlocal function add(\nreturn count +", "total")
	require.NoError(t, err)
	assert.Equal(t, "local total = 1\nif ) total then\nlocal function add(\nreturn total +", renamed)
}

func TestRenameIsDeterministic(t *testing.T) {
	marked := strings.Replace(shadowed, "count = count + add", "co▮unt = count + add", 1)
	first, offset := analyzeSource(t, mustDefaultContext(t), marked)
	second, _ := analyzeSource(t, mustDefaultContext(t), marked)
	one, err := first.Rename(offset, RenameOptions{URI: scriptURI, NewName: "total"})
	require.NoError(t, err)
	two, err := second.Rename(offset, RenameOptions{URI: scriptURI, NewName: "total"})
	require.NoError(t, err)
	assert.Equal(t, one, two)

	// A rejected rename leaves the view answering as before.
	_, err = first.Rename(offset, RenameOptions{URI: scriptURI, NewName: "add"})
	require.ErrorIs(t, err, ErrRenameRejected)
	three, err := first.Rename(offset, RenameOptions{URI: scriptURI, NewName: "total"})
	require.NoError(t, err)
	assert.Equal(t, one, three)
}

// A global is read through the _ENV in scope, which no name in the source
// shows, so a local cannot become or stop being the environment.
func TestRenameRejectsChangingTheEnvironment(t *testing.T) {
	for _, testCase := range []struct{ marked, newName string }{
		{"local e▮nv = {math = {pi = 0}}\nreturn math.pi", "_ENV"},
		{"local _E▮NV = {math = {pi = 0}}\nreturn math.pi", "env"},
		{"local function scoped(_ENV)\n  return math.pi, _E▮NV\nend\nreturn scoped", "environment"},
	} {
		view, offset := analyzeSource(t, exampleContext(t), testCase.marked)
		edit, err := view.Rename(offset, RenameOptions{URI: "script:/a", NewName: testCase.newName})
		require.ErrorIs(t, err, ErrRenameRejected, testCase.marked)
		require.ErrorContains(t, err, "would change the environment globals are read from")
		assert.Nil(t, edit)
	}
}

// A rename never produces a document over the limit its own was analyzed
// under, and never parses one to find out.
func TestRenameRejectsADocumentOverTheSourceLimit(t *testing.T) {
	source := "local x=1;return x"
	analyze := func(limit int) *SemanticView {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{MaxSourceBytes: limit})
		require.NoError(t, err)
		view, err := Analyze(snapshot, exampleContext(t), SemanticOptions{})
		require.NoError(t, err)
		return view
	}
	offset := strings.Index(source, "x")

	edit, err := analyze(20).Rename(offset, RenameOptions{URI: "script:/a", NewName: "total"})
	require.ErrorIs(t, err, ErrRenameRejected)
	require.ErrorContains(t, err, "the renamed document would be 26 bytes, over the limit of 20 bytes")
	assert.Nil(t, edit)

	// Exactly at the limit still fits, and a shorter name always does.
	edit, err = analyze(20).Rename(offset, RenameOptions{URI: "script:/a", NewName: "xy"})
	require.NoError(t, err)
	assert.Len(t, edit.Changes["script:/a"], 2)
	edit, err = analyze(26).Rename(offset, RenameOptions{URI: "script:/a", NewName: "total"})
	require.NoError(t, err)
	assert.Len(t, edit.Changes["script:/a"], 2)

	// A profile that lowers the limit below the syntax ceiling is the one
	// that counts. The example profile allows 16384 bytes.
	padded := source + " --" + strings.Repeat("-", 16384-len(source)-3)
	snapshot, err := ParseSyntax([]byte(padded), SyntaxOptions{MaxSourceBytes: 65536})
	require.NoError(t, err)
	view, err := Analyze(snapshot, exampleContext(t), SemanticOptions{})
	require.NoError(t, err)
	edit, err = view.Rename(offset, RenameOptions{URI: "script:/a", NewName: "xy"})
	require.ErrorIs(t, err, ErrRenameRejected)
	require.ErrorContains(t, err, "the renamed document would be 16386 bytes, over the limit of 16384 bytes")
	assert.Nil(t, edit)
	edit, err = view.Rename(offset, RenameOptions{URI: "script:/a", NewName: "y"})
	require.NoError(t, err)
	assert.Len(t, edit.Changes["script:/a"], 2)
}
