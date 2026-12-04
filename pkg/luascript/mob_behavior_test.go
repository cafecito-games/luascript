package luascript_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

const retreatLeafSource = `
return function(ctx, args)
	if not ctx.has_target then
		return "failure"
	end
	if ctx.self_hp > args.retreat_hp then
		return "failure"
	end
	if ctx.distance >= args.desired_distance then
		return "success"
	end
	if ctx.retreat() then
		return "running"
	end
	return "failure"
end
`

const castOrAttackLeafSource = `
return function(ctx, args)
	if not ctx.has_target then
		return "failure"
	end
	if ctx.cast(args.spell_slot) then
		return "success"
	end
	if ctx.distance <= 1 and ctx.attack() then
		return "success"
	end
	if ctx.chase() then
		return "running"
	end
	return "failure"
end
`

type stagedIntent struct {
	action string
	slot   int64
}

func runMobLeaf(
	t *testing.T,
	instance *luascript.VM,
	chunk *luascript.Chunk,
	selfHP int64,
	distance int64,
	hasTarget bool,
	eligibleSlots []int64,
	args map[string]luascript.Value,
) (status string, committed *stagedIntent, usage luascript.Usage, err error) {
	t.Helper()

	var staged *stagedIntent
	stage := func(call *luascript.HostCall, action string, slot int64) ([]luascript.Value, error) {
		call.ChargeExecution(25)
		if staged != nil {
			return []luascript.Value{luascript.Bool(false)}, nil
		}
		staged = &stagedIntent{action: action, slot: slot}
		return []luascript.Value{luascript.Bool(true)}, nil
	}

	ctxTable := luascript.FrozenTable(map[string]luascript.Value{
		"self_hp":    luascript.Int(selfHP),
		"distance":   luascript.Int(distance),
		"has_target": luascript.Bool(hasTarget),
		"tick":       luascript.Int(100),
		"attack": luascript.Func("attack", func(call *luascript.HostCall) ([]luascript.Value, error) {
			return stage(call, "attack", 0)
		}),
		"chase": luascript.Func("chase", func(call *luascript.HostCall) ([]luascript.Value, error) {
			return stage(call, "chase", 0)
		}),
		"retreat": luascript.Func("retreat", func(call *luascript.HostCall) ([]luascript.Value, error) {
			return stage(call, "retreat", 0)
		}),
		"cast": luascript.Func("cast", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeExecution(25)
			slot, argErr := call.ArgInt(0)
			if argErr != nil {
				return []luascript.Value{luascript.Bool(false)}, nil
			}
			if !slices.Contains(eligibleSlots, slot) {
				return []luascript.Value{luascript.Bool(false)}, nil
			}
			return stage(call, "cast", slot)
		}),
	})

	result, callErr := instance.Call(chunk, luascript.CallOptions{}, ctxTable, luascript.FrozenTable(args))
	if callErr != nil {
		// Fail closed: discard any staged intent when the script faults or exhausts quota.
		return "failure", nil, result.Usage, callErr
	}

	gotStatus, ok := result.First().AsString()
	if !ok || (gotStatus != "running" && gotStatus != "success" && gotStatus != "failure") {
		return "failure", nil, result.Usage, nil
	}
	if gotStatus == "failure" {
		return "failure", nil, result.Usage, nil
	}
	return gotStatus, staged, result.Usage, nil
}

func TestMobBehaviorLeafStatusesAndIntentValidation(t *testing.T) {
	retreatChunk, err := luascript.Compile("lua:retreat-low-hp", []byte(retreatLeafSource), luascript.CompileOptions{})
	require.NoError(t, err)

	castChunk, err := luascript.Compile("lua:cast-or-attack", []byte(castOrAttackLeafSource), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	retreatArgs := map[string]luascript.Value{
		"retreat_hp":       luascript.Int(30),
		"desired_distance": luascript.Int(6),
	}

	// Low HP and too close -> running + retreat staged.
	status, intent, usage, err := runMobLeaf(t, instance, retreatChunk, 20, 2, true, nil, retreatArgs)
	require.NoError(t, err)
	assert.Equal(t, "running", status)
	require.NotNil(t, intent)
	assert.Equal(t, "retreat", intent.action)
	assert.Positive(t, usage.ExecutionUnits)
	assert.Positive(t, usage.MemoryBytes)

	// Reached desired distance -> success, no action needed.
	status, intent, _, err = runMobLeaf(t, instance, retreatChunk, 20, 6, true, nil, retreatArgs)
	require.NoError(t, err)
	assert.Equal(t, "success", status)
	assert.Nil(t, intent)

	// Healthy HP -> failure (yields to native branch).
	status, intent, _, err = runMobLeaf(t, instance, retreatChunk, 80, 2, true, nil, retreatArgs)
	require.NoError(t, err)
	assert.Equal(t, "failure", status)
	assert.Nil(t, intent)

	// Spoofed cast slot rejected -> falls back to chase.
	status, intent, _, err = runMobLeaf(t, instance, castChunk, 100, 4, true, []int64{1, 2}, map[string]luascript.Value{
		"spell_slot": luascript.Int(99),
	})
	require.NoError(t, err)
	assert.Equal(t, "running", status)
	require.NotNil(t, intent)
	assert.Equal(t, "chase", intent.action)

	// Eligible cast slot accepted -> success + cast(2).
	status, intent, _, err = runMobLeaf(t, instance, castChunk, 100, 4, true, []int64{1, 2}, map[string]luascript.Value{
		"spell_slot": luascript.Int(2),
	})
	require.NoError(t, err)
	assert.Equal(t, "success", status)
	require.NotNil(t, intent)
	assert.Equal(t, "cast", intent.action)
	assert.Equal(t, int64(2), intent.slot)
}

func TestExhaustedScriptAfterStagedActionDiscardsIntent(t *testing.T) {
	source := []byte(`
		return function(ctx, args)
			ctx.retreat()
			while true do end
		end
	`)
	chunk, err := luascript.Compile("lua:infinite-after-retreat", source, luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	status, intent, usage, err := runMobLeaf(t, instance, chunk, 10, 1, true, nil, nil)
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	assert.Equal(t, "failure", status)
	assert.Nil(t, intent)
	assert.GreaterOrEqual(t, usage.ExecutionUnits, luascript.DefaultMaxExecutionUnits)
}
