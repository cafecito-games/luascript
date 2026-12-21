package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/headless/parity"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// transcriptsDirectory holds the recorded sessions, resolved before any
// test changes the working directory. testdata/transcripts/v1/README.md
// describes the layout.
var transcriptsDirectory = func() string {
	directory, err := filepath.Abs(filepath.Join("testdata", "transcripts", "v1"))
	if err != nil {
		panic(err)
	}
	return directory
}()

// sessionOutcome is everything about the output of a session that its input
// determines. The order of responses relative to each other and to
// publications depends on scheduling, as does which superseded text a
// publication was computed for, so responses are kept by id and
// publications as the last one of each document. What the dispatcher sends
// itself keeps its order.
type sessionOutcome struct {
	ExitCode int `json:"exit_code"`
	// Responses holds {"result": …} or {"error": …} by request id. A
	// successful initialize is recorded as {"initialized": true}, because
	// its result reports the build.
	Responses map[string]json.RawMessage `json:"responses"`
	// Refusals are the errors answered under a null id, in order.
	Refusals []json.RawMessage `json:"refusals"`
	// Shown are the params of each window/showMessage, in order.
	Shown []json.RawMessage `json:"shown"`
	// Diagnostics holds the params of the last publication for each URI.
	Diagnostics map[string]json.RawMessage `json:"diagnostics"`
}

// recording is one recorded session: the message bodies a client sent, one
// per line, and the outcome a server owes them.
type recording struct {
	name string
	path string
	// bodies are framed as they are. Some are not JSON on purpose.
	bodies [][]byte
	// initializations and canceled are request ids as they are spelled in
	// the session.
	initializations map[string]bool
	canceled        map[string]bool
	expected        sessionOutcome
}

func loadRecordings(t *testing.T) []*recording {
	t.Helper()
	entries, err := os.ReadDir(transcriptsDirectory)
	require.NoError(t, err)
	var recordings []*recording
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		loaded := &recording{
			name:            entry.Name(),
			path:            filepath.Join(transcriptsDirectory, entry.Name()),
			initializations: map[string]bool{},
			canceled:        map[string]bool{},
		}
		session, err := os.ReadFile(filepath.Join(loaded.path, "session.jsonl"))
		require.NoError(t, err)
		for line := range bytes.Lines(session) {
			line = bytes.TrimRight(line, "\r\n")
			if len(line) == 0 {
				continue
			}
			loaded.bodies = append(loaded.bodies, line)
			var message struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					ID json.RawMessage `json:"id"`
				} `json:"params"`
			}
			if json.Unmarshal(line, &message) != nil {
				continue
			}
			switch {
			case message.Method == "initialize" && message.ID != nil:
				loaded.initializations[string(message.ID)] = true
			case message.Method == "$/cancelRequest" && message.Params.ID != nil:
				loaded.canceled[string(message.Params.ID)] = true
			}
		}
		require.NotEmpty(t, loaded.bodies, "%s holds no messages", loaded.name)
		expected, err := os.ReadFile(filepath.Join(loaded.path, "expected.json"))
		// A recording that is being made has no outcome yet.
		if !*updateGolden || err == nil {
			require.NoError(t, err)
			decoder := json.NewDecoder(bytes.NewReader(expected))
			decoder.DisallowUnknownFields()
			require.NoError(t, decoder.Decode(&loaded.expected), "%s/expected.json", loaded.name)
		}
		recordings = append(recordings, loaded)
	}
	require.NotEmpty(t, recordings)
	return recordings
}

// input frames the session. Without cancellations it leaves out every
// $/cancelRequest, which makes the outcome of each request certain.
func (recorded *recording) input(withCancellations bool) []byte {
	var input bytes.Buffer
	for _, body := range recorded.bodies {
		if !withCancellations && bytes.Contains(body, []byte(`"method":"$/cancelRequest"`)) {
			continue
		}
		input.Write(lsptest.Frame(body))
	}
	return input.Bytes()
}

// replay pipes a complete session through `luascript lsp` with the example
// profile and summarizes what came back. Standard output has to hold the
// protocol and nothing else.
func (recorded *recording) replay(t *testing.T, launch parity.Launch, input []byte) sessionOutcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exitCode, err := launch([]string{"lsp", "--profile", exampleProfilePath}, bytes.NewReader(input), &stdout, &stderr)
	require.NoError(t, err)
	messages, err := lsptest.ReadMessages(&stdout)
	require.NoError(t, err, "stdout holds something that is not a protocol message")

	outcome := sessionOutcome{
		ExitCode:    exitCode,
		Responses:   map[string]json.RawMessage{},
		Refusals:    []json.RawMessage{},
		Shown:       []json.RawMessage{},
		Diagnostics: map[string]json.RawMessage{},
	}
	for _, message := range messages {
		switch {
		case message.IsResponse():
			answer := json.RawMessage(`{"result":` + string(message.Result) + `}`)
			if message.Error != nil {
				encoded, err := json.Marshal(message.Error)
				require.NoError(t, err)
				answer = json.RawMessage(`{"error":` + string(encoded) + `}`)
			}
			id := string(message.ID)
			if id == "null" {
				outcome.Refusals = append(outcome.Refusals, answer)
				continue
			}
			if recorded.initializations[id] && message.Error == nil {
				answer = json.RawMessage(`{"initialized":true}`)
			}
			_, answered := outcome.Responses[id]
			require.False(t, answered, "request %s was answered twice", id)
			outcome.Responses[id] = answer
		case message.Method == "window/showMessage":
			outcome.Shown = append(outcome.Shown, message.Params)
		case message.Method == "textDocument/publishDiagnostics":
			var published lsptest.Published
			require.NoError(t, json.Unmarshal(message.Params, &published))
			outcome.Diagnostics[published.URI] = message.Params
		default:
			require.Failf(t, "unexpected message", "%s", message.Raw)
		}
	}
	return outcome
}

// compact renders a JSON value without insignificant space and nothing else
// changed, so that member and array order take part in a comparison.
func compact(t *testing.T, value json.RawMessage) string {
	t.Helper()
	var compacted bytes.Buffer
	require.NoError(t, json.Compact(&compacted, value))
	return compacted.String()
}

func compactAll(t *testing.T, values []json.RawMessage) []string {
	t.Helper()
	compacted := make([]string, len(values))
	for index, value := range values {
		compacted[index] = compact(t, value)
	}
	return compacted
}

func compactByKey(t *testing.T, values map[string]json.RawMessage) map[string]string {
	t.Helper()
	compacted := make(map[string]string, len(values))
	for key, value := range values {
		compacted[key] = compact(t, value)
	}
	return compacted
}

// verify compares an outcome with the recorded one. With cancellations in
// the input, a request the session cancels may be answered either way: the
// cancellation races the worker, and the protocol allows both.
func (recorded *recording) verify(t *testing.T, outcome sessionOutcome, withCancellations bool) {
	t.Helper()
	expected := recorded.expected
	assert.Equal(t, expected.ExitCode, outcome.ExitCode, "exit code")
	assert.Equal(t, compactAll(t, expected.Refusals), compactAll(t, outcome.Refusals), "refusals")
	assert.Equal(t, compactAll(t, expected.Shown), compactAll(t, outcome.Shown), "shown messages")
	assert.Equal(t, compactByKey(t, expected.Diagnostics), compactByKey(t, outcome.Diagnostics), "final diagnostics")

	answers := compactByKey(t, outcome.Responses)
	if withCancellations {
		for id := range recorded.canceled {
			var answer struct {
				Error *lsptest.Error `json:"error"`
			}
			raw, answered := outcome.Responses[id]
			recordedAnswer, known := expected.Responses[id]
			if answered && known && json.Unmarshal(raw, &answer) == nil &&
				answer.Error != nil && answer.Error.Code == int(lsp.CodeRequestCancelled) {
				answers[id] = compact(t, recordedAnswer)
			}
		}
	}
	assert.Equal(t, compactByKey(t, expected.Responses), answers, "responses")
}

// record stores the outcome of the session without its cancellations as
// the expected one, indented for review.
func (recorded *recording) record(t *testing.T) {
	t.Helper()
	outcome := recorded.replay(t, inProcess, recorded.input(false))
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	require.NoError(t, encoder.Encode(outcome))
	require.NoError(t, os.WriteFile(filepath.Join(recorded.path, "expected.json"), encoded.Bytes(), 0o644))
	recorded.expected = outcome
}

// Each recorded session yields its recorded outcome from the server of this
// process: with its cancellations left out, exactly, and with them, up to
// which of the canceled requests were still answered.
func TestRecordedTranscriptsReplayToTheirRecordedOutcome(t *testing.T) {
	for _, recorded := range loadRecordings(t) {
		t.Run(recorded.name, func(t *testing.T) {
			if *updateGolden {
				recorded.record(t)
			}
			require.NotEmpty(t, recorded.expected.Responses, "the recording answers nothing")
			for range 3 {
				recorded.verify(t, recorded.replay(t, inProcess, recorded.input(false)), false)
				recorded.verify(t, recorded.replay(t, inProcess, recorded.input(true)), true)
			}
		})
	}
}

// The recordings exercise what their names promise. A recording that lost
// its malformed input, its bounds or its cancellations would still replay
// cleanly, so their presence is asserted here.
func TestRecordedTranscriptsCoverWhatTheyAreNamedFor(t *testing.T) {
	recordings := map[string]*recording{}
	for _, recorded := range loadRecordings(t) {
		recordings[recorded.name] = recorded
	}
	codes := func(name string) map[int]int {
		recorded := recordings[name]
		require.NotNil(t, recorded, "%s is not recorded", name)
		found := map[int]int{}
		count := func(answer json.RawMessage) {
			var decoded struct {
				Error *lsptest.Error `json:"error"`
			}
			require.NoError(t, json.Unmarshal(answer, &decoded))
			if decoded.Error != nil {
				found[decoded.Error.Code]++
			}
		}
		for _, answer := range recorded.expected.Responses {
			count(answer)
		}
		for _, answer := range recorded.expected.Refusals {
			count(answer)
		}
		return found
	}
	diagnosticCodes := func(name, uri string) string {
		recorded := recordings[name]
		require.NotNil(t, recorded, "%s is not recorded", name)
		var published lsptest.Published
		require.NoError(t, json.Unmarshal(recorded.expected.Diagnostics[uri], &published), "%s publishes nothing for %s", name, uri)
		var found []string
		for _, raw := range published.Diagnostics {
			var diagnostic struct {
				Code string `json:"code"`
			}
			require.NoError(t, json.Unmarshal(raw, &diagnostic))
			found = append(found, diagnostic.Code)
		}
		return strings.Join(found, ",")
	}

	malformed := codes("malformed-input-and-bounds")
	for _, code := range []lsp.ErrorCode{lsp.CodeParseError, lsp.CodeInvalidRequest, lsp.CodeMethodNotFound, lsp.CodeInvalidParams, lsp.CodeServerNotInitialized} {
		assert.Positive(t, malformed[int(code)], "no response with code %d", code)
	}
	assert.Equal(t, "source-limit", diagnosticCodes("malformed-input-and-bounds", "uzirworld-script:/oversize"))
	assert.JSONEq(t, `{"result":null}`, string(recordings["malformed-input-and-bounds"].expected.Responses["14"]), "a query on text over the limit")
	assert.Contains(t, string(recordings["malformed-input-and-bounds"].expected.Responses["13"]), `"signatures"`, "a query on text at the limit")

	isolation := recordings["document-isolation"]
	require.NotNil(t, isolation)
	assert.Equal(t, "unknown-symbol", diagnosticCodes("document-isolation", "uzirworld-script:/wolf-hunt"))
	assert.Empty(t, diagnosticCodes("document-isolation", "uzirworld-script:/bear-hunt"))
	assert.Len(t, isolation.expected.Shown, 6, "every rejected notification is shown")
	assert.Equal(t, compact(t, isolation.expected.Responses["6"]), compact(t, isolation.expected.Responses["8"]),
		"rejected pushes and changes left the other document's answers alone")
	assert.NotEqual(t, compact(t, isolation.expected.Responses["2"]), compact(t, isolation.expected.Responses["9"]),
		"the accepted push changed its own document's answers")

	storm := recordings["cancellation-storm"]
	require.NotNil(t, storm)
	assert.GreaterOrEqual(t, len(storm.canceled), 12)
	assert.Empty(t, codes("cancellation-storm"), "without its cancellations the storm answers everything")
	for id := range storm.canceled {
		if _, asked := storm.expected.Responses[id]; !asked {
			// Cancellations of ids nobody asked under are part of the storm.
			continue
		}
		assert.NotContains(t, string(storm.expected.Responses[id]), `"error"`, "request %s", id)
	}
}
