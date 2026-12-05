// Command frameloop shows what luascript is for: running designer-authored
// scripts you do not control inside a frame budget, pausing the ones that run
// long, resuming them on later frames, and getting the same result every time.
//
// Run it with:
//
//	go run ./examples/frameloop
//
// The simulation ticks 100 mobs. Each mob runs a behaviour script that the
// host did not write. One of the behaviours is deliberately expensive: it
// cannot finish inside one frame's slice of execution units. Instead of
// failing it, or letting it overrun the frame, the host suspends it and
// resumes it next frame.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

const (
	// mobCount is how many scripted mobs the world holds.
	mobCount = 100
	// frames is how many ticks to simulate.
	frames = 6
	// unitsPerMobPerFrame is each mob's slice of the frame. A behaviour that
	// needs more is suspended and continues next frame. The cheap behaviour
	// costs about 25 units; the expensive one about 6,800, so it takes three
	// slices to decide.
	unitsPerMobPerFrame = 2500
	// vmPoolSize is how many VMs the host keeps. A suspended script holds its
	// VM until it finishes, so the pool bounds how many mobs can be mid-think
	// at once.
	vmPoolSize = 8
	// frameBudget is the wall-clock target the report compares against.
	frameBudget = 16667 * time.Microsecond
)

// behaviours are written in the style a designer would hand over: they read
// the mob's state, call back into the host, and return an action. The host
// chose what they can see and what they can do; nothing else is reachable.
var behaviours = map[string]string{
	// Cheap: a couple of comparisons and one host call.
	"skirmisher": `
		return function(mob)
			if mob.hp < mob.flee_below then
				return "retreat", mob.distance_to_cover()
			end
			if mob.distance_to_target() < 2.0 then
				return "attack", 1
			end
			return "advance", 1
		end
	`,
	// Expensive on purpose: scores every reachable tile before deciding, which
	// does not fit in one frame's slice.
	"tactician": `
		return function(mob)
			local best, best_score = 0, -1e9
			for tile = 1, 420 do
				local cover = (tile * 37) % 11
				local threat = (tile * 17) % 7
				local distance = (tile * 7) % 23
				local score = cover * 3.0 - threat * 2.5 - distance * 0.5
				if mob.hp < 40 then
					score = score + cover * 2.0
				end
				if score > best_score then
					best, best_score = tile, score
				end
			end
			if best_score < 0 then
				return "hold", best
			end
			return "reposition", best
		end
	`,
}

// mob is the host's own state. A script never sees this struct, only the
// read-only view the host builds for it.
type mob struct {
	id        int
	behaviour string
	hp        int64
	// suspended is non-nil while this mob's behaviour is mid-think, holding a
	// VM from the pool until it finishes.
	suspended *luascript.Suspended
	vm        *luascript.VM
	// action and target are the last decision the script returned.
	action string
	target int64
	// units is what this mob's thinking has cost in total.
	units uint64
	// counted is how much of units has already been reported in a frame
	// total, so each frame reports only what it spent.
	counted uint64
	// frameStarted and frameFinished record how the work spread across frames.
	frameStarted  int
	frameFinished int
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	// Compile once, at load time. Chunks are immutable and shared by every VM.
	chunks := make(map[string]*luascript.Chunk, len(behaviours))
	for name, source := range behaviours {
		chunk, err := luascript.Compile("behaviour:"+name, []byte(source), luascript.CompileOptions{})
		if err != nil {
			return fmt.Errorf("compiling %s: %w", name, err)
		}
		chunks[name] = chunk
	}

	first, firstReport, err := simulate(chunks)
	if err != nil {
		return err
	}
	fmt.Print(firstReport)

	// Determinism: the same world, the same scripts, the same seed, twice.
	second, _, err := simulate(chunks)
	if err != nil {
		return err
	}
	if first == second {
		fmt.Printf("Replay          identical (decision digest %s)\n", first[:16])
	} else {
		fmt.Printf("Replay          DIVERGED: %s vs %s\n", first[:16], second[:16])
	}
	return nil
}

// simulate ticks the world and returns a digest of every decision made, so two
// runs can be compared exactly.
func simulate(chunks map[string]*luascript.Chunk) (string, string, error) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: unitsPerMobPerFrame,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}

	pool := make([]*luascript.VM, 0, vmPoolSize)
	for range vmPoolSize {
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		if err != nil {
			return "", "", err
		}
		pool = append(pool, instance)
	}

	mobs := make([]*mob, mobCount)
	for index := range mobs {
		behaviour := "skirmisher"
		// Every tenth mob gets the expensive behaviour.
		if index%10 == 0 {
			behaviour = "tactician"
		}
		mobs[index] = &mob{
			id:        index + 1,
			behaviour: behaviour,
			hp:        int64(20 + (index*7)%80),
		}
	}

	digest := sha256.New()
	var report strings.Builder
	report.WriteString("frame   completed  suspended  deferred  units       wall\n")
	var worst time.Duration

	for frame := 1; frame <= frames; frame++ {
		var completed, suspended, deferred int
		var frameUnits uint64
		start := time.Now()

		for _, current := range mobs {
			// Already decided this round; nothing to do.
			if current.suspended == nil && current.action != "" {
				continue
			}

			if current.suspended != nil {
				// Mid-think: give it this frame's slice and see if it finishes.
				result, done, err := current.suspended.Resume(luascript.ResumeOptions{
					ExecutionUnits: unitsPerMobPerFrame,
				})
				if err != nil {
					return "", "", fmt.Errorf("mob %d resume: %w", current.id, err)
				}
				if !done {
					suspended++
					frameUnits += current.spend(current.suspended.Usage().ExecutionUnits)
					continue
				}
				frameUnits += current.spend(result.Usage.ExecutionUnits)
				current.record(result, frame)
				release(&pool, current)
				completed++
				continue
			}

			instance := acquire(&pool)
			if instance == nil {
				// Every VM is held by a mob that is still thinking. This mob
				// waits for a later frame: the pool is the backpressure.
				deferred++
				continue
			}
			if err := instance.Reset(limits); err != nil {
				return "", "", err
			}
			result, pending, err := instance.StartCall(
				chunks[current.behaviour],
				luascript.CallOptions{},
				current.view(),
			)
			if err != nil {
				return "", "", fmt.Errorf("mob %d start: %w", current.id, err)
			}
			current.vm = instance
			current.frameStarted = frame
			if pending != nil {
				current.suspended = pending
				suspended++
				frameUnits += current.spend(pending.Usage().ExecutionUnits)
				continue
			}
			frameUnits += current.spend(result.Usage.ExecutionUnits)
			current.record(result, frame)
			release(&pool, current)
			completed++
		}

		elapsed := time.Since(start)
		if elapsed > worst {
			worst = elapsed
		}
		fmt.Fprintf(&report, "%5d   %9d  %9d  %8d  %-10d  %v\n",
			frame, completed, suspended, deferred, frameUnits, elapsed.Round(time.Microsecond))
	}

	// Fold every decision into the digest, in mob order.
	for _, current := range mobs {
		// A hash never fails to write.
		_, _ = fmt.Fprintf(digest, "%d:%s:%d:%d\n", current.id, current.action, current.target, current.units)
	}

	report.WriteString(summary(mobs, worst))
	return hex.EncodeToString(digest.Sum(nil)), report.String(), nil
}

// view is the read-only world the script sees: the mob's own numbers and the
// host calls it may make. Anything not in here does not exist to the script.
func (current *mob) view() luascript.Value {
	return luascript.FrozenTable(map[string]luascript.Value{
		"hp":         luascript.Int(current.hp),
		"flee_below": luascript.Int(25),
		"distance_to_target": luascript.Func("distance_to_target", func(call *luascript.HostCall) ([]luascript.Value, error) {
			// Host work is charged to the script's budget, so an expensive
			// query cannot be used to escape it.
			call.ChargeExecution(8)
			return []luascript.Value{luascript.Float(float64((current.id*13)%40) / 10.0)}, nil
		}),
		"distance_to_cover": luascript.Func("distance_to_cover", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeExecution(8)
			return []luascript.Value{luascript.Int(int64((current.id * 7) % 12))}, nil
		}),
	})
}

// spend reports how much of a cumulative usage total is new since the last
// frame, so a frame's number is what that frame actually cost.
func (current *mob) spend(cumulative uint64) uint64 {
	if cumulative < current.counted {
		return 0
	}
	delta := cumulative - current.counted
	current.counted = cumulative
	return delta
}

func (current *mob) record(result luascript.EvalResult, frame int) {
	if len(result.Values) > 0 {
		current.action, _ = result.Values[0].AsString()
	}
	if len(result.Values) > 1 {
		current.target, _ = result.Values[1].AsInt()
	}
	current.units = result.Usage.ExecutionUnits
	current.suspended = nil
	current.frameFinished = frame
}

func acquire(pool *[]*luascript.VM) *luascript.VM {
	if len(*pool) == 0 {
		return nil
	}
	last := len(*pool) - 1
	instance := (*pool)[last]
	*pool = (*pool)[:last]
	return instance
}

func release(pool *[]*luascript.VM, current *mob) {
	if current.vm != nil {
		*pool = append(*pool, current.vm)
		current.vm = nil
	}
}

func summary(mobs []*mob, worst time.Duration) string {
	var spread, unfinished int
	var total uint64
	actions := map[string]int{}
	for _, current := range mobs {
		total += current.units
		if current.action == "" {
			unfinished++
			continue
		}
		actions[current.action]++
		if current.frameFinished > current.frameStarted {
			spread++
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nMobs            %d (%d decided, %d still thinking after %d frames)\n",
		len(mobs), len(mobs)-unfinished, unfinished, frames)
	fmt.Fprintf(&out, "Spread          %d mobs needed more than one frame to decide\n", spread)
	fmt.Fprintf(&out, "Total units     %d across all mobs\n", total)
	fmt.Fprintf(&out, "Per-mob slice   %d units per frame, enforced; nothing overran it\n", unitsPerMobPerFrame)
	fmt.Fprintf(&out, "Worst frame     %v of a %v budget (%.1f%%)\n",
		worst.Round(time.Microsecond), frameBudget, 100*float64(worst)/float64(frameBudget))
	out.WriteString("Decisions       ")
	decisions := make([]string, 0, len(actions))
	for _, action := range []string{"advance", "attack", "retreat", "reposition", "hold"} {
		if count := actions[action]; count > 0 {
			decisions = append(decisions, fmt.Sprintf("%s=%d", action, count))
		}
	}
	out.WriteString(strings.Join(decisions, ", "))
	out.WriteString("\n")
	return out.String()
}
