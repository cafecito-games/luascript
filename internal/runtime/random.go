package runtime

import "math/bits"

const (
	// randomFloatShift discards the lowest 11 bits of a 64-bit random integer,
	// leaving 53 uniformly distributed bits for an IEEE 754 float64 significand.
	randomFloatShift = 64 - 53
	// randomFloatScale is 2^-53, mapping a 53-bit unsigned integer into [0, 1).
	randomFloatScale = 0x1p-53
	// randomSeedSpreadRounds is the number of initial xoshiro256** steps
	// discarded by Lua 5.5 after seeding to mix the seed bits.
	randomSeedSpreadRounds = 16
)

// zeroSeedRandomState is the xoshiro256** state after seeding with (0, 0) and
// discarding randomSeedSpreadRounds outputs.
var zeroSeedRandomState = [4]uint64{
	0xc4e5dc5a2a80f13a,
	0xca305206fdc9963b,
	0x8dafad280965941a,
	0x673b6126b21db35c,
}

// SeedRandom initializes the runtime's xoshiro256** PRNG using Lua 5.5's
// two-component seeding algorithm.
func (r *Runtime) SeedRandom(first, second uint64) {
	if first == 0 && second == 0 {
		r.randomState = zeroSeedRandomState
		return
	}
	r.randomState[0] = first
	r.randomState[1] = 0xff
	r.randomState[2] = second
	r.randomState[3] = 0
	for range randomSeedSpreadRounds {
		r.NextRandomUint64()
	}
}

// NextRandomUint64 advances the runtime's xoshiro256** PRNG and returns the
// next 64-bit unsigned integer.
func (r *Runtime) NextRandomUint64() uint64 {
	state0 := r.randomState[0]
	state1 := r.randomState[1]
	state2 := r.randomState[2] ^ state0
	state3 := r.randomState[3] ^ state1
	result := bits.RotateLeft64(state1*5, 7) * 9
	r.randomState[0] = state0 ^ state3
	r.randomState[1] = state1 ^ state2
	r.randomState[2] = state2 ^ (state1 << 17)
	r.randomState[3] = bits.RotateLeft64(state3, 45)
	return result
}

// RandomFloat returns a uniformly distributed float64 in [0, 1).
func (r *Runtime) RandomFloat() float64 {
	return float64(r.NextRandomUint64()>>randomFloatShift) * randomFloatScale
}

// RandomUint64Range returns a uniformly distributed uint64 in [0, span]
// inclusive using Lua 5.5's unbiased bitmask rejection algorithm, charging
// execution units for any rejection retry draws.
func (r *Runtime) RandomUint64Range(span uint64) uint64 {
	value := r.NextRandomUint64()
	if (span & (span + 1)) == 0 {
		return value & span
	}
	mask := span
	mask |= mask >> 1
	mask |= mask >> 2
	mask |= mask >> 4
	mask |= mask >> 8
	mask |= mask >> 16
	mask |= mask >> 32
	for {
		value &= mask
		if value <= span {
			return value
		}
		r.RequireCPU(1)
		value = r.NextRandomUint64()
	}
}
