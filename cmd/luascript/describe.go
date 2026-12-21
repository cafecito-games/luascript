package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

type capabilities struct {
	Version        string              `json:"version"`
	Commit         string              `json:"commit"`
	BuildDate      string              `json:"build_date"`
	LuaVersion     string              `json:"lua_version"`
	Globals        []string            `json:"globals"`
	Libraries      map[string][]string `json:"libraries"`
	HandleTypes    []string            `json:"handle_types"`
	CompileOptions compileDefaults     `json:"compile_options"`
	DefaultLimits  *limitReport        `json:"default_limits"`
}

type compileDefaults struct {
	ReservedGlobal bool `json:"reserved_global"`
}

// describe reports the live sandbox from the catalog shared with analysis, so
// the CLI and editor queries can never disagree about what the runtime provides.
func describe() *capabilities {
	catalog := analysis.LiveCatalog()
	info := &capabilities{
		Version:       version,
		Commit:        commit,
		BuildDate:     date,
		LuaVersion:    catalog.LuaVersion(),
		Globals:       catalog.Globals(),
		Libraries:     make(map[string][]string),
		HandleTypes:   []string{},
		DefaultLimits: limitsReport(luascript.DefaultLimits()),
	}
	for _, library := range catalog.Libraries() {
		members, _ := catalog.Members(library)
		info.Libraries[library] = members
	}
	return info
}

func sortedKeys[V any](values map[string]V) []string {
	return slices.Sorted(maps.Keys(values))
}

func (info capabilities) writeText(output io.Writer) error {
	_, err := fmt.Fprintf(output, "luascript %s (%s)\nDefault limits: %d source bytes, %d execution units, %d memory bytes\nThe global keyword is context-sensitive by default.\nGlobals: %s\n",
		info.Version, info.LuaVersion, info.DefaultLimits.SourceBytes, info.DefaultLimits.ExecutionUnits,
		info.DefaultLimits.MemoryBytes, strings.Join(info.Globals, ", "))
	if err != nil {
		return err
	}
	for _, library := range sortedKeys(info.Libraries) {
		if _, err := fmt.Fprintf(output, "%s: %s\n", library, strings.Join(info.Libraries[library], ", ")); err != nil {
			return err
		}
	}
	if len(info.HandleTypes) > 0 {
		if _, err := fmt.Fprintf(output, "Handle types: %s\n", strings.Join(info.HandleTypes, ", ")); err != nil {
			return err
		}
	}
	return nil
}
