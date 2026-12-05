package vm

import (
	"cmp"
	"slices"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// ProfileEntry attributes metered execution units and allocated memory to a
// Lua function and source line.
type ProfileEntry struct {
	Source         string
	Function       string
	Line           int
	ExecutionUnits uint64
	MemoryBytes    uint64
}

type profileKey struct {
	source   string
	function string
	line     int
}

type callProfiler struct {
	runtime   *rt.Runtime
	active    bool
	current   profileKey
	lastCPU   uint64
	lastAlloc uint64
	totals    map[profileKey]*ProfileEntry
}

func newCallProfiler(runtimeInstance *rt.Runtime) *callProfiler {
	return &callProfiler{
		runtime: runtimeInstance,
		totals:  make(map[profileKey]*ProfileEntry),
	}
}

func (profiler *callProfiler) credit(cpu, alloc uint64) {
	if !profiler.active {
		return
	}
	var deltaCPU, deltaAlloc uint64
	if cpu > profiler.lastCPU {
		deltaCPU = cpu - profiler.lastCPU
	}
	if alloc > profiler.lastAlloc {
		deltaAlloc = alloc - profiler.lastAlloc
	}
	if deltaCPU == 0 && deltaAlloc == 0 {
		return
	}
	entry, exists := profiler.totals[profiler.current]
	if !exists {
		entry = &ProfileEntry{
			Source:   profiler.current.source,
			Function: profiler.current.function,
			Line:     profiler.current.line,
		}
		profiler.totals[profiler.current] = entry
	}
	entry.ExecutionUnits += deltaCPU
	entry.MemoryBytes += deltaAlloc
}

func (profiler *callProfiler) onLine(source, function string, line int32) {
	cpu := profiler.runtime.TotalUsedResources().Cpu
	alloc := profiler.runtime.AllocatedMem()
	profiler.credit(cpu, alloc)
	profiler.current = profileKey{
		source:   source,
		function: function,
		line:     int(line),
	}
	profiler.active = true
	profiler.lastCPU = cpu
	profiler.lastAlloc = alloc
}

func (profiler *callProfiler) finish() []ProfileEntry {
	cpu := profiler.runtime.TotalUsedResources().Cpu
	alloc := profiler.runtime.AllocatedMem()
	profiler.credit(cpu, alloc)
	profiler.active = false
	profiler.lastCPU = cpu
	profiler.lastAlloc = alloc

	if len(profiler.totals) == 0 {
		return nil
	}
	entries := make([]ProfileEntry, 0, len(profiler.totals))
	for _, entry := range profiler.totals {
		if entry.ExecutionUnits > 0 || entry.MemoryBytes > 0 {
			entries = append(entries, *entry)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	slices.SortFunc(entries, func(left, right ProfileEntry) int {
		if order := cmp.Compare(right.ExecutionUnits, left.ExecutionUnits); order != 0 {
			return order
		}
		if order := cmp.Compare(right.MemoryBytes, left.MemoryBytes); order != 0 {
			return order
		}
		if order := cmp.Compare(left.Source, right.Source); order != 0 {
			return order
		}
		if order := cmp.Compare(left.Function, right.Function); order != 0 {
			return order
		}
		return cmp.Compare(left.Line, right.Line)
	})
	return entries
}
