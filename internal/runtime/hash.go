package runtime

import "reflect"

type identifiable interface {
	objectID() uint64
}

// hashScalar hashes a 64-bit scalar representation (integers, floats, booleans,
// and strings whose hash is precomputed in their scalar word) using the
// MurmurHash3 64-bit finalizer (fmix64).
func hashScalar(x uint64, seed uintptr) uintptr {
	x ^= uint64(seed)
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	return uintptr(x)
}

// hashInterface deterministically hashes non-scalar Lua values without relying
// on Go runtime internals or heap pointer addresses.
func hashInterface(i any, seed uintptr) uintptr {
	switch value := i.(type) {
	case *Closure:
		return hashClosure(value, seed)
	case identifiable:
		return hashScalar(value.objectID(), seed)
	case string:
		return hashScalar(hashStringBytes(value), seed)
	case LightUserData:
		return hashInterface(value.Data, seed)
	default:
		if i == nil {
			return hashScalar(0, seed)
		}
		// Deterministic hash based on the concrete Go type name for registry keys
		// and other non-Lua comparable structs.
		return hashScalar(hashStringBytes(reflect.TypeOf(i).String()), seed)
	}
}

func hashClosure(c *Closure, seed uintptr) uintptr {
	if c == nil {
		return hashScalar(0, seed)
	}
	var h uint64
	if c.Code != nil {
		h = c.Code.id
	}
	for idx, upvalue := range c.Upvalues {
		h ^= upvalue.id + 0x9e3779b97f4a7c15 + uint64(idx)
		h = uint64(hashScalar(h, 0))
	}
	return hashScalar(h, seed)
}

func hashStringBytes(s string) uint64 {
	var h uint64 = 14695981039346656037
	for idx := range len(s) {
		h ^= uint64(s[idx])
		h *= 1099511628211
	}
	return h
}
