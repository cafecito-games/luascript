package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// omittedMembers are standard library members luascript leaves out on
// purpose, with the reason. Everything else the official suite references must
// be present.
var omittedMembers = map[string]string{
	"string.pack":     "binary packing is a parsing surface on untrusted input with no sandbox use",
	"string.unpack":   "see string.pack",
	"string.packsize": "see string.pack",
	"string.dump":     "bytecode dumping would let a script hand back bytecode to load",
	"table.maxn":      "removed from Lua after 5.1; the suite references it only to assert it is gone",
}

var memberPattern = regexp.MustCompile(`\b(string|table|math|utf8|coroutine)\.([a-z][a-zA-Z0-9_]*)\b`)

// TestLibrarySurfaceCoversOfficialSuite asserts that every standard library
// member the official Lua 5.5.0 suite references is present in the sandbox,
// except those listed in omittedMembers. This is the conformance claim that
// does not depend on the suite being runnable: the suite is an inventory of
// what Lua 5.5 is expected to provide, and this test checks ours against it.
func TestLibrarySurfaceCoversOfficialSuite(t *testing.T) {
	referenced, err := referencedMembers()
	if err != nil {
		t.Fatalf("scanning suite: %v", err)
	}
	if len(referenced) < 50 {
		t.Fatalf("only %d members found; the scan is probably broken", len(referenced))
	}

	var missing []string
	for _, member := range referenced {
		if _, omitted := omittedMembers[member]; omitted {
			continue
		}
		present, checkErr := memberExists(member)
		if checkErr != nil {
			t.Fatalf("checking %s: %v", member, checkErr)
		}
		if !present {
			missing = append(missing, member)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("referenced by the official suite but absent here, and not in omittedMembers: %v", missing)
	}
	t.Logf("%d standard library members referenced by the official suite; %d present, %d omitted on purpose",
		len(referenced), len(referenced)-len(omittedMembers), len(omittedMembers))
}

// TestOmissionsAreStillOmitted keeps omittedMembers honest: an entry that is
// no longer absent is a stale claim in the README and in this list.
func TestOmissionsAreStillOmitted(t *testing.T) {
	for member, reason := range omittedMembers {
		present, err := memberExists(member)
		if err != nil {
			t.Fatalf("checking %s: %v", member, err)
		}
		if present {
			t.Errorf("%s is documented as omitted (%s) but is present", member, reason)
		}
	}
}

func referencedMembers() ([]string, error) {
	paths, err := suiteFiles()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, path := range paths {
		source, readErr := os.ReadFile(path) //nolint:gosec // fixed, vendored test corpus
		if readErr != nil {
			return nil, readErr
		}
		for _, match := range memberPattern.FindAllStringSubmatch(string(source), -1) {
			// Skip matches that are really file names, e.g. "coroutine.lua".
			if match[2] == "lua" {
				continue
			}
			seen[match[1]+"."+match[2]] = true
		}
		_ = filepath.Base(path)
	}
	members := make([]string, 0, len(seen))
	for member := range seen {
		members = append(members, member)
	}
	sort.Strings(members)
	return members, nil
}

func memberExists(member string) (bool, error) {
	source := fmt.Sprintf("return %s ~= nil", member)
	chunk, err := luascript.Compile("surface", []byte(source), suiteLimits.CompileOptions())
	if err != nil {
		return false, err
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: suiteLimits})
	if err != nil {
		return false, err
	}
	result, err := instance.Eval(chunk, luascript.CallOptions{})
	if err != nil {
		// Indexing a library that does not exist at all is a runtime error.
		return false, nil //nolint:nilerr // absence is the answer, not a failure
	}
	present, _ := result.First().AsBool()
	return present, nil
}
