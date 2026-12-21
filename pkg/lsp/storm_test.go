package lsp_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// Edits, context pushes, queries and cancellations arrive for several
// documents at once. Whatever the interleaving, every request is answered
// exactly once, publications never go back in time and each document ends
// on the diagnostics of its final text.
func TestAStormOfEditsQueriesAndCancellationsStaysConsistent(t *testing.T) {
	const documents, versions = 4, 40
	options := exampleOptions(t)
	options.Limits = lsp.Limits{MaxWorkers: 3, MaxQueuedRequests: 6, DiagnosticDelay: time.Millisecond}
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)

	text := func(document, version int) (string, map[string]any) {
		uri := fmt.Sprintf("uzirworld-script:/storm-%d", document)
		marked := optionHook(fmt.Sprintf("local revision = %d\nctx.player.bag:take(items.pelt, 1)\nctx.player.▮\nreturn pages.thanks", version))
		if version == versions {
			marked = optionHook(fmt.Sprintf("ctx.player.bag:take(items.nope%d, 1) ▮\nreturn pages.thanks", document))
		}
		return cursor(t, uri, marked)
	}

	var storm sync.WaitGroup
	outcomes := make([]map[int]int, documents)
	for document := range documents {
		outcomes[document] = map[int]int{}
		storm.Go(func() {
			// A goroutine other than the test's reports and returns: it
			// must not stop the test itself.
			failed := func(err error) bool {
				if err != nil {
					t.Error(err)
				}
				return err != nil
			}
			uri := fmt.Sprintf("uzirworld-script:/storm-%d", document)
			var pending []*lsptest.Pending
			for version := 1; version <= versions; version++ {
				source, position := text(document, version)
				send := session.Change
				if version == 1 {
					send = session.Open
				}
				if failed(send(uri, version, source)) {
					return
				}
				if version%7 == 0 {
					pushed := exampleContextJSON(t)
					if version%14 == 0 {
						pushed = withoutItems(t)
					}
					if failed(session.SetContext(uri, pushed)) {
						return
					}
				}
				for _, method := range []string{"textDocument/completion", "textDocument/hover", "textDocument/signatureHelp"} {
					request, err := session.Request(method, position)
					if failed(err) {
						return
					}
					pending = append(pending, request)
					if (version+len(pending))%3 == 0 && failed(session.Cancel(request)) {
						return
					}
				}
			}
			for _, request := range pending {
				_, err := request.Await()
				code := 0
				if err != nil {
					var failure *lsptest.Error
					if !errors.As(err, &failure) {
						t.Error(err)
						return
					}
					code = failure.Code
				}
				outcomes[document][code]++
			}
		})
	}
	storm.Wait()
	require.NoError(t, session.End())

	for document := range documents {
		answered := 0
		for code, count := range outcomes[document] {
			assert.Contains(t, []int{0, int(lsp.CodeRequestCancelled), int(lsp.CodeRequestFailed)}, code)
			answered += count
		}
		assert.Equal(t, versions*3, answered)

		uri := fmt.Sprintf("uzirworld-script:/storm-%d", document)
		published := publications(t, session.Received(), uri)
		require.NotEmpty(t, published)
		last := 0
		for _, publication := range published {
			require.NotNil(t, publication.Version)
			assert.GreaterOrEqual(t, *publication.Version, last, "a publication went back in time")
			last = *publication.Version
		}
		require.Equal(t, versions, last)
		source, _ := text(document, versions)
		// The last push before the final version restored the full context.
		final := diagnose(t, exampleContextJSON(t), source)
		assert.Equal(t, encodedDiagnostics(t, final.Diagnostics), rawStrings(published[len(published)-1].Diagnostics))
	}
	assertOneResponseEach(t, session.Received())
}
