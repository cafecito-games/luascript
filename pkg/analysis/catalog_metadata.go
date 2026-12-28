package analysis

// builtinMetadata is the hand-written documentation for one sandbox global or
// library member. It decorates a name the live environment provides and never
// decides membership.
type builtinMetadata struct {
	summary     string
	annotations []string
	declaration string
}

var libraryMetadata = map[string]string{
	"coroutine": "Sandboxed Lua 5.5 coroutine library.",
	"math":      "Sandboxed, deterministic Lua 5.5 math library.",
	"string":    "Sandboxed Lua 5.5 string library (excludes dump, pack, packsize, and unpack).",
	"table":     "Sandboxed Lua 5.5 table library.",
	"utf8":      "Sandboxed Lua 5.5 UTF-8 library.",
}

var builtinSymbolMetadata = map[string]builtinMetadata{
	// Base globals
	"_G": {
		summary:     "A global variable (not a function) that holds the global environment.",
		annotations: []string{"---@type table"},
		declaration: "_G = {}",
	},
	"_VERSION": {
		summary:     "A global variable (not a function) that holds a string containing the running Lua version.",
		annotations: []string{"---@type string"},
		declaration: `_VERSION = "Lua 5.5"`,
	},
	"assert": {
		summary: "Raises an error if the value of its argument `v` is false (i.e., `nil` or `false`); otherwise, returns all its arguments.",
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
		summary: "Raises an error with `message` as the error object. This function never returns.",
		annotations: []string{
			"---@param message any",
			"---@param level? integer",
		},
		declaration: "function error(message, level) end",
	},
	"getmetatable": {
		summary: "Returns the metatable of `object`, or `nil` if it has no metatable. If the metatable has a `__metatable` field, returns that value.",
		annotations: []string{
			"---@param object any",
			"---@return any",
		},
		declaration: "function getmetatable(object) end",
	},
	"ipairs": {
		summary: "Returns three values (an iterator function, the table `t`, and `0`) to iterate over integer keys `1, 2, ...` until the first absent index.",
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
		summary: "Allows a program to traverse all fields of a table, returning the next index and its associated value.",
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
		summary: "Returns up to four values (an iterator function, the state `t`, `nil`, and an optional closing value) to iterate over all key-value pairs of `t`, honoring the `__pairs` metamethod if present.",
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
		summary: "Calls function `f` with the given arguments in protected mode, catching any runtime error.",
		annotations: []string{
			"---@param f function",
			"---@param ... any",
			"---@return boolean status",
			"---@return any ...",
		},
		declaration: "function pcall(f, ...) end",
	},
	"rawequal": {
		summary: "Checks whether `v1` is equal to `v2`, without invoking the `__eq` metamethod.",
		annotations: []string{
			"---@param v1 any",
			"---@param v2 any",
			"---@return boolean",
		},
		declaration: "function rawequal(v1, v2) end",
	},
	"rawget": {
		summary: "Gets the real value of `table[index]`, without invoking the `__index` metamethod.",
		annotations: []string{
			"---@param table table",
			"---@param index any",
			"---@return any",
		},
		declaration: "function rawget(table, index) end",
	},
	"rawlen": {
		summary: "Returns the length of the object `v` (a table or a string), without invoking the `__len` metamethod.",
		annotations: []string{
			"---@param v table|string",
			"---@return integer",
		},
		declaration: "function rawlen(v) end",
	},
	"rawset": {
		summary: "Sets the real value of `table[index]` to `value`, without invoking the `__newindex` metamethod.",
		annotations: []string{
			"---@param table table",
			"---@param index any",
			"---@param value any",
			"---@return table",
		},
		declaration: "function rawset(table, index, value) end",
	},
	"require": {
		summary: "Loads the module `name` through the host's module loader and returns its value, or `true` if it returns `nil`. A loaded module is cached for the rest of the call into the VM; a failed load raises an error.",
		annotations: []string{
			"---@param name string",
			"---@return any",
		},
		declaration: "function require(name) end",
	},
	"select": {
		summary: `If ` + "`index`" + ` is a number, returns all arguments after argument number ` + "`index`" + `; if ` + "`\"#\"`" + `, returns the total number of extra arguments.`,
		annotations: []string{
			`---@param index integer|"#"`,
			"---@param ... any",
			"---@return any ...",
		},
		declaration: "function select(index, ...) end",
	},
	"setmetatable": {
		summary: "Sets the metatable for the given table. Raises an error if the original metatable has a `__metatable` field.",
		annotations: []string{
			"---@param table table",
			"---@param metatable? table",
			"---@return table",
		},
		declaration: "function setmetatable(table, metatable) end",
	},
	"tonumber": {
		summary: "Tries to convert its argument `e` to a number, optionally interpreting a string in the given `base` (2..36).",
		annotations: []string{
			"---@param e any",
			"---@param base? integer",
			"---@return number?",
		},
		declaration: "function tonumber(e, base) end",
	},
	"tostring": {
		summary: "Receives a value of any type and converts it to a string in a deterministic human-readable format.",
		annotations: []string{
			"---@param v any",
			"---@return string",
		},
		declaration: "function tostring(v) end",
	},
	"type": {
		summary: "Returns the type of its only argument, coded as a string.",
		annotations: []string{
			"---@param v any",
			`---@return "nil"|"number"|"string"|"boolean"|"table"|"function"|"thread"|"userdata"`,
		},
		declaration: "function type(v) end",
	},
	"xpcall": {
		summary: "Calls function `f` in protected mode with a message handler `msgh` invoked on error.",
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
		summary: "Closes coroutine `co`, closing all its pending to-be-closed variables and putting it in a dead state.",
		annotations: []string{
			"---@param co thread",
			"---@return boolean noerror",
			"---@return any errorobject",
		},
		declaration: "function coroutine.close(co) end",
	},
	"coroutine.create": {
		summary: "Creates a new coroutine with body `f`.",
		annotations: []string{
			"---@param f function",
			"---@return thread",
		},
		declaration: "function coroutine.create(f) end",
	},
	"coroutine.isyieldable": {
		summary: "Returns true when the coroutine `co` (defaulting to the running coroutine) can yield.",
		annotations: []string{
			"---@param co? thread",
			"---@return boolean",
		},
		declaration: "function coroutine.isyieldable(co) end",
	},
	"coroutine.resume": {
		summary: "Starts or continues the execution of coroutine `co`.",
		annotations: []string{
			"---@param co thread",
			"---@param ... any",
			"---@return boolean success",
			"---@return any ...",
		},
		declaration: "function coroutine.resume(co, ...) end",
	},
	"coroutine.running": {
		summary: "Returns the running coroutine plus a boolean, true when the running coroutine is the main one.",
		annotations: []string{
			"---@return thread running",
			"---@return boolean ismain",
		},
		declaration: "function coroutine.running() end",
	},
	"coroutine.status": {
		summary: "Returns the status of coroutine `co` as a string.",
		annotations: []string{
			"---@param co thread",
			`---@return "running"|"suspended"|"normal"|"dead"`,
		},
		declaration: "function coroutine.status(co) end",
	},
	"coroutine.wrap": {
		summary: "Creates a new coroutine with body `f` and returns a function that resumes the coroutine each time it is called.",
		annotations: []string{
			"---@param f function",
			"---@return fun(...): ...",
		},
		declaration: "function coroutine.wrap(f) end",
	},
	"coroutine.yield": {
		summary: "Suspends the execution of the calling coroutine.",
		annotations: []string{
			"---@param ... any",
			"---@return any ...",
		},
		declaration: "function coroutine.yield(...) end",
	},

	// math library
	"math.abs": {
		summary: "Returns the maximum value between `x` and `-x`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@return T",
		},
		declaration: "function math.abs(x) end",
	},
	"math.acos": {
		summary: "Returns the arc cosine of `x` (in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.acos(x) end",
	},
	"math.asin": {
		summary: "Returns the arc sine of `x` (in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.asin(x) end",
	},
	"math.atan": {
		summary: "Returns the arc tangent of `y / x` (in radians), using the signs of both arguments to find the quadrant.",
		annotations: []string{
			"---@param y number",
			"---@param x? number",
			"---@return number",
		},
		declaration: "function math.atan(y, x) end",
	},
	"math.ceil": {
		summary: "Returns the smallest integral value greater than or equal to `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
		},
		declaration: "function math.ceil(x) end",
	},
	"math.cos": {
		summary: "Returns the cosine of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.cos(x) end",
	},
	"math.deg": {
		summary: "Converts the angle `x` from radians to degrees.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.deg(x) end",
	},
	"math.exp": {
		summary: "Returns the value `e^x` (where `e` is the base of natural logarithms).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.exp(x) end",
	},
	"math.floor": {
		summary: "Returns the largest integral value less than or equal to `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
		},
		declaration: "function math.floor(x) end",
	},
	"math.fmod": {
		summary: "Returns the remainder of the division of `x` by `y` that rounds the quotient towards zero.",
		annotations: []string{
			"---@param x number",
			"---@param y number",
			"---@return number",
		},
		declaration: "function math.fmod(x, y) end",
	},
	"math.frexp": {
		summary: "Decomposes `x` into a normalized fraction `m` and an integral power of two `e` such that `x = m * 2^e`.",
		annotations: []string{
			"---@param x number",
			"---@return number m",
			"---@return integer e",
		},
		declaration: "function math.frexp(x) end",
	},
	"math.huge": {
		summary:     "The float value `HUGE_VAL`, a value greater than any other numeric value.",
		annotations: []string{"---@type number"},
		declaration: "math.huge = 1 / 0",
	},
	"math.ldexp": {
		summary: "Returns `m * 2^e`.",
		annotations: []string{
			"---@param m number",
			"---@param e integer",
			"---@return number",
		},
		declaration: "function math.ldexp(m, e) end",
	},
	"math.log": {
		summary: "Returns the logarithm of `x` in the given `base` (defaulting to `e`).",
		annotations: []string{
			"---@param x number",
			"---@param base? number",
			"---@return number",
		},
		declaration: "function math.log(x, base) end",
	},
	"math.max": {
		summary: "Returns the argument with the maximum value, according to the Lua operator `<`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@param ... T",
			"---@return T",
		},
		declaration: "function math.max(x, ...) end",
	},
	"math.maxinteger": {
		summary:     "An integer with the maximum value for an integer.",
		annotations: []string{"---@type integer"},
		declaration: "math.maxinteger = 9223372036854775807",
	},
	"math.min": {
		summary: "Returns the argument with the minimum value, according to the Lua operator `<`.",
		annotations: []string{
			"---@generic T: number",
			"---@param x T",
			"---@param ... T",
			"---@return T",
		},
		declaration: "function math.min(x, ...) end",
	},
	"math.mininteger": {
		summary:     "An integer with the minimum value for an integer.",
		annotations: []string{"---@type integer"},
		declaration: "math.mininteger = -9223372036854775807 - 1",
	},
	"math.modf": {
		summary: "Returns the integral part of `x` and the fractional part of `x`.",
		annotations: []string{
			"---@param x number",
			"---@return integer",
			"---@return number",
		},
		declaration: "function math.modf(x) end",
	},
	"math.pi": {
		summary:     "The value of pi.",
		annotations: []string{"---@type number"},
		declaration: "math.pi = 3.141592653589793",
	},
	"math.rad": {
		summary: "Converts the angle `x` from degrees to radians.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.rad(x) end",
	},
	"math.random": {
		summary: "Returns a deterministic pseudo-random number from the host-seeded PRNG: a float in `[0, 1)` with no arguments, an integer in `[1, m]` with one argument, or an integer in `[m, n]` with two arguments.",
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
		summary: "Seeds the deterministic PRNG and returns the two seed integers actually used.",
		annotations: []string{
			"---@param x? integer",
			"---@param y? integer",
			"---@return integer",
			"---@return integer",
		},
		declaration: "function math.randomseed(x, y) end",
	},
	"math.sin": {
		summary: "Returns the sine of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.sin(x) end",
	},
	"math.sqrt": {
		summary: "Returns the square root of `x`.",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.sqrt(x) end",
	},
	"math.tan": {
		summary: "Returns the tangent of `x` (assumed to be in radians).",
		annotations: []string{
			"---@param x number",
			"---@return number",
		},
		declaration: "function math.tan(x) end",
	},
	"math.tointeger": {
		summary: "If the value `x` is convertible to an integer, returns that integer; otherwise, returns `nil`.",
		annotations: []string{
			"---@param x any",
			"---@return integer?",
		},
		declaration: "function math.tointeger(x) end",
	},
	"math.type": {
		summary: `Returns ` + "`\"integer\"`" + ` if ` + "`x`" + ` is an integer, ` + "`\"float\"`" + ` if it is a float, or ` + "`nil`" + ` if ` + "`x`" + ` is not a number.`,
		annotations: []string{
			"---@param x any",
			`---@return "integer"|"float"|nil`,
		},
		declaration: "function math.type(x) end",
	},
	"math.ult": {
		summary: "Returns a boolean, true if and only if integer `m` is below integer `n` when they are compared as unsigned integers.",
		annotations: []string{
			"---@param m integer",
			"---@param n integer",
			"---@return boolean",
		},
		declaration: "function math.ult(m, n) end",
	},

	// string library
	"string.byte": {
		summary: "Returns the internal numeric codes of the characters `s[i]`, `s[i+1]`, ..., `s[j]`.",
		annotations: []string{
			"---@param s string|number",
			"---@param i? integer",
			"---@param j? integer",
			"---@return integer ...",
		},
		declaration: "function string.byte(s, i, j) end",
	},
	"string.char": {
		summary: "Receives zero or more integers and returns a string with length equal to the number of arguments, in which each character has the internal numeric code equal to its corresponding argument.",
		annotations: []string{
			"---@param ... integer",
			"---@return string",
		},
		declaration: "function string.char(...) end",
	},
	"string.find": {
		summary: "Looks for the first match of `pattern` in the string `s`.",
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
		summary: "Returns a formatted version of its variable number of arguments following the description given in its first argument (`%p` is unsupported in the sandbox).",
		annotations: []string{
			"---@param s string|number",
			"---@param ... any",
			"---@return string",
		},
		declaration: "function string.format(s, ...) end",
	},
	"string.gmatch": {
		summary: "Returns an iterator function that, each time it is called, returns the next captures from `pattern` over the string `s`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param init? integer",
			"---@return fun(): string|integer|nil, ...",
		},
		declaration: "function string.gmatch(s, pattern, init) end",
	},
	"string.gsub": {
		summary: "Returns a copy of `s` in which all (or the first `n`, if given) occurrences of the `pattern` have been replaced by a replacement string specified by `repl`.",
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
		summary: "Receives a string and returns its length in bytes.",
		annotations: []string{
			"---@param s string|number",
			"---@return integer",
		},
		declaration: "function string.len(s) end",
	},
	"string.lower": {
		summary: "Receives a string and returns a copy of this string with all uppercase letters changed to lowercase.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.lower(s) end",
	},
	"string.match": {
		summary: "Looks for the first match of `pattern` in the string `s`.",
		annotations: []string{
			"---@param s string|number",
			"---@param pattern string|number",
			"---@param init? integer",
			"---@return any ...",
		},
		declaration: "function string.match(s, pattern, init) end",
	},
	"string.rep": {
		summary: "Returns a string that is the concatenation of `n` copies of the string `s` separated by the string `sep`.",
		annotations: []string{
			"---@param s string|number",
			"---@param n integer",
			"---@param sep? string|number",
			"---@return string",
		},
		declaration: "function string.rep(s, n, sep) end",
	},
	"string.reverse": {
		summary: "Returns a string that is the string `s` reversed.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.reverse(s) end",
	},
	"string.sub": {
		summary: "Returns the substring of `s` that starts at `i` and continues until `j`.",
		annotations: []string{
			"---@param s string|number",
			"---@param i integer",
			"---@param j? integer",
			"---@return string",
		},
		declaration: "function string.sub(s, i, j) end",
	},
	"string.upper": {
		summary: "Receives a string and returns a copy of this string with all lowercase letters changed to uppercase.",
		annotations: []string{
			"---@param s string|number",
			"---@return string",
		},
		declaration: "function string.upper(s) end",
	},

	// table library
	"table.concat": {
		summary: "Given a list where all elements are strings or numbers, returns the string `list[i]..sep..list[i+1]...sep..list[j]`.",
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
		summary: "Creates a new empty table, preallocating memory for `nseq` sequence elements and `nrec` non-sequence elements.",
		annotations: []string{
			"---@param nseq integer",
			"---@param nrec? integer",
			"---@return table",
		},
		declaration: "function table.create(nseq, nrec) end",
	},
	"table.insert": {
		summary: "Inserts element `value` at position `pos` in `list` (defaulting to `#list + 1`).",
		annotations: []string{
			"---@overload fun(list: table, value: any)",
			"---@param list table",
			"---@param pos integer",
			"---@param value any",
		},
		declaration: "function table.insert(list, pos, value) end",
	},
	"table.move": {
		summary: "Moves elements from the table `a1` to the table `a2` (defaulting to `a1`).",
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
		summary: `Returns a new table with all arguments stored into keys ` + "`1, 2, ...`" + ` and with a field ` + "`\"n\"`" + ` with the total number of arguments.`,
		annotations: []string{
			"---@param ... any",
			"---@return table",
		},
		declaration: "function table.pack(...) end",
	},
	"table.remove": {
		summary: "Removes from `list` the element at position `pos`, returning the value of the removed element.",
		annotations: []string{
			"---@param list table",
			"---@param pos? integer",
			"---@return any",
		},
		declaration: "function table.remove(list, pos) end",
	},
	"table.sort": {
		summary: "Sorts the list elements in a given order, in-place, from `list[1]` to `list[#list]`.",
		annotations: []string{
			"---@generic T",
			"---@param list T[]",
			"---@param comp? fun(a: T, b: T): boolean",
		},
		declaration: "function table.sort(list, comp) end",
	},
	"table.unpack": {
		summary: "Returns the elements from the given list (`list[i], list[i+1], ..., list[j]`).",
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
		summary: "Receives zero or more integers, converts each one to its corresponding UTF-8 byte sequence, and returns a string with the concatenation of all these sequences.",
		annotations: []string{
			"---@param ... integer",
			"---@return string",
		},
		declaration: "function utf8.char(...) end",
	},
	"utf8.charpattern": {
		summary:     "The pattern which matches exactly one UTF-8 byte sequence, assuming that the subject is a valid UTF-8 string.",
		annotations: []string{"---@type string"},
		declaration: `utf8.charpattern = "[\0-\x7F\xC2-\xFD][\x80-\xBF]*"`,
	},
	"utf8.codepoint": {
		summary: "Returns the codepoints (as integers) from all characters in `s` that start between byte position `i` and `j` (both included).",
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
		summary: "Returns values so that `for p, c in utf8.codes(s) do ... end` iterates over all UTF-8 characters in string `s`.",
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
		summary: "Returns the number of UTF-8 characters in string `s` that start between positions `i` and `j` (both inclusive), or `nil` plus the position of the first invalid byte.",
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
		summary: "Returns the start and end byte positions of the `n`-th character in `s` starting from position `i`.",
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
