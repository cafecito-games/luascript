package analysis

import (
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib"
)

// CatalogEntryKind classifies a sandbox global or library member.
type CatalogEntryKind string

const (
	// CatalogFunction is a callable builtin.
	CatalogFunction CatalogEntryKind = "function"
	// CatalogLibrary is a library table such as math.
	CatalogLibrary CatalogEntryKind = "library"
	// CatalogValue is a constant such as math.pi or _VERSION.
	CatalogValue CatalogEntryKind = "value"
	// CatalogEnvironment is _G, the global environment's reference to itself.
	// A path through it names the same entry as the path without it.
	CatalogEnvironment CatalogEntryKind = "environment"
)

// CatalogEntry describes one global or library member of the sandbox.
// Membership and Kind come from the live environment. The descriptive fields
// are hand-written and may be empty for a builtin that has none.
type CatalogEntry struct {
	// Path is the canonical dotted path, such as "pairs" or "math.random".
	Path string
	// Name is the last segment of Path.
	Name string
	// Library is the owning library of a member, and empty for a global.
	Library string
	Kind    CatalogEntryKind
	// LuaType is the Lua type name of the live value, such as "function".
	LuaType string
	// Summary is one line of plain text.
	Summary string
	// Annotations are LuaLS annotation lines that precede Declaration in a
	// definition file. They are display metadata, not a typed contract.
	Annotations []string
	// Declaration is the Lua declaration emitted in a LuaLS definition file.
	Declaration string
	// signature is the typed contract calls are checked against, or nil for
	// a builtin whose calls are not checked.
	signature *Signature
}

// Catalog is the set of globals and library members a script can reach in the
// sandbox, with their documentation. It is immutable and safe for concurrent
// use.
//
// LiveCatalog reports what the stock runtime provides. A validated profile
// holds a catalog adjusted by its sandbox section; the runtime itself never
// changes.
type Catalog struct {
	luaVersion string
	globals    []string
	members    map[string][]string
	entries    map[string]CatalogEntry
	excluded   []string
	// removed maps every path an exclusion took away to that exclusion, so an
	// excluded builtin stays distinguishable from a name that never existed.
	removed map[string]string
}

// LiveCatalog returns the catalog of the sandbox this build provides,
// enumerated from the same standard library bundle a VM runs with. It omits
// require, which exists only for a host that sets a module loader.
func LiveCatalog() *Catalog {
	return liveCatalog()
}

var liveCatalog = sync.OnceValue(func() *Catalog {
	environment := stdlib.NewBundle(rt.New(io.Discard)).BaseEnv
	catalog := &Catalog{
		luaVersion: environment.Get(rt.StringValue("_VERSION")).AsString(),
		members:    make(map[string][]string),
		entries:    make(map[string]CatalogEntry),
	}
	for key, value, ok := environment.Next(rt.NilValue); ok && !key.IsNil(); key, value, ok = environment.Next(key) {
		name := key.AsString()
		catalog.globals = append(catalog.globals, name)
		entry := describeBuiltin(name, name, "", value)
		if library, isTable := value.TryTable(); isTable {
			if library == environment {
				entry.Kind = CatalogEnvironment
			} else {
				entry.Kind = CatalogLibrary
				entry.Summary = libraryMetadata[name]
				var members []string
				for memberKey, memberValue, ok := library.Next(rt.NilValue); ok && !memberKey.IsNil(); memberKey, memberValue, ok = library.Next(memberKey) {
					member := memberKey.AsString()
					members = append(members, member)
					path := name + "." + member
					catalog.entries[path] = describeBuiltin(path, member, name, memberValue)
				}
				slices.Sort(members)
				catalog.members[name] = members
			}
		}
		catalog.entries[name] = entry
	}
	slices.Sort(catalog.globals)
	return catalog
})

// requireName is the global a VM gains when its host sets a module loader.
const requireName = "require"

// withModules returns a copy of the catalog that also provides require. The
// type of a loaded module is unknown, so its members are not checked.
func (catalog *Catalog) withModules() *Catalog {
	extended := *catalog
	extended.globals = slices.Clone(catalog.globals)
	if position, found := slices.BinarySearch(extended.globals, requireName); !found {
		extended.globals = slices.Insert(extended.globals, position, requireName)
	}
	metadata := builtinSymbolMetadata[requireName]
	extended.entries = maps.Clone(catalog.entries)
	extended.entries[requireName] = CatalogEntry{
		Path:        requireName,
		Name:        requireName,
		Kind:        CatalogFunction,
		LuaType:     "function",
		Summary:     metadata.summary,
		Annotations: metadata.annotations,
		Declaration: metadata.declaration,
		signature: &Signature{
			Params:  []Parameter{{Name: "name", Type: NamedType(TypeString)}},
			Returns: []Type{DynamicType()},
		},
	}
	return &extended
}

func describeBuiltin(path, name, library string, value rt.Value) CatalogEntry {
	metadata := builtinSymbolMetadata[path]
	kind := CatalogValue
	if _, callable := value.TryCallable(); callable {
		kind = CatalogFunction
	}
	return CatalogEntry{
		Path:        path,
		Name:        name,
		Library:     library,
		Kind:        kind,
		LuaType:     value.TypeName(),
		Summary:     metadata.summary,
		Annotations: metadata.annotations,
		Declaration: metadata.declaration,
	}
}

// LuaVersion returns the sandbox's _VERSION string.
func (catalog *Catalog) LuaVersion() string {
	return catalog.luaVersion
}

// Globals returns the names of the available globals in sorted order,
// libraries included.
func (catalog *Catalog) Globals() []string {
	return slices.Clone(catalog.globals)
}

// Libraries returns the names of the available library tables in sorted order.
func (catalog *Catalog) Libraries() []string {
	return sortedNames(catalog.members)
}

// Members returns the available member names of a library in sorted order. It
// returns false when library is not an available library.
func (catalog *Catalog) Members(library string) ([]string, bool) {
	members, ok := catalog.members[library]
	if !ok {
		return nil, false
	}
	return slices.Clone(members), true
}

// Lookup returns the entry at a dotted path such as "pairs" or "math.random".
// Leading "_G." segments are followed while _G is available, so an entry is
// not reachable through the environment once it is excluded.
func (catalog *Catalog) Lookup(path string) (CatalogEntry, bool) {
	entry, ok := catalog.entries[catalog.canonicalPath(path)]
	if !ok {
		return CatalogEntry{}, false
	}
	entry.Annotations = slices.Clone(entry.Annotations)
	return entry, true
}

func (catalog *Catalog) canonicalPath(path string) string {
	for {
		rest, found := strings.CutPrefix(path, "_G.")
		if !found {
			return path
		}
		if _, available := catalog.entries["_G"]; !available {
			return path
		}
		path = rest
	}
}

// Excluded returns, in sorted order, the paths removed from this catalog.
func (catalog *Catalog) Excluded() []string {
	return slices.Clone(catalog.excluded)
}

// IsExcluded reports whether the profile removed path from the sandbox, either
// directly or by excluding its library. It is false for a path the sandbox
// never provided, so callers can tell an excluded builtin from an unknown name.
func (catalog *Catalog) IsExcluded(path string) bool {
	_, excluded := catalog.ExcludedBy(path)
	return excluded
}

// ExcludedBy returns the exclusion that removed path: the path itself or its
// library. Leading "_G." segments are ignored. It returns false for a path the
// sandbox never provided, including an unknown member of an excluded library.
func (catalog *Catalog) ExcludedBy(path string) (string, bool) {
	for strings.HasPrefix(path, "_G.") {
		path = strings.TrimPrefix(path, "_G.")
	}
	exclusion, removed := catalog.removed[path]
	return exclusion, removed
}

// Exclude returns a copy of the catalog without the named globals and library
// members. Excluding a library removes its members. The receiver is unchanged.
//
// It fails, removing nothing, when a path names nothing the catalog provides:
// an exclusion that silently matched nothing would leave the sandbox wider
// than its author intended.
func (catalog *Catalog) Exclude(paths ...string) (*Catalog, error) {
	for _, path := range paths {
		if reason := catalog.exclusionDefect(path); reason != "" {
			return nil, errors.New(reason)
		}
	}
	narrowed := &Catalog{
		luaVersion: catalog.luaVersion,
		members:    make(map[string][]string, len(catalog.members)),
		entries:    make(map[string]CatalogEntry, len(catalog.entries)),
		excluded:   slices.Clone(catalog.excluded),
	}
	narrowed.excluded = append(narrowed.excluded, paths...)
	slices.Sort(narrowed.excluded)
	narrowed.excluded = slices.Compact(narrowed.excluded)

	narrowed.removed = make(map[string]string, len(catalog.removed)+len(paths))
	maps.Copy(narrowed.removed, catalog.removed)
	isExcluded := func(path string) bool {
		_, found := slices.BinarySearch(narrowed.excluded, path)
		return found
	}
	for _, name := range catalog.globals {
		members, isLibrary := catalog.members[name]
		if isExcluded(name) {
			narrowed.removed[name] = name
			for _, member := range members {
				narrowed.removed[name+"."+member] = name
			}
			continue
		}
		narrowed.globals = append(narrowed.globals, name)
		narrowed.entries[name] = catalog.entries[name]
		if !isLibrary {
			continue
		}
		kept := make([]string, 0, len(members))
		for _, member := range members {
			path := name + "." + member
			if isExcluded(path) {
				narrowed.removed[path] = path
				continue
			}
			kept = append(kept, member)
			narrowed.entries[path] = catalog.entries[path]
		}
		narrowed.members[name] = kept
	}
	return narrowed, nil
}

// exclusionDefect explains why path cannot be excluded, or returns "" when it
// names an entry of this catalog by its canonical path. Repeating an earlier
// exclusion is accepted so that narrowing is idempotent.
func (catalog *Catalog) exclusionDefect(path string) string {
	if _, ok := catalog.entries[path]; ok {
		return ""
	}
	if _, repeated := slices.BinarySearch(catalog.excluded, path); repeated {
		return ""
	}
	segments := strings.Split(path, ".")
	if len(segments) > 2 || slices.ContainsFunc(segments, func(segment string) bool { return !isPlainKey(segment) }) {
		return "invalid exclusion path " + strconv.Quote(path) + "; expected a global such as \"coroutine\" or a library member such as \"math.random\""
	}
	return "unknown exclusion " + strconv.Quote(path) + "; the sandbox provides no such global or library member"
}
