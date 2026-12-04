package stringlib

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"unsafe"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/base"
)

func format(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	f, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	s, err := Format(t, f, c.Etc())
	if err != nil {
		return nil, err
	}
	t.RequireBytes(len(s))
	return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
}

var errNotEnoughValues = errors.New("not enough values for format string")

// Format is the base for the implementation of lua string.format()
//
// It works by scanning the verbs in the format string and converting the
// argument corresponding to this verb to the correct type, then calling Go's
// fmt.Sprintf().
//
// It temporarily requires all the memory needed to store the formatted string,
// but releases it before returning so the caller should require memory first
// thing after the call.
func Format(t *rt.Thread, format string, values []rt.Value) (string, error) {
	var tmpMem uint64
	defer func() { t.ReleaseMem(tmpMem) }()
	tmpMem += t.RequireArrSize(unsafe.Sizeof(any(nil)), len(values))
	args := make([]any, len(values))
	j := 0
	tmpMem += t.RequireBytes(len(format))
	outFormat := []byte(format)

	t.RequireCPU(uint64(len(format) + 1))
OuterLoop:
	for i := 0; i < len(format); i++ {
		if format[i] == '%' {
			var (
				start        = i + 1
				arg          any
				length, prec int
				foundDot     bool
				matchedVerb  bool
			)
		ArgLoop:
			for i++; i < len(format); i++ {
				switch format[i] {
				case '%':
					continue OuterLoop
				case 'c':
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					n, ok := rt.ToInt(values[j])
					if !ok {
						return "", errors.New("invalid value for integer format")
					}
					// Like C's printf, %c keeps the low byte of the value.
					arg = []byte{byte(n & 0xff)}
					tmpMem += t.RequireBytes(max(1, length))
					outFormat[i] = 's'
					matchedVerb = true
					break ArgLoop
				case 'b', 'd', 'o', 'x', 'X', 'U', 'i', 'u':
					// integer verbs
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					n, ok := rt.ToInt(values[j])
					if !ok {
						return "", errors.New("invalid value for integer format")
					}
					tmpMem += t.RequireBytes(max(24, length+prec))
					switch format[i] {
					case 'u':
						arg = uint64(n)
						outFormat[i] = 'd'
					case 'i':
						arg = int64(n)
						outFormat[i] = 'd'
					case 'x', 'X':
						arg = uint64(n)
					default:
						arg = int64(n)
					}
					matchedVerb = true
					break ArgLoop
				case 'a', 'A':
					// Hexadecimal float verbs
					outFormat[i] += 'x' - 'a'
					fallthrough
				case 'e', 'E', 'f', 'F', 'g', 'G':
					// float verbs
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					f, ok := rt.ToFloat(values[j])
					if !ok {
						return "", errors.New("invalid value for float format")
					}
					tmpMem += t.RequireBytes(max(64, length+prec))
					arg = float64(f)
					matchedVerb = true
					break ArgLoop
				case 's':
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					s, err := base.ToString(t, values[j])
					if err != nil {
						return "", err
					}
					t.RequireCPU(uint64(len(s)/16 + 1))
					tmpMem += t.RequireBytes(max(len(s), length))
					arg = s
					matchedVerb = true
					break ArgLoop
				case 'q':
					if start < i {
						return "", errors.New("specifier '%q' cannot have modifiers")
					}
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					v := values[j]
					if strVal, isStr := v.TryString(); isStr {
						t.RequireCPU(uint64(len(strVal)/16 + 1))
						tmpMem += t.RequireBytes(len(strVal) + 2)
					}
					if s, ok := quote(v); ok {
						tmpMem += t.RequireBytes(len(s))
						arg = s
						outFormat[i] = 's'
						matchedVerb = true
					} else {
						return "", errors.New("no literal")
					}
					break ArgLoop
				case 'p':
					return "", errors.New("pointer formatting '%p' is disabled")
				case 't':
					if len(args) <= j {
						return "", errNotEnoughValues
					}
					b, ok := values[j].TryBool()
					if !ok {
						return "", errors.New("invalid value for boolean format")
					}
					tmpMem += t.RequireBytes(max(5, length))
					arg = b
					matchedVerb = true
					break ArgLoop
				case '.':
					foundDot = true
				case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
					if foundDot {
						prec = prec*10 + int(format[i]-'0')
						if prec >= 100 {
							return "", errors.New("length too long")
						}
					} else {
						length = length*10 + int(format[i]-'0')
						if length >= 100 {
							return "", errors.New("precision too long")
						}
					}
				case '+', '-', '#', ' ':
					// flag characters
				default:
					// Unrecognised verbs
					return "", errors.New("invalid format string")
				}
			}
			if !matchedVerb {
				return "", errors.New("invalid format string")
			}
			args[j] = arg
			j++
		}
	}
	if j < len(args) {
		args = args[:j]
	}

	// Release temporary memory
	return fmt.Sprintf(string(outFormat), args...), nil
}

// Quote returns a string representing the value as a valid Lua literal if
// possible, the boolean returned indicating success or failure.
func quote(v rt.Value) (string, bool) {
	if v.IsNil() {
		return "nil", true
	}
	switch v.Type() {
	case rt.IntType:
		return strconv.FormatInt(v.AsInt(), 10), true
	case rt.FloatType:
		x := v.AsFloat()
		if math.IsInf(x, 0) {
			// Use an out of range literal to represent infinity.  It works
			// because that parses to infinity
			if x > 0 {
				return "1e9999", true
			} else {
				return "-1e9999", true
			}
		}
		if math.IsNaN(x) {
			return "(0/0)", true
		}
		return rt.FloatToString(x), true
	case rt.BoolType:
		return strconv.FormatBool(v.AsBool()), true
	case rt.StringType:
		return strconv.Quote(v.AsString()), true // An approximation
	default:
		return "", false
	}
}
