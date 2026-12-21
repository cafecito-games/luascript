// Package parity replays golden fixtures of the headless queries through
// every interface that answers them: the Go API, a luascript command line
// and a language server over stdio. All three sit on pkg/analysis, and the
// fixtures prove that they return the same payload.
//
// # Fixture layout
//
// A fixture is a directory of five files:
//
//	profile.json   the host profile, schema version 1
//	context.json   the document context, schema version 1
//	source.lua     the UTF-8 source
//	case.json      {"schema_version":1,"query":"complete","expected":"expected.json"}
//	expected.json  the expected result, named by case.json
//
// The query is the Name of a headless.Query. A query that declares
// arguments takes them from a fourth member of case.json, an object keyed
// by headless.Argument.Name:
//
//	{"schema_version":1,"query":"rename","arguments":{"newName":"total"},"expected":"expected.json"}
//
// The member is an optional addition to schema version 1: a case without it
// reads as it always did, a case whose query has required arguments cannot
// omit it, and a reader from before the addition rejects it as an unknown
// member rather than run the query without its arguments. A query whose
// result names the document names it by [Case.URI], which every interface
// is given. The source of a query with a
// cursor holds the marker ▮ (U+25AE) exactly once: it is removed before
// analysis, and its place is both the byte offset a command line takes and
// the position a language server takes. A query whose result names the
// document, such as code-actions, names it [Case.URI] through every
// interface. The source of any other query
// holds no marker. The expected file holds one JSON value, the raw result
// of the query: the result of the language server request, or the
// diagnostics array. Results are compared as JSON values, so whitespace and
// the order of object members do not matter and the order of every array
// does.
//
// [Published] holds the fixtures of this repository under one directory per
// layout version. A host keeps fixtures for its own profile in the same
// layout and loads them with [Load] or [LoadAll].
//
// # Replaying
//
// [Go], [CommandLine] and [StdioServer] are the three interfaces, and
// [Server] is a language server of this process. [Verify] asks each of them
// and compares every answer with the expected result. [Binary] runs a built
// command line, so the same fixtures check a luascript binary or a host
// binary that takes the same subcommands.
package parity

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
)

const (
	// SchemaVersion is the schema_version of case.json that this package
	// reads.
	SchemaVersion = 1
	// CursorMarker stands for the cursor in the source of a fixture.
	CursorMarker = "▮"
	// PublishedVersion is the directory of Published that holds the
	// fixtures of the current layout.
	PublishedVersion = "v1"

	profileFile = "profile.json"
	contextFile = "context.json"
	sourceFile  = "source.lua"
	caseFile    = "case.json"
)

//go:embed all:fixtures
var published embed.FS

// Published returns the fixtures this repository publishes. Its root holds
// one directory per layout version, and PublishedVersion names the one this
// package reads: LoadAll(Published(), PublishedVersion).
func Published() fs.FS {
	root, err := fs.Sub(published, "fixtures")
	if err != nil {
		// The embedded tree always has the directory the embed names.
		panic(err)
	}
	return root
}

// Case is one loaded fixture.
type Case struct {
	// Name is the name of the fixture's directory.
	Name string
	// Query is the query the fixture asks.
	Query headless.Query
	// Profile and Context are the two JSON documents as they were read.
	Profile []byte
	Context []byte
	// Source is the source without the cursor marker.
	Source []byte
	// Offset is the byte offset the marker stood at, and Position the same
	// place in zero-based lines and UTF-16 code units. Both are zero for a
	// query without a cursor.
	Offset   int
	Position analysis.Position
	// Arguments are the values of the arguments the query declares, from
	// the "arguments" member of case.json. It is empty for a case without
	// that member.
	Arguments headless.Arguments
	// Expected is the expected result as the fixture holds it.
	Expected json.RawMessage
}

// LoadAll loads every fixture directly under root, ordered by name. Files
// under root are not fixtures and are skipped, which leaves room for a
// README. It fails on the first directory that is not a valid fixture.
func LoadAll(fileSystem fs.FS, root string) ([]*Case, error) {
	entries, err := fs.ReadDir(fileSystem, root)
	if err != nil {
		return nil, err
	}
	var cases []*Case
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		loaded, err := Load(fileSystem, path.Join(root, entry.Name()))
		if err != nil {
			return nil, err
		}
		cases = append(cases, loaded)
	}
	return cases, nil
}

// Load loads the fixture in one directory. It rejects a case.json that
// lacks one of the three required members or holds a member the layout
// does not define, an unsupported schema version, an unknown query,
// arguments the query does not declare, lacks or declares with another
// type, an expected file outside the directory, a missing file, source
// that is not UTF-8, a marker count the query does not allow, and a
// profile or context that does not validate.
func Load(fileSystem fs.FS, directory string) (*Case, error) {
	loaded, err := load(fileSystem, directory)
	if err != nil {
		return nil, fmt.Errorf("fixture %s: %w", directory, err)
	}
	return loaded, nil
}

func load(fileSystem fs.FS, directory string) (*Case, error) {
	read := func(name string) ([]byte, error) {
		return fs.ReadFile(fileSystem, path.Join(directory, name))
	}
	description, err := read(caseFile)
	if err != nil {
		return nil, err
	}
	decoded, err := decodeCase(description)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", caseFile, err)
	}
	switch {
	case decoded.SchemaVersion == nil || decoded.Query == nil || decoded.Expected == nil:
		return nil, fmt.Errorf("%s: schema_version, query and expected are all required", caseFile)
	case *decoded.SchemaVersion != SchemaVersion:
		return nil, fmt.Errorf("%s: schema_version %d is not supported; this reader supports %d", caseFile, *decoded.SchemaVersion, SchemaVersion)
	}
	query, known := headless.Lookup(*decoded.Query)
	if !known {
		return nil, fmt.Errorf("%s: unknown query %q", caseFile, *decoded.Query)
	}
	expectedName := *decoded.Expected
	if expectedName == "" || expectedName == "." || expectedName == ".." || strings.ContainsAny(expectedName, `/\`) {
		return nil, fmt.Errorf("%s: expected %q must name a file in the fixture directory", caseFile, expectedName)
	}

	arguments, err := query.DecodeArguments(decoded.Arguments)
	if err != nil {
		return nil, fmt.Errorf("%s: arguments: %w", caseFile, err)
	}

	loaded := &Case{Name: path.Base(directory), Query: query, Arguments: arguments}
	if loaded.Profile, err = read(profileFile); err != nil {
		return nil, err
	}
	if loaded.Context, err = read(contextFile); err != nil {
		return nil, err
	}
	if _, err := loaded.ValidatedContext(); err != nil {
		return nil, err
	}
	marked, err := read(sourceFile)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(marked) {
		return nil, fmt.Errorf("%s: %w", sourceFile, analysis.ErrSourceNotUTF8)
	}
	markers := bytes.Count(marked, []byte(CursorMarker))
	switch {
	case query.Cursor && markers != 1:
		return nil, fmt.Errorf("%s: a %s fixture needs exactly one %s marker, found %d", sourceFile, query.Name, CursorMarker, markers)
	case !query.Cursor && markers != 0:
		return nil, fmt.Errorf("%s: a %s fixture takes no %s marker, found %d", sourceFile, query.Name, CursorMarker, markers)
	}
	loaded.Source = marked
	if query.Cursor {
		before, after, _ := bytes.Cut(marked, []byte(CursorMarker))
		loaded.Source = append(append([]byte(nil), before...), after...)
		loaded.Offset = len(before)
		sourceMap, err := analysis.NewSourceMap(loaded.Source)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sourceFile, err)
		}
		if loaded.Position, err = sourceMap.OffsetToPosition(loaded.Offset); err != nil {
			return nil, fmt.Errorf("%s: %w", sourceFile, err)
		}
	}
	if loaded.Expected, err = read(expectedName); err != nil {
		return nil, err
	}
	if _, err := decodeValue(loaded.Expected); err != nil {
		return nil, fmt.Errorf("%s: %w", expectedName, err)
	}
	return loaded, nil
}

// caseDescription is the content of case.json. A nil member was absent.
type caseDescription struct {
	SchemaVersion *int
	Query         *string
	Expected      *string
	// Arguments is the raw "arguments" member, which the query decodes.
	Arguments json.RawMessage
}

// decodeCase reads case.json member by member, so that a member named twice
// is rejected instead of the later one silently winning.
func decodeCase(data []byte) (caseDescription, error) {
	var decoded caseDescription
	members := map[string]any{
		"schema_version": &decoded.SchemaVersion, "query": &decoded.Query, "expected": &decoded.Expected,
		"arguments": &decoded.Arguments,
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if opening, err := decoder.Token(); err != nil {
		return decoded, err
	} else if opening != json.Delim('{') {
		return decoded, errors.New("the case must be a JSON object")
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return decoded, err
		}
		name, _ := token.(string)
		target, known := members[name]
		switch {
		case !known:
			return decoded, fmt.Errorf("unknown member %q", name)
		case seen[name]:
			return decoded, fmt.Errorf("member %q is given twice", name)
		}
		seen[name] = true
		if err := decoder.Decode(target); err != nil {
			return decoded, fmt.Errorf("member %q: %w", name, err)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return decoded, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return decoded, errors.New("content follows the case")
	}
	return decoded, nil
}

// URI returns the opaque name every interface gives the fixture's document:
// the URI a language server opens it under and the --uri of a command line
// whose result names the document.
func (fixture *Case) URI() string {
	return "luascript-fixture:/" + fixture.Name
}

// ValidatedContext validates the fixture's context against its profile.
func (fixture *Case) ValidatedContext() (*analysis.ValidatedContext, error) {
	profile, err := analysis.LoadProfile(fixture.Profile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", profileFile, err)
	}
	documentContext, err := profile.LoadContext(fixture.Context)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", contextFile, err)
	}
	return documentContext, nil
}

// decodeValue decodes exactly one JSON value, keeping numbers as written.
// An object that names a member twice is rejected, because which of the two
// a reader keeps is not something a comparison may depend on.
func decodeValue(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeNext(decoder, maxValueDepth)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("content follows the JSON value")
	}
	return value, nil
}

// maxValueDepth bounds how deep a compared value nests, which bounds the
// recursion that decodes it.
const maxValueDepth = 512

func decodeNext(decoder *json.Decoder, depth int) (any, error) {
	if depth == 0 {
		return nil, fmt.Errorf("the value nests deeper than %d levels", maxValueDepth)
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('['):
		elements := []any{}
		for decoder.More() {
			element, err := decodeNext(decoder, depth-1)
			if err != nil {
				return nil, err
			}
			elements = append(elements, element)
		}
		_, err := decoder.Token()
		return elements, err
	case json.Delim('{'):
		members := map[string]any{}
		for decoder.More() {
			name, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, _ := name.(string)
			if _, duplicate := members[key]; duplicate {
				return nil, fmt.Errorf("member %q is given twice", key)
			}
			if members[key], err = decodeNext(decoder, depth-1); err != nil {
				return nil, err
			}
		}
		_, err := decoder.Token()
		return members, err
	}
	return token, nil
}
