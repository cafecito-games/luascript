package runtime

import (
	"context"
	"fmt"
	"math/bits"
	"strings"
	"sync/atomic"
)

const QuotasAvailable = true

type contextFrame struct {
	id               uint64
	hardLimits       RuntimeResources
	softLimits       RuntimeResources
	usedResources    RuntimeResources
	renewedResources RuntimeResources
	releasedMem      uint64
	killedMemOffset  uint64

	requiredFlags ComplianceFlags

	status RuntimeContextStatus

	messageHandler Callable

	// The continuation that was running when the context started: protected calls
	// further down its chain were made outside the context.
	startCont Cont

	// view is lazily created when Parent() is called while a child is active so
	// repeated Parent() calls share one handle and PopContext detaches it with
	// the frame's final state.
	view *parentContextView

	inCallContext    bool
	resumable        bool
	suspendCPUBudget uint64
	trackCpu         bool
	trackMem         bool
	stopLevel        StopLevel
	cpuFastLimit     uint64
	memFastLimit     uint64
	termErr          ContextTerminationError
}

type runtimeContextManager struct {
	contextFrame
	nextFrameID         uint64
	rootResetGeneration uint64
	parents             []contextFrame
	parentBuf           [4]contextFrame
	cancelFlag          *atomic.Bool
	cancelCtx           context.Context
}

type contextSnapshot struct {
	hardLimits       RuntimeResources
	softLimits       RuntimeResources
	usedResources    RuntimeResources
	renewedResources RuntimeResources
	allocatedMem     uint64
	requiredFlags    ComplianceFlags
	status           RuntimeContextStatus
	termKind         TerminationKind
	stopLevel        StopLevel
	parent           *contextSnapshot
}

type poppedContextPair struct {
	child  contextSnapshot
	parent contextSnapshot
}

func saturatingAdd(left, right uint64) uint64 {
	if sum := left + right; sum >= left {
		return sum
	}
	return ^uint64(0)
}

func totalUsed(
	renewed RuntimeResources,
	active RuntimeResources,
	hardLimit RuntimeResources,
	status RuntimeContextStatus,
	kind TerminationKind,
) RuntimeResources {
	cpu := active.Cpu
	mem := active.Memory
	if status == StatusKilled {
		if kind == TerminationCPULimit && hardLimit.Cpu > 0 && cpu > hardLimit.Cpu {
			cpu = hardLimit.Cpu
		}
		if kind == TerminationMemoryLimit && hardLimit.Memory > 0 && mem > hardLimit.Memory {
			mem = hardLimit.Memory
		}
	}
	return RuntimeResources{
		Cpu:    saturatingAdd(renewed.Cpu, cpu),
		Memory: saturatingAdd(renewed.Memory, mem),
	}
}

func allocatedMemFromFrame(usedMem, releasedMem, killedMemOffset uint64) uint64 {
	var netUsed uint64
	if usedMem > killedMemOffset {
		netUsed = usedMem - killedMemOffset
	}
	return saturatingAdd(netUsed, releasedMem)
}

func snapshotFromFrame(f *contextFrame, parent *contextSnapshot) contextSnapshot {
	var used RuntimeResources
	if f.trackCpu {
		used.Cpu = f.usedResources.Cpu
	}
	if f.trackMem {
		used.Memory = f.usedResources.Memory
	}
	return contextSnapshot{
		hardLimits:       f.hardLimits,
		softLimits:       f.softLimits,
		usedResources:    used,
		renewedResources: f.renewedResources,
		allocatedMem:     allocatedMemFromFrame(used.Memory, f.releasedMem, f.killedMemOffset),
		requiredFlags:    f.requiredFlags,
		status:           f.status,
		termKind:         f.termErr.kind,
		stopLevel:        f.stopLevel,
		parent:           parent,
	}
}

var _ RuntimeContext = (*contextSnapshot)(nil)

func (s *contextSnapshot) HardLimits() RuntimeResources    { return s.hardLimits }
func (s *contextSnapshot) SoftLimits() RuntimeResources    { return s.softLimits }
func (s *contextSnapshot) UsedResources() RuntimeResources { return s.usedResources }
func (s *contextSnapshot) TotalUsedResources() RuntimeResources {
	return totalUsed(s.renewedResources, s.usedResources, s.hardLimits, s.status, s.termKind)
}
func (s *contextSnapshot) Status() RuntimeContextStatus { return s.status }
func (s *contextSnapshot) Parent() RuntimeContext {
	if s.parent == nil {
		return nil
	}
	return s.parent
}
func (s *contextSnapshot) RequiredFlags() ComplianceFlags { return s.requiredFlags }
func (s *contextSnapshot) Due() bool {
	return s.stopLevel&SoftStop != 0 || !s.softLimits.Dominates(s.usedResources)
}
func (s *contextSnapshot) SetStopLevel(stopLevel StopLevel) {
	s.stopLevel |= stopLevel
	if stopLevel&HardStop != 0 && s.status == StatusLive {
		s.status = StatusKilled
	}
}

type parentContextView struct {
	manager  *runtimeContextManager
	index    int
	frameID  uint64
	snapshot contextSnapshot
}

var _ RuntimeContext = (*parentContextView)(nil)

func (m *runtimeContextManager) parentViewAt(index int) *parentContextView {
	f := &m.parents[index]
	if f.view != nil {
		return f.view
	}
	var parentSnap *contextSnapshot
	for i := range index {
		snap := snapshotFromFrame(&m.parents[i], parentSnap)
		parentSnap = &snap
	}
	v := &parentContextView{
		manager:  m,
		index:    index,
		frameID:  f.id,
		snapshot: snapshotFromFrame(f, parentSnap),
	}
	f.view = v
	return v
}

func (m *runtimeContextManager) detachAllViews() {
	hasView := m.view != nil
	if !hasView {
		for i := range m.parents {
			if m.parents[i].view != nil {
				hasView = true
				break
			}
		}
	}
	if !hasView {
		return
	}
	var parentSnap *contextSnapshot
	for i := range m.parents {
		snap := snapshotFromFrame(&m.parents[i], parentSnap)
		if m.parents[i].view != nil {
			m.parents[i].view.snapshot = snap
			m.parents[i].view.manager = nil
			m.parents[i].view = nil
		}
		parentSnap = &snap
	}
	if m.view != nil {
		m.view.snapshot = snapshotFromFrame(&m.contextFrame, parentSnap)
		m.view.manager = nil
		m.view = nil
	}
}

func (v *parentContextView) liveFrame() (*contextFrame, bool) {
	if v.manager == nil {
		return nil, false
	}
	if v.index < len(v.manager.parents) && v.manager.parents[v.index].id == v.frameID {
		return &v.manager.parents[v.index], false
	}
	if v.index == len(v.manager.parents) && v.manager.id == v.frameID {
		return &v.manager.contextFrame, true
	}
	return nil, false
}

func (v *parentContextView) HardLimits() RuntimeResources {
	if f, _ := v.liveFrame(); f != nil {
		return f.hardLimits
	}
	return v.snapshot.hardLimits
}

func (v *parentContextView) SoftLimits() RuntimeResources {
	if f, _ := v.liveFrame(); f != nil {
		return f.softLimits
	}
	return v.snapshot.softLimits
}

func (v *parentContextView) UsedResources() RuntimeResources {
	if f, _ := v.liveFrame(); f != nil {
		var used RuntimeResources
		if f.trackCpu {
			used.Cpu = f.usedResources.Cpu
		}
		if f.trackMem {
			used.Memory = f.usedResources.Memory
		}
		return used
	}
	return v.snapshot.usedResources
}

func (v *parentContextView) TotalUsedResources() RuntimeResources {
	if f, _ := v.liveFrame(); f != nil {
		var used RuntimeResources
		if f.trackCpu {
			used.Cpu = f.usedResources.Cpu
		}
		if f.trackMem {
			used.Memory = f.usedResources.Memory
		}
		return totalUsed(f.renewedResources, used, f.hardLimits, f.status, f.termErr.kind)
	}
	return v.snapshot.TotalUsedResources()
}

func (v *parentContextView) Status() RuntimeContextStatus {
	if f, _ := v.liveFrame(); f != nil {
		return f.status
	}
	return v.snapshot.status
}

func (v *parentContextView) RequiredFlags() ComplianceFlags {
	if f, _ := v.liveFrame(); f != nil {
		return f.requiredFlags
	}
	return v.snapshot.requiredFlags
}

func (v *parentContextView) Due() bool {
	if f, _ := v.liveFrame(); f != nil {
		return f.stopLevel&SoftStop != 0 || !f.softLimits.Dominates(f.usedResources)
	}
	return v.snapshot.Due()
}

func (v *parentContextView) Parent() RuntimeContext {
	if f, _ := v.liveFrame(); f != nil {
		if v.index <= 0 {
			return nil
		}
		return v.manager.parentViewAt(v.index - 1)
	}
	return v.snapshot.Parent()
}

func (v *parentContextView) SetStopLevel(stopLevel StopLevel) {
	v.snapshot.SetStopLevel(stopLevel)
	f, isActive := v.liveFrame()
	if f == nil {
		return
	}
	if isActive {
		v.manager.SetStopLevel(stopLevel)
		return
	}
	f.stopLevel |= stopLevel
	if stopLevel&HardStop == 0 {
		return
	}
	if !f.trackCpu {
		f.usedResources.Cpu = 0
		f.trackCpu = true
	}
	if !f.trackMem {
		f.usedResources.Memory = 0
		f.trackMem = true
	}
	f.cpuFastLimit = f.usedResources.Cpu
	f.memFastLimit = f.usedResources.Memory
	if f.status == StatusLive {
		f.status = StatusKilled
		f.termErr = ContextTerminationError{
			message: "force kill",
			kind:    TerminationForceKill,
		}
	}
	// Propagate HardStop to all active child contexts above this parent so no
	// descendant can continue executing even if a callback recovers the panic.
	for i := v.index + 1; i < len(v.manager.parents); i++ {
		child := &v.manager.parents[i]
		child.stopLevel |= HardStop
		if !child.trackCpu {
			child.usedResources.Cpu = 0
			child.trackCpu = true
		}
		if !child.trackMem {
			child.usedResources.Memory = 0
			child.trackMem = true
		}
		child.cpuFastLimit = child.usedResources.Cpu
		child.memFastLimit = child.usedResources.Memory
		if child.status == StatusLive {
			child.status = StatusKilled
			child.termErr = f.termErr
		}
	}
	active := &v.manager.contextFrame
	active.stopLevel |= HardStop
	if !active.trackCpu {
		active.usedResources.Cpu = 0
		active.trackCpu = true
	}
	if !active.trackMem {
		active.usedResources.Memory = 0
		active.trackMem = true
	}
	active.cpuFastLimit = active.usedResources.Cpu
	active.memFastLimit = active.usedResources.Memory
	if active.status == StatusLive {
		active.status = StatusKilled
		active.termErr = f.termErr
	}
	if f.status == StatusKilled {
		panic(f.termErr)
	}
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
	m.detachAllViews()
	clear(m.parents)
	clear(m.parentBuf[:])
	m.parents = m.parentBuf[:0]
	m.cancelFlag = nil
	m.cancelCtx = nil
	m.nextFrameID++
	m.contextFrame = contextFrame{
		id:           m.nextFrameID,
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
	if m.view != nil || len(m.parents) > 0 {
		m.detachAllViews()
		if len(m.parents) > 0 {
			clear(m.parents)
			m.parents = m.parents[:0]
		}
	} else if m.parents == nil {
		m.parents = m.parentBuf[:0]
	}
	m.cancelFlag = nil
	m.cancelCtx = nil
	m.nextFrameID++
	m.rootResetGeneration++
	m.contextFrame = contextFrame{
		id:            m.nextFrameID,
		hardLimits:    hardLimits,
		requiredFlags: flags,
		status:        StatusLive,
		trackCpu:      hardLimits.Cpu > 0,
		trackMem:      hardLimits.Memory > 0,
		cpuFastLimit:  fastLimit(hardLimits.Cpu, 0),
		memFastLimit:  fastLimit(hardLimits.Memory, 0),
	}
}

func (m *runtimeContextManager) beginRootCallContext(ctx RuntimeContextDef) {
	flags := ctx.RequiredFlags
	if ctx.HardLimits.Cpu > 0 {
		flags |= ComplyCpuSafe
	}
	if ctx.HardLimits.Memory > 0 {
		flags |= ComplyMemSafe
	}
	softLimits := ctx.HardLimits.Merge(ctx.SoftLimits)
	m.nextFrameID++
	m.rootResetGeneration++
	m.id = m.nextFrameID
	m.hardLimits = ctx.HardLimits
	m.softLimits = softLimits
	m.usedResources = RuntimeResources{}
	m.renewedResources = RuntimeResources{}
	m.releasedMem = 0
	m.killedMemOffset = 0
	m.requiredFlags = flags
	m.status = StatusLive
	m.messageHandler = ctx.MessageHandler
	m.inCallContext = true
	m.resumable = ctx.Resumable
	m.suspendCPUBudget = ctx.SuspendCPUBudget
	m.trackCpu = ctx.HardLimits.Cpu > 0 || softLimits.Cpu > 0 || (ctx.Resumable && ctx.SuspendCPUBudget > 0)
	m.trackMem = ctx.HardLimits.Memory > 0 || softLimits.Memory > 0
	m.stopLevel = 0
	m.cpuFastLimit = fastLimit(ctx.HardLimits.Cpu, 0)
	m.memFastLimit = fastLimit(ctx.HardLimits.Memory, 0)
	m.termErr = ContextTerminationError{}
}

func (m *runtimeContextManager) endRootCallContext() RuntimeResources {
	if m.view != nil || len(m.parents) > 0 {
		m.detachAllViews()
		if len(m.parents) > 0 {
			clear(m.parents)
			m.parents = m.parents[:0]
		}
	}
	status := m.status
	if status == StatusLive {
		status = StatusDone
	}
	used := totalUsed(m.renewedResources, m.UsedResources(), m.hardLimits, status, m.termErr.kind)
	m.nextFrameID++
	m.contextFrame = contextFrame{
		id:           m.nextFrameID,
		status:       StatusLive,
		cpuFastLimit: ^uint64(0),
		memFastLimit: ^uint64(0),
	}
	return used
}

// SetCancelContext attaches a per-call atomic cancel flag and context.
func (m *runtimeContextManager) SetCancelContext(ctx context.Context, flag *atomic.Bool) {
	m.cancelCtx = ctx
	m.cancelFlag = flag
}

// ClearCancelContext detaches any active cancellation context and flag.
func (m *runtimeContextManager) ClearCancelContext() {
	m.cancelCtx = nil
	m.cancelFlag = nil
}

// CheckCanceled terminates execution immediately if the attached context has been canceled.
func (m *runtimeContextManager) CheckCanceled() {
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		m.terminateCanceled()
	}
}

// CheckCanceledSync checks both the atomic cancel flag and ctx.Err() synchronously.
// Use after host callbacks that may observe <-ctx.Done() before context.AfterFunc runs.
func (m *runtimeContextManager) CheckCanceledSync() {
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		m.terminateCanceled()
	}
	if m.cancelCtx != nil && m.cancelCtx.Err() != nil {
		m.terminateCanceled()
	}
}

//go:noinline
func (m *runtimeContextManager) terminateCanceled() {
	cause := context.Canceled
	if m.cancelCtx != nil {
		if ctxCause := context.Cause(m.cancelCtx); ctxCause != nil {
			cause = ctxCause
		}
	}
	m.terminateWithCause(TerminationCanceled, cause, "execution canceled: %v", cause)
}

func (m *runtimeContextManager) HardLimits() RuntimeResources {
	return m.hardLimits
}

func (m *runtimeContextManager) SoftLimits() RuntimeResources {
	return m.softLimits
}

func (m *runtimeContextManager) UsedResources() RuntimeResources {
	var used RuntimeResources
	if m.trackCpu {
		used.Cpu = m.usedResources.Cpu
	}
	if m.trackMem {
		used.Memory = m.usedResources.Memory
	}
	return used
}

func (m *runtimeContextManager) TotalUsedResources() RuntimeResources {
	return totalUsed(m.renewedResources, m.UsedResources(), m.hardLimits, m.status, m.termErr.kind)
}

// ShouldSuspend reports whether execution has reached the slice CPU budget
// in resumable mode.
func (m *runtimeContextManager) ShouldSuspend() bool {
	return m.resumable && m.suspendCPUBudget > 0 && m.usedResources.Cpu >= m.suspendCPUBudget
}

// ShouldSuspendWith reports whether adding pending execution units reaches the
// slice CPU budget in resumable mode.
func (m *runtimeContextManager) ShouldSuspendWith(pending uint64) bool {
	return m.resumable && m.suspendCPUBudget > 0 && saturatingAdd(m.usedResources.Cpu, pending) >= m.suspendCPUBudget
}

// RefreshCPUForResume rolls active CPU usage into renewedResources.Cpu, resets
// active CPU to 0, and installs the new slice budget. Memory usage is preserved.
func (m *runtimeContextManager) RefreshCPUForResume(sliceBudget uint64) {
	m.renewedResources.Cpu = saturatingAdd(m.renewedResources.Cpu, m.usedResources.Cpu)
	m.usedResources.Cpu = 0
	m.suspendCPUBudget = sliceBudget
	hardCPU := saturatingAdd(sliceBudget, sliceBudget)
	m.hardLimits.Cpu = hardCPU
	m.trackCpu = m.hardLimits.Cpu > 0 || m.softLimits.Cpu > 0 || m.stopLevel&HardStop != 0 || (m.resumable && m.suspendCPUBudget > 0)
	m.cpuFastLimit = fastLimit(hardCPU, m.stopLevel)
}

// AllocatedMem returns the monotonic total bytes charged via RequireMem
// in the active context, unaffected by ReleaseMem or RenewResources.
func (m *runtimeContextManager) AllocatedMem() uint64 {
	if !m.trackMem {
		return 0
	}
	return allocatedMemFromFrame(m.usedResources.Memory, m.releasedMem, m.killedMemOffset)
}

// RenewResources rolls the active window's used CPU and memory into
// renewedResources and resets active usedResources to zero so the active
// hard/soft limits apply to work performed after the renewal.
// It is a no-op if the context is not live, hard-stopped, or canceled.
func (m *runtimeContextManager) RenewResources() {
	if m.status != StatusLive || m.stopLevel&HardStop != 0 {
		return
	}
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		return
	}
	if m.cancelCtx != nil && m.cancelCtx.Err() != nil {
		return
	}
	used := m.UsedResources()
	m.renewedResources.Cpu = saturatingAdd(m.renewedResources.Cpu, used.Cpu)
	m.renewedResources.Memory = saturatingAdd(m.renewedResources.Memory, used.Memory)
	m.releasedMem = saturatingAdd(m.releasedMem, used.Memory)
	m.usedResources = RuntimeResources{}
	m.cpuFastLimit = fastLimit(m.hardLimits.Cpu, m.stopLevel)
	m.memFastLimit = fastLimit(m.hardLimits.Memory, m.stopLevel)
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
	if missingFlags := m.requiredFlags &^ flags; missingFlags != 0 {
		return missingFlagsError(missingFlags)
	}
	return nil
}

//go:noinline
func missingFlagsError(missingFlags ComplianceFlags) error {
	return fmt.Errorf("missing flags: %s", strings.Join(missingFlags.Names(), " "))
}

func (m *runtimeContextManager) Parent() RuntimeContext {
	if len(m.parents) == 0 {
		return nil
	}
	return m.parentViewAt(len(m.parents) - 1)
}

func (m *runtimeContextManager) SetStopLevel(stopLevel StopLevel) {
	m.stopLevel |= stopLevel
	if stopLevel&HardStop != 0 {
		if !m.trackCpu {
			m.usedResources.Cpu = 0
			m.trackCpu = true
		}
		if !m.trackMem {
			m.usedResources.Memory = 0
			m.trackMem = true
		}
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
	if m.parents == nil {
		m.parents = m.parentBuf[:0]
	}
	spillingInline := len(m.parents) == len(m.parentBuf) && cap(m.parents) == len(m.parentBuf)
	m.parents = append(m.parents, m.contextFrame)
	if spillingInline {
		clear(m.parentBuf[:])
	}
	m.nextFrameID++
	m.id = m.nextFrameID
	m.view = nil
	m.inCallContext = false
	m.resumable = ctx.Resumable
	m.suspendCPUBudget = ctx.SuspendCPUBudget
	used := m.UsedResources()
	if !m.softLimits.Dominates(used) {
		m.stopLevel |= SoftStop
	}
	if !m.hardLimits.Dominates(used) {
		m.stopLevel |= HardStop
	}
	m.hardLimits = m.hardLimits.Remove(used).Merge(ctx.HardLimits)
	m.softLimits = m.hardLimits.Merge(m.softLimits.Remove(used)).Merge(ctx.SoftLimits)
	m.usedResources = RuntimeResources{}
	m.renewedResources = RuntimeResources{}
	m.releasedMem = 0
	m.killedMemOffset = 0
	m.requiredFlags |= ctx.RequiredFlags

	if ctx.HardLimits.Cpu > 0 {
		m.requiredFlags |= ComplyCpuSafe
	}
	if ctx.HardLimits.Memory > 0 {
		m.requiredFlags |= ComplyMemSafe
	}
	m.trackCpu = m.hardLimits.Cpu > 0 || m.softLimits.Cpu > 0 || m.stopLevel&HardStop != 0 || (m.resumable && m.suspendCPUBudget > 0)
	m.trackMem = m.hardLimits.Memory > 0 || m.softLimits.Memory > 0 || m.stopLevel&HardStop != 0
	m.cpuFastLimit = fastLimit(m.hardLimits.Cpu, m.stopLevel)
	m.memFastLimit = fastLimit(m.hardLimits.Memory, m.stopLevel)
	m.status = StatusLive
	m.termErr = ContextTerminationError{}
	m.messageHandler = ctx.MessageHandler
}

func (m *runtimeContextManager) PopContext() RuntimeContext {
	if m == nil || len(m.parents) == 0 {
		return nil
	}
	last := len(m.parents) - 1
	var popped *contextSnapshot
	if last == 0 {
		pair := new(poppedContextPair)
		pair.parent = snapshotFromFrame(&m.parents[0], nil)
		pair.child = snapshotFromFrame(&m.contextFrame, &pair.parent)
		popped = &pair.child
	} else {
		var parentSnap *contextSnapshot
		for i := range m.parents {
			snap := snapshotFromFrame(&m.parents[i], parentSnap)
			parentSnap = &snap
		}
		childSnap := snapshotFromFrame(&m.contextFrame, parentSnap)
		popped = &childSnap
	}
	if popped.status == StatusLive {
		popped.status = StatusDone
	}
	if m.view != nil {
		m.view.snapshot = *popped
		m.view.manager = nil
	}
	m.contextFrame = m.parents[last]
	m.parents[last] = contextFrame{}
	m.parents = m.parents[:last]
	poppedTotal := popped.TotalUsedResources()
	if m.status == StatusKilled {
		m.recordKilledUsage(poppedTotal)
		if !m.inCallContext {
			return popped
		}
		panic(m.termErr)
	}
	m.RequireCPU(poppedTotal.Cpu)
	m.RequireMem(poppedTotal.Memory)
	return popped
}

// PopContextUsage pops the active context and returns its total used resources
// without allocating a detached RuntimeContext snapshot when no parent view is attached.
func (m *runtimeContextManager) PopContextUsage() (RuntimeResources, bool) {
	if m == nil || len(m.parents) == 0 {
		return RuntimeResources{}, false
	}
	if m.view != nil {
		popped := m.PopContext()
		return popped.TotalUsedResources(), true
	}
	last := len(m.parents) - 1
	status := m.status
	if status == StatusLive {
		status = StatusDone
	}
	poppedTotal := totalUsed(m.renewedResources, m.UsedResources(), m.hardLimits, status, m.termErr.kind)
	m.contextFrame = m.parents[last]
	m.parents[last] = contextFrame{}
	m.parents = m.parents[:last]
	if m.status == StatusKilled {
		m.recordKilledUsage(poppedTotal)
		if !m.inCallContext {
			return poppedTotal, true
		}
		panic(m.termErr)
	}
	m.RequireCPU(poppedTotal.Cpu)
	m.RequireMem(poppedTotal.Memory)
	return poppedTotal, true
}

func (m *runtimeContextManager) recordKilledUsage(used RuntimeResources) {
	if m.trackCpu {
		cpuUsed := m.usedResources.Cpu + used.Cpu
		if cpuUsed < m.usedResources.Cpu {
			cpuUsed = ^uint64(0)
		}
		m.usedResources.Cpu = cpuUsed
		m.cpuFastLimit = cpuUsed
	}
	if m.trackMem {
		memUsed := m.usedResources.Memory + used.Memory
		if memUsed < m.usedResources.Memory {
			memUsed = ^uint64(0)
		}
		delta := memUsed - m.usedResources.Memory
		m.usedResources.Memory = memUsed
		m.killedMemOffset = saturatingAdd(m.killedMemOffset, delta)
		m.memFastLimit = memUsed
	}
}

func (m *runtimeContextManager) RequireCPU(cpuAmount uint64) {
	if m.cpuFastLimit-m.usedResources.Cpu > cpuAmount {
		m.usedResources.Cpu += cpuAmount
	} else {
		m.requireCPUSlow(cpuAmount)
	}
}

//go:noinline
func (m *runtimeContextManager) requireCPUSlow(cpuAmount uint64) {
	if !m.trackCpu {
		m.usedResources.Cpu = 0
		m.cpuFastLimit = ^uint64(0)
		return
	}
	if m.status == StatusKilled {
		panic(m.termErr)
	}
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		m.terminateCanceled()
	}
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

// HasHeadroom reports whether the active context is live, uncanceled, and has
// strict fast-path headroom above cpu execution units and mem bytes.
func (m *runtimeContextManager) HasHeadroom(cpu, mem uint64) bool {
	if m.status != StatusLive || m.stopLevel&HardStop != 0 {
		return false
	}
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		return false
	}
	if m.trackCpu && (m.usedResources.Cpu >= m.cpuFastLimit || m.cpuFastLimit-m.usedResources.Cpu <= cpu) {
		return false
	}
	if m.trackMem && (m.usedResources.Memory >= m.memFastLimit || m.memFastLimit-m.usedResources.Memory <= mem) {
		return false
	}
	return true
}

func (m *runtimeContextManager) RequireMem(memAmount uint64) {
	if m.memFastLimit-m.usedResources.Memory > memAmount {
		m.usedResources.Memory += memAmount
	} else {
		m.requireMemSlow(memAmount)
	}
}

//go:noinline
func (m *runtimeContextManager) requireMemSlow(memAmount uint64) {
	if !m.trackMem {
		m.usedResources.Memory = 0
		m.releasedMem = 0
		m.killedMemOffset = 0
		m.memFastLimit = ^uint64(0)
		return
	}
	if m.status == StatusKilled {
		panic(m.termErr)
	}
	if m.cancelFlag != nil && m.cancelFlag.Load() {
		m.terminateCanceled()
	}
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
	if !m.trackMem {
		return
	}
	if memAmount > m.usedResources.Memory {
		memAmount = m.usedResources.Memory
	}
	m.usedResources.Memory -= memAmount
	if m.status == StatusKilled || m.stopLevel&HardStop != 0 {
		m.releaseMemSlow(memAmount)
		return
	}
	if sum := m.releasedMem + memAmount; sum >= m.releasedMem {
		m.releasedMem = sum
	} else {
		m.releasedMem = ^uint64(0)
	}
}

//go:noinline
func (m *runtimeContextManager) releaseMemSlow(memAmount uint64) {
	m.memFastLimit = m.usedResources.Memory
	if m.killedMemOffset > 0 {
		if memAmount <= m.killedMemOffset {
			m.killedMemOffset -= memAmount
			return
		}
		memAmount -= m.killedMemOffset
		m.killedMemOffset = 0
	}
	m.releasedMem = saturatingAdd(m.releasedMem, memAmount)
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
	m.terminateWithCause(kind, nil, format, args...)
}

func (m *runtimeContextManager) terminateWithCause(kind TerminationKind, cause error, format string, args ...any) {
	if m.status == StatusKilled {
		panic(m.termErr)
	}
	if m.status != StatusLive {
		return
	}
	m.status = StatusKilled
	if !m.trackCpu {
		m.usedResources.Cpu = 0
		m.trackCpu = true
	}
	if !m.trackMem {
		m.usedResources.Memory = 0
		m.trackMem = true
	}
	m.cpuFastLimit = m.usedResources.Cpu
	m.memFastLimit = m.usedResources.Memory
	m.termErr = ContextTerminationError{
		message: fmt.Sprintf(format, args...),
		kind:    kind,
		cause:   cause,
	}
	panic(m.termErr)
}
