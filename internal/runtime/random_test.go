package runtime

import (
	"io"
	"math"
	"math/bits"
	"testing"

	"github.com/stretchr/testify/assert"
)

func referenceXoshiro256Seed(first, second uint64) [4]uint64 {
	state := [4]uint64{first, 0xff, second, 0}
	for range randomSeedSpreadRounds {
		state0 := state[0]
		state1 := state[1]
		state2 := state[2] ^ state0
		state3 := state[3] ^ state1
		state[0] = state0 ^ state3
		state[1] = state1 ^ state2
		state[2] = state2 ^ (state1 << 17)
		state[3] = bits.RotateLeft64(state3, 45)
	}
	return state
}

func referenceXoshiro256Next(state *[4]uint64) uint64 {
	state0 := state[0]
	state1 := state[1]
	state2 := state[2] ^ state0
	state3 := state[3] ^ state1
	result := bits.RotateLeft64(state1*5, 7) * 9
	state[0] = state0 ^ state3
	state[1] = state1 ^ state2
	state[2] = state2 ^ (state1 << 17)
	state[3] = bits.RotateLeft64(state3, 45)
	return result
}

func TestZeroSeedRandomStateMatchesSpread(t *testing.T) {
	expected := referenceXoshiro256Seed(0, 0)
	assert.Equal(t, expected, zeroSeedRandomState)
}

func TestSeedRandomMatchesReferenceForZeroAndNonzeroSeeds(t *testing.T) {
	seeds := [][2]uint64{
		{0, 0},
		{1, 0},
		{0, 1},
		{42, 0},
		{20261205, 0},
		{123456789, 987654321},
		{math.MaxUint64, 0},
		{math.MaxUint64, math.MaxUint64},
	}

	runtimeInstance := New(io.Discard)
	for _, seed := range seeds {
		runtimeInstance.SeedRandom(seed[0], seed[1])
		refState := referenceXoshiro256Seed(seed[0], seed[1])
		assert.Equal(t, refState, runtimeInstance.randomState, "state mismatch for seed (%d, %d)", seed[0], seed[1])

		for draw := range 16 {
			got := runtimeInstance.NextRandomUint64()
			want := referenceXoshiro256Next(&refState)
			assert.Equal(t, want, got, "draw %d mismatch for seed (%d, %d)", draw, seed[0], seed[1])
		}
	}
}
