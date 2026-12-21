package lsp_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// stormTexts are the texts a storm moves its documents between, each with
// the cursor its queries ask at: complete, unfinished, with a finding, with
// a non-BMP character before the cursor, over the source limit, and empty.
var stormTexts = []string{
	optionHook("ctx.player.bag:take(▮items.pelt, 1)\nreturn pages.thanks"),
	optionHook("ctx.player.▮"),
	optionHook("ctx.player.bag:ta▮ke(items.nope, 1)\nreturn pages.thanks"),
	"local s = \"😀\" local t = s:▮",
	strings.Repeat("-- filler\n", 2000) + "▮",
	"▮",
}

var stormMethods = []string{"textDocument/completion", "textDocument/hover", "textDocument/signatureHelp"}

const stormDocuments = 3

func stormURI(document int) string {
	return fmt.Sprintf("uzirworld-script:/storm-%d", document)
}

// stormState is what the client of a storm knows a document to be.
type stormState struct {
	open bool
	// version is the text version the server holds.
	version int
	text    int
	// withoutItems says the document's context is the one with no items
	// rather than the default.
	withoutItems bool
}

// quietAnswers answers for one document state from a session that does
// nothing else, which is what a storm has to agree with.
type quietAnswers struct {
	server *lsp.Server
	mutex  sync.Mutex
	known  map[string]quietAnswer
}

type quietAnswer struct {
	results     map[string]string
	diagnostics []string
}

func (quiet *quietAnswers) of(t *testing.T, document int, state stormState) quietAnswer {
	t.Helper()
	key := fmt.Sprintf("%d/%d/%t", document, state.text, state.withoutItems)
	quiet.mutex.Lock()
	defer quiet.mutex.Unlock()
	if answer, known := quiet.known[key]; known {
		return answer
	}
	uri := stormURI(document)
	session := start(t, quiet.server)
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	source, position := cursor(t, uri, stormTexts[state.text])
	require.NoError(t, session.Open(uri, 1, source))
	if state.withoutItems {
		require.NoError(t, session.SetContext(uri, withoutItems(t)))
	}
	answer := quietAnswer{results: map[string]string{}}
	for _, method := range stormMethods {
		result, err := session.Call(method, position)
		require.NoError(t, err)
		answer.results[method] = string(result)
	}
	require.NoError(t, session.End())
	published := publications(t, session.Received(), uri)
	require.NotEmpty(t, published)
	answer.diagnostics = rawStrings(published[len(published)-1].Diagnostics)
	quiet.known[key] = answer
	return answer
}

// FuzzSessionStorm lets the fuzzer script a session: each pair of bytes
// opens, edits or closes one of three documents, replaces a context, sends
// a change the server has to reject, asks a query, cancels an earlier
// request or sends a message that is not JSON, against a server with two
// workers and room for four waiting requests.
//
// Whatever the script, every request is answered exactly once: with what a
// quiet session answers for the text and context the document had when the
// request was sent, or with a cancellation the script asked for, or with
// the overload refusal. Rejected input changes nothing, publications never
// go back in time, and each document ends on the diagnostics of its final
// state.
func FuzzSessionStorm(f *testing.F) {
	f.Add([]byte{0, 0, 2, 0, 2, 1, 2, 2, 4, 0})
	f.Add([]byte{0, 0, 0, 7, 0, 14, 2, 0, 3, 0, 2, 4, 3, 0, 2, 8, 3, 1, 0, 3, 2, 0, 3, 2})
	f.Add([]byte{0, 4, 2, 0, 0, 0, 1, 0, 2, 0, 1, 3, 2, 3, 4, 0, 2, 0, 0, 2, 2, 0})
	f.Add([]byte{5, 0, 0, 1, 5, 1, 6, 0, 1, 1, 2, 1, 2, 4, 2, 7, 2, 10, 2, 13, 2, 16, 2, 1, 2, 4, 3, 2, 3, 3, 3, 4})
	f.Add([]byte{0, 2, 0, 5, 0, 8, 2, 0, 2, 1, 2, 2, 2, 3, 2, 4, 2, 5, 2, 6, 2, 7, 2, 8, 3, 0, 3, 1, 3, 2, 3, 3, 4, 1, 0, 1})

	options := exampleOptions(f)
	options.Limits.MaxWorkers = 2
	options.Limits.MaxQueuedRequests = 4
	server := newServer(f, options)
	quiet := &quietAnswers{server: newServer(f, exampleOptions(f)), known: map[string]quietAnswer{}}

	type sentRequest struct {
		pending *lsptest.Pending
		// expected is the quiet answer, when the document was open.
		expected string
		open     bool
		canceled bool
	}

	f.Fuzz(func(t *testing.T, script []byte) {
		// A bounded script keeps one execution fast enough to explore many.
		script = script[:min(len(script), 128)]
		session := start(t, server)
		_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
		require.NoError(t, err)

		states := make([]stormState, stormDocuments)
		var requests []*sentRequest
		version, rejected, malformed := 0, 0, 0
		for index := 0; index+1 < len(script); index += 2 {
			operation, argument := int(script[index]%7), int(script[index+1])
			document := argument % stormDocuments
			state := &states[document]
			uri := stormURI(document)
			switch operation {
			case 0:
				text := argument / stormDocuments % len(stormTexts)
				source, _ := cursor(t, uri, stormTexts[text])
				version++
				send := session.Change
				if !state.open {
					send = session.Open
				}
				require.NoError(t, send(uri, version, source))
				state.open, state.version, state.text = true, version, text
			case 1:
				emptied := argument/stormDocuments%2 == 1
				pushed := exampleContextJSON(t)
				if emptied {
					pushed = withoutItems(t)
				}
				require.NoError(t, session.SetContext(uri, pushed))
				if state.open {
					state.withoutItems = emptied
				} else {
					rejected++
				}
			case 2:
				method := stormMethods[argument/stormDocuments%len(stormMethods)]
				sent := &sentRequest{open: state.open}
				position := lsptest.Position(uri, 0, 0)
				if state.open {
					_, position = cursor(t, uri, stormTexts[state.text])
					sent.expected = quiet.of(t, document, *state).results[method]
				}
				sent.pending, err = session.Request(method, position)
				require.NoError(t, err)
				requests = append(requests, sent)
			case 3:
				if len(requests) > 0 {
					chosen := requests[len(requests)-1-argument%len(requests)]
					chosen.canceled = true
					require.NoError(t, session.Cancel(chosen.pending))
				}
			case 4:
				if state.open {
					require.NoError(t, session.CloseDocument(uri))
					*state = stormState{}
				}
			case 5:
				// A change that does not move the version forward, or names
				// a document that is not open, is rejected whole.
				require.NoError(t, session.Change(uri, state.version, "return ("))
				rejected++
			case 6:
				require.NoError(t, session.WriteMessage([]byte("{not json")))
				malformed++
			}
		}

		for _, sent := range requests {
			result, err := sent.pending.Await()
			if err == nil {
				require.True(t, sent.open, "a query on a document that is not open was answered: %s", result)
				require.Equal(t, sent.expected, string(result))
				continue
			}
			var failure *lsptest.Error
			require.ErrorAs(t, err, &failure)
			switch lsp.ErrorCode(failure.Code) {
			case lsp.CodeRequestFailed:
				// The only refusal a storm can earn is the full queue.
				var overload lsp.OverloadData
				require.NoError(t, json.Unmarshal(failure.Data, &overload), "%v", failure)
				require.Equal(t, lsp.OverloadData{Limit: lsp.LimitQueuedRequests, Maximum: options.Limits.MaxQueuedRequests}, overload)
			case lsp.CodeRequestCancelled:
				require.True(t, sent.canceled, "a request nobody canceled was answered as canceled")
			case lsp.CodeInvalidParams:
				require.False(t, sent.open, "a query on an open document was refused: %v", failure)
			default:
				require.Failf(t, "unexpected failure", "%v", failure)
			}
		}
		require.NoError(t, session.End())

		received := session.Received()
		responses := map[string]int{}
		shown, refused := 0, 0
		for _, message := range received {
			switch {
			case message.IsResponse() && string(message.ID) == "null":
				refused++
			case message.IsResponse():
				responses[string(message.ID)]++
			case message.Method == "window/showMessage":
				shown++
			}
		}
		// The initialize request is the one the script did not send.
		require.Len(t, responses, len(requests)+1)
		for id, count := range responses {
			require.Equal(t, 1, count, "request %s", id)
		}
		require.Equal(t, malformed, refused)
		require.Equal(t, rejected, shown)

		for document, state := range states {
			uri := stormURI(document)
			published := publications(t, received, uri)
			last := 0
			for _, publication := range published {
				if publication.Version == nil {
					require.Empty(t, publication.Diagnostics, "a closing publication carries diagnostics")
					continue
				}
				require.GreaterOrEqual(t, *publication.Version, last, "a publication went back in time")
				last = *publication.Version
			}
			if !state.open {
				if len(published) > 0 {
					require.Nil(t, published[len(published)-1].Version, "a closed document ends on its clearing publication")
				}
				continue
			}
			require.NotEmpty(t, published)
			final := published[len(published)-1]
			require.NotNil(t, final.Version)
			require.Equal(t, state.version, *final.Version)
			require.Equal(t, quiet.of(t, document, state).diagnostics, rawStrings(final.Diagnostics))
		}
	})
}

// A storm's oracle is only as good as its texts: they have to tell the
// contexts and the queries apart, and include one the server refuses to
// analyze.
func TestStormTextsDistinguishContextsAndIncludeTheSourceLimit(t *testing.T) {
	quiet := &quietAnswers{server: newServer(t, exampleOptions(t)), known: map[string]quietAnswer{}}
	withItems := quiet.of(t, 0, stormState{text: 0})
	emptied := quiet.of(t, 0, stormState{text: 0, withoutItems: true})
	require.NotEqual(t, withItems.results["textDocument/completion"], emptied.results["textDocument/completion"])
	require.Empty(t, withItems.diagnostics)
	require.Len(t, emptied.diagnostics, 1)
	require.Contains(t, emptied.diagnostics[0], `"code":"unknown-symbol"`)
	require.Contains(t, withItems.results["textDocument/signatureHelp"], `"activeParameter":0`)

	hover := quiet.of(t, 1, stormState{text: 2})
	require.Contains(t, hover.results["textDocument/hover"], "Remove items from the bag.")

	oversize := quiet.of(t, 2, stormState{text: 4})
	require.Len(t, oversize.diagnostics, 1)
	require.Contains(t, oversize.diagnostics[0], `"code":"source-limit"`)
	for _, method := range stormMethods {
		require.Equal(t, "null", oversize.results[method])
	}
}
