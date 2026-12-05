# Lua 5.5 conformance

This package runs the **official Lua 5.5.0 test suite**, copied verbatim, against
the `luascript` embedding API. The files are never modified: the runner adapts
the environment they run in, so what passes is a statement about the official
suite rather than about a local fork of it. See
[`testdata/lua-5.5.0-tests/PROVENANCE.md`](testdata/lua-5.5.0-tests/PROVENANCE.md)
for the archive and its checksum.

Run it with:

```sh
cd conformance && go test ./...
```

## What this establishes

**Every standard library member the official suite references is present, except
five omitted on purpose.** The suite is an inventory of what Lua 5.5 is expected
to provide; `TestLibrarySurfaceCoversOfficialSuite` checks ours against it and
currently reports:

> 69 standard library members referenced by the official suite; 64 present, 5 omitted on purpose

The five are `string.pack`, `string.unpack`, `string.packsize`, `string.dump`, and
`table.maxn`, each with a reason recorded in `omittedMembers`. Nothing else the
suite asks for is missing — including Lua 5.5 additions such as `table.create`.
`TestOmissionsAreStillOmitted` fails if one of the five ever reappears, so the
README's omission list cannot go stale.

**Two disagreements with reference Lua, both in error message wording.** They are
the only stops in the whole suite not attributable to a feature the sandbox omits
by design:

| Where | Reference Lua | `luascript` |
|---|---|---|
| `strings.lua:114` | message containing `too large` | `rep causes overflow` |
| `utf8.lua:148` | `position out of bounds` | `position out of range` |

Both are tracked in
[#103](https://github.com/cafecito-games/luascript/issues/103).
`TestEveryDivergenceIsRecorded` fails if a third ever appears, which makes this
file a ratchet rather than a snapshot.

## What this does not establish

**The suite cannot be run to completion in this sandbox, and never will be.** It
is written for the reference standalone interpreter, which has `io`, `os`,
`debug`, `load`, and a C API. The single biggest blocker is `load`: ten files use
it to compile source at runtime, and `luascript` cannot provide it even as a host
function, because compiling and running new source from inside a call needs
reentrant evaluation, which the VM rejects by design.

So a pass count is not the measure here. What the table below gives instead is
**exactly where each file stops and why**, hand-verified against the suite line
that triggered it, pinned by a test that fails in both directions. Several files
get a long way first — `math.lua` runs 300 lines of arithmetic conformance,
`pm.lua` 200 lines of pattern conformance, `events.lua` 450 lines of metamethod
conformance, `nextvar.lua` 400 lines of table and `next` conformance — and that
work is exercised on every run.

### Totals

| Cause | Files |
|---|---|
| ran to completion | 5 |
| `absent:load` | 10 |
| `alloc-counted-budget` | 3 |
| `no-collector` | 3 |
| `absent:debug` | 2 |
| `absent:os` | 2 |
| `absent:package` | 2 |
| `absent:shebang` | 2 |
| `frozen-stdlib` | 2 |
| **`divergence`** | **2** |
| `absent:string-packing` | 1 |

Causes other than `divergence` are features `luascript` omits by design, or
consequences of design choices the README states: allocation-counted memory
budgets rather than a live heap, and frozen standard libraries.

### Per file

| File | Status | Stops at | Cause | What was found |
|---|---|---|---|---|
| `all.lua` | compile_error | all.lua:1 | `absent:shebang` | #!../lua on line 1 |
| `api.lua` | pass | — | `pass` | exercises the C API, which this build has none of, so the file's body is skipped |
| `attrib.lua` | stopped | attrib.lua:13 | `absent:package` | asserts package.path is a string; lines 6-11, require'string' == string and friends, pass |
| `big.lua` | stopped | big.lua:22 | `absent:load` | load'return 10' |
| `bitwise.lua` | stopped | mod:bwcoercion:49 | `frozen-stdlib` | requires the suite's bwcoercion module, which installs a string metatable |
| `bwcoercion.lua` | stopped | bwcoercion.lua:49 | `frozen-stdlib` | debug.setmetatable on a string |
| `calls.lua` | stopped | calls.lua:86 | `absent:load` | load used to test call semantics |
| `closure.lua` | stopped | closure.lua:40 | `alloc-counted-budget` | allocates closures in a loop expecting collection |
| `code.lua` | pass | — | `pass` | needs debug.getinfo to inspect bytecode; skips its body without it |
| `constructs.lua` | stopped | constructs.lua:73 | `absent:load` | checkload compiles source strings |
| `coroutine.lua` | stopped | coroutine.lua:131 | `alloc-counted-budget` | runs 130 lines of coroutine conformance first, then allocates in a loop |
| `cstack.lua` | stopped | cstack.lua:24 | `alloc-counted-budget` | deliberately recurses until the stack gives out |
| `db.lua` | stopped | db.lua:16 | `absent:debug` | debug.gethook |
| `errors.lua` | stopped | errors.lua:46 | `absent:load` | doit() at line 19 compiles its argument with load |
| `events.lua` | stopped | events.lua:461 | `absent:debug` | runs 450 lines of metamethod conformance first, then needs debug.setmetatable |
| `files.lua` | stopped | files.lua:10 | `absent:os` | asserts os.getenv'PATH' is a string |
| `gc.lua` | stopped | gc.lua:15 | `no-collector` | asserts on collectgarbage('count') |
| `gengc.lua` | stopped | gengc.lua:122 | `no-collector` | asserts a generational collection step had an effect |
| `goto.lua` | stopped | goto.lua:14 | `absent:load` | errmsg() at line 12 compiles its argument with load |
| `heavy.lua` | pass | — | `pass` | body is gated behind a flag the suite leaves off |
| `literals.lua` | stopped | literals.lua:11 | `absent:load` | dostring() asserts on load's result with an empty message |
| `locals.lua` | stopped | locals.lua:46 | `absent:load` | load('local a = {}')() |
| `main.lua` | compile_error | main.lua:1 | `absent:shebang` | #!../lua on line 1 |
| `math.lua` | stopped | math.lua:307 | `absent:load` | runs 300 lines of arithmetic conformance first, then needs load |
| `memerr.lua` | pass | — | `pass` | body is gated behind a flag the suite leaves off |
| `nextvar.lua` | stopped | nextvar.lua:422 | `absent:package` | runs 400 lines of table/next conformance first, then reads package.loaded |
| `pm.lua` | stopped | pm.lua:213 | `absent:load` | runs 200 lines of pattern conformance first, then dostring() needs load |
| `sort.lua` | stopped | sort.lua:22 | `no-collector` | table.create test asserts the heap grew by collectgarbage('count') |
| `strings.lua` | stopped | strings.lua:16 | `divergence` | checkerror at line 114: string.rep overflow message |
| `tpack.lua` | stopped | tpack.lua:13 | `absent:string-packing` | packsize('h') |
| `tracegc.lua` | pass | — | `pass` | defines helpers only |
| `utf8.lua` | stopped | utf8.lua:15 | `divergence` | checkerror at line 148: utf8.offset out-of-bounds message |
| `vararg.lua` | stopped | vararg.lua:137 | `absent:load` | load used to build vararg functions |
| `verybig.lua` | stopped | verybig.lua:141 | `absent:os` | os.tmpname |

## The host prelude

The suite needs globals the sandbox does not have. `hostPrelude` in
[`harness.go`](harness.go) supplies them, and lists every one, so a reader can
see precisely what was handed to the suite:

- `print` discards its arguments (the sandbox has no output; the suite prints progress).
- `collectgarbage` reports zero for `"count"`. There is no live heap to measure.
- `os` provides fixed `time`, `clock`, `date`, and `getenv`; everything else
  raises a named "not available" error. Fixed values keep the report reproducible.
- `debug` and `io` raise a named "not available" error for every member, so a
  file that depends on one stops with an attributable message rather than an
  opaque `attempt to index a nil value`.
- `load` returns the `nil, message` pair that Lua's `load` returns on failure.
- `require` resolves the standard libraries to the sandbox's own tables and the
  suite's helper modules to the vendored files, through `VMOptions.ModuleLoader`.

Limits are deliberately generous (`1<<38` execution units, 512 MiB): this package
measures language and library conformance. Quota behaviour is covered by the main
module's tests.
