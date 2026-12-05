package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib"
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

func describe() *capabilities {
	env := stdlib.NewBundle(rt.New(io.Discard)).BaseEnv
	info := &capabilities{
		Version:       version,
		Commit:        commit,
		BuildDate:     date,
		LuaVersion:    env.Get(rt.StringValue("_VERSION")).AsString(),
		Libraries:     make(map[string][]string),
		HandleTypes:   []string{},
		DefaultLimits: limitsReport(luascript.DefaultLimits()),
	}
	for key, value, ok := env.Next(rt.NilValue); ok && !key.IsNil(); key, value, ok = env.Next(key) {
		name := key.AsString()
		info.Globals = append(info.Globals, name)
		if library, ok := value.TryTable(); ok && library != env {
			info.Libraries[name] = tableNames(library)
		}
	}
	slices.Sort(info.Globals)
	return info
}

func tableNames(table *rt.Table) []string {
	var names []string
	for key, _, ok := table.Next(rt.NilValue); ok && !key.IsNil(); key, _, ok = table.Next(key) {
		names = append(names, key.AsString())
	}
	slices.Sort(names)
	return names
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
