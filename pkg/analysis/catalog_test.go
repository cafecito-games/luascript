package analysis

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveCatalogDescribesTheSandbox(t *testing.T) {
	catalog := LiveCatalog()
	assert.Equal(t, "Lua 5.5", catalog.LuaVersion())
	assert.IsIncreasing(t, catalog.Globals())
	assert.Equal(t, []string{"coroutine", "math", "string", "table", "utf8"}, catalog.Libraries())
	for _, absent := range []string{"io", "os", "debug", "package", "print", "load", "require"} {
		assert.NotContains(t, catalog.Globals(), absent)
	}

	pairs, ok := catalog.Lookup("pairs")
	require.True(t, ok)
	assert.Equal(t, CatalogEntry{
		Path:        "pairs",
		Name:        "pairs",
		Kind:        CatalogFunction,
		LuaType:     "function",
		Summary:     pairs.Summary,
		Annotations: pairs.Annotations,
		Declaration: "function pairs(t) end",
	}, pairs)
	assert.NotEmpty(t, pairs.Summary)
	assert.NotEmpty(t, pairs.Annotations)

	floor, ok := catalog.Lookup("math.floor")
	require.True(t, ok)
	assert.Equal(t, "math", floor.Library)
	assert.Equal(t, "floor", floor.Name)
	assert.Equal(t, CatalogFunction, floor.Kind)

	pi, ok := catalog.Lookup("math.pi")
	require.True(t, ok)
	assert.Equal(t, CatalogValue, pi.Kind)
	assert.Equal(t, "number", pi.LuaType)

	library, ok := catalog.Lookup("math")
	require.True(t, ok)
	assert.Equal(t, CatalogLibrary, library.Kind)
	assert.NotEmpty(t, library.Summary)

	environment, ok := catalog.Lookup("_G")
	require.True(t, ok)
	assert.Equal(t, CatalogEnvironment, environment.Kind)

	_, ok = catalog.Lookup("math.teleport")
	assert.False(t, ok)
	_, ok = catalog.Members("pairs")
	assert.False(t, ok)
}

func TestEveryLiveBuiltinIsDocumented(t *testing.T) {
	catalog := LiveCatalog()
	for _, name := range catalog.Globals() {
		entry, ok := catalog.Lookup(name)
		require.True(t, ok)
		if entry.Kind == CatalogLibrary {
			members, _ := catalog.Members(name)
			assert.IsIncreasing(t, members)
			for _, member := range members {
				memberEntry, ok := catalog.Lookup(name + "." + member)
				require.True(t, ok)
				assert.NotEmpty(t, memberEntry.Declaration, "%s.%s needs catalog metadata", name, member)
			}
			continue
		}
		assert.NotEmpty(t, entry.Declaration, "%s needs catalog metadata", name)
	}
}

func TestCatalogLookupFollowsTheEnvironment(t *testing.T) {
	catalog := LiveCatalog()
	direct, _ := catalog.Lookup("math.random")
	through, ok := catalog.Lookup("_G._G.math.random")
	require.True(t, ok)
	assert.Equal(t, direct, through)

	narrowed, err := catalog.Exclude("math.random", "coroutine")
	require.NoError(t, err)
	_, ok = narrowed.Lookup("_G.math.random")
	assert.False(t, ok, "an excluded member is not reachable through _G")
	_, ok = narrowed.Lookup("_G.coroutine.wrap")
	assert.False(t, ok)
	_, ok = narrowed.Lookup("_G.math.floor")
	assert.True(t, ok)

	withoutEnvironment, err := catalog.Exclude("_G")
	require.NoError(t, err)
	_, ok = withoutEnvironment.Lookup("_G.math.floor")
	assert.False(t, ok)
	_, ok = withoutEnvironment.Lookup("math.floor")
	assert.True(t, ok)
}

func TestCatalogExclusionIsImmutableAndIdempotent(t *testing.T) {
	catalog := LiveCatalog()
	globals := catalog.Globals()

	narrowed, err := catalog.Exclude("coroutine", "math.random")
	require.NoError(t, err)
	assert.Equal(t, globals, catalog.Globals())
	assert.Empty(t, catalog.Excluded())
	assert.Len(t, narrowed.Globals(), len(globals)-1)

	assert.True(t, narrowed.IsExcluded("coroutine"))
	assert.True(t, narrowed.IsExcluded("coroutine.wrap"))
	assert.True(t, narrowed.IsExcluded("_G.math.random"))
	assert.False(t, narrowed.IsExcluded("math.floor"))
	assert.False(t, narrowed.IsExcluded("math.teleport"), "an unknown name is not an excluded builtin")
	assert.False(t, narrowed.IsExcluded("coroutine.teleport"), "an unknown member of an excluded library never existed")
	assert.False(t, narrowed.IsExcluded("teleport"))
	owner, ok := narrowed.ExcludedBy("coroutine.wrap")
	require.True(t, ok)
	assert.Equal(t, "coroutine", owner)

	again, err := narrowed.Exclude("coroutine", "math.random", "math.randomseed")
	require.NoError(t, err)
	assert.Equal(t, []string{"coroutine", "math.random", "math.randomseed"}, again.Excluded())
	assert.Equal(t, []string{"coroutine", "math.random"}, narrowed.Excluded())
	assert.True(t, again.IsExcluded("coroutine.wrap"), "earlier exclusions survive further narrowing")
	owner, ok = again.ExcludedBy("math.randomseed")
	require.True(t, ok)
	assert.Equal(t, "math.randomseed", owner)

	wholeLibrary, err := narrowed.Exclude("math")
	require.NoError(t, err)
	owner, ok = wholeLibrary.ExcludedBy("math.random")
	require.True(t, ok)
	assert.Equal(t, "math.random", owner, "the first exclusion to remove a path owns it")
	owner, ok = wholeLibrary.ExcludedBy("math.floor")
	require.True(t, ok)
	assert.Equal(t, "math", owner)

	globals[0] = "mutated"
	assert.NotEqual(t, "mutated", catalog.Globals()[0])
	entry, _ := catalog.Lookup("pairs")
	entry.Annotations[0] = "mutated"
	fresh, _ := catalog.Lookup("pairs")
	assert.NotEqual(t, "mutated", fresh.Annotations[0])
}

func TestCatalogRejectsUnknownExclusionsWithoutNarrowing(t *testing.T) {
	for path, reason := range map[string]string{
		"os":               `unknown exclusion "os"`,
		"math.teleport":    `unknown exclusion "math.teleport"`,
		"math.random.seed": "invalid exclusion path",
		"":                 "invalid exclusion path",
		"_G.math":          `unknown exclusion "_G.math"`,
	} {
		narrowed, err := LiveCatalog().Exclude("coroutine", path)
		assert.Nil(t, narrowed, path)
		assert.ErrorContains(t, err, reason, path)
	}
}
