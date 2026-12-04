package runtime

import (
	"fmt"
	"math/bits"
	"strings"
)

const QuotasAvailable = true

type runtimeContextManager struct {
	hardLimits    RuntimeResources
	softLimits    RuntimeResources
	usedResources RuntimeResources

	requiredFlags ComplianceFlags

	status RuntimeContextStatus

	parent *runtimeContextManager

	messageHandler Callable

	// The continuation that was running when the context started: protected calls
	// further down its chain were made outside the context.
	startCont Cont

	trackCpu     bool
	trackMem     bool
	stopLevel    StopLevel
	cpuFastLimit uint64
	memFastLimit uint64
}

var _ RuntimeContext = (*runtimeContextManager)(nil)

func fastLimit(hardLimit uint64, stopLevel StopLevel) uint64 {
	if stopLevel&HardStop != 0 {
		return 0
	}
	if hardLimit > 0 {
		return hardLimit
	}
	return ^uint64(0)
}

func (m *runtimeContextManager) initRoot() {
	*m = runtimeContextManager{
		status:       StatusLive,
		cpuFastLimit: ^uint64(0),
		memFastLimit: ^uint64(0),
	}
}

// ResetRoot resets the context stack to a clean root with the specified hard limits.
func (m *runtimeContextManager) ResetRoot(hardLimits RuntimeResources, requiredFlags ComplianceFlags) {
	flags := requiredFlags
	if hardLimits.Cpu > 0 {
		flags |= ComplyCpuSafe
	}
	if hardLimits.Memory > 0 {
		flags |= ComplyMemSafe
	}
	*m = runtimeContextManager{
		hardLimits:    hardLimits,
		requiredFlags: flags,
		status:        StatusLive,
		trackCpu:      hardLimits.Cpu > 0,
		trackMem:      hardLimits.Memory > 0,
		cpuFastLimit:  fastLimit(hardLimits.Cpu, 0),
		memFastLimit:  fastLimit(hardLimits.Memory, 0),
	}
}

func (m *runtimeContextManager) HardLimits() RuntimeResources {
	return m.hardLimits
}

func (m *runtimeContextManager) SoftLimits() RuntimeResources {
	return m.softLimits
}

func (m *runtimeContextManager) UsedResources() RuntimeResources {
	return m.usedResources
}

func (m *runtimeContextManager) Status() RuntimeContextStatus {
	return m.status
}

func (m *runtimeContextManager) setStatus(st RuntimeContextStatus) {
	m.status = st
}

func (m *runtimeContextManager) RequiredFlags() ComplianceFlags {
	return m.requiredFlags
}

func (m *runtimeContextManager) CheckRequiredFlags(flags ComplianceFlags) error {
	missingFlags := m.requiredFlags &^ flags
	if missingFlags != 0 {
		return fmt.Errorf("missing flags: %s", strings.Join(missingFlags.Names(), " "))
	}
	return nil
}

func (m *runtimeContextManager) Parent() RuntimeContext {
	return m.parent
}

func (m *runtimeContextManager) SetStopLevel(stopLevel StopLevel) {
	m.stopLevel |= stopLevel
	if stopLevel&HardStop != 0 {
		m.cpuFastLimit = m.usedResources.Cpu
		m.memFastLimit = m.usedResources.Memory
		if m.status == StatusLive {
			m.KillContext()
		}
	}
}

func (m *runtimeContextManager) Due() bool {
	return m.stopLevel&SoftStop != 0 || !m.softLimits.Dominates(m.usedResources)
}

func (m *runtimeContextManager) RuntimeContext() RuntimeContext {
	return m
}

func (m *runtimeContextManager) PushContext(ctx RuntimeContextDef) {
	parent := *m
	m.hardLimits = m.hardLimits.Remove(m.usedResources).Merge(ctx.HardLimits)
	m.softLimits = m.hardLimits.Merge(m.softLimits.Remove(m.usedResources)).Merge(ctx.SoftLimits)
	m.usedResources = RuntimeResources{}
	m.requiredFlags |= ctx.RequiredFlags

	if ctx.HardLimits.Cpu > 0 {
		m.requiredFlags |= ComplyCpuSafe
	}
	if ctx.HardLimits.Memory > 0 {
		m.requiredFlags |= ComplyMemSafe
	}
	m.trackCpu = m.hardLimits.Cpu > 0 || m.softLimits.Cpu > 0
	m.trackMem = m.hardLimits.Memory > 0 || m.softLimits.Memory > 0
	m.cpuFastLimit = fastLimit(m.hardLimits.Cpu, m.stopLevel)
	m.memFastLimit = fastLimit(m.hardLimits.Memory, m.stopLevel)
	m.status = StatusLive
	m.messageHandler = ctx.MessageHandler
	m.parent = &parent
}

func (m *runtimeContextManager) PopContext() RuntimeContext {
	if m == nil || m.parent == nil {
		return nil
	}
	mCopy := *m
	if mCopy.status == StatusLive {
		mCopy.status = StatusDone
	}
	*m = *m.parent
	m.RequireCPU(mCopy.usedResources.Cpu)
	m.RequireMem(mCopy.usedResources.Memory)
	return &mCopy
}

func (m *runtimeContextManager) popContextNoTerminate() {
	if m == nil || m.parent == nil {
		return
	}
	used := m.usedResources
	*m = *m.parent
	if m.trackCpu {
		cpuUsed := m.usedResources.Cpu + used.Cpu
		if cpuUsed < m.usedResources.Cpu {
			cpuUsed = ^uint64(0)
		}
		m.usedResources.Cpu = cpuUsed
		if cpuUsed > m.cpuFastLimit {
			m.cpuFastLimit = cpuUsed
		}
	}
	if m.trackMem {
		memUsed := m.usedResources.Memory + used.Memory
		if memUsed < m.usedResources.Memory {
			memUsed = ^uint64(0)
		}
		m.usedResources.Memory = memUsed
		if memUsed > m.memFastLimit {
			m.memFastLimit = memUsed
		}
	}
}

func (m *runtimeContextManager) RequireCPU(cpuAmount uint64) {
	if !m.trackCpu {
		return
	}
	if m.cpuFastLimit-m.usedResources.Cpu <= cpuAmount {
		m.requireCPUSlow(cpuAmount)
		return
	}
	m.usedResources.Cpu += cpuAmount
}

//go:noinline
func (m *runtimeContextManager) requireCPUSlow(cpuAmount uint64) {
	if m.stopLevel&HardStop != 0 {
		m.KillContext()
	}
	cpuUsed := m.usedResources.Cpu + cpuAmount
	if cpuUsed < m.usedResources.Cpu {
		cpuUsed = ^uint64(0)
	}
	m.usedResources.Cpu = cpuUsed
	if cpuUsed > m.cpuFastLimit {
		m.cpuFastLimit = cpuUsed
	}
	if atLimit(cpuUsed, m.hardLimits.Cpu) {
		m.terminateWithKind(TerminationCPULimit, "CPU limit of %d exceeded", m.hardLimits.Cpu)
	}
}

func (m *runtimeContextManager) UnusedCPU() uint64 {
	if m.hardLimits.Cpu == 0 || m.usedResources.Cpu >= m.hardLimits.Cpu {
		return 0
	}
	return m.hardLimits.Cpu - m.usedResources.Cpu
}

func (m *runtimeContextManager) RequireMem(memAmount uint64) {
	if !m.trackMem {
		return
	}
	if m.memFastLimit-m.usedResources.Memory <= memAmount {
		m.requireMemSlow(memAmount)
		return
	}
	m.usedResources.Memory += memAmount
}

//go:noinline
func (m *runtimeContextManager) requireMemSlow(memAmount uint64) {
	if m.stopLevel&HardStop != 0 {
		m.KillContext()
	}
	memUsed := m.usedResources.Memory + memAmount
	if memUsed < m.usedResources.Memory {
		memUsed = ^uint64(0)
	}
	m.usedResources.Memory = memUsed
	if memUsed > m.memFastLimit {
		m.memFastLimit = memUsed
	}
	if atLimit(memUsed, m.hardLimits.Memory) {
		m.terminateWithKind(TerminationMemoryLimit, "memory limit of %d exceeded", m.hardLimits.Memory)
	}
}

func (m *runtimeContextManager) RequireSize(sz uintptr) (mem uint64) {
	mem = uint64(sz)
	m.RequireMem(mem)
	return
}

func (m *runtimeContextManager) RequireArrSize(sz uintptr, n int) (mem uint64) {
	if n <= 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(sz), uint64(n))
	if hi != 0 {
		mem = ^uint64(0)
	} else {
		mem = lo
	}
	m.RequireMem(mem)
	return
}

func (m *runtimeContextManager) RequireBytes(n int) (mem uint64) {
	if n <= 0 {
		return 0
	}
	mem = uint64(n)
	m.RequireMem(mem)
	return
}

func (m *runtimeContextManager) ReleaseMem(memAmount uint64) {
	if m.trackMem {
		if memAmount <= m.usedResources.Memory {
			m.usedResources.Memory -= memAmount
		} else {
			m.usedResources.Memory = 0
		}
	}
}

func (m *runtimeContextManager) ReleaseSize(sz uintptr) {
	m.ReleaseMem(uint64(sz))
}

func (m *runtimeContextManager) ReleaseArrSize(sz uintptr, n int) {
	if n <= 0 {
		return
	}
	m.ReleaseMem(uint64(sz) * uint64(n))
}

func (m *runtimeContextManager) ReleaseBytes(n int) {
	if n <= 0 {
		return
	}
	m.ReleaseMem(uint64(n))
}

func (m *runtimeContextManager) UnusedMem() uint64 {
	if m.hardLimits.Memory == 0 || m.usedResources.Memory >= m.hardLimits.Memory {
		return 0
	}
	return m.hardLimits.Memory - m.usedResources.Memory
}

// LinearUnused returns a combined resource budget for operations whose CPU and
// memory costs scale linearly with output size.
func (m *runtimeContextManager) LinearUnused(cpuFactor uint64) uint64 {
	mem := m.UnusedMem()
	unusedCPU := m.UnusedCPU()
	var cpu uint64
	if unusedCPU > 0 && cpuFactor > 0 {
		hi, lo := bits.Mul64(unusedCPU, cpuFactor)
		if hi != 0 {
			cpu = ^uint64(0)
		} else {
			cpu = lo
		}
	}
	switch {
	case cpu == 0:
		return mem
	case mem == 0:
		return cpu
	case cpu > mem:
		return mem
	default:
		return cpu
	}
}

// LinearRequire consumes amt memory and amt/cpuFactor CPU units.
func (m *runtimeContextManager) LinearRequire(cpuFactor uint64, amt uint64) {
	if cpuFactor > 0 {
		m.RequireCPU(amt / cpuFactor)
	} else {
		m.RequireCPU(amt)
	}
	m.RequireMem(amt)
}

// KillContext forcefully terminates the context with "force kill".
func (m *runtimeContextManager) KillContext() {
	m.terminateWithKind(TerminationForceKill, "force kill")
}

// TerminateContext forcefully terminates the context with the given message.
func (m *runtimeContextManager) TerminateContext(format string, args ...any) {
	m.terminateWithKind(TerminationForceKill, format, args...)
}

func (m *runtimeContextManager) terminateWithKind(kind TerminationKind, format string, args ...any) {
	if m.status != StatusLive {
		return
	}
	m.status = StatusKilled
	panic(ContextTerminationError{
		message: fmt.Sprintf(format, args...),
		kind:    kind,
	})
}
