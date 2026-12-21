# Recorded language server sessions, version 1

Each directory is one session a client held with `luascript lsp --profile
pkg/analysis/examples/profile.json`, and the outcome the server owes it.

```text
session.jsonl   the message bodies the client sent, one per line, in order
expected.json   the outcome
```

A line of `session.jsonl` is framed with its `Content-Length` exactly as it is.
Some lines are not JSON, or not JSON-RPC, on purpose.

`expected.json` holds everything about the output that the input determines:

| Member | Content |
| --- | --- |
| `exit_code` | the exit status of the process |
| `responses` | `{"result": …}` or `{"error": …}` by request id, compared with member and array order intact |
| `refusals` | the errors answered under a `null` id, in order |
| `shown` | the params of each `window/showMessage`, in order |
| `diagnostics` | the params of the last `textDocument/publishDiagnostics` for each URI |

A successful `initialize` is recorded as `{"initialized": true}`, because its
result reports the build. The order of responses relative to each other and to
publications depends on scheduling, as does which superseded text an earlier
publication was computed for, so neither is recorded.

A request the session cancels with `$/cancelRequest` races the worker that
answers it. The recorded response is the one the request gets when it is not
canceled, and a replay accepts `RequestCancelled` (-32800) in its place. The
tests also replay every session with its cancellations left out, which has to
match the recording exactly.

| Session | Exercises |
| --- | --- |
| `document-isolation` | two documents with their own contexts, rejected context pushes and changes that leave both unchanged, and a document closed and reopened |
| `malformed-input-and-bounds` | invalid JSON and JSON-RPC, requests outside the lifecycle, text one byte over and exactly at the 16 KiB source limit, and positions outside the text or inside a surrogate pair |
| `cancellation-storm` | edits, context pushes, queries and cancellations interleaved over three documents |

```sh
go test -count=1 -run 'Recorded|BuiltBinary' ./cmd/luascript                             # this process, and a fresh release build as separate processes
go test -count=1 -run 'Recorded|BuiltBinary' ./cmd/luascript -luascript /abs/path/binary # and that binary instead of a fresh build
go test -count=1 -run Recorded ./cmd/luascript -update                                   # record expected.json again
```
