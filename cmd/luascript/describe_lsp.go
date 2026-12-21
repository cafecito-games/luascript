package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func validateDescribeMode(opts options) error {
	selected := 0
	for _, mode := range []bool{opts.json, opts.luarc, opts.definitions, opts.profileSchema, opts.contextSchema, opts.defaultProfile} {
		if mode {
			selected++
		}
	}
	if selected > 1 {
		return errors.New("--json, --luarc, --definitions, --profile-schema, --context-schema, and --default-profile are mutually exclusive")
	}
	if opts.surfacePath != "" && !opts.definitions {
		return errors.New("--surface requires --definitions")
	}
	return nil
}

// writeDefaultProfile emits the profile analysis uses when a host supplies
// none, as a starting point for writing one.
func writeDefaultProfile(output io.Writer) error {
	encoded, err := json.MarshalIndent(analysis.DefaultProfile(), "", "  ")
	if err != nil {
		return err
	}
	_, err = output.Write(append(encoded, '\n'))
	return err
}

func loadHostSurface(input io.Reader, path string, maxBytes int64) (luascript.HostSurface, error) {
	var data []byte
	var err error
	tooLarge := func() error {
		return fmt.Errorf("surface file exceeds %d bytes", maxBytes)
	}
	if path == "-" {
		data, err = readBounded(input, int(maxBytes), tooLarge)
	} else {
		file, openErr := os.Open(path)
		if openErr != nil {
			return luascript.HostSurface{}, openErr
		}
		defer func() { _ = file.Close() }()
		data, err = readBounded(file, int(maxBytes), tooLarge)
	}
	if err != nil {
		return luascript.HostSurface{}, err
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var surface luascript.HostSurface
	if err := decoder.Decode(&surface); err != nil {
		return luascript.HostSurface{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return luascript.HostSurface{}, errors.New("surface file must contain a single JSON document")
		}
		return luascript.HostSurface{}, err
	}
	return surface, nil
}

type luaRCConfig struct {
	RuntimeVersion string            `json:"runtime.version"`
	RuntimeBuiltin map[string]string `json:"runtime.builtin"`
}

type luaBuiltinSpec struct {
	name    string
	globals []string
	library string
	members []string
}

// standardLua55Builtins lists the standard Lua 5.5 libraries recognized by
// lua-language-server's runtime.builtin setting. Any builtin that is absent
// or missing standard members in the live sandbox is disabled in --luarc.
var standardLua55Builtins = []luaBuiltinSpec{
	{
		name: "basic",
		globals: []string{
			"_G", "_VERSION", "assert", "collectgarbage", "dofile", "error",
			"getmetatable", "ipairs", "load", "loadfile", "next", "pairs",
			"pcall", "print", "rawequal", "rawget", "rawlen", "rawset",
			"select", "setmetatable", "tonumber", "tostring", "type", "warn",
			"xpcall",
		},
	},
	{
		name:    "coroutine",
		library: "coroutine",
		members: []string{
			"close", "create", "isyieldable", "resume", "running", "status",
			"wrap", "yield",
		},
	},
	{
		name:    "debug",
		library: "debug",
		members: []string{
			"debug", "gethook", "getinfo", "getlocal", "getmetatable",
			"getregistry", "getupvalue", "getuservalue", "sethook", "setlocal",
			"setmetatable", "setupvalue", "setuservalue", "traceback",
			"upvalueid", "upvaluejoin",
		},
	},
	{
		name:    "io",
		library: "io",
		members: []string{
			"close", "flush", "input", "lines", "open", "output", "popen",
			"read", "stderr", "stdin", "stdout", "tmpfile", "type", "write",
		},
	},
	{
		name:    "math",
		library: "math",
		members: []string{
			"abs", "acos", "asin", "atan", "ceil", "cos", "deg", "exp",
			"floor", "fmod", "huge", "log", "max", "maxinteger", "min",
			"mininteger", "modf", "pi", "rad", "random", "randomseed", "sin",
			"sqrt", "tan", "tointeger", "type", "ult",
		},
	},
	{
		name:    "os",
		library: "os",
		members: []string{
			"clock", "date", "difftime", "execute", "exit", "getenv", "remove",
			"rename", "setlocale", "time", "tmpname",
		},
	},
	{
		name:    "package",
		globals: []string{"require"},
		library: "package",
		members: []string{
			"config", "cpath", "loaded", "loadlib", "path", "preload",
			"searchers", "searchpath",
		},
	},
	{
		name:    "string",
		library: "string",
		members: []string{
			"byte", "char", "dump", "find", "format", "gmatch", "gsub", "len",
			"lower", "match", "pack", "packsize", "rep", "reverse", "sub",
			"unpack", "upper",
		},
	},
	{
		name:    "table",
		library: "table",
		members: []string{
			"concat", "create", "insert", "move", "pack", "remove", "sort",
			"unpack",
		},
	},
	{
		name:    "utf8",
		library: "utf8",
		members: []string{
			"char", "charpattern", "codepoint", "codes", "len", "offset",
		},
	},
}

func (info capabilities) buildLuaRC() luaRCConfig {
	disabled := make(map[string]string)
	for _, spec := range standardLua55Builtins {
		if !info.hasCompleteBuiltin(spec) {
			disabled[spec.name] = "disable"
		}
	}
	return luaRCConfig{
		RuntimeVersion: info.LuaVersion,
		RuntimeBuiltin: disabled,
	}
}

func (info capabilities) hasCompleteBuiltin(spec luaBuiltinSpec) bool {
	for _, name := range spec.globals {
		if !slices.Contains(info.Globals, name) {
			return false
		}
	}
	if spec.library == "" {
		return true
	}
	members, ok := info.Libraries[spec.library]
	if !ok {
		return false
	}
	for _, member := range spec.members {
		if !slices.Contains(members, member) {
			return false
		}
	}
	return true
}

func (info capabilities) writeLuaRC(output io.Writer) error {
	encoded, err := json.MarshalIndent(info.buildLuaRC(), "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	_, err = output.Write(encoded)
	return err
}

func (info capabilities) writeDefinitions(output io.Writer) error {
	return info.writeDefinitionsWithSurface(output, nil)
}

func (info capabilities) writeDefinitionsWithSurface(output io.Writer, surface *luascript.HostSurface) error {
	var hostDefs []byte
	if surface != nil {
		var err error
		hostDefs, err = luascript.RenderDefinitions(*surface, luascript.DefinitionsOptions{
			OmitMetaHeader: true,
		})
		if err != nil {
			return err
		}
	}

	var builder strings.Builder
	builder.WriteString("---@meta\n\n")
	if surface == nil {
		builder.WriteString("-- Generated by `luascript describe --definitions`.\n")
		fmt.Fprintf(&builder, "-- LuaLS type definitions for the luascript %s sandbox surface.\n", info.LuaVersion)
		builder.WriteString("-- Host APIs injected via CallOptions.Globals belong in separate workspace.library files.\n")
	} else {
		builder.WriteString("-- Generated by `luascript describe --definitions --surface`.\n")
		fmt.Fprintf(&builder, "-- LuaLS type definitions for the luascript %s sandbox and host surface.\n", info.LuaVersion)
	}

	for _, name := range info.Globals {
		if _, isLibrary := info.Libraries[name]; isLibrary {
			continue
		}
		builder.WriteByte('\n')
		writeSymbolDefinition(&builder, name, info.LuaVersion)
	}

	for _, library := range sortedKeys(info.Libraries) {
		builder.WriteByte('\n')
		if entry, ok := analysis.LiveCatalog().Lookup(library); ok && entry.Summary != "" {
			fmt.Fprintf(&builder, "---%s\n", entry.Summary)
		}
		fmt.Fprintf(&builder, "---@class %slib\n", library)
		fmt.Fprintf(&builder, "%s = {}\n", library)
		for _, member := range info.Libraries[library] {
			builder.WriteByte('\n')
			writeSymbolDefinition(&builder, library+"."+member, info.LuaVersion)
		}
	}

	if len(hostDefs) > 0 {
		builder.WriteString("\n-- Host-injected surface\n\n")
		builder.Write(hostDefs)
	}

	_, err := io.WriteString(output, builder.String())
	return err
}

func writeSymbolDefinition(builder *strings.Builder, symbol, luaVersion string) {
	definition, ok := analysis.LiveCatalog().Lookup(symbol)
	if !ok || definition.Declaration == "" {
		builder.WriteString("---@type any\n")
		fmt.Fprintf(builder, "%s = nil\n", symbol)
		return
	}
	if definition.Summary != "" {
		fmt.Fprintf(builder, "---%s\n", definition.Summary)
	}
	for _, annotation := range definition.Annotations {
		builder.WriteString(annotation)
		builder.WriteByte('\n')
	}
	declaration := definition.Declaration
	if symbol == "_VERSION" && luaVersion != "" {
		declaration = fmt.Sprintf("_VERSION = %s", strconv.Quote(luaVersion))
	}
	builder.WriteString(declaration)
	builder.WriteByte('\n')
}
