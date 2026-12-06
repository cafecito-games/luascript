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

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func validateDescribeMode(opts options) error {
	selected := 0
	if opts.json {
		selected++
	}
	if opts.luarc {
		selected++
	}
	if opts.definitions {
		selected++
	}
	if selected > 1 {
		return errors.New("--json, --luarc, and --definitions are mutually exclusive")
	}
	if opts.surfacePath != "" && !opts.definitions {
		return errors.New("--surface requires --definitions")
	}
	return nil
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

type luaSymbolDefinition struct {
	doc         string
	annotations []string
	declaration string
}

var luaLibraryClassDescriptions = map[string]string{
	"coroutine": "Sandboxed Lua 5.5 coroutine library.",
	"math":      "Sandboxed, deterministic Lua 5.5 math library.",
	"string":    "Sandboxed Lua 5.5 string library (excludes dump, pack, packsize, and unpack).",
	"table":     "Sandboxed Lua 5.5 table library.",
	"utf8":      "Sandboxed Lua 5.5 UTF-8 library.",
}

var luaSymbolDefinitions = map[string]luaSymbolDefinition{
	// Base globals
	"_G": {
		doc:         "A global variable (not a function) that holds the global environment.",
		annotations: []string{"---@type table"},
		declaration: "_G = {}",
	},
	"_VERSION": {
		doc:         "A global variable (not a function) that holds a string containing the running Lua version.",
		annotations: []string{"---@type string"},
		declaration: `_VERSION = "Lua 5.5"`,
	},
	"assert": {
		doc: "Raises an error if the value of its argument `v` is false (i.e., `nil` or `false`); otherwise, returns all its arguments.",
		annotations: []string{
			"---@generic T",
			"---@param v? T",
			"---@param message? any",
			"---@param ... any",
			"---@return T",
			"---@return any ...",
		},
		declaration: "function assert(v, message, ...) end",
	},
	"error": {
		doc: "Raises an error with `message` as the error object. This function never returns.",
		annotations: []string{
			"---@param message any",
			"---@param level? integer",
		},
		declaration: "function error(message, level) end",
	},
	"getmetatable": {
		doc: "Returns the metatable of `object`, or `nil` if it has no metatable. If the metatable has a `__metatable` field, returns that value.",
		annotations: []string{
			"---@param object any",
			"---@return any",
		},
		declaration: "function getmetatable(object) end",
	},
	"ipairs": {
		doc: "Returns three values (an iterator function, the table `t`, and `0`) to iterate over integer keys `1, 2, ...` until the first absent index.",
		annotations: []string{
			"---@generic T: table, V",
			"---@param t T",
			"---@return fun(table: V[], i?: integer): integer, V",
			"---@return T",
			"---@return integer i",
		},
		declaration: "function ipairs(t) end",
	},
	"next": {
		doc: "Allows a program to traverse all fields of a table, returning the next index and its associated value.",
		annotations: []string{
			"---@generic K, V",
			"---@param table table<K, V>",
			"---@param index? K",
			"---@return K?",
			"---@return V?",
		},
		declaration: "function next(table, index) end",
	},
	"pairs": {
		doc: "Returns up to four values (an iterator function, the state `t`, `nil`, and an optional closing value) to iterate over all key-value pairs of `t`, honoring the `__pairs` metamethod if present.",
		annotations: []string{
			"---@generic T: table, K, V",
			"---@param t T",
			"---@return fun(table: table<K, V>, index?: K): K, V",
			"---@return T",
			"---@return nil",
			"---@return any closing",
		},
		declaration: "function pairs(t) end",
	},
	"pcall": {
		doc: "Calls function `f` with the given arguments in protected mode, catching any runtime error.",
		annotations: []string{
			"---@param f function",
			"---@param ... any",
			"---@return boolean status",
			"---@return any ...",
		},
		declaration: "function pcall(f, ...) end",
	},
	"rawequal": {
		doc: "Checks whether `v1` is equal to `v2`, without invoking the `__eq` metamethod.",
		annotations: []string{
			"---@param v1 any",
			"---@param v2 any",
			"---@return boolean",
		},
		declaration: "function rawequal(v1, v2) end",
	},
	"rawget": {
		doc: "Gets the real value of `table[index]`, without invoking the `__index` metamethod.",
		annotations: []string{
			"---@param table table",
			"---@param index any",
			"---@return any",
		},
		declaration: "function rawget(table, index) end",
	},
	"rawlen": {
		doc: "Returns the length of the object `v` (a table or a string), without invoking the `__len` metamethod.",
		annotations: []string{
			"---@param v table|string",
			"---@return integer",
		},
		declaration: "function rawlen(v) end",
	},
	"rawset": {
		doc: "Sets the real value of `table[index]` to `value`, without invoking the `__newindex` metamethod.",
		annotations: []string{
			"---@param table table",
			"---@param index any",
			"---@param value any",
			"---@return table",
		},
		declaration: "function rawset(table, index, value) end",
	},
	"select": {
		doc: `If ` + "`index`" + ` is a number, returns all arguments after argument number ` + "`index`" + `; if ` + "`\"#\"`" + `, returns the total number of extra arguments.`,
		annotations: []string{
			`---@param index integer|"#"`,
			"---@param ... any",
			"---@return any ...",
		},
		declaration: "function select(index, ...) end",
	},
	"setmetatable": {
		doc: "Sets the metatable for the given table. Raises an error if the original metatable has a `__metatable` field.",
		annotations: []string{
			"---@param table table",
			"---@param metatable? table",
			"---@return table",
		},
		declaration: "function setmetatable(table, metatable) end",
	},
	"tonumber": {
		doc: "Tries to convert its argument `e` to a number, optionally interpreting a string in the given `base` (2..36).",
		annotations: []string{
			"---@param e any",
			"---@param base? integer",
			"---@return number?",
		},
		declaration: "function tonumber(e, base) end",
	},
	"tostring": {
		doc: "Receives a value of any type and converts it to a string in a deterministic human-readable format.",
		annotations: []string{
			"---@param v any",
			"---@return string",
		},
		declaration: "function tostring(v) end",
	},
	"type": {
		doc: "Returns the type of its only argument, coded as a string.",
		annotations: []string{
			"---@param v any",
			`---@return "nil"|"number"|"string"|"boolean"|"table"|"function"|"thread"|"userdata"`,
		},
		declaration: "function type(v) end",
	},
	"xpcall": {
		doc: "Calls function `f` in protected mode with a message handler `msgh` invoked on error.",
		annotations: []string{
			"---@param f function",
			"---@param msgh function",
			"---@param ... any",
			"---@return boolean status",
			"---@return any ...",
		},
		declaration: "function xpcall(f, msgh, ...) end",
	},

	// coroutine library
	"coroutine.close": {
		doc: "Closes coroutine `co`, closing all its pending to-be-closed variables and putting it in a dead state.",
		annotations: []string{
			"---@param co thread",
			"---@return boolean noerror",
			"---@return any errorobject",
		},
		declaration: "function coroutine.close(co) end",
	},
	"coroutine.create": {
		doc: "Creates a new coroutine with body `f`.",
		annotations: []string{
			"---@param f function",
			"---@return thread",
		},
		declaration: "function coroutine.create(f) end",
	},
	"coroutine.isyieldable": {
		doc: "Returns true when the coroutine `co` (defaulting to the running coroutine) can yield.",
		annotations: []string{
			"---@param co? thread",
			"---@return boolean",
		},
		declaration: "function coroutine.isyieldable(co) end",
	},
	"coroutine.resume": {
		doc: "Starts or continues the execution of coroutine `co`.",
		annotations: []string{
			"---@param co thread",
			"---@param ... any",
			"---@return boolean success",
			"---@return any ...",
		},
		declaration: "function coroutine.resume(co, ...) end",
	},
	"coroutine.running": {
		doc: "Returns the running coroutine plus a boolean, true when the running coroutine is the main one.",
		annotations: []string{
			"---@return thread running",
			"---@return boolean ismain",
		},
		declaration: "function coroutine.running() end",
	},
	"coroutine.status": {
		doc: "Returns the status of coroutine `co` as a string.",
		annotations: []string{
			"---@param co thread",
			`---@return "running"|"suspended"|"normal"|"dead"`,
		},
		declaration: "function coroutine.status(co) end",
	},
	"coroutine.wrap": {
		doc: "Creates a new coroutine with body `f` and returns a function that resumes the coroutine each time it is called.",
		annotations: []string{
			"---@param f function",
			"---@return fun(...): ...",
		},
		declaration: "function coroutine.wrap(f) end",
	},
	"coroutine.yield": {
		doc: "Suspends the execution of the calling coroutine.",
		annotations: []string{
			"---@param ... any",
			"---@return any ...",
		},
		declaration: "function coroutine.yield(...) end",
	},

	// math library
	"math.abs": {
		doc: "Returns the maximum value between `x` and `-x`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@return T",
		},
		declaration: "function math.abs(x) end",
	},
	"math.acos": {
		doc: "Returns the arc cosine of `x` (in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.acos(x) end",
	},
	"math.asin": {
		doc: "Returns the arc sine of `x` (in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.asin(x) end",
	},
	"math.atan": {
		doc: "Returns the arc tangent of `y / x` (in radians), using the signs of both arguments to find the quadrant.",
		annotations: []string{
			"---@param y number",
			"---@param x? number",
			"---@return number",
		},
		declaration: "function math.atan(y, x) end",
	},
	"math.ceil": {
		doc: "Returns the smallest integral value greater than or equal to `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
		},
		declaration: "function math.ceil(x) end",
	},
	"math.cos": {
		doc: "Returns the cosine of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.cos(x) end",
	},
	"math.deg": {
		doc: "Converts the angle `x` from radians to degrees.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.deg(x) end",
	},
	"math.exp": {
		doc: "Returns the value `e^x` (where `e` is the base of natural logarithms).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.exp(x) end",
	},
	"math.floor": {
		doc: "Returns the largest integral value less than or equal to `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
		},
		declaration: "function math.floor(x) end",
	},
	"math.fmod": {
		doc: "Returns the remainder of the division of `x` by `y` that rounds the quotient towards zero.",
		annotations: []string{
			"---@param x number",
			"---@param y number",
			"---@return number",
		},
		declaration: "function math.fmod(x, y) end",
	},
	"math.frexp": {
		doc: "Decomposes `x` into a normalized fraction `m` and an integral power of two `e` such that `x = m * 2^e`.",
		annotations: []string{
			"---@param x number",
			"---@return number m",
			"---@return integer e",
		},
		declaration: "function math.frexp(x) end",
	},
	"math.huge": {
		doc:         "The float value `HUGE_VAL`, a value greater than any other numeric value.",
		annotations: []string{"---@type number"},
		declaration: "math.huge = 1 / 0",
	},
	"math.ldexp": {
		doc: "Returns `m * 2^e`.",
		annotations: []string{
			"---@param m number",
			"---@param e integer",
			"---@return number",
		},
		declaration: "function math.ldexp(m, e) end",
	},
	"math.log": {
		doc: "Returns the logarithm of `x` in the given `base` (defaulting to `e`).",
		annotations: []string{
			"---@param x number",
			"---@param base? number",
			"---@return number",
		},
		declaration: "function math.log(x, base) end",
	},
	"math.max": {
		doc: "Returns the argument with the maximum value, according to the Lua operator `<`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@param ... T",
			"---@return T",
		},
		declaration: "function math.max(x, ...) end",
	},
	"math.maxinteger": {
		doc:         "An integer with the maximum value for an integer.",
		annotations: []string{"---@type integer"},
		declaration: "math.maxinteger = 9223372036854775807",
	},
	"math.min": {
		doc: "Returns the argument with the minimum value, according to the Lua operator `<`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@param ... T",
			"---@return T",
		},
		declaration: "function math.min(x, ...) end",
	},
	"math.mininteger": {
		doc:         "An integer with the minimum value for an integer.",
		annotations: []string{"---@type integer"},
		declaration: "math.mininteger = -9223372036854775807 - 1",
	},
	"math.modf": {
		doc: "Returns the integral part of `x` and the fractional part of `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
			"---@return number",
		},
		declaration: "function math.modf(x) end",
	},
	"math.pi": {
		doc:         "The value of pi.",
		annotations: []string{"---@type number"},
		declaration: "math.pi = 3.141592653589793",
	},
	"math.rad": {
		doc: "Converts the angle `x` from degrees to radians.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.rad(x) end",
	},
	"math.random": {
		doc: "Returns a deterministic pseudo-random number from the host-seeded PRNG: a float in `[0, 1)` with no arguments, an integer in `[1, m]` with one argument, or an integer in `[m, n]` with two arguments.",
		annotations: []string{
			"---@overload fun(): number",
			"---@overload fun(m: integer): integer",
			"---@param m integer",
			"---@param n integer",
			"---@return integer",
		},
		declaration: "function math.random(m, n) end",
	},
	"math.randomseed": {
		doc: "Seeds the deterministic PRNG and returns the two seed integers actually used.",
		annotations: []string{
			"---@param x? integer",
			"---@param y? integer",
			"---@return integer",
			"---@return integer",
		},
		declaration: "function math.randomseed(x, y) end",
	},
	"math.sin": {
		doc: "Returns the sine of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.sin(x) end",
	},
	"math.sqrt": {
		doc: "Returns the square root of `x`.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.sqrt(x) end",
	},
	"math.tan": {
		doc: "Returns the tangent of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.tan(x) end",
	},
	"math.tointeger": {
		doc: "If the value `x` is convertible to an integer, returns that integer; otherwise, returns `nil`.",
		annotations: []string{
			"---@param x any",
			"---@return integer?",
		},
		declaration: "function math.tointeger(x) end",
	},
	"math.type": {
		doc: `Returns ` + "`\"integer\"`" + ` if ` + "`x`" + ` is an integer, ` + "`\"float\"`" + ` if it is a float, or ` + "`nil`" + ` if ` + "`x`" + ` is not a number.`,
		annotations: []string{
			"---@param x any",
			`---@return "integer"|"float"|nil`,
		},
		declaration: "function math.type(x) end",
	},
	"math.ult": {
		doc: "Returns a boolean, true if and only if integer `m` is below integer `n` when they are compared as unsigned integers.",
		annotations: []string{
			"---@param m integer",
			"---@param n integer",
			"---@return boolean",
		},
		declaration: "function math.ult(m, n) end",
	},

	// string library
	"string.byte": {
		doc: "Returns the internal numeric codes of the characters `s[i]`, `s[i+1]`, ..., `s[j]`.",
		annotations: []string{
			"---@param s string|number",
			"---@param i? integer",
			"---@param j? integer",
			"---@return integer ...",
		},
		declaration: "function string.byte(s, i, j) end",
	},
	"string.char": {
		doc: "Receives zero or more integers and returns a string with length equal to the number of arguments, in which each character has the internal numeric code equal to its corresponding argument.",
		annotations: []string{
			"---@param ... integer",
			"---@return string",
		},
		declaration: "function string.char(...) end",
	},
	"string.find": {
		doc: "Looks for the first match of `pattern` in the string `s`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param init? integer",
			"---@param plain? boolean",
			"---@return integer? start",
			"---@return integer? end",
			"---@return any ...",
		},
		declaration: "function string.find(s, pattern, init, plain) end",
	},
	"string.format": {
		doc: "Returns a formatted version of its variable number of arguments following the description given in its first argument (`%p` is unsupported in the sandbox).",
		annotations: []string{
			"---@param s string|number",
			"---@param ... any",
			"---@return string",
		},
		declaration: "function string.format(s, ...) end",
	},
	"string.gmatch": {
		doc: "Returns an iterator function that, each time it is called, returns the next captures from `pattern` over the string `s`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param init? integer",
			"---@return fun(): string|integer|nil, ...",
		},
		declaration: "function string.gmatch(s, pattern, init) end",
	},
	"string.gsub": {
		doc: "Returns a copy of `s` in which all (or the first `n`, if given) occurrences of the `pattern` have been replaced by a replacement string specified by `repl`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param repl string|number|table|function",
			"---@param n? integer",
			"---@return string",
			"---@return integer count",
		},
		declaration: "function string.gsub(s, pattern, repl, n) end",
	},
	"string.len": {
		doc: "Receives a string and returns its length in bytes.",
		annotations: []string{
			"---@param s string|number",
			"---@return integer",
		},
		declaration: "function string.len(s) end",
	},
	"string.lower": {
		doc: "Receives a string and returns a copy of this string with all uppercase letters changed to lowercase.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.lower(s) end",
	},
	"string.match": {
		doc: "Looks for the first match of `pattern` in the string `s`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param init? integer",
			"---@return any ...",
		},
		declaration: "function string.match(s, pattern, init) end",
	},
	"string.rep": {
		doc: "Returns a string that is the concatenation of `n` copies of the string `s` separated by the string `sep`.",
		annotations: []string{
			"---@param s string|number",
			"---@param n integer",
			"---@param sep? string|number",
			"---@return string",
		},
		declaration: "function string.rep(s, n, sep) end",
	},
	"string.reverse": {
		doc: "Returns a string that is the string `s` reversed.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.reverse(s) end",
	},
	"string.sub": {
		doc: "Returns the substring of `s` that starts at `i` and continues until `j`.",
		annotations: []string{
			"---@param s string|number",
			"---@param i integer",
			"---@param j? integer",
			"---@return string",
		},
		declaration: "function string.sub(s, i, j) end",
	},
	"string.upper": {
		doc: "Receives a string and returns a copy of this string with all lowercase letters changed to uppercase.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.upper(s) end",
	},

	// table library
	"table.concat": {
		doc: "Given a list where all elements are strings or numbers, returns the string `list[i]..sep..list[i+1]...sep..list[j]`.",
		annotations: []string{
			"---@param list table",
			"---@param sep? string",
			"---@param i? integer",
			"---@param j? integer",
			"---@return string",
		},
		declaration: "function table.concat(list, sep, i, j) end",
	},
	"table.create": {
		doc: "Creates a new empty table, preallocating memory for `nseq` sequence elements and `nrec` non-sequence elements.",
		annotations: []string{
			"---@param nseq integer",
			"---@param nrec? integer",
			"---@return table",
		},
		declaration: "function table.create(nseq, nrec) end",
	},
	"table.insert": {
		doc: "Inserts element `value` at position `pos` in `list` (defaulting to `#list + 1`).",
		annotations: []string{
			"---@overload fun(list: table, value: any)",
			"---@param list table",
			"---@param pos integer",
			"---@param value any",
		},
		declaration: "function table.insert(list, pos, value) end",
	},
	"table.move": {
		doc: "Moves elements from the table `a1` to the table `a2` (defaulting to `a1`).",
		annotations: []string{
			"---@param a1 table",
			"---@param f integer",
			"---@param e integer",
			"---@param t integer",
			"---@param a2? table",
			"---@return table a2",
		},
		declaration: "function table.move(a1, f, e, t, a2) end",
	},
	"table.pack": {
		doc: `Returns a new table with all arguments stored into keys ` + "`1, 2, ...`" + ` and with a field ` + "`\"n\"`" + ` with the total number of arguments.`,
		annotations: []string{
			"---@param ... any",
			"---@return table",
		},
		declaration: "function table.pack(...) end",
	},
	"table.remove": {
		doc: "Removes from `list` the element at position `pos`, returning the value of the removed element.",
		annotations: []string{
			"---@param list table",
			"---@param pos? integer",
			"---@return any",
		},
		declaration: "function table.remove(list, pos) end",
	},
	"table.sort": {
		doc: "Sorts the list elements in a given order, in-place, from `list[1]` to `list[#list]`.",
		annotations: []string{
			"---@generic T",
			"---@param list T[]",
			"---@param comp? fun(a: T, b: T): boolean",
		},
		declaration: "function table.sort(list, comp) end",
	},
	"table.unpack": {
		doc: "Returns the elements from the given list (`list[i], list[i+1], ..., list[j]`).",
		annotations: []string{
			"---@generic T",
			"---@param list T[]",
			"---@param i? integer",
			"---@param j? integer",
			"---@return T ...",
		},
		declaration: "function table.unpack(list, i, j) end",
	},

	// utf8 library
	"utf8.char": {
		doc: "Receives zero or more integers, converts each one to its corresponding UTF-8 byte sequence, and returns a string with the concatenation of all these sequences.",
		annotations: []string{
			"---@param ... integer",
			"---@return string",
		},
		declaration: "function utf8.char(...) end",
	},
	"utf8.charpattern": {
		doc:         "The pattern which matches exactly one UTF-8 byte sequence, assuming that the subject is a valid UTF-8 string.",
		annotations: []string{"---@type string"},
		declaration: `utf8.charpattern = "[\0-\x7F\xC2-\xFD][\x80-\xBF]*"`,
	},
	"utf8.codepoint": {
		doc: "Returns the codepoints (as integers) from all characters in `s` that start between byte position `i` and `j` (both included).",
		annotations: []string{
			"---@param s string",
			"---@param i? integer",
			"---@param j? integer",
			"---@param lax? boolean",
			"---@return integer ...",
		},
		declaration: "function utf8.codepoint(s, i, j, lax) end",
	},
	"utf8.codes": {
		doc: "Returns values so that `for p, c in utf8.codes(s) do ... end` iterates over all UTF-8 characters in string `s`.",
		annotations: []string{
			"---@param s string",
			"---@param lax? boolean",
			"---@return fun(s: string, p: integer): integer, integer",
			"---@return string",
			"---@return integer",
		},
		declaration: "function utf8.codes(s, lax) end",
	},
	"utf8.len": {
		doc: "Returns the number of UTF-8 characters in string `s` that start between positions `i` and `j` (both inclusive), or `nil` plus the position of the first invalid byte.",
		annotations: []string{
			"---@param s string",
			"---@param i? integer",
			"---@param j? integer",
			"---@param lax? boolean",
			"---@return integer?",
			"---@return integer? errpos",
		},
		declaration: "function utf8.len(s, i, j, lax) end",
	},
	"utf8.offset": {
		doc: "Returns the start and end byte positions of the `n`-th character in `s` starting from position `i`.",
		annotations: []string{
			"---@param s string",
			"---@param n integer",
			"---@param i? integer",
			"---@return integer? startpos",
			"---@return integer? endpos",
		},
		declaration: "function utf8.offset(s, n, i) end",
	},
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
		if description, ok := luaLibraryClassDescriptions[library]; ok {
			fmt.Fprintf(&builder, "---%s\n", description)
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
	definition, ok := luaSymbolDefinitions[symbol]
	if !ok {
		builder.WriteString("---@type any\n")
		fmt.Fprintf(builder, "%s = nil\n", symbol)
		return
	}
	if definition.doc != "" {
		fmt.Fprintf(builder, "---%s\n", definition.doc)
	}
	for _, annotation := range definition.annotations {
		builder.WriteString(annotation)
		builder.WriteByte('\n')
	}
	declaration := definition.declaration
	if symbol == "_VERSION" && luaVersion != "" {
		declaration = fmt.Sprintf("_VERSION = %s", strconv.Quote(luaVersion))
	}
	builder.WriteString(declaration)
	builder.WriteByte('\n')
}
