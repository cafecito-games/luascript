package runtime

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

func compareShortStrings(a, b uint64) int {
	na, nb := int(a>>56), int(b>>56)
	var ba, bb [8]byte
	binary.LittleEndian.PutUint64(ba[:], a)
	binary.LittleEndian.PutUint64(bb[:], b)
	return bytes.Compare(ba[:na], bb[:nb])
}

func compareBytesToString(b []byte, s string) int {
	n := min(len(b), len(s))
	for i := range n {
		if b[i] != s[i] {
			if b[i] < s[i] {
				return -1
			}
			return 1
		}
	}
	return cmp.Compare(len(b), len(s))
}

func compareStringValues(t *Thread, x, y Value) int {
	xShort := x.scalar < hashedStringTag
	yShort := y.scalar < hashedStringTag
	if xShort && yShort {
		return compareShortStrings(x.scalar, y.scalar)
	}
	if xShort {
		var bx [8]byte
		binary.LittleEndian.PutUint64(bx[:], x.scalar)
		return compareBytesToString(bx[:x.scalar>>56], y.iface.(string))
	}
	if yShort {
		var by [8]byte
		binary.LittleEndian.PutUint64(by[:], y.scalar)
		return -compareBytesToString(by[:y.scalar>>56], x.iface.(string))
	}
	sx, sy := x.iface.(string), y.iface.(string)
	if n := min(len(sx), len(sy)); n > 64 {
		t.RequireCPU(uint64(n / 64))
	}
	return strings.Compare(sx, sy)
}

// RawEqual returns two values.  The second one is true if raw equality makes
// sense for x and y.  The first one returns whether x and y are raw equal.
func RawEqual(x, y Value) (bool, bool) {
	if x.Equals(y) {
		return true, true
	}
	switch x.NumberType() {
	case IntType:
		if fy, ok := y.TryFloat(); ok {
			return equalIntAndFloat(x.AsInt(), fy), true
		}
	case FloatType:
		if ny, ok := y.TryInt(); ok {
			return equalIntAndFloat(ny, x.AsFloat()), true
		}
	}
	return false, false
}

// isZero returns true if x is a number and is equal to 0.
func isZero(x Value) bool {
	switch x.iface.(type) {
	case int64:
		return x.AsInt() == 0
	case float64:
		return x.AsFloat() == 0
	}
	return false
}

// isPositive returns true if x is a number and is > 0.
func isPositive(x Value) bool {
	switch x.iface.(type) {
	case int64:
		return x.AsInt() > 0
	case float64:
		return x.AsFloat() > 0
	}
	return false
}

// isNegative returns true if x is a number and is < 0.
func isNegative(x Value) bool {
	switch x.iface.(type) {
	case int64:
		return x.AsInt() < 0
	case float64:
		return x.AsFloat() < 0
	}
	return false
}

func numIsLessOrEqual(x, y Value) bool {
	switch x.iface.(type) {
	case int64:
		switch y.iface.(type) {
		case int64:
			return x.AsInt() <= y.AsInt()
		case float64:
			return leIntAndFloat(x.AsInt(), y.AsFloat())
		}
	case float64:
		switch y.iface.(type) {
		case int64:
			return leFloatAndInt(x.AsFloat(), y.AsInt())
		case float64:
			return x.AsFloat() <= y.AsFloat()
		}
	}
	return false
}

func isLessThan(x, y Value) (bool, bool) {
	switch x.iface.(type) {
	case int64:
		switch y.iface.(type) {
		case int64:
			return x.AsInt() < y.AsInt(), true
		case float64:
			return ltIntAndFloat(x.AsInt(), y.AsFloat()), true
		}
	case float64:
		switch y.iface.(type) {
		case int64:
			return ltFloatAndInt(x.AsFloat(), y.AsInt()), true
		case float64:
			return x.AsFloat() < y.AsFloat(), true
		}
	}
	return false, false
}

func equalIntAndFloat(n int64, f float64) bool {
	if f != f || f < int64LowerBound || f >= int64UpperBound {
		return false
	}
	nf := int64(f)
	return float64(nf) == f && nf == n
}

func eq(t *Thread, x, y Value) (bool, error) {
	if sx, ok := x.iface.(string); ok {
		if sy, ok := y.iface.(string); ok {
			if x.scalar != y.scalar {
				return false, nil
			}
			if x.scalar < hashedStringTag {
				return true, nil
			}
			if len(sx) != len(sy) {
				return false, nil
			}
			if len(sx) > 64 {
				t.RequireCPU(uint64(len(sx) / 64))
			}
			return sx == sy, nil
		}
	}
	if res, ok := RawEqual(x, y); ok {
		return res, nil
	}
	if _, ok := x.TryTable(); ok {
		if _, ok := y.TryTable(); !ok {
			return false, nil
		}
	} else if _, ok := x.TryUserData(); ok {
		if _, ok := y.TryUserData(); !ok {
			return false, nil
		}
	} else {
		return false, nil
	}
	res, err, ok := metabin(t, metaEq, x, y)
	if ok {
		return Truth(res), err
	}
	return false, nil
}

// Lt returns whether x < y is true (and an error if it's not possible to
// compare them).
func Lt(t *Thread, x, y Value) (bool, error) {
	lt, ok := isLessThan(x, y)
	if ok {
		return lt, nil
	}
	if _, ok := x.iface.(string); ok {
		if _, ok := y.iface.(string); ok {
			return compareStringValues(t, x, y) < 0, nil
		}
	}
	res, err, ok := metabin(t, metaLt, x, y)
	if ok {
		return Truth(res), err
	}
	return false, compareError(x, y)
}

// Define exact boundaries of int64 in float64 space.
const (
	// int64LowerBound is exactly -2^63.
	int64LowerBound = float64(math.MinInt64)

	// int64UpperBound is 2^63.
	// math.MaxInt64 is 2^63 - 1. When converted to float64, it rounds UP to 2^63.
	int64UpperBound = float64(math.MaxInt64)
)

// ltIntAndFloat returns true if n < f
func ltIntAndFloat(n int64, f float64) bool {
	if f != f || f < int64LowerBound {
		return false
	}
	if f >= int64UpperBound {
		return true
	}

	fi := int64(f)
	// n is less if:
	// 1. n < fi (Integer part is strictly smaller)
	// 2. n == fi (Integers match) AND f > 0 with a fraction (e.g., 5 < 5.1)
	return n < fi || (n == fi && f > 0 && f != math.Trunc(f))
}

// ltFloatAndInt returns true if f < n
func ltFloatAndInt(f float64, n int64) bool {
	if f != f || f >= int64UpperBound {
		return false
	}
	if f < int64LowerBound {
		return true
	}

	fi := int64(f)
	// f is less if:
	// 1. fi < n (Integer part is strictly smaller)
	// 2. fi == n (Integers match) AND f < 0 with a fraction (e.g., -5.1 < -5)
	return fi < n || (fi == n && f < 0 && f != math.Trunc(f))
}

// leIntAndFloat returns true if n <= f
func leIntAndFloat(n int64, f float64) bool {
	if f != f || f < int64LowerBound {
		return false
	}
	if f >= int64UpperBound {
		return true
	}

	fi := int64(f)
	// n is <= if:
	// 1. n < fi
	// 2. n == fi AND f is "larger or equal" (Positive or Exact)
	//    (e.g., 5 <= 5.0 is True; 5 <= 5.1 is True; -5 <= -5.1 is False)
	return n < fi || (n == fi && (f >= 0 || f == math.Trunc(f)))
}

// leFloatAndInt returns true if f <= n
func leFloatAndInt(f float64, n int64) bool {
	if f != f || f >= int64UpperBound {
		return false
	}
	if f < int64LowerBound {
		return true
	}

	fi := int64(f)
	// f is <= if:
	// 1. fi < n
	// 2. fi == n AND f is "smaller or equal" (Negative or Exact)
	//    (e.g., -5.0 <= -5 is True; -5.1 <= -5 is True; 5.1 <= 5 is False)
	return fi < n || (fi == n && (f < 0 || f == math.Trunc(f)))
}

func le(t *Thread, x, y Value) (bool, error) {
	switch x.NumberType() {
	case IntType:
		switch y.NumberType() {
		case IntType:
			return x.AsInt() <= y.AsInt(), nil
		case FloatType:
			return leIntAndFloat(x.AsInt(), y.AsFloat()), nil
		}
	case FloatType:
		switch y.NumberType() {
		case IntType:
			return leFloatAndInt(x.AsFloat(), y.AsInt()), nil
		case FloatType:
			return x.AsFloat() <= y.AsFloat(), nil
		}
	}
	if _, ok := x.iface.(string); ok {
		if _, ok := y.iface.(string); ok {
			return compareStringValues(t, x, y) <= 0, nil
		}
	}
	res, err, ok := metabin(t, metaLe, x, y)
	if ok {
		return Truth(res), err
	}
	return false, compareError(x, y)
}

func compareError(x, y Value) error {
	tx, ty := x.CustomTypeName(), y.CustomTypeName()
	if tx == ty {
		return fmt.Errorf("attempt to compare two %s values", tx)
	}
	return fmt.Errorf("attempt to compare %s with %s", tx, ty)
}
