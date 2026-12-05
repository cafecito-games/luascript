package runtime

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unsafe"
)

func stringValueToNumber(v Value) (int64, float64, NumberType) {
	if v.scalar < hashedStringTag {
		var bs [8]byte
		binary.LittleEndian.PutUint64(bs[:], v.scalar)
		return StringToNumber(unsafe.String(&bs[0], int(v.scalar>>56)))
	}
	return StringToNumber(v.iface.(string))
}

// NumberType represents a type of number
type NumberType uint16

const (
	// IsFloat is the type of Floats
	IsFloat NumberType = 1 << iota
	// IsInt is the type of Ints
	IsInt
	// NaN is the type of values which are not numbers
	NaN
	// NaI is a type for values which a not Ints
	NaI
)

func numberType(v Value) NumberType {
	switch v.iface.(type) {
	case int64:
		return IsInt
	case float64:
		return IsFloat
	default:
		return NaN
	}
}

// ToNumber returns x as a Float or Int, and the type (IsFloat, IsInt or NaN).
func ToNumber(v Value) (int64, float64, NumberType) {
	switch v.iface.(type) {
	case int64:
		return v.AsInt(), 0, IsInt
	case float64:
		return 0, v.AsFloat(), IsFloat
	case string:
		return stringValueToNumber(v)
	}
	return 0, 0, NaN
}

// ToNumberValue returns the Value v as a Float or Int, and if it is a number.
// If it is not a number, it returns v unchanged and NaN.
func ToNumberValue(v Value) (Value, NumberType) {
	switch v.NumberType() {
	case IntType:
		return v, IsInt
	case FloatType:
		return v, IsFloat
	}
	if _, ok := v.iface.(string); ok {
		n, f, tp := stringValueToNumber(v)
		switch tp {
		case IsInt:
			return IntValue(n), IsInt
		case IsFloat:
			return FloatValue(f), IsFloat
		}
	}
	return v, NaN
}

// ToInt returns v as an Int and true if v is actually a valid integer.
func ToInt(v Value) (int64, bool) {
	if n, ok := v.TryInt(); ok {
		return n, true
	}
	if f, ok := v.TryFloat(); ok {
		n, tp := FloatToInt(f)
		return n, tp == IsInt
	}
	if _, ok := v.iface.(string); ok {
		n, f, tp := stringValueToNumber(v)
		switch tp {
		case IsInt:
			return n, true
		case IsFloat:
			ni, ntp := FloatToInt(f)
			return ni, ntp == IsInt
		}
	}
	return 0, false
}

// ClampToInt converts a Lua integer to an int, saturating at the bounds of int
// instead of wrapping. Where int is 32 bits, a plain int(n) turns a large
// position, count or level into an unrelated small one: string.sub(s, 2^32+1)
// would start at position 1. A saturated value stays out of range, which is
// what callers already check for. Where int is 64 bits this is a plain
// conversion.
func ClampToInt(n int64) int {
	if n > math.MaxInt {
		return math.MaxInt
	}
	if n < math.MinInt {
		return math.MinInt
	}
	return int(n)
}

// ToIntNoString returns v as an Int and true if v is actually a valid integer.
func ToIntNoString(v Value) (int64, bool) {
	switch v.iface.(type) {
	case int64:
		return v.AsInt(), true
	case float64:
		n, tp := FloatToInt(v.AsFloat())
		return n, tp == IsInt
	}
	return 0, false
}

// ToFloat returns v as a FLoat and true if v is a valid float.
func ToFloat(v Value) (float64, bool) {
	switch v.iface.(type) {
	case int64:
		return float64(v.AsInt()), true
	case float64:
		return v.AsFloat(), true
	case string:
		n, f, tp := stringValueToNumber(v)
		switch tp {
		case IsInt:
			return float64(n), true
		case IsFloat:
			return f, true
		}
	}
	return 0, false
}

// FloatToInt turns a float64 into an int64 if possible.
func FloatToInt(f float64) (int64, NumberType) {
	if math.Trunc(f) != f {
		return 0, NaI
	}
	if f < float64(math.MinInt64) || f >= float64(math.MaxInt64) {
		return 0, NaI
	}
	return int64(f), IsInt
}

//
// String
//

func isLuaSpace(b byte) bool {
	return b == ' ' || b == '\f' || b == '\n' || b == '\r' || b == '\t' || b == '\v'
}

func trimLuaSpace(s string) string {
	start := 0
	for start < len(s) && isLuaSpace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isLuaSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func StringToNumber(s string) (n int64, f float64, tp NumberType) {
	s = trimLuaSpace(s)
	var err error
	if len(s) == 0 || strings.IndexByte(s, '_') >= 0 {
		tp = NaN
		return
	}
	var i0 = 0
	// If the string starts with -?0[xX] then it may be an hex number
	switch s[0] {
	case '+':
		s = s[1:]
		if len(s) == 0 || s[0] == '+' || s[0] == '-' {
			tp = NaN
			return
		}
	case '-':
		i0++
		if len(s) == 1 || s[1] == '+' || s[1] == '-' {
			tp = NaN
			return
		}
	}
	var isHex = len(s) >= 2+i0 && s[i0] == '0' && (s[i0+1] == 'x' || s[i0+1] == 'X')
	var isFloat = isHex && strings.ContainsAny(s, ".pP") || !isHex && strings.ContainsAny(s, ".eE")
	if isFloat {
		// This is to make strconv.ParseFloat happy
		if isHex && !strings.ContainsAny(s, "pP") {
			s = s + "p0"
		}
		f, err = strconv.ParseFloat(s, 64)
		if err != nil && f == 0 {
			tp = NaN
			return
		}
		tp = IsFloat
		return
	}

	// If s is an hex number, it is parsed as a uint of 64 bits
	if isHex {
		us := s[2+i0:]
		if len(us) > 16 {
			prefix := us[:len(us)-16]
			for idx := range len(prefix) {
				if !isHexDigit(prefix[idx]) {
					tp = NaN
					return
				}
			}
			us = us[len(us)-16:]
		}
		un, err := strconv.ParseUint(us, 16, 64)
		if err != nil {
			tp = NaN
			return
		}
		n = int64(un)
		if s[0] == '-' {
			n = -n
		}
		tp = IsInt
		return
	}
	n, err = strconv.ParseInt(s, 10, 64)
	if err != nil {
		if err.(*strconv.NumError).Err == strconv.ErrRange {
			// Try a float instead
			f, err = strconv.ParseFloat(s, 64)
			if err == nil || f != 0 {
				tp = IsFloat
				return
			}
		}
		tp = NaN
		return
	}
	tp = IsInt
	return
}
