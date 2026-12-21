package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

var enforceLatency = flag.Bool("enforce-latency", false, "fail a latency benchmark whose p95 misses its target")

// The latency targets of the language server contract.
const (
	queryLatencyTarget       = 50 * time.Millisecond
	diagnosticsLatencyTarget = 150 * time.Millisecond
)

const latencyURI = "uzirworld-script:/latency-corpus"

// latencyCorpus is the versioned 16 KiB document the latency benchmarks
// edit and query.
type latencyCorpus struct {
	text string
	// revisionStart and revisionEnd bound the digits an edit rewrites.
	revisionStart, revisionEnd int
	// completion and signatureHelp are asked in the first argument of the
	// last bag:take call, and hover on its method name.
	completion, hover, signatureHelp map[string]any
}

func loadLatencyCorpus(tb testing.TB) latencyCorpus {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "latency", "v1", "hook.lua"))
	require.NoError(tb, err)
	corpus := latencyCorpus{text: string(data)}

	const declaration = "local revision = "
	corpus.revisionStart = strings.LastIndex(corpus.text, declaration) + len(declaration)
	require.GreaterOrEqual(tb, corpus.revisionStart, len(declaration), "the corpus declares no revision")
	corpus.revisionEnd = corpus.revisionStart + strings.IndexByte(corpus.text[corpus.revisionStart:], '\n')

	const call = "bag:take(items.pelt, quota)"
	callStart := strings.LastIndex(corpus.text, call)
	require.Positive(tb, callStart, "the corpus has no call to query")
	position := func(offset int) map[string]any {
		lineStart := strings.LastIndexByte(corpus.text[:offset], '\n') + 1
		return lsptest.Position(latencyURI, strings.Count(corpus.text[:offset], "\n"), len(utf16.Encode([]rune(corpus.text[lineStart:offset]))))
	}
	corpus.completion = position(callStart + len("bag:take("))
	corpus.signatureHelp = corpus.completion
	corpus.hover = position(callStart + len("bag:ta"))
	return corpus
}

// revision returns the corpus as it reads after one more keystroke: the
// same length, with other digits in its revision.
func (corpus latencyCorpus) revision(version int) string {
	digits := fmt.Sprintf("%0*d", corpus.revisionEnd-corpus.revisionStart, version)
	return corpus.text[:corpus.revisionStart] + digits + corpus.text[corpus.revisionEnd:]
}

// The benchmarks are only evidence for the contract's 16 KiB target while
// the corpus is that size, accepted by the example profile and free of
// findings, with every query resolving.
func TestLatencyCorpusIsARepresentativeDocumentAtTheSourceLimit(t *testing.T) {
	corpus := loadLatencyCorpus(t)
	require.Len(t, corpus.text, 16<<10)
	require.Len(t, corpus.revision(1234567), 16<<10)
	assert.NotEqual(t, corpus.revision(1), corpus.revision(2))

	client := startLatencySession(t, inProcessServer)
	version := 0
	require.NoError(t, edit(client, corpus, &version))
	require.NoError(t, awaitCleanDiagnostics(client, version))
	for _, measurement := range latencyMeasurements() {
		_, err := measurement.sample(client, corpus, &version)
		require.NoError(t, err, measurement.name)
	}
	assert.Greater(t, version, 1, "no measurement edited the document")
}

// latencyTransport starts a language server and returns the client end of
// one session with it.
type latencyTransport func(tb testing.TB) *lsptest.Client

// inProcessServer serves the example profile under the default limits from
// this process, over in-memory pipes.
func inProcessServer(tb testing.TB) *lsptest.Client {
	tb.Helper()
	profile, err := readProfileFile(exampleProfilePath)
	require.NoError(tb, err)
	server, err := lsp.NewServer(lsp.Options{Profile: profile})
	require.NoError(tb, err)
	session := lsptest.Start(server)
	tb.Cleanup(func() { _ = session.Abort() })
	return session.Client
}

// stdioServer runs `luascript lsp` with the example profile as a process
// and talks to it over its pipes, which is how an editor reaches it.
func stdioServer(binary string) latencyTransport {
	return func(tb testing.TB) *lsptest.Client {
		tb.Helper()
		command := exec.Command(binary, "lsp", "--profile", exampleProfilePath)
		var stderr bytes.Buffer
		command.Stderr = &stderr
		stdin, err := command.StdinPipe()
		require.NoError(tb, err)
		stdout, err := command.StdoutPipe()
		require.NoError(tb, err)
		require.NoError(tb, command.Start())
		client := lsptest.NewClient(stdout, stdin)
		tb.Cleanup(func() {
			_ = stdin.Close()
			// The output has to be read to its end before the process is
			// reaped, which closes the pipe.
			_ = client.Wait()
			if err := command.Wait(); err != nil {
				tb.Errorf("the language server ended with %v: %s", err, stderr.String())
			}
		})
		return client
	}
}

// startLatencySession initializes a session as a snippet-capable client
// under the example context.
func startLatencySession(tb testing.TB, transport latencyTransport) *lsptest.Client {
	tb.Helper()
	client := transport(tb)
	_, err := client.Initialize(map[string]any{
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"completion": map[string]any{"completionItem": map[string]any{
					"snippetSupport": true, "documentationFormat": []string{"markdown", "plaintext"},
				}},
				"hover": map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"signatureHelp": map[string]any{"signatureInformation": map[string]any{
					"documentationFormat":  []string{"markdown", "plaintext"},
					"parameterInformation": map[string]any{"labelOffsetSupport": true},
				}},
			},
		},
		"initializationOptions": map[string]any{"defaultContext": exampleContext},
	})
	require.NoError(tb, err)
	return client
}

// latencyMeasurement times one interaction of an editor with the server.
type latencyMeasurement struct {
	name   string
	target time.Duration
	// sample performs the interaction once and returns how long the part
	// the target is about took. version is the document's text version: 0
	// before it is opened.
	sample func(client *lsptest.Client, corpus latencyCorpus, version *int) (time.Duration, error)
}

func latencyMeasurements() []latencyMeasurement {
	queries := []struct {
		name, method string
		position     func(latencyCorpus) map[string]any
		// answered reports whether a result is the one the corpus calls for.
		answered func(result json.RawMessage) bool
	}{
		{"completion", "textDocument/completion", func(corpus latencyCorpus) map[string]any { return corpus.completion },
			func(result json.RawMessage) bool { return bytes.Contains(result, []byte(`"label":"items.pelt"`)) }},
		{"hover", "textDocument/hover", func(corpus latencyCorpus) map[string]any { return corpus.hover },
			func(result json.RawMessage) bool { return bytes.Contains(result, []byte("Remove items from the bag.")) }},
		{"signature-help", "textDocument/signatureHelp", func(corpus latencyCorpus) map[string]any { return corpus.signatureHelp },
			func(result json.RawMessage) bool { return bytes.Contains(result, []byte(`"activeParameter":0`)) }},
	}
	var measurements []latencyMeasurement
	// A query right after an edit is the first to analyze the new text. A
	// query on unchanged text reuses the analysis of its snapshot.
	for _, afterEdit := range []bool{true, false} {
		for _, query := range queries {
			name := query.name + "-on-unchanged-text"
			if afterEdit {
				name = query.name + "-after-edit"
			}
			measurements = append(measurements, latencyMeasurement{
				name:   name,
				target: queryLatencyTarget,
				sample: func(client *lsptest.Client, corpus latencyCorpus, version *int) (time.Duration, error) {
					if afterEdit {
						if err := edit(client, corpus, version); err != nil {
							return 0, err
						}
					}
					started := time.Now()
					result, err := client.Call(query.method, query.position(corpus))
					elapsed := time.Since(started)
					if err != nil {
						return 0, err
					}
					if !query.answered(result) {
						return 0, fmt.Errorf("%s answered %.200s", query.method, result)
					}
					if afterEdit {
						// The pass the edit scheduled is awaited outside the
						// measurement, so that each sample starts from an
						// idle server.
						err = awaitCleanDiagnostics(client, *version)
					}
					return elapsed, err
				},
			})
		}
	}
	return append(measurements, latencyMeasurement{
		name:   "change-to-diagnostics",
		target: diagnosticsLatencyTarget,
		sample: func(client *lsptest.Client, corpus latencyCorpus, version *int) (time.Duration, error) {
			started := time.Now()
			if err := edit(client, corpus, version); err != nil {
				return 0, err
			}
			err := awaitCleanDiagnostics(client, *version)
			return time.Since(started), err
		},
	})
}

// edit sends the next version of the corpus, opening the document first.
func edit(client *lsptest.Client, corpus latencyCorpus, version *int) error {
	*version++
	if *version == 1 {
		return client.Open(latencyURI, *version, corpus.revision(*version))
	}
	return client.Change(latencyURI, *version, corpus.revision(*version))
}

func awaitCleanDiagnostics(client *lsptest.Client, version int) error {
	published, err := client.DiagnosticsAt(latencyURI, version)
	if err != nil {
		return err
	}
	if len(published.Diagnostics) != 0 {
		return fmt.Errorf("the corpus has findings at version %d: %s", version, published.Diagnostics)
	}
	return nil
}

// percentile returns the nearest-rank percentile of sorted samples.
func percentile(sorted []time.Duration, percent float64) time.Duration {
	rank := int(math.Ceil(percent / 100 * float64(len(sorted))))
	return sorted[max(rank, 1)-1]
}

func TestPercentileIsTheNearestRank(t *testing.T) {
	samples := make([]time.Duration, 100)
	for index := range samples {
		samples[index] = time.Duration(index + 1)
	}
	assert.Equal(t, time.Duration(50), percentile(samples, 50))
	assert.Equal(t, time.Duration(95), percentile(samples, 95))
	assert.Equal(t, time.Duration(100), percentile(samples, 100))
	assert.Equal(t, time.Duration(7), percentile([]time.Duration{7}, 95))
	assert.Equal(t, time.Duration(20), percentile([]time.Duration{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}, 95.5))
	assert.Equal(t, time.Duration(19), percentile([]time.Duration{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}, 95))
}

// BenchmarkServerLatency measures what an editor waits for on the 16 KiB
// corpus: each interactive query from request to response, right after an
// edit and on unchanged text, and an edit until its diagnostics arrive,
// which includes the server's diagnostic delay. It measures a server of
// this process over in-memory pipes and, unless -short is given, a binary
// over the pipes of a process: a fresh release build, or the binary named
// by -luascript.
//
// Every iteration is one sample, so the iteration count of a result line
// is its sample count. Beside it are the median, the nearest-rank 95th
// percentile and the maximum in milliseconds, and misses, the number of
// samples at or over the target: 50 ms for a query and 150 ms for
// diagnostics. ns/op is the mean of the samples. -enforce-latency fails a
// benchmark whose p95 misses its target.
func BenchmarkServerLatency(b *testing.B) {
	corpus := loadLatencyCorpus(b)
	transports := []struct {
		name  string
		start latencyTransport
	}{{"in-process", inProcessServer}}
	if !testing.Short() {
		binary, _ := nativeBinary(b)
		transports = append(transports, struct {
			name  string
			start latencyTransport
		}{"stdio-binary", stdioServer(binary)})
	}
	for _, transport := range transports {
		b.Run(transport.name, func(b *testing.B) {
			for _, measurement := range latencyMeasurements() {
				b.Run(measurement.name, func(b *testing.B) {
					client := startLatencySession(b, transport.start)
					version := 0
					if err := errors.Join(edit(client, corpus, &version), awaitCleanDiagnostics(client, version)); err != nil {
						b.Fatal(err)
					}
					var samples []time.Duration
					for b.Loop() {
						sample, err := measurement.sample(client, corpus, &version)
						if err != nil {
							b.Fatal(err)
						}
						samples = append(samples, sample)
					}
					reportLatency(b, samples, measurement.target)
				})
			}
		})
	}
}

func reportLatency(b *testing.B, samples []time.Duration, target time.Duration) {
	b.Helper()
	slices.Sort(samples)
	var total time.Duration
	misses := 0
	for _, sample := range samples {
		total += sample
		if sample >= target {
			misses++
		}
	}
	milliseconds := func(duration time.Duration) float64 {
		return float64(duration) / float64(time.Millisecond)
	}
	p95 := percentile(samples, 95)
	b.ReportMetric(float64(total)/float64(len(samples)), "ns/op")
	b.ReportMetric(milliseconds(percentile(samples, 50)), "p50-ms")
	b.ReportMetric(milliseconds(p95), "p95-ms")
	b.ReportMetric(milliseconds(samples[len(samples)-1]), "max-ms")
	b.ReportMetric(float64(misses), "misses")
	if *enforceLatency && p95 >= target {
		b.Errorf("p95 is %v over %d samples, which misses the target of %v", p95, len(samples), target)
	}
}
