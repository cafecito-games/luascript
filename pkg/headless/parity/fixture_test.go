package parity_test

import (
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/headless/parity"
	"github.com/cafecito-games/luascript/pkg/lsp"
)

const minimalDocument = `{"schema_version": 1}`

// fixtureFiles is a valid hover fixture in a directory named "case".
func fixtureFiles() fstest.MapFS {
	return fstest.MapFS{
		"case/profile.json":  {Data: []byte(minimalDocument)},
		"case/context.json":  {Data: []byte(minimalDocument)},
		"case/source.lua":    {Data: []byte("local wolf = \"🐺\"\r\nret▮urn wolf")},
		"case/case.json":     {Data: []byte(`{"schema_version":1,"query":"hover","expected":"expected.json"}`)},
		"case/expected.json": {Data: []byte("null")},
	}
}

func TestLoadDerivesTheOffsetAndThePositionFromTheMarker(t *testing.T) {
	fixture, err := parity.Load(fixtureFiles(), "case")
	require.NoError(t, err)
	assert.Equal(t, "case", fixture.Name)
	assert.Equal(t, "hover", fixture.Query.Name)
	assert.Equal(t, "local wolf = \"🐺\"\r\nreturn wolf", string(fixture.Source))
	// The emoji is four bytes and two UTF-16 code units, and CRLF is two
	// bytes that end one line.
	assert.Equal(t, strings.Index(string(fixture.Source), "urn"), fixture.Offset)
	assert.Equal(t, analysis.Position{Line: 1, Character: 3}, fixture.Position)
	assert.Equal(t, "null", string(fixture.Expected))

	// A marker on the first line counts the emoji before it in UTF-16.
	files := fixtureFiles()
	files["case/source.lua"] = &fstest.MapFile{Data: []byte("local wolf = \"🐺\" ▮")}
	fixture, err = parity.Load(files, "case")
	require.NoError(t, err)
	assert.Equal(t, 20, fixture.Offset)
	assert.Equal(t, analysis.Position{Line: 0, Character: 18}, fixture.Position)
	assert.Equal(t, len(fixture.Source), fixture.Offset)

	// A query about the whole document has no cursor.
	files["case/case.json"] = &fstest.MapFile{Data: []byte(`{"schema_version":1,"query":"diagnose","expected":"expected.json"}`)}
	files["case/source.lua"] = &fstest.MapFile{Data: []byte("return 1")}
	fixture, err = parity.Load(files, "case")
	require.NoError(t, err)
	assert.Zero(t, fixture.Offset)
	assert.Equal(t, "return 1", string(fixture.Source))
}

// The "arguments" member is an optional addition to layout version 1: a
// case without it reads as before, and one with it carries the values to
// every interface.
func TestLoadReadsTheArgumentsAQueryDeclares(t *testing.T) {
	plain, err := parity.Load(fixtureFiles(), "case")
	require.NoError(t, err)
	assert.Empty(t, plain.Arguments)
	assert.Equal(t, "luascript-fixture:/case", plain.URI())

	files := fixtureFiles()
	replace("case/case.json", `{"schema_version":1,"query":"hover","arguments":{},"expected":"expected.json"}`)(files)
	empty, err := parity.Load(files, "case")
	require.NoError(t, err)
	assert.Empty(t, empty.Arguments)

	replace("case/case.json", `{"schema_version":1,"query":"rename","arguments":{"newName":"pack"},"expected":"expected.json"}`)(files)
	replace("case/source.lua", "local wolf = 1\nreturn wo▮lf")(files)
	renamed, err := parity.Load(files, "case")
	require.NoError(t, err)
	assert.Equal(t, headless.Arguments{"newName": "pack"}, renamed.Arguments)

	var seen []string
	_, err = parity.CommandLine(func(arguments []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
		seen = arguments
		_, _ = io.WriteString(stdout, "null\n")
		return 0, nil
	}).Answer(renamed)
	require.NoError(t, err)
	require.Len(t, seen, 12)
	assert.Equal(t, []string{"--offset", "24", "--uri", "luascript-fixture:/case", "--new-name=pack", "-"}, seen[6:])

	answer, err := parity.Go().Answer(renamed)
	require.NoError(t, err)
	assert.Contains(t, string(answer), `{"changes":{"luascript-fixture:/case":[`)
	served, err := parity.Server(lsp.Options{}).Answer(renamed)
	require.NoError(t, err)
	assert.Equal(t, string(answer), string(served))

	// An optional argument left out and the same argument at its default
	// ask the same question.
	replace("case/case.json", `{"schema_version":1,"query":"references","expected":"expected.json"}`)(files)
	omitted, err := parity.Load(files, "case")
	require.NoError(t, err)
	replace("case/case.json", `{"schema_version":1,"query":"references","arguments":{"includeDeclaration":false},"expected":"expected.json"}`)(files)
	stated, err := parity.Load(files, "case")
	require.NoError(t, err)
	for _, asked := range []parity.Interface{parity.Go(), parity.Server(lsp.Options{})} {
		first, err := asked.Answer(omitted)
		require.NoError(t, err)
		second, err := asked.Answer(stated)
		require.NoError(t, err)
		assert.Equal(t, string(first), string(second), asked.Name())
	}
}

// A place in the source that a query takes as an argument is a marker like
// the cursor. The markers are given out in source order: to the cursor,
// then to each offset argument as declared, and the rest to a list.
func TestLoadGivesMarkersToTheArgumentsThatArePlaces(t *testing.T) {
	load := func(query, arguments, source string) *parity.Case {
		t.Helper()
		files := fixtureFiles()
		replace("case/case.json", `{"schema_version":1,"query":"`+query+`"`+arguments+`,"expected":"expected.json"}`)(files)
		replace("case/source.lua", source)(files)
		fixture, err := parity.Load(files, "case")
		require.NoError(t, err)
		return fixture
	}
	commandLine := func(fixture *parity.Case) []string {
		t.Helper()
		var seen []string
		_, err := parity.CommandLine(func(arguments []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
			seen = arguments
			_, _ = io.WriteString(stdout, "[]\n")
			return 0, nil
		}).Answer(fixture)
		require.NoError(t, err)
		return seen[6:]
	}

	// Offsets count the bytes of the source without any marker.
	selection := load("selection-ranges", "", "local wolf = \"🐺\"\r\nret▮urn wo▮lf▮")
	assert.Equal(t, "local wolf = \"🐺\"\r\nreturn wolf", string(selection.Source))
	assert.Equal(t, headless.Arguments{"positions": []int{24, 30, 32}}, selection.Arguments)
	assert.Zero(t, selection.Offset)
	assert.Equal(t, []string{"--offsets=24,30,32", "-"}, commandLine(selection))

	whole := load("inlay-hints", "", "return 1")
	assert.Empty(t, whole.Arguments)
	assert.Equal(t, []string{"-"}, commandLine(whole))
	from := load("inlay-hints", "", "return ▮1")
	assert.Equal(t, headless.Arguments{"start": 7}, from.Arguments)
	between := load("format-range", `,"arguments":{"tabSize":2,"insertSpaces":true}`, "▮return ▮1")
	assert.Equal(t, headless.Arguments{"start": 0, "end": 7, "tabSize": 2, "insertSpaces": true}, between.Arguments)
	assert.Equal(t, []string{"--start=0", "--end=7", "--insert-spaces=true", "--tab-size=2", "-"}, commandLine(between))

	typed := load("format-on-type", `,"arguments":{"ch":"\n"}`, "do\n▮")
	assert.Equal(t, 3, typed.Offset)
	assert.Equal(t, analysis.Position{Line: 1, Character: 0}, typed.Position)
	assert.Equal(t, headless.Arguments{"ch": "\n"}, typed.Arguments)
	assert.Equal(t, []string{"--offset", "3", "--ch=\n", "-"}, commandLine(typed))

	// Every interface is asked about the same places.
	for _, fixture := range []*parity.Case{selection, from, between, typed} {
		answer, err := parity.Go().Answer(fixture)
		require.NoError(t, err, fixture.Query.Name)
		served, err := parity.Server(lsp.Options{}).Answer(fixture)
		require.NoError(t, err, fixture.Query.Name)
		assert.Equal(t, string(answer), string(served), fixture.Query.Name)
		assert.NotEqual(t, "null", string(answer), fixture.Query.Name)
	}
}

func TestLoadRejectsEverythingOutsideTheLayout(t *testing.T) {
	cases := []struct {
		name   string
		change func(files fstest.MapFS)
		reason string
	}{
		{"no case.json", func(files fstest.MapFS) { delete(files, "case/case.json") }, "case.json"},
		{"no profile", func(files fstest.MapFS) { delete(files, "case/profile.json") }, "profile.json"},
		{"no context", func(files fstest.MapFS) { delete(files, "case/context.json") }, "context.json"},
		{"no source", func(files fstest.MapFS) { delete(files, "case/source.lua") }, "source.lua"},
		{"no expected result", func(files fstest.MapFS) { delete(files, "case/expected.json") }, "expected.json"},
		{"case that is not JSON", replace("case/case.json", `{"schema_version":1`), "case.json"},
		{"case with an unknown member", replace("case/case.json", `{"schema_version":1,"query":"hover","expected":"expected.json","offset":3}`), `unknown member "offset"`},
		{"case with conflicting versions", replace("case/case.json", `{"schema_version":2,"schema_version":1,"query":"hover","expected":"expected.json"}`), `member "schema_version" is given twice`},
		{"case with two queries", replace("case/case.json", `{"schema_version":1,"query":"complete","query":"hover","expected":"expected.json"}`), `member "query" is given twice`},
		{"case that is an array", replace("case/case.json", `[1]`), "the case must be a JSON object"},
		{"case with a null version", replace("case/case.json", `{"schema_version":null,"query":"hover","expected":"expected.json"}`), "are all required"},
		{"case with a text version", replace("case/case.json", `{"schema_version":"1","query":"hover","expected":"expected.json"}`), `member "schema_version"`},
		{"case followed by content", replace("case/case.json", `{"schema_version":1,"query":"hover","expected":"expected.json"} {}`), "content follows the case"},
		{"case without a version", replace("case/case.json", `{"query":"hover","expected":"expected.json"}`), "are all required"},
		{"case without a query", replace("case/case.json", `{"schema_version":1,"expected":"expected.json"}`), "are all required"},
		{"case without an expected file", replace("case/case.json", `{"schema_version":1,"query":"hover"}`), "are all required"},
		{"unsupported version", replace("case/case.json", `{"schema_version":2,"query":"hover","expected":"expected.json"}`), "schema_version 2 is not supported; this reader supports 1"},
		{"unknown query", replace("case/case.json", `{"schema_version":1,"query":"transmute","expected":"expected.json"}`), `unknown query "transmute"`},
		{"arguments for a query that takes none", replace("case/case.json", `{"schema_version":1,"query":"hover","arguments":{"newName":"x"},"expected":"expected.json"}`), `arguments: invalid input: hover takes no argument "newName"`},
		{"a missing required argument", replace("case/case.json", `{"schema_version":1,"query":"rename","expected":"expected.json"}`), `arguments: invalid input: rename needs the argument "newName"`},
		{"an argument of the wrong type", replace("case/case.json", `{"schema_version":1,"query":"rename","arguments":{"newName":3},"expected":"expected.json"}`), `argument "newName" must be a string`},
		{"an argument given twice", replace("case/case.json", `{"schema_version":1,"query":"rename","arguments":{"newName":"a","newName":"b"},"expected":"expected.json"}`), `argument "newName" is given twice`},
		{"arguments given twice", replace("case/case.json", `{"schema_version":1,"query":"rename","arguments":{"newName":"a"},"arguments":{"newName":"b"},"expected":"expected.json"}`), `member "arguments" is given twice`},
		{"arguments that are no object", replace("case/case.json", `{"schema_version":1,"query":"rename","arguments":["a"],"expected":"expected.json"}`), "the arguments must be a JSON object"},
		{"null arguments", replace("case/case.json", `{"schema_version":1,"query":"hover","arguments":null,"expected":"expected.json"}`), "the arguments must be a JSON object"},
		{"expected file in another directory", replace("case/case.json", `{"schema_version":1,"query":"hover","expected":"../expected.json"}`), "must name a file in the fixture directory"},
		{"expected file that is a directory name", replace("case/case.json", `{"schema_version":1,"query":"hover","expected":".."}`), "must name a file in the fixture directory"},
		{"empty expected name", replace("case/case.json", `{"schema_version":1,"query":"hover","expected":""}`), "must name a file in the fixture directory"},
		{"no marker", replace("case/source.lua", "return 1"), "needs exactly one ▮ marker, found 0"},
		{"two markers", replace("case/source.lua", "ret▮urn ▮1"), "needs exactly one ▮ marker, found 2"},
		{"source that is not UTF-8", replace("case/source.lua", "return \"\xff\" ▮"), analysis.ErrSourceNotUTF8.Error()},
		{"invalid profile", replace("case/profile.json", `{"schema_version": 3}`), "profile.json: profile: $.schema_version"},
		{"invalid context", replace("case/context.json", `{"schema_version": 1, "symbols": {"items": []}}`), "context.json: context: $.symbols.items"},
		{"expected result that is not JSON", replace("case/expected.json", `{"contents":`), "expected.json"},
		{"expected result with a repeated member", replace("case/expected.json", `{"contents": {"kind": "markdown", "kind": "plaintext"}}`), `member "kind" is given twice`},
		{"two expected results", replace("case/expected.json", `null null`), "content follows the JSON value"},
		{"a marker in a diagnose fixture", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"diagnose","expected":"expected.json"}`)(files)
		}, "takes no ▮ marker, found 1"},
		{"a marker in a format fixture", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"format","expected":"expected.json"}`)(files)
		}, "the format fixture takes no ▮ marker, found 1"},
		{"no marker for a list of places", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"selection-ranges","expected":"expected.json"}`)(files)
			replace("case/source.lua", "return 1")(files)
		}, `source.lua: invalid input: selection-ranges needs the argument "positions"`},
		{"more markers than a range has ends", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"inlay-hints","expected":"expected.json"}`)(files)
			replace("case/source.lua", "▮return▮ ▮1")(files)
		}, "the inlay-hints fixture takes 0 to 2 ▮ markers, found 3"},
		{"a second marker after the cursor", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"format-on-type","expected":"expected.json"}`)(files)
			replace("case/source.lua", "do\n▮\n▮")(files)
		}, "the format-on-type fixture needs exactly one ▮ marker, found 2"},
		{"no cursor for an on-type format", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"format-on-type","expected":"expected.json"}`)(files)
			replace("case/source.lua", "do\n")(files)
		}, "the format-on-type fixture needs exactly one ▮ marker, found 0"},
		{"a place given as JSON", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"inlay-hints","arguments":{"start":3},"expected":"expected.json"}`)(files)
			replace("case/source.lua", "return 1")(files)
		}, `argument "start" is a place in the source`},
		{"places given as JSON", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"selection-ranges","arguments":{"positions":[1]},"expected":"expected.json"}`)(files)
		}, `argument "positions" is a place in the source`},
		{"format options of the wrong type", func(files fstest.MapFS) {
			replace("case/case.json", `{"schema_version":1,"query":"format","arguments":{"tabSize":"2"},"expected":"expected.json"}`)(files)
			replace("case/source.lua", "return 1")(files)
		}, `argument "tabSize" must be an integer`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			files := fixtureFiles()
			testCase.change(files)
			fixture, err := parity.Load(files, "case")
			require.Error(t, err)
			assert.Nil(t, fixture)
			require.ErrorContains(t, err, "fixture case: ")
			require.ErrorContains(t, err, testCase.reason)

			_, err = parity.LoadAll(files, ".")
			require.ErrorContains(t, err, testCase.reason)
		})
	}
}

func replace(name, content string) func(files fstest.MapFS) {
	return func(files fstest.MapFS) { files[name] = &fstest.MapFile{Data: []byte(content)} }
}

func TestLoadAllOrdersFixturesByNameAndSkipsFiles(t *testing.T) {
	files := fstest.MapFS{"v1/README.md": {Data: []byte("not a fixture")}}
	for _, name := range []string{"zebra", "alpha", "middle"} {
		for path, file := range fixtureFiles() {
			files["v1/"+name+strings.TrimPrefix(path, "case")] = file
		}
	}
	cases, err := parity.LoadAll(files, "v1")
	require.NoError(t, err)
	require.Len(t, cases, 3)
	assert.Equal(t, []string{"alpha", "middle", "zebra"}, []string{cases[0].Name, cases[1].Name, cases[2].Name})

	_, err = parity.LoadAll(files, "v2")
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestPublishedFixturesAreTheCurrentLayoutVersion(t *testing.T) {
	versions, err := fs.ReadDir(parity.Published(), ".")
	require.NoError(t, err)
	var names []string
	for _, version := range versions {
		names = append(names, version.Name())
	}
	assert.Equal(t, []string{parity.PublishedVersion}, names)
}

func TestEqualComparesValuesAndKeepsArrayOrder(t *testing.T) {
	cases := []struct {
		left, right string
		equal       bool
	}{
		{`{"a": 1, "b": [1, 2]}`, "{\"b\":[1,2],\n\"a\":1}", true},
		{`[1, 2]`, `[2, 1]`, false},
		{`{"items": [{"label": "a"}, {"label": "b"}]}`, `{"items": [{"label": "b"}, {"label": "a"}]}`, false},
		{`null`, `[]`, false},
		{`[]`, `[]`, true},
		{`null`, ` null `, true},
		{`{"a": null}`, `{}`, false},
		{`1`, `1.0`, false},
		{`"é"`, `"\u00e9"`, true},
	}
	for _, testCase := range cases {
		equal, err := parity.Equal([]byte(testCase.left), []byte(testCase.right))
		require.NoError(t, err)
		assert.Equal(t, testCase.equal, equal, "%s and %s", testCase.left, testCase.right)
	}
	_, err := parity.Equal([]byte(`{"a": 1, "a": 1}`), []byte(`{"a": 1}`))
	require.ErrorContains(t, err, `member "a" is given twice`)
	_, err = parity.Equal([]byte(strings.Repeat("[", 100000)), []byte(`[]`))
	require.ErrorContains(t, err, "nests deeper than 512 levels")
	_, err = parity.Equal([]byte(`[`), []byte(`[]`))
	require.Error(t, err)
	_, err = parity.Equal([]byte(`[]`), []byte(`[] []`))
	require.Error(t, err)
}

func TestVerifyNamesEveryInterfaceThatDiffersOrFails(t *testing.T) {
	files := fixtureFiles()
	fixture, err := parity.Load(files, "case")
	require.NoError(t, err)
	require.NoError(t, parity.Verify(fixture, parity.Go()))

	replace("case/expected.json", `{"contents": "something else"}`)(files)
	stale, err := parity.Load(files, "case")
	require.NoError(t, err)
	err = parity.Verify(stale, parity.Go(), parity.CommandLine(refusing), parity.StdioServer(refusing), parity.Interface{})
	require.Error(t, err)
	require.ErrorContains(t, err, "fixture case: go: the answer differs from the expected result\n got: null\nwant: {\"contents\":\"something else\"}")
	require.ErrorContains(t, err, "fixture case: command line: hover exited with 2: refused")
	require.ErrorContains(t, err, "fixture case: stdio language server: lsp exited with 2: refused")
	require.ErrorContains(t, err, "the zero Interface answers nothing")
}

// refusing is a command line that rejects whatever it is asked.
func refusing(_ []string, _ io.Reader, _, stderr io.Writer) (int, error) {
	_, _ = io.WriteString(stderr, "refused\n")
	return 2, nil
}

// A command line gets the profile and context as files, the offset as a
// flag and the source on stdin, and a server gets the profile as a file.
func TestInterfacesPassTheFixtureToTheCommandLine(t *testing.T) {
	fixture, err := parity.Load(fixtureFiles(), "case")
	require.NoError(t, err)

	var seen []string
	var stdin string
	answer, err := parity.CommandLine(func(arguments []string, input io.Reader, stdout, _ io.Writer) (int, error) {
		seen = arguments
		source, err := io.ReadAll(input)
		stdin = string(source)
		_, _ = io.WriteString(stdout, "null\n")
		return 0, err
	}).Answer(fixture)
	require.NoError(t, err)
	assert.Equal(t, "null", string(answer))
	require.Len(t, seen, 9)
	assert.Equal(t, []string{"hover", "--json", "--profile"}, seen[:3])
	assert.Equal(t, "--context", seen[4])
	assert.Equal(t, []string{"--offset", "24", "-"}, seen[6:])
	assert.Equal(t, string(fixture.Source), stdin)

	files := fixtureFiles()
	replace("case/case.json", `{"schema_version":1,"query":"diagnose","expected":"expected.json"}`)(files)
	replace("case/source.lua", "return 1")(files)
	replace("case/expected.json", "[]")(files)
	whole, err := parity.Load(files, "case")
	require.NoError(t, err)
	_, err = parity.CommandLine(func(arguments []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
		seen = arguments
		_, _ = io.WriteString(stdout, "[]\n")
		return 0, nil
	}).Answer(whole)
	require.NoError(t, err)
	assert.NotContains(t, seen, "--offset")
	assert.Equal(t, "diagnose", seen[0])

	replace("case/case.json", `{"schema_version":1,"query":"code-actions","expected":"expected.json"}`)(files)
	replace("case/source.lua", "return ▮1")(files)
	named, err := parity.Load(files, "case")
	require.NoError(t, err)
	assert.Equal(t, "luascript-fixture:/case", named.URI())
	_, err = parity.CommandLine(func(arguments []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
		seen = arguments
		_, _ = io.WriteString(stdout, "[]\n")
		return 0, nil
	}).Answer(named)
	require.NoError(t, err)
	require.Len(t, seen, 11)
	assert.Equal(t, []string{"--offset", "7", "--uri", "luascript-fixture:/case", "-"}, seen[6:], "a result that names the document is given the fixture's URI")

	_, err = parity.StdioServer(func(arguments []string, _ io.Reader, _, _ io.Writer) (int, error) {
		seen = arguments
		return 0, nil
	}).Answer(fixture)
	require.ErrorContains(t, err, "the server sent no answer to textDocument/hover in 0 messages")
	require.Len(t, seen, 3)
	assert.Equal(t, []string{"lsp", "--profile"}, seen[:2])
}
