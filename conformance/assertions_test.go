package conformance

import (
	"errors"
	"path/filepath"
	"sort"
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// countingAssert returns an `assert` that behaves like the standard one and
// records how many calls it let through. The official suite states nearly every
// expectation as an assert, so this count is how many of the suite's own checks
// actually ran and passed, rather than how far down a file execution reached.
func countingAssert(passed *int) luascript.Value {
	return luascript.Func("assert", func(call *luascript.HostCall) ([]luascript.Value, error) {
		arguments := call.Args()
		if len(arguments) == 0 {
			return nil, errors.New("bad argument #1 to 'assert' (value expected)")
		}
		first := arguments[0]
		truthy := true
		switch first.Kind() {
		case luascript.KindNil:
			truthy = false
		case luascript.KindBool:
			value, _ := first.AsBool()
			truthy = value
		}
		if !truthy {
			if len(arguments) > 1 {
				if message, isString := arguments[1].AsString(); isString {
					return nil, errors.New(message)
				}
			}
			return nil, errors.New("assertion failed!")
		}
		*passed++
		return arguments, nil
	})
}

// TestOfficialAssertionsPass reports how many of the official suite's own
// assertions execute and pass. A file that cannot reach its end still proves
// out everything it checked on the way, and that is the number worth reporting:
// "where each file stops" says how far execution got, not how much was verified.
//
// This runs with assert replaced, so it is kept apart from
// TestOfficialSuiteOutcomes, which records stop positions on the untouched
// environment.
func TestOfficialAssertionsPass(t *testing.T) {
	type fileResult struct {
		name   string
		passed int
	}
	results := make([]fileResult, 0, len(expectations))
	total := 0

	names, err := suiteFiles()
	if err != nil {
		t.Fatalf("listing the suite: %v", err)
	}
	for _, path := range names {
		name := filepath.Base(path)
		passed := 0
		globals, loader := hostPrelude()
		globals["assert"] = countingAssert(&passed)
		runFileWithGlobals(t, path, globals, loader)
		results = append(results, fileResult{name: name, passed: passed})
		total += passed
	}

	sort.Slice(results, func(first, second int) bool {
		return results[first].passed > results[second].passed
	})

	t.Logf("%d official Lua 5.5.0 assertions execute and pass", total)
	for _, result := range results {
		if result.passed > 0 {
			t.Logf("  %-18s %6d", result.name, result.passed)
		}
	}

	// A floor, not a target: this is here so that a change which stops the
	// suite reaching its assertions cannot pass unnoticed. Raise it when the
	// number rises.
	const floor = 10000
	if total < floor {
		t.Errorf("only %d assertions passed, below the recorded floor of %d; a change has stopped the suite reaching checks it used to run", total, floor)
	}
}

// runFileWithGlobals runs one suite file with a caller-supplied environment and
// reports nothing: this test cares only about how many assertions passed before
// the file stopped, which the counter records either way.
func runFileWithGlobals(t *testing.T, path string, globals map[string]luascript.Value, loader luascript.ModuleLoader) {
	t.Helper()
	source, err := readSuite(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	chunk, err := luascript.Compile(filepath.Base(path), source, luascript.CompileOptions{MaxSourceBytes: suiteLimits.MaxSourceBytes})
	if err != nil {
		return
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: suiteLimits, ModuleLoader: loader})
	if err != nil {
		t.Fatalf("creating VM for %s: %v", path, err)
	}
	_, _ = instance.Eval(chunk, luascript.CallOptions{Globals: globals})
}
