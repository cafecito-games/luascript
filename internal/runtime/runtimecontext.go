package runtime

// RuntimeContextDef contains the configuration for a nested runtime quota context.
type RuntimeContextDef struct {
	HardLimits       RuntimeResources
	SoftLimits       RuntimeResources
	RequiredFlags    ComplianceFlags
	MessageHandler   Callable
	Resumable        bool
	SuspendCPUBudget uint64
}

// RuntimeContext exposes the state and limits of a runtime quota context.
type RuntimeContext interface {
	HardLimits() RuntimeResources
	SoftLimits() RuntimeResources
	UsedResources() RuntimeResources
	TotalUsedResources() RuntimeResources

	Status() RuntimeContextStatus
	Parent() RuntimeContext

	RequiredFlags() ComplianceFlags

	SetStopLevel(StopLevel)
	Due() bool
}

// StopLevel controls soft and hard context stop signals.
type StopLevel uint8

const (
	// SoftStop marks a context as due.
	SoftStop StopLevel = 1 << iota
	// HardStop forces immediate context termination.
	HardStop
)

// ContextTerminationError is raised when a runtime context exhausts its resource limits
// or is canceled.
type ContextTerminationError struct {
	message   string
	kind      TerminationKind
	cause     error
	source    string
	function  string
	line      int
	traceback string
}

// TerminationKind identifies why a runtime context was terminated.
type TerminationKind uint8

const (
	TerminationForceKill TerminationKind = iota
	TerminationCPULimit
	TerminationMemoryLimit
	TerminationCanceled
)

var _ error = ContextTerminationError{}

// Error returns the termination reason.
func (e ContextTerminationError) Error() string {
	return e.message
}

// Kind returns the structured termination reason.
func (e ContextTerminationError) Kind() TerminationKind {
	return e.kind
}

// Cause returns the underlying cancellation cause, if any.
func (e ContextTerminationError) Cause() error {
	return e.cause
}

// Unwrap returns the underlying cancellation cause for errors.Is/errors.As.
func (e ContextTerminationError) Unwrap() error {
	return e.cause
}

// Source returns the short Lua source name where execution stopped, if known.
func (e ContextTerminationError) Source() string {
	return e.source
}

// Function returns the Lua function name where execution stopped, if known.
func (e ContextTerminationError) Function() string {
	return e.function
}

// Line returns the 1-based Lua source line where execution stopped, or 0 if unknown.
func (e ContextTerminationError) Line() int {
	return e.line
}

// Traceback returns the bounded Lua call stack captured when execution stopped.
func (e ContextTerminationError) Traceback() string {
	return e.traceback
}

// RuntimeContextStatus describes the lifecycle status of a context.
type RuntimeContextStatus uint16

const (
	StatusLive   RuntimeContextStatus = iota // currently executing
	StatusDone                               // finished successfully (no error)
	StatusError                              // finished with a Lua error
	StatusKilled                             // terminated because hard limits were reached
)

const (
	liveStatusString   = "live"
	doneStatusString   = "done"
	errorStatusString  = "error"
	killedStatusString = "killed"
)

func (s RuntimeContextStatus) String() string {
	switch s {
	case StatusLive:
		return liveStatusString
	case StatusDone:
		return doneStatusString
	case StatusError:
		return errorStatusString
	case StatusKilled:
		return killedStatusString
	default:
		return ""
	}
}

// ComplianceFlags represents resource-safety constraints that called Go functions must satisfy.
type ComplianceFlags uint16

const (
	// ComplyMemSafe requires checking memory availability before allocating.
	ComplyMemSafe ComplianceFlags = 1 << iota

	// ComplyCpuSafe requires checking execution-unit availability before work.
	ComplyCpuSafe

	// ComplyIoSafe requires performing no unapproved host I/O.
	ComplyIoSafe

	// ComplyTimeSafe requires avoiding blocking operations.
	ComplyTimeSafe

	complyflagsLimit
)

const (
	memSafeString  = "memsafe"
	cpuSafeString  = "cpusafe"
	timeSafeString = "timesafe"
	ioSafeString   = "iosafe"
)

var complianceFlagNames = map[ComplianceFlags]string{
	ComplyMemSafe:  memSafeString,
	ComplyCpuSafe:  cpuSafeString,
	ComplyTimeSafe: timeSafeString,
	ComplyIoSafe:   ioSafeString,
}

var complianceFlagsByName = map[string]ComplianceFlags{
	memSafeString:  ComplyMemSafe,
	cpuSafeString:  ComplyCpuSafe,
	timeSafeString: ComplyTimeSafe,
	ioSafeString:   ComplyIoSafe,
}

// AddFlagWithName parses a compliance flag name and ORs it into f.
func (f ComplianceFlags) AddFlagWithName(name string) (ComplianceFlags, bool) {
	fn, ok := complianceFlagsByName[name]
	return fn | f, ok
}

// Names returns the human-readable names of all set compliance flags.
func (f ComplianceFlags) Names() (names []string) {
	for i := ComplianceFlags(1); i < complyflagsLimit; i <<= 1 {
		if i&f != 0 {
			names = append(names, complianceFlagNames[i])
		}
	}
	return names
}

// RuntimeResources describes metered CPU execution units and guest memory bytes.
// For limit fields, 0 means unlimited.
type RuntimeResources struct {
	Cpu    uint64
	Memory uint64
}

// Remove lowers the resources in r by the resources in v, saturating at 0.
func (r RuntimeResources) Remove(v RuntimeResources) RuntimeResources {
	if r.Cpu >= v.Cpu {
		r.Cpu -= v.Cpu
	} else {
		r.Cpu = 0
	}
	if r.Memory >= v.Memory {
		r.Memory -= v.Memory
	} else {
		r.Memory = 0
	}
	return r
}

// Merge returns the stricter intersection of two resource limits.
func (r RuntimeResources) Merge(r1 RuntimeResources) RuntimeResources {
	if smallerLimit(r1.Cpu, r.Cpu) {
		r.Cpu = r1.Cpu
	}
	if smallerLimit(r1.Memory, r.Memory) {
		r.Memory = r1.Memory
	}
	return r
}

// Dominates returns true if v has not reached the limit r.
func (r RuntimeResources) Dominates(v RuntimeResources) bool {
	return !atLimit(v.Cpu, r.Cpu) && !atLimit(v.Memory, r.Memory)
}

func smallerLimit(n, m uint64) bool {
	return n > 0 && (m == 0 || n < m)
}

func atLimit(v, l uint64) bool {
	return l > 0 && v >= l
}
