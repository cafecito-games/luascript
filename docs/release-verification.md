# Release verification

The [language server contract](design/language-server.md#adoption-tests) sets an
adoption gate: latency targets on Apple silicon at 16 KiB, robustness under
malformed input, bounds, cancellation and replay, and one self-contained
CGO-disabled binary per Darwin and Linux, amd64 and arm64 target. This page is
the procedure that checks the gate, and the record of what has been checked so
far and on which machine.

A result on this page is a measurement that was actually taken, labelled with
the hardware and operating system it was taken on. Nothing here is extrapolated
from one platform to another.

## Status

| Gate | Status |
| --- | --- |
| p95 per query under 50 ms at 16 KiB on Apple silicon | **Outstanding.** Not measured: no Apple silicon machine has run the benchmark yet. Measured on Linux x86-64 only, [below](#linux-x86-64-amd-ryzen-7-pro-8845hs). |
| Change to diagnostics under 150 ms including debounce, on Apple silicon | **Outstanding**, as above. |
| Malformed input, bounds, cancellation storms, race checks | Covered by tests and fuzz targets that run in `task ci` and `task fuzz`. See [Robustness](#robustness). |
| Deterministic replay across processes | Covered on Linux x86-64, locally and in CI. **Outstanding on Darwin and on Linux arm64**: no binary for them has been executed. |
| Four CGO-disabled binaries, linkage inspected | Built and inspected for all four targets, locally and in CI from GoReleaser's own output. See [Binaries](#binaries). |
| Native binaries smoke tested, describe metadata matched | Done for `linux/amd64`. **Outstanding for `linux/arm64`, `darwin/amd64` and `darwin/arm64`**: they were inspected, never executed. |

## Procedure

Run from a checkout of the commit being released, with Go 1.26 or later and
[Task](https://taskfile.dev/).

1. `task ci` runs the race tests, which include every check below except
   latency and fuzzing.
2. `task fuzz` runs each editor fuzz target for 30 seconds. `FUZZTIME=5m task fuzz`
   runs them longer.
3. `task verify:release` cross-builds the four targets, inspects each binary,
   and executes the one the machine can run. Run it on every platform that is
   to be claimed as smoke tested.
4. `task bench:latency` measures latency. Run it on every platform a latency
   claim is made for, and record the output here with the hardware.

### What still has to be run, and where

On an Apple silicon Mac, from a checkout of the release commit:

```sh
sysctl -n machdep.cpu.brand_string hw.memsize && sw_vers && go version
task verify:release
task bench:latency -- -enforce-latency
```

The first line prints the hardware and operating system to record. The second
executes the `darwin/arm64` binary: it has to describe itself, print its
version, run Lua, serve a session, and replay the published fixtures and
recorded sessions from separate processes. The third prints the latency table
for [Apple silicon](#apple-silicon) below and fails if a p95 misses its target.

On an Intel Mac and on a Linux arm64 machine, `task verify:release` is what
turns "inspected" into "smoke tested" for `darwin/amd64` and `linux/arm64`.

To verify a binary that was downloaded from a release rather than built from
the checkout, name it. Both commands then use it instead of a fresh build:

```sh
task verify:release -- -luascript /absolute/path/to/luascript
task bench:latency -- -luascript /absolute/path/to/luascript -enforce-latency
```

## Latency

### What is measured

`BenchmarkServerLatency` in `cmd/luascript/latency_test.go` holds one session
with a language server and times what an editor waits for.

- **Corpus.** `cmd/luascript/testdata/latency/v1/hook.lua`, a module hook for
  the example profile in `pkg/analysis/examples`: 16,384 bytes, which is exactly
  the profile's source limit, 691 lines, 49 local functions and two entries,
  with no diagnostics. SHA-256
  `2f5a45f973a7376d274aec67c1468cf37b4037f335c988dec35ed34c186255e0`. A test
  fails if the corpus stops being that size, stops being clean, or a query on
  it stops resolving.
- **Session.** The example profile, the example context as
  `initializationOptions.defaultContext`, a client that announces snippets and
  Markdown, and the server's default limits: 4 request workers, 1 diagnostics
  worker and a diagnostic delay (debounce) of 30 ms.
- **Edit.** A `textDocument/didChange` carrying the whole text with other
  digits in one number of the last function, as full synchronization sends it
  after a keystroke. The length stays 16,384 bytes.
- **Query after edit.** The edit is sent, then the request. The sample runs
  from just before the request is written to the moment its response has been
  read and parsed. This is the first use of the new text, so it includes the
  whole analysis. The diagnostics the edit caused are awaited before the next
  sample and are not part of it.
- **Query on unchanged text.** The same request again without an edit, which
  reuses the analysis of the snapshot.
- **Change to diagnostics.** The sample runs from just before the edit is
  written to the moment the `textDocument/publishDiagnostics` for that version
  has been read. It includes the 30 ms delay.
- **Queries.** Completion and signature help in the first argument of the last
  `bag:take(items.pelt, quota)` call, where every local of the document is in
  scope, and hover on `take`.
- **Transports.** `in-process` is a server of the test process over in-memory
  pipes. `stdio-binary` is `luascript lsp --profile …` running as a process and
  reached over its pipes, as an editor reaches it. The binary is a fresh build
  with the flags of `.goreleaser.yaml`, or the one named by `-luascript`.

Every iteration is one sample, so the iteration count of a result line is its
sample count. `p50-ms` and `p95-ms` are the median and the nearest-rank 95th
percentile, `max-ms` the slowest sample, and `misses` the number of samples at
or over the target: 50 ms for a query, 150 ms for change to diagnostics.
`ns/op` is the mean of the samples. `task bench:latency` takes 1000 samples of
each; `SAMPLES=5000 task bench:latency` takes more. `task bench` also runs the
benchmark, for about a second each, which is too few samples of the slower
measurements for a p95 worth recording.

### Apple silicon

**Not measured.** The targets in the contract are for Apple silicon, and no
result for it exists yet. Run the commands [above](#what-still-has-to-be-run-and-where)
on that hardware and replace this paragraph with the hardware line, the
operating system, the Go version, the commit, and the result lines.

### Linux x86-64, AMD Ryzen 7 PRO 8845HS

These numbers are for this machine only. They say nothing about Apple silicon.

- **Hardware.** AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics, 8 cores and 16
  threads, 29 GiB of memory. A laptop processor under the `powersave` frequency
  governor.
- **System.** Ubuntu 24.04.5 LTS, Linux 6.8.0-151-generic, `linux/amd64`,
  `go1.26.9`.
- **Conditions.** Recorded 2026-12-21 with `task bench:latency`, 1000 samples
  each, from `b8746b0`: `main` at `e00089e` merged with the change that added
  this page. That commit is on the pull request's branch and not on `main`,
  which holds the same tree squashed. The machine was shared with
  other builds and test runs; its one-minute load average was 4.7 when the run
  started and 1.2 when it ended. The run was not taken on an idle machine.
- **Result.** No sample of any measurement missed its target.

| Transport | Measurement | Samples | p50 | p95 | Maximum | Misses | Target |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| in-process | completion after edit | 1000 | 6.09 ms | 7.74 ms | 9.29 ms | 0 | 50 ms |
| in-process | hover after edit | 1000 | 7.66 ms | 8.88 ms | 10.02 ms | 0 | 50 ms |
| in-process | signature help after edit | 1000 | 7.73 ms | 9.13 ms | 10.30 ms | 0 | 50 ms |
| in-process | completion on unchanged text | 1000 | 0.38 ms | 0.48 ms | 1.78 ms | 0 | 50 ms |
| in-process | hover on unchanged text | 1000 | 0.012 ms | 0.035 ms | 0.34 ms | 0 | 50 ms |
| in-process | signature help on unchanged text | 1000 | 0.013 ms | 0.037 ms | 0.28 ms | 0 | 50 ms |
| in-process | change to diagnostics | 1000 | 39.09 ms | 40.41 ms | 41.35 ms | 0 | 150 ms |
| stdio binary | completion after edit | 1000 | 8.81 ms | 10.08 ms | 11.32 ms | 0 | 50 ms |
| stdio binary | hover after edit | 1000 | 8.13 ms | 9.41 ms | 10.25 ms | 0 | 50 ms |
| stdio binary | signature help after edit | 1000 | 8.13 ms | 9.39 ms | 10.41 ms | 0 | 50 ms |
| stdio binary | completion on unchanged text | 1000 | 0.45 ms | 0.97 ms | 1.48 ms | 0 | 50 ms |
| stdio binary | hover on unchanged text | 1000 | 0.030 ms | 0.057 ms | 0.29 ms | 0 | 50 ms |
| stdio binary | signature help on unchanged text | 1000 | 0.030 ms | 0.052 ms | 0.32 ms | 0 | 50 ms |
| stdio binary | change to diagnostics | 1000 | 38.87 ms | 40.15 ms | 40.88 ms | 0 | 150 ms |

The output the table was taken from:

```text
goos: linux
goarch: amd64
pkg: github.com/cafecito-games/luascript/cmd/luascript
cpu: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics
BenchmarkServerLatency/in-process/completion-after-edit-16                  1000   6243218 ns/op  9.294 max-ms   0 misses  6.093 p50-ms    7.739 p95-ms
BenchmarkServerLatency/in-process/hover-after-edit-16                       1000   7662668 ns/op  10.02 max-ms   0 misses  7.663 p50-ms    8.875 p95-ms
BenchmarkServerLatency/in-process/signature-help-after-edit-16              1000   7750962 ns/op  10.30 max-ms   0 misses  7.727 p50-ms    9.129 p95-ms
BenchmarkServerLatency/in-process/completion-on-unchanged-text-16           1000    415855 ns/op  1.783 max-ms   0 misses  0.3772 p50-ms   0.4770 p95-ms
BenchmarkServerLatency/in-process/hover-on-unchanged-text-16                1000     17111 ns/op  0.3382 max-ms  0 misses  0.01217 p50-ms  0.03465 p95-ms
BenchmarkServerLatency/in-process/signature-help-on-unchanged-text-16       1000     18423 ns/op  0.2778 max-ms  0 misses  0.01267 p50-ms  0.03675 p95-ms
BenchmarkServerLatency/in-process/change-to-diagnostics-16                  1000  39071278 ns/op  41.35 max-ms   0 misses  39.09 p50-ms    40.41 p95-ms
BenchmarkServerLatency/stdio-binary/completion-after-edit-16                1000   8784338 ns/op  11.32 max-ms   0 misses  8.811 p50-ms    10.08 p95-ms
BenchmarkServerLatency/stdio-binary/hover-after-edit-16                     1000   8093931 ns/op  10.25 max-ms   0 misses  8.128 p50-ms    9.409 p95-ms
BenchmarkServerLatency/stdio-binary/signature-help-after-edit-16            1000   8108537 ns/op  10.41 max-ms   0 misses  8.128 p50-ms    9.386 p95-ms
BenchmarkServerLatency/stdio-binary/completion-on-unchanged-text-16         1000    551662 ns/op  1.475 max-ms   0 misses  0.4537 p50-ms   0.9655 p95-ms
BenchmarkServerLatency/stdio-binary/hover-on-unchanged-text-16              1000     35587 ns/op  0.2920 max-ms  0 misses  0.03033 p50-ms  0.05659 p95-ms
BenchmarkServerLatency/stdio-binary/signature-help-on-unchanged-text-16     1000     35199 ns/op  0.3159 max-ms  0 misses  0.02989 p50-ms  0.05199 p95-ms
BenchmarkServerLatency/stdio-binary/change-to-diagnostics-16                1000  38869945 ns/op  40.88 max-ms   0 misses  38.87 p50-ms    40.15 p95-ms
```

## Binaries

`TestReleaseBinariesAreSelfContained` builds each target the way
`.goreleaser.yaml` does (`CGO_ENABLED=0`, `-trimpath`, `-ldflags "-s -w -X
main.version=… -X main.commit=… -X main.date=…"`) and reads the binary's
headers with the Go standard library, which works for every target on any host.
With `-dist` it reads the binaries GoReleaser built instead.
`TestReleaseConfigurationBuildsTheVerifiedTargets` fails if `.goreleaser.yaml`
stops building these targets this way.

For each target it requires:

- the expected executable format and architecture;
- on Linux, a statically linked ELF binary: no dynamic section, no interpreter,
  no imported library;
- on Darwin, no imported library other than the two the operating system ships
  and Go itself uses;
- Go build information that records `CGO_ENABLED=0`, `-trimpath`, and the
  target's `GOOS` and `GOARCH`;
- the injected version, commit and date present in the binary as text.

For the target the machine can execute it then runs the binary, and requires
that `describe --json` and `--version` report the injected version, commit
and date, that the `initialize` result of `luascript lsp`, which carries no
date, reports the same version and commit, and that `-e 'return 1 + 2'` prints
3. For GoReleaser's binaries the expected version and commit come from
`dist/metadata.json` and the expected date is that commit's date in the
checkout, so `-dist` has to be run from a checkout that holds the commit. `TestBuiltBinaryReplaysThePublishedFixtures`
replays the fixtures and sessions through that same binary. Other targets are
logged as `not executed`. No emulator is involved anywhere.

### Platform dependencies

| Target | Format | Requires from the system |
| --- | --- | --- |
| `linux/amd64` | ELF, statically linked | The kernel. No interpreter, no shared library. |
| `linux/arm64` | ELF, statically linked | The kernel. No interpreter, no shared library. |
| `darwin/amd64` | Mach-O | `/usr/lib/libSystem.B.dylib` and `/usr/lib/libresolv.9.dylib` |
| `darwin/arm64` | Mach-O | `/usr/lib/libSystem.B.dylib` and `/usr/lib/libresolv.9.dylib` |

Both Darwin libraries are part of macOS. Go links every Darwin program against
`libSystem`, because macOS has no stable system call interface below it, and
the standard library's `internal/syscall/unix` imports `libresolv` for every
program that uses package `os`. The binary does not import `net`: on Darwin,
`go list -deps ./cmd/luascript` lists neither `net`, `os/user` nor `plugin`.
No binary bundles an interpreter or starts another program.

Not checked here: the minimum macOS version the binaries run on, code signing,
notarization and Gatekeeper behaviour. Signing belongs to the consuming
application. The Homebrew cask strips the quarantine attribute because the
binaries are not notarized.

### Recorded results

Recorded 2026-12-21 on the Linux x86-64 machine described above, `go1.26.9`,
with `task verify:release`, from the same `b8746b0`.

| Target | Built, `CGO_ENABLED=0` | Linkage as inspected | Size | Executed |
| --- | --- | --- | ---: | --- |
| `linux/amd64` | yes | ELF amd64, statically linked, no interpreter, no libraries | 6,193,314 bytes | **Yes, natively.** `describe` and `--version` reported the injected version, commit and date, the `initialize` result of `lsp` reported the same version and commit (it carries no date), and the binary replayed 33 fixtures and 3 sessions. |
| `linux/arm64` | yes | ELF arm64, statically linked, no interpreter, no libraries | 5,701,794 bytes | **No.** This host cannot run it and has no emulator. |
| `darwin/amd64` | yes | Mach-O amd64, `libSystem.B.dylib`, `libresolv.9.dylib` | 6,265,856 bytes | **No.** This host cannot run it. |
| `darwin/arm64` | yes | Mach-O arm64, `libSystem.B.dylib`, `libresolv.9.dylib` | 5,765,842 bytes | **No.** This host cannot run it. |

The same linkage came from GoReleaser's own snapshot build on this machine
(`goreleaser release --snapshot --clean`, then `task verify:release -- -dist
"$PWD/dist"`), where the `linux/amd64` binary reported the snapshot version
`0.7.1-SNAPSHOT-5c0e0bd` and commit `5c0e0bd`, matching `dist/metadata.json`,
and the date of that commit, read from the checkout.

The **Release Snapshot** check of PR Checks repeats this for every pull request
on an `ubuntu-latest` runner, and the **Release** workflow repeats it on the
binaries it has just published. Both run on Linux x86-64, so in CI too only
`linux/amd64` is executed.

## Robustness

| Concern | Where it is exercised |
| --- | --- |
| Malformed frames and messages | `FuzzServe` feeds arbitrary bytes to a session, and `TestMalformedFramesEndTheSessionCleanly` and `TestMalformedMessagesAreAnsweredPerJSONRPC` in `pkg/lsp` pin each case. The recorded session `malformed-input-and-bounds` replays invalid JSON and JSON-RPC and requests outside the lifecycle through the binary. |
| Bounds | `pkg/lsp/limits_test.go` tests each limit at its boundary. The recorded session sends text one byte over and exactly at the 16 KiB source limit, and positions outside the text and inside a surrogate pair. The latency corpus is exactly at the limit. |
| Cancellation storms | `FuzzSessionStorm` lets the fuzzer script edits, context pushes, rejected changes, queries, cancellations and malformed messages over three documents against two workers and a queue of four. Every request has to be answered once, with what a quiet session answers for the same text and context, a cancellation the script asked for, or the overload refusal. `TestAStormOfEditsQueriesAndCancellationsStaysConsistent` and the recorded session `cancellation-storm` cover fixed storms. |
| Isolation and failed work | The recorded session `document-isolation` pushes invalid contexts, stale versions and ranged changes at one document and requires the other to answer byte for byte as before. `FuzzSessionStorm` requires every rejected input to leave the state it found. |
| Stale work | `FuzzSessionStorm` requires that publications for a document never go back in version and that each document ends on the diagnostics of its final text and context. |
| Races | `task test:race`, which CI runs, covers all of the above in process, including the fuzz targets' seed corpora. |
| Deterministic replay across processes | `TestBuiltBinaryReplaysThePublishedFixtures` runs the published fixtures and replays each recorded session six times, each replay in its own process, against the recording in `cmd/luascript/testdata/transcripts/v1`. `TestRecordedTranscriptsReplayToTheirRecordedOutcome` does the same in process under the race detector. |

A recorded session compares what the input determines: each response by id with
member and array order intact, refusals and shown messages in order, and the
last publication for each document. It does not compare the order of responses
relative to each other, which scheduling decides. The
[recordings' README](../cmd/luascript/testdata/transcripts/v1/README.md) has the
details.

`FuzzSessionStorm` ran for 60 seconds on the Linux x86-64 machine above, about
245,000 executions on 16 workers, without a failure. That is a smoke run, not
an exhaustive one.
