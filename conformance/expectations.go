package conformance

// expectation records how far one file of the official Lua 5.5.0 suite gets,
// and why it stops. Every cause below was established by reading the suite
// line the run stopped at; none is inferred from the error text.
//
// The test pins status and stop position. cause and note are documentation
// for the reader, and the single assertion made about cause is that
// causeDivergence appears only for files listed in knownDivergences, so a new
// disagreement with reference Lua cannot land unnoticed.
type expectation struct {
	status string
	stop   string
	cause  string
	note   string
}

// Causes. Everything except causeDivergence is a feature luascript omits by
// design, or a consequence of a design choice the README states.
const (
	// causePass means the file ran to completion.
	causePass = "pass"
	// causeShebang: the file opens with a #! line, which the reference
	// standalone interpreter strips. It is not Lua syntax.
	causeShebang = "absent:shebang"
	// causeLoad: the file builds chunks at runtime with load(). luascript has
	// no load, and cannot gain one cheaply: compiling and running new source
	// from inside a call needs reentrant evaluation, which the VM rejects.
	causeLoad = "absent:load"
	// causeDebug: the file needs the debug library.
	causeDebug = "absent:debug"
	// causeOS: the file needs os beyond a fixed clock.
	causeOS = "absent:os"
	// Note: no io or c-library cause is defined, because after verifying every
	// stop by hand, no file reaches one: the files that would need io or the
	// suite's C modules stop earlier, on load, os, or package.
	//
	// causePointerFormat: the file formats a pointer with %p, which the sandbox
	// disables because pointer values are not reproducible.
	causePointerFormat = "absent:pointer-format"
	// causePackage: the file inspects package.path / package.loaded.
	causePackage = "absent:package"
	// causePacking: the file needs string.pack/unpack/packsize/dump.
	causePacking = "absent:string-packing"
	// causeFrozenStdlib: the file mutates a standard library table or a
	// string metatable, which the frozen sandbox refuses.
	causeFrozenStdlib = "frozen-stdlib"
	// causeNoCollector: the file asserts on heap size through
	// collectgarbage("count"). luascript meters allocations instead of
	// tracking a live heap, so there is no number to report.
	causeNoCollector = "no-collector"
	// causeAllocBudget: the file allocates in a loop and relies on a
	// collector reclaiming it. The allocation-counted budget runs out first.
	causeAllocBudget = "alloc-counted-budget"
	// causeDivergence: our implementation disagrees with reference Lua.
	// The only cause that represents a defect.
	causeDivergence = "divergence"
)

// expectations is a measured snapshot, not a target. The test fails in both
// directions: a file that regresses, and a file that gets further than
// recorded. When a file improves, update it here and in CONFORMANCE.md.
var expectations = map[string]expectation{
	// Runs to completion.
	"api.lua":     {status: "pass", cause: causePass, note: "exercises the C API, which this build has none of, so the file's body is skipped"},
	"code.lua":    {status: "pass", cause: causePass, note: "needs debug.getinfo to inspect bytecode; skips its body without it"},
	"heavy.lua":   {status: "pass", cause: causePass, note: "body is gated behind a flag the suite leaves off"},
	"memerr.lua":  {status: "pass", cause: causePass, note: "body is gated behind a flag the suite leaves off"},
	"tracegc.lua": {status: "pass", cause: causePass, note: "defines helpers only"},

	// Reference-interpreter entry points.
	"all.lua":  {status: "compile_error", stop: "all.lua:1", cause: causeShebang, note: "#!../lua on line 1"},
	"main.lua": {status: "compile_error", stop: "main.lua:1", cause: causeShebang, note: "#!../lua on line 1"},

	// Need load().
	"big.lua":        {status: "stopped", stop: "big.lua:22", cause: causeLoad, note: "load'return 10'"},
	"calls.lua":      {status: "stopped", stop: "calls.lua:86", cause: causeLoad, note: "load used to test call semantics"},
	"constructs.lua": {status: "stopped", stop: "constructs.lua:73", cause: causeLoad, note: "checkload compiles source strings"},
	"errors.lua":     {status: "stopped", stop: "errors.lua:46", cause: causeLoad, note: "doit() at line 19 compiles its argument with load"},
	"goto.lua":       {status: "stopped", stop: "goto.lua:14", cause: causeLoad, note: "errmsg() at line 12 compiles its argument with load"},
	"literals.lua":   {status: "stopped", stop: "literals.lua:11", cause: causeLoad, note: "dostring() asserts on load's result with an empty message"},
	"locals.lua":     {status: "stopped", stop: "locals.lua:46", cause: causeLoad, note: "load('local a = {}')()"},
	"math.lua":       {status: "stopped", stop: "math.lua:307", cause: causeLoad, note: "runs 300 lines of arithmetic conformance first, then needs load"},
	"pm.lua":         {status: "stopped", stop: "pm.lua:213", cause: causeLoad, note: "runs 200 lines of pattern conformance first, then dostring() needs load"},
	"vararg.lua":     {status: "stopped", stop: "vararg.lua:137", cause: causeLoad, note: "load used to build vararg functions"},

	// Need the debug library.
	"db.lua":     {status: "stopped", stop: "db.lua:16", cause: causeDebug, note: "debug.gethook"},
	"events.lua": {status: "stopped", stop: "events.lua:461", cause: causeDebug, note: "runs 450 lines of metamethod conformance first, then needs debug.setmetatable"},

	// Need os or io.
	"files.lua":   {status: "stopped", stop: "files.lua:10", cause: causeOS, note: "asserts os.getenv'PATH' is a string"},
	"verybig.lua": {status: "stopped", stop: "verybig.lua:141", cause: causeOS, note: "os.tmpname"},

	// Inspect the package table.
	"attrib.lua":  {status: "stopped", stop: "attrib.lua:13", cause: causePackage, note: "asserts package.path is a string; lines 6-11, require'string' == string and friends, pass"},
	"nextvar.lua": {status: "stopped", stop: "nextvar.lua:422", cause: causePackage, note: "runs 400 lines of table/next conformance first, then reads package.loaded"},

	// Need string packing.
	"tpack.lua": {status: "stopped", stop: "tpack.lua:13", cause: causePacking, note: "packsize('h')"},

	// Refused by the frozen sandbox.
	"bitwise.lua":    {status: "stopped", stop: "mod:bwcoercion:49", cause: causeFrozenStdlib, note: "requires the suite's bwcoercion module, which installs a string metatable"},
	"bwcoercion.lua": {status: "stopped", stop: "bwcoercion.lua:49", cause: causeFrozenStdlib, note: "debug.setmetatable on a string"},

	// Depend on a garbage collector.
	"gc.lua":        {status: "stopped", stop: "gc.lua:15", cause: causeNoCollector, note: "asserts on collectgarbage('count')"},
	"gengc.lua":     {status: "stopped", stop: "gengc.lua:122", cause: causeNoCollector, note: "asserts a generational collection step had an effect"},
	"sort.lua":      {status: "stopped", stop: "sort.lua:22", cause: causeNoCollector, note: "table.create test asserts the heap grew by collectgarbage('count')"},
	"closure.lua":   {status: "stopped", stop: "closure.lua:40", cause: causeAllocBudget, note: "allocates closures in a loop expecting collection"},
	"coroutine.lua": {status: "stopped", stop: "coroutine.lua:131", cause: causeAllocBudget, note: "runs 130 lines of coroutine conformance first, then allocates in a loop"},
	"cstack.lua":    {status: "stopped", stop: "cstack.lua:24", cause: causeAllocBudget, note: "deliberately recurses until the stack gives out"},

	// Disagree with reference Lua. See knownDivergences.
	"strings.lua": {status: "stopped", stop: "strings.lua:171", cause: causePointerFormat, note: "string.format(\"%p\"), which the sandbox disables; the 170 lines before it, string.rep overflow included, pass"},
	"utf8.lua":    {status: "stopped", stop: "utf8.lua:34", cause: causeLoad, note: "load inside the 'check' helper. The helper is called after line 148, so this lower line number is reached later than the old stop there: every utf8.offset and utf8.len bounds check now passes"},
}

// knownDivergences names every file whose stop is a disagreement with
// reference Lua, with what was found. This list is debt: it should shrink.
//
// It is empty. The two entries it held were the error-message mismatches of
// issue #103, fixed by matching reference Lua's wording in utf8lib and
// stringlib. Every file now stops on a feature the sandbox omits by design, so
// nothing in the official suite currently disagrees with reference Lua about
// behaviour. TestEveryDivergenceIsRecorded fails if that stops being true.
var knownDivergences = map[string]string{}
