// Package conformance runs the official Lua 5.5.0 test suite against the
// luascript embedding API and records how far each file gets.
//
// The suite is written for the reference standalone interpreter, which has
// io, os, debug, load, and a C API. luascript deliberately has none of those,
// so most files cannot run to completion; the point of this package is to say
// exactly where each one stops, and to fail if that ever changes.
//
// The files themselves are never modified. Everything the suite needs that the
// sandbox does not provide is supplied here as host values, and every such
// value is listed in hostPrelude so a reader can see precisely what was
// handed to the suite.
package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// suiteDir holds the verbatim official suite; see its PROVENANCE.md.
const suiteDir = "testdata/lua-5.5.0-tests"

// suiteLimits are deliberately generous: this package measures language and
// library conformance, not quota behaviour, which the main module's tests cover.
var suiteLimits = luascript.Limits{
	MaxSourceBytes:    4 << 20,
	MaxExecutionUnits: 1 << 38,
	MaxMemoryBytes:    512 << 20,
}

// outcome is how far one suite file got.
type outcome struct {
	// status is "pass" when the file ran to completion, "stopped" when it hit
	// something the sandbox does not provide, or "compile_error".
	status string
	// stop is the "file:line" the run stopped at, empty when status is "pass".
	// It is taken from the error rather than inferred, so it is what the test
	// pins: a change in where a file stops is a change worth reviewing.
	stop string
	// detail is the first line of the underlying error.
	detail string
}

// hostPrelude lists every value handed to the suite that the sandbox itself
// does not have. Each one is a stub that either returns a fixed deterministic
// value or raises a "not available" error naming itself, so a file that truly
// depends on the feature stops with an attributable message instead of
// silently taking a different path.
func hostPrelude() (map[string]luascript.Value, luascript.ModuleLoader) {
	absent := func(owner, member string) luascript.HostFunc {
		return func(*luascript.HostCall) ([]luascript.Value, error) {
			return nil, fmt.Errorf("%s.%s is not available in the sandbox", owner, member)
		}
	}
	stub := func(owner string, members ...string) luascript.Value {
		fields := make(map[string]luascript.Value, len(members))
		for _, member := range members {
			fields[member] = luascript.Func(member, absent(owner, member))
		}
		return luascript.FrozenTable(fields)
	}

	// debug and io are absent by design; these stubs exist only so that a file
	// stops with "debug.getinfo is not available" rather than with an opaque
	// "attempt to index a nil value".
	debugStub := stub("debug",
		"getinfo", "getlocal", "setlocal", "sethook", "gethook", "traceback",
		"getmetatable", "setmetatable", "getupvalue", "setupvalue", "upvalueid",
		"upvaluejoin", "getuservalue", "setuservalue", "getregistry")
	ioStub := stub("io",
		"open", "close", "read", "write", "lines", "input", "output", "tmpfile", "type", "popen")

	// os time functions return fixed values: the sandbox has no clock, and a
	// real one would make the report unreproducible.
	osStub := luascript.FrozenTable(map[string]luascript.Value{
		"time": luascript.Func("time", func(*luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.Int(1700000000)}, nil
		}),
		"clock": luascript.Func("clock", func(*luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.Float(0)}, nil
		}),
		"date": luascript.Func("date", func(*luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.String("Tue Nov 14 22:13:20 2023")}, nil
		}),
		"getenv":    luascript.Func("getenv", func(*luascript.HostCall) ([]luascript.Value, error) { return []luascript.Value{luascript.Nil()}, nil }),
		"remove":    luascript.Func("remove", absent("os", "remove")),
		"rename":    luascript.Func("rename", absent("os", "rename")),
		"tmpname":   luascript.Func("tmpname", absent("os", "tmpname")),
		"exit":      luascript.Func("exit", absent("os", "exit")),
		"setlocale": luascript.Func("setlocale", absent("os", "setlocale")),
		"execute":   luascript.Func("execute", absent("os", "execute")),
		"difftime":  luascript.Func("difftime", absent("os", "difftime")),
	})

	globals := map[string]luascript.Value{
		"debug": debugStub,
		"io":    ioStub,
		"os":    osStub,
		// print is absent from the sandbox because the host decides where
		// output goes; the suite prints progress, so it is discarded here.
		"print": luascript.Func("print", func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil }),
		// There is no garbage collector to drive: luascript meters allocations
		// rather than tracking a live heap, so "count" reports zero. Files
		// whose assertions compare heap sizes stop here, by construction.
		"collectgarbage": luascript.Func("collectgarbage", func(call *luascript.HostCall) ([]luascript.Value, error) {
			if what, err := call.ArgString(0); err == nil && what == "count" {
				return []luascript.Value{luascript.Float(0), luascript.Int(0)}, nil
			}
			return []luascript.Value{luascript.Int(0)}, nil
		}),
		// load cannot be provided at all: compiling and running new source
		// from inside a call would need reentrant evaluation, which the VM
		// rejects by design. It returns the nil, message pair that Lua's load
		// returns for a failure, which is the closest honest answer.
		"load": luascript.Func("load", func(*luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.Nil(), luascript.String("load is not available in the sandbox")}, nil
		}),
	}

	// The suite's own helper modules are loaded from the vendored files; the
	// standard libraries resolve to the sandbox's real tables.
	loader := func(name string) (*luascript.Chunk, error) {
		switch name {
		case "string", "table", "math", "utf8", "coroutine":
			return luascript.Compile("mod:"+name, []byte("return "+name), suiteLimits.CompileOptions())
		case "debug", "io", "os":
			return luascript.Compile("mod:"+name, []byte("return "+name), suiteLimits.CompileOptions())
		}
		path := filepath.Join(suiteDir, name+".lua")
		source, err := os.ReadFile(path) //nolint:gosec // fixed, vendored test corpus
		if err != nil {
			return nil, fmt.Errorf("module %q is not part of the suite: %w", name, err)
		}
		return luascript.Compile("mod:"+name, source, suiteLimits.CompileOptions())
	}
	return globals, loader
}

// runFile executes one suite file and reports how far it got.
func runFile(path string) outcome {
	source, err := os.ReadFile(path) //nolint:gosec // fixed, vendored test corpus
	if err != nil {
		return outcome{status: "compile_error", stop: filepath.Base(path), detail: err.Error()}
	}
	name := filepath.Base(path)

	chunk, err := luascript.Compile(name, source, suiteLimits.CompileOptions())
	if err != nil {
		detail := firstLine(err.Error())
		return outcome{status: "compile_error", stop: stopPosition(detail), detail: detail}
	}
	globals, loader := hostPrelude()
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: suiteLimits, ModuleLoader: loader})
	if err != nil {
		return outcome{status: "compile_error", stop: name, detail: err.Error()}
	}
	if _, err = instance.Eval(chunk, luascript.CallOptions{Globals: globals}); err != nil {
		detail := firstLine(err.Error())
		return outcome{status: "stopped", stop: stopPosition(detail), detail: detail}
	}
	return outcome{status: "pass"}
}

// stopPosition extracts the "file:line" an error points at, so the test can
// pin where a file stops without pinning the whole message.
func stopPosition(detail string) string {
	matches := stopPattern.FindStringSubmatch(detail)
	if matches == nil {
		return ""
	}
	return matches[1]
}

var stopPattern = regexp.MustCompile(`((?:mod:)?[A-Za-z0-9_.-]+(?:\.lua)?:[0-9]+)`)

func firstLine(message string) string {
	if index := strings.IndexByte(message, '\n'); index >= 0 {
		message = message[:index]
	}
	return strings.TrimSpace(message)
}

// suiteFiles lists the vendored suite files in a stable order.
func suiteFiles() ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(suiteDir, "*.lua"))
	if err != nil {
		return nil, err
	}
	return paths, nil
}

// readSuite reads one vendored suite file.
func readSuite(path string) ([]byte, error) {
	return os.ReadFile(path) //nolint:gosec // fixed, vendored test corpus
}

// fullError runs one suite file and returns the complete error text,
// traceback included, for diagnosing where a file stops.
func fullError(path string) string {
	source, err := readSuite(path)
	if err != nil {
		return err.Error()
	}
	chunk, err := luascript.Compile(filepath.Base(path), source, suiteLimits.CompileOptions())
	if err != nil {
		return err.Error()
	}
	globals, loader := hostPrelude()
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: suiteLimits, ModuleLoader: loader})
	if err != nil {
		return err.Error()
	}
	if _, err = instance.Eval(chunk, luascript.CallOptions{Globals: globals}); err != nil {
		return err.Error()
	}
	return "(ran to completion)"
}
