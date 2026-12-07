package luascript

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime/debug"
	"slices"
	"unsafe"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/vm"
)

var (
	metatableIndexKey     = rt.StringValue("__index")
	metatableNewIndexKey  = rt.StringValue("__newindex")
	metatableLenKey       = rt.StringValue("__len")
	metatablePairsKey     = rt.StringValue("__pairs")
	metatableProtectedKey = rt.StringValue("__metatable")
	errReadOnlyHandle     = errors.New("attempt to modify a read-only handle")
	errNegativeHandleLen  = errors.New("handle length must not be negative")
)

// HandleIndexFunc resolves a string field read (handle.field or handle["field"])
// on a KindHandle value on demand. Returning Nil() (or a zero Value) with a nil
// error yields Lua nil. Access the receiver's underlying Go value via
// call.Receiver() or call.ArgHandle(0, typeName).
type HandleIndexFunc func(call *HostCall, field string) (Value, error)

// HandleIndexIntFunc resolves an integer key read (handle[1] or handle[1.0]) on
// a KindHandle value on demand. Returning Nil() (or a zero Value) with a nil
// error yields Lua nil. Access the receiver's underlying Go value via
// call.Receiver() or call.ArgHandle(0, typeName).
type HandleIndexIntFunc func(call *HostCall, index int64) (Value, error)

// HandleLenFunc computes the length returned by Lua's # operator for a
// KindHandle value. Returning a negative length raises a Lua error. Access the
// receiver's underlying Go value via call.Receiver() or call.ArgHandle(0, typeName).
type HandleLenFunc func(call *HostCall) (int64, error)

// HandleIterateFunc advances Lua's pairs() iteration for a KindHandle value.
// On the first step previousKey is Nil(); on each subsequent step previousKey
// is the key returned by the previous step. Returning a nil key (Nil() or zero
// Value) with a nil error terminates iteration.
//
// Implementations must yield keys in a deterministic order (for example, by
// sorting map keys) so repeated iterations and replay produce identical results.
type HandleIterateFunc func(call *HostCall, previousKey Value) (Value, Value, error)

// HandleTypeOptions configures the methods and optional lazy field, integer
// indexing, length, and iteration callbacks for a HandleType.
//
// When Methods are provided alongside Index or IndexInt, Methods always take
// precedence so a field cannot shadow a method of the same name. When both
// Index and IndexInt are nil, __index points directly at the frozen method
// table with no Go callback indirection.
//
// When Iterate is provided, implementations must yield keys in deterministic
// order so repeated iterations and replay behave identically.
type HandleTypeOptions struct {
	Methods  map[string]HostFunc
	Index    HandleIndexFunc
	IndexInt HandleIndexIntFunc
	Len      HandleLenFunc
	Iterate  HandleIterateFunc
}

// HandleType defines an opaque host object type with a fixed, read-only method
// set and optional lazy field, integer index, length, and iteration callbacks.
// A HandleType is immutable after creation and safe to share across VMs and
// goroutines.
type HandleType struct {
	name      string
	nameValue rt.Value
	methods   []handleMethod
	index     HandleIndexFunc
	indexInt  HandleIndexIntFunc
	len       HandleLenFunc
	iterate   HandleIterateFunc
	ephemeral bool
}

type cachedHandleMetatable struct {
	meta            *rt.Table
	cpuCost         uint64
	memCost         uint64
	lastChargedCall uint64
}

type handleMethod struct {
	name      string
	nameValue rt.Value
	callback  HostFunc
}

type handleData struct {
	handleType *HandleType
	value      any
	pool       *valueBridge
	generation uint64
	pinned     *PinnedHandle
}

func (data *handleData) isStale(generation uint64) bool {
	if data.pinned != nil {
		return data.pinned.released
	}
	if data.pool == nil {
		return false
	}
	return data.generation == 0 || data.generation != generation || data.generation != data.pool.handleGeneration
}

type runtimeHandlePayload struct {
	data *handleData
}

type handleIdentityKey struct {
	handleType *HandleType
	value      any
}

// HandleValue holds the type name and underlying Go value of a KindHandle Value.
type HandleValue struct {
	Type  string
	Value any
}

// NewHandleType constructs a reusable HandleType with the given type name and
// options. Returns an error if name is empty, any method name is empty, or any
// method callback is nil.
func NewHandleType(name string, options HandleTypeOptions) (*HandleType, error) {
	if name == "" {
		return nil, errors.New("luascript: handle type name must not be empty")
	}
	sorted := make([]handleMethod, 0, len(options.Methods))
	for methodName, callback := range options.Methods {
		if methodName == "" {
			return nil, errors.New("luascript: handle method name must not be empty")
		}
		if callback == nil {
			return nil, fmt.Errorf("luascript: handle method %q callback must not be nil", methodName)
		}
		sorted = append(sorted, handleMethod{
			name:      methodName,
			nameValue: rt.StringValue(methodName),
			callback:  callback,
		})
	}
	slices.SortFunc(sorted, func(left, right handleMethod) int {
		return cmp.Compare(left.name, right.name)
	})
	return &HandleType{
		name:      name,
		nameValue: rt.StringValue(name),
		methods:   sorted,
		index:     options.Index,
		indexInt:  options.IndexInt,
		len:       options.Len,
		iterate:   options.Iterate,
	}, nil
}

// Name returns the handle type name (also exposed as __name and __metatable in Lua).
func (handleType *HandleType) Name() string {
	if handleType == nil {
		return ""
	}
	return handleType.name
}

// MethodNames returns a sorted copy of the method names registered on this HandleType.
func (handleType *HandleType) MethodNames() []string {
	if handleType == nil || len(handleType.methods) == 0 {
		return nil
	}
	names := make([]string, len(handleType.methods))
	for index, method := range handleType.methods {
		names[index] = method.name
	}
	return names
}

// New wraps value as a KindHandle Value of this HandleType.
func (handleType *HandleType) New(value any) Value {
	if handleType == nil {
		return Nil()
	}
	return Value{
		kind:   KindHandle,
		frozen: true,
		text:   handleType.name,
		ref: &handleData{
			handleType: handleType,
			value:      value,
		},
	}
}

// PinnedHandle is a reusable, VM-bound handle slot for a fixed HandleType.
// It pre-builds and caches the handle's runtime userdata and metatable on the
// owning VM so sequential calls can replace the underlying Go value via Rebind
// without per-call handle map hashing, insertion, or allocation.
//
// A PinnedHandle owns a dedicated runtime userdata slot whose Lua identity is
// tied to the slot itself: passing the same PinnedHandle multiple times in one
// call yields equal Lua values, while distinct PinnedHandles and unpinned
// handles are distinct in Lua.
//
// PinnedHandles survive VM.Reset; Reset clears their bound Go value to nil for
// GC hygiene while keeping the slot active and reusable. Call Release when a
// PinnedHandle is no longer needed.
type PinnedHandle struct {
	owner           *valueBridge
	data            handleData
	metatable       *cachedHandleMetatable
	runtimeValue    rt.Value
	cachedValue     Value
	lastChargedCall uint64
	slotIndex       int
	released        bool
}

// NewPinnedHandle allocates a reusable, VM-bound PinnedHandle slot for
// handleType with its metatable and runtime userdata pre-built on this VM.
// The slot starts with a nil bound Go value; call Rebind before each call to
// bind a new Go value without per-call handle map hashing or allocation.
func (instance *VM) NewPinnedHandle(handleType *HandleType) (*PinnedHandle, error) {
	if instance == nil || instance.bridge == nil {
		return nil, fmt.Errorf("%w: VM must not be nil", ErrNotPinnable)
	}
	if handleType == nil {
		return nil, fmt.Errorf("%w: handle type must not be nil", ErrNotPinnable)
	}
	if instance.machine.IsRunning() {
		return nil, &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if instance.machine.IsSuspended() {
		return nil, ErrVMSuspended
	}
	if instance.machine.PersistentObjectIDRemaining() == 0 {
		return nil, fmt.Errorf("%w: persistent object ID space exhausted", ErrNotPinnable)
	}

	bridge := instance.bridge
	runtimeInstance := instance.machine.Runtime()
	runtimeInstance.ResetRoot(rt.RuntimeResources{Cpu: math.MaxUint64, Memory: math.MaxUint64}, 0)
	bridge.pinning = true
	meta := bridge.handleMetatable(handleType)
	metaEntry := bridge.handleMetatables[handleType]
	if metaEntry == nil || instance.machine.PersistentObjectIDRemaining() == 0 {
		bridge.pinning = false
		runtimeInstance.ResetRoot(rt.RuntimeResources{}, 0)
		return nil, fmt.Errorf("%w: persistent object ID space exhausted", ErrNotPinnable)
	}

	pinned := &PinnedHandle{
		owner:     bridge,
		metatable: metaEntry,
		slotIndex: -1,
	}
	pinned.data = handleData{
		handleType: handleType,
		pinned:     pinned,
	}
	pinned.cachedValue = Value{
		kind:   KindHandle,
		frozen: true,
		text:   handleType.name,
		ref:    &pinned.data,
	}
	instance.machine.WithPersistentObjectIDs(func() {
		pinned.runtimeValue = runtimeInstance.NewUserDataValue(runtimeHandlePayload{data: &pinned.data}, meta)
	})
	bridge.pinning = false
	runtimeInstance.ResetRoot(rt.RuntimeResources{}, 0)

	pinned.slotIndex = len(bridge.pinnedHandles)
	bridge.pinnedHandles = append(bridge.pinnedHandles, pinned)
	return pinned, nil
}

// Type returns the HandleType bound to this PinnedHandle, or nil if the handle
// is nil or has been released.
func (handle *PinnedHandle) Type() *HandleType {
	if handle == nil || handle.released {
		return nil
	}
	return handle.data.handleType
}

// Active reports whether this PinnedHandle is still valid and has not been released.
func (handle *PinnedHandle) Active() bool {
	return handle != nil && !handle.released
}

// Value returns the reusable KindHandle Value backed by this PinnedHandle slot,
// or Nil() if the handle is nil or has been released. The returned Value stays
// valid across Rebind and Clear calls and reflects the currently bound Go value.
func (handle *PinnedHandle) Value() Value {
	if handle == nil || handle.released {
		return Nil()
	}
	return handle.cachedValue
}

// Rebind replaces the underlying Go value stored in this PinnedHandle slot while
// keeping its HandleType, metatable, and runtime userdata cached.
func (handle *PinnedHandle) Rebind(value any) error {
	if handle == nil || handle.owner == nil || handle.released {
		return ErrStaleHandle
	}
	if handle.owner.machine.IsRunning() {
		return &RuntimeError{Message: vm.ErrReentrantCall.Error()}
	}
	if handle.owner.machine.IsSuspended() {
		return ErrVMSuspended
	}
	handle.data.value = value
	return nil
}

// Clear drops the currently bound Go value (setting it to nil) for GC hygiene
// while keeping the PinnedHandle slot active and reusable for future Rebind calls.
// Calling Clear on a nil or released handle, or while the VM is running or
// suspended, is a no-op.
func (handle *PinnedHandle) Clear() {
	if handle == nil || handle.owner == nil || handle.released {
		return
	}
	if handle.owner.machine.IsRunning() || handle.owner.machine.IsSuspended() {
		return
	}
	handle.data.value = nil
}

// Release permanently invalidates this PinnedHandle, clears its bound Go value
// and runtime userdata, and detaches it from the owning VM. Subsequent calls to
// Rebind or passing any Value obtained from this handle to a VM fail with
// ErrStaleHandle. Calling Release multiple times, on a nil handle, or while the
// VM is running or suspended is a no-op.
func (handle *PinnedHandle) Release() {
	if handle == nil || handle.released {
		return
	}
	bridge := handle.owner
	if bridge != nil && (bridge.machine.IsRunning() || bridge.machine.IsSuspended()) {
		return
	}
	handle.released = true
	handle.data.value = nil
	handle.data.handleType = nil
	if userData, ok := handle.runtimeValue.TryUserData(); ok && userData != nil {
		userData.Clear()
	}
	handle.runtimeValue = rt.NilValue
	handle.cachedValue = Nil()
	handle.metatable = nil
	handle.lastChargedCall = 0
	if bridge != nil {
		bridge.removePinnedHandle(handle)
	}
	handle.owner = nil
}

func (bridge *valueBridge) removePinnedHandle(handle *PinnedHandle) {
	last := len(bridge.pinnedHandles) - 1
	if handle.slotIndex >= 0 && handle.slotIndex <= last && bridge.pinnedHandles[handle.slotIndex] == handle {
		if handle.slotIndex != last {
			moved := bridge.pinnedHandles[last]
			bridge.pinnedHandles[handle.slotIndex] = moved
			moved.slotIndex = handle.slotIndex
		}
		bridge.pinnedHandles[last] = nil
		bridge.pinnedHandles = bridge.pinnedHandles[:last]
	}
	handle.slotIndex = -1
}

func (bridge *valueBridge) clearPinnedHandleValues() {
	for _, pinned := range bridge.pinnedHandles {
		pinned.data.value = nil
	}
}

func (bridge *valueBridge) chargePinnedHandle(pinned *PinnedHandle) {
	runtimeInstance := bridge.machine.Runtime()
	if bridge.readOnlyNewIndex != nil && bridge.readOnlyNewIndexLastChargedCall != bridge.callSequence {
		bridge.readOnlyNewIndexLastChargedCall = bridge.callSequence
		if bridge.readOnlyNewIndexCPU > 0 {
			runtimeInstance.RequireCPU(bridge.readOnlyNewIndexCPU)
		}
		if bridge.readOnlyNewIndexMem > 0 {
			runtimeInstance.RequireMem(bridge.readOnlyNewIndexMem)
		}
	}
	if entry := pinned.metatable; entry != nil && entry.lastChargedCall != bridge.callSequence {
		entry.lastChargedCall = bridge.callSequence
		if entry.cpuCost > 0 {
			runtimeInstance.RequireCPU(entry.cpuCost)
		}
		if entry.memCost > 0 {
			runtimeInstance.RequireMem(entry.memCost)
		}
	}
	runtimeInstance.RequireMem(uint64(unsafe.Sizeof(rt.UserData{})))
	pinned.lastChargedCall = bridge.callSequence
}

// NewHandle wraps value as a KindHandle Value of handleType backed by this VM's
// per-call handle pool. The returned Value is valid only for the current or next
// call on this VM and is invalidated when the call completes, is discarded, or
// VM.Reset is called. Using a retained handle after invalidation or on a
// different VM fails with ErrStaleHandle.
//
// Returns Nil() if instance or handleType is nil.
func (instance *VM) NewHandle(handleType *HandleType, value any) Value {
	if instance == nil || instance.bridge == nil || handleType == nil {
		return Nil()
	}
	return instance.bridge.newHandle(handleType, value)
}

// NewHandle wraps value as a KindHandle Value of handleType backed by the
// owning VM's per-call handle pool. The returned Value is valid only for the
// active VM call and is invalidated when the call completes, is discarded, or
// VM.Reset is called. Using a retained handle after invalidation or on a
// different VM fails with ErrStaleHandle.
//
// Returns Nil() if call is nil or expired, or if handleType is nil. Like other
// HostCall methods, call must not be retained past its callback invocation;
// HostCall slots are pooled per VM across sibling callbacks and subsequent VM calls.
func (call *HostCall) NewHandle(handleType *HandleType, value any) Value {
	if call == nil || call.bridge == nil || !call.internal.IsValid() || !call.bridge.isActiveHostCall(call) || handleType == nil {
		return Nil()
	}
	return call.bridge.newHandle(handleType, value)
}

func (bridge *valueBridge) newHandle(handleType *HandleType, value any) Value {
	var data *handleData
	if bridge.handlePoolUsed < len(bridge.handlePool) {
		data = bridge.handlePool[bridge.handlePoolUsed]
		bridge.handlePoolUsed++
	} else {
		data = &handleData{pool: bridge}
		bridge.handlePool = append(bridge.handlePool, data)
		bridge.handlePoolUsed = len(bridge.handlePool)
	}
	generation := bridge.handleGeneration
	data.handleType = handleType
	data.value = value
	data.generation = generation
	return Value{
		kind:   KindHandle,
		frozen: true,
		scalar: generation,
		text:   handleType.name,
		ref:    data,
	}
}

// Handle wraps value as an opaque KindHandle with an explicit method set.
// For repeated instances of the same Go type (and cross-instance == identity),
// prefer NewHandleType.
func Handle(name string, value any, methods map[string]HostFunc) Value {
	if name == "" {
		name = "handle"
	}
	sorted := make([]handleMethod, 0, len(methods))
	for methodName, callback := range methods {
		if methodName == "" || callback == nil {
			continue
		}
		sorted = append(sorted, handleMethod{
			name:      methodName,
			nameValue: rt.StringValue(methodName),
			callback:  callback,
		})
	}
	slices.SortFunc(sorted, func(left, right handleMethod) int {
		return cmp.Compare(left.name, right.name)
	})
	handleType := &HandleType{
		name:      name,
		nameValue: rt.StringValue(name),
		methods:   sorted,
		ephemeral: true,
	}
	return handleType.New(value)
}

// AsHandle returns the HandleValue and true if value is KindHandle.
func (value Value) AsHandle() (HandleValue, bool) {
	if value.kind != KindHandle {
		return HandleValue{}, false
	}
	data, _ := value.ref.(*handleData)
	if data == nil || data.isStale(value.scalar) || data.handleType == nil {
		return HandleValue{}, false
	}
	return HandleValue{
		Type:  data.handleType.name,
		Value: data.value,
	}, true
}

// ArgHandle extracts a KindHandle argument at zero-based index.
// If expectedType is non-empty, the handle's Type must match expectedType.
func (call *HostCall) ArgHandle(index int, expectedType string) (any, error) {
	if call != nil && index >= 0 && index < len(call.rawArgs) {
		if userData, ok := call.rawArgs[index].TryUserData(); ok {
			if payload, ok := userData.Value().(runtimeHandlePayload); ok && payload.data != nil && !payload.data.isStale(payload.data.generation) && payload.data.handleType != nil {
				if expectedType != "" && payload.data.handleType.name != expectedType {
					return nil, fmt.Errorf("argument #%d: expected %s handle, got %s handle", index+1, expectedType, payload.data.handleType.name)
				}
				return payload.data.value, nil
			}
		}
	}
	value := call.Arg(index)
	handle, ok := value.AsHandle()
	if !ok {
		if expectedType != "" {
			return nil, fmt.Errorf("argument #%d: expected %s handle, got %s", index+1, expectedType, value.typeName())
		}
		return nil, fmt.Errorf("argument #%d: expected handle, got %s", index+1, value.typeName())
	}
	if expectedType != "" && handle.Type != expectedType {
		return nil, fmt.Errorf("argument #%d: expected %s handle, got %s handle", index+1, expectedType, handle.Type)
	}
	return handle.Value, nil
}

func isComparableHandleValue(value any) bool {
	if value == nil {
		return true
	}
	valueType := reflect.TypeOf(value)
	switch valueType.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.Chan, reflect.Pointer, reflect.String, reflect.UnsafePointer:
		return true
	case reflect.Func, reflect.Map, reflect.Slice:
		return false
	default:
		// Structs and arrays may contain interface fields holding non-comparable dynamic values.
		return reflect.ValueOf(value).Comparable()
	}
}

func (bridge *valueBridge) readOnlyNewIndexFunc() *rt.GoFunction {
	runtimeInstance := bridge.machine.Runtime()
	if bridge.readOnlyNewIndex != nil {
		if !bridge.pinning && bridge.readOnlyNewIndexLastChargedCall != bridge.callSequence {
			bridge.readOnlyNewIndexLastChargedCall = bridge.callSequence
			if bridge.readOnlyNewIndexCPU > 0 {
				runtimeInstance.RequireCPU(bridge.readOnlyNewIndexCPU)
			}
			if bridge.readOnlyNewIndexMem > 0 {
				runtimeInstance.RequireMem(bridge.readOnlyNewIndexMem)
			}
		}
		return bridge.readOnlyNewIndex
	}
	before := runtimeInstance.TotalUsedResources()
	var fn *rt.GoFunction
	bridge.machine.WithPersistentObjectIDs(func() {
		fn = bridge.machine.NewGoFunction("__newindex", func(_ *rt.Thread, _ *rt.GoCont) (rt.Cont, error) {
			return nil, errReadOnlyHandle
		})
	})
	after := runtimeInstance.TotalUsedResources()
	bridge.readOnlyNewIndex = fn
	bridge.readOnlyNewIndexCPU = after.Cpu - before.Cpu
	bridge.readOnlyNewIndexMem = after.Memory - before.Memory
	if !bridge.pinning {
		bridge.readOnlyNewIndexLastChargedCall = bridge.callSequence
	}
	return fn
}

func (bridge *valueBridge) buildHandleMethodTable(handleType *HandleType) *rt.Table {
	runtimeInstance := bridge.machine.Runtime()
	methodTable := runtimeInstance.NewTableWithCapacity(0, len(handleType.methods))
	for _, method := range handleType.methods {
		functionName := handleType.name + "." + method.name
		goFunction := bridge.newHostGoFunctionWithReceiver(functionName, method.callback, handleType)
		runtimeInstance.RequireBytes(len(method.name))
		runtimeInstance.SetTable(methodTable, method.nameValue, rt.FunctionValue(goFunction))
	}
	methodTable.Freeze()
	return methodTable
}

func extractHandleReceiver(rawValue rt.Value, expectedType *HandleType) (*handleData, bool) {
	userData, isUserData := rawValue.TryUserData()
	if !isUserData {
		return nil, false
	}
	payload, ok := userData.Value().(runtimeHandlePayload)
	if !ok || payload.data == nil || payload.data.handleType != expectedType {
		return nil, false
	}
	return payload.data, true
}

func (bridge *valueBridge) recordHandleCallbackError(thread *rt.Thread, continuation rt.Cont, err error) {
	thread.RequireMem(uint64(unsafe.Sizeof(err)))
	bridge.callbackErrors = append(bridge.callbackErrors, err)
	if !isInsideProtectedCall(thread, continuation) {
		bridge.machine.MarkPendingReturnError(err)
	}
}

func (bridge *valueBridge) convertHandleReturnValue(thread *rt.Thread, continuation rt.Cont, value Value) (rt.Value, error) {
	switch value.kind {
	case KindNil:
		return rt.NilValue, nil
	case KindBool:
		return rt.BoolValue(value.scalar != 0), nil
	case KindInt:
		return rt.IntValue(int64(value.scalar)), nil
	case KindFloat:
		return rt.FloatValue(math.Float64frombits(value.scalar)), nil
	case KindString:
		thread.RequireBytes(len(value.text))
		return rt.StringValue(value.text), nil
	}
	converted, err := bridge.toRuntimeValue(value, 0, false)
	if err != nil {
		if (errors.Is(err, ErrNestingTooDeep) || errors.Is(err, ErrUnsupportedValue) || errors.Is(err, ErrStaleHandle)) && !isInsideProtectedCall(thread, continuation) {
			bridge.machine.MarkPendingReturnError(err)
		}
		return rt.NilValue, err
	}
	return converted, nil
}

func (bridge *valueBridge) invokeHandleIndexString(thread *rt.Thread, continuation rt.Cont, handleType *HandleType, receiver *handleData, key string, cpuCost uint64) (rt.Value, error) {
	var hostCall *HostCall
	defer func() {
		if hostCall != nil {
			bridge.releaseHostCall(hostCall)
			hostCall = nil
		}
		if recovered := recover(); recovered != nil {
			bridge.machine.CaptureUsage()
			if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
				panic(recovered)
			}
			if _, isHostPanic := recovered.(*vm.PanicError); isHostPanic {
				panic(recovered)
			}
			panic(&vm.PanicError{
				Value: recovered,
				Stack: debug.Stack(),
			})
		}
	}()
	thread.RequireCPU(cpuCost)
	hostCall = bridge.acquireHostCall(thread.Runtime, nil, nil, receiver)
	result, err := handleType.index(hostCall, key)
	bridge.releaseHostCall(hostCall)
	hostCall = nil
	thread.CheckCanceledSync()
	if err != nil {
		bridge.recordHandleCallbackError(thread, continuation, err)
		return rt.NilValue, err
	}
	return bridge.convertHandleReturnValue(thread, continuation, result)
}

func (bridge *valueBridge) invokeHandleIndexInt(thread *rt.Thread, continuation rt.Cont, handleType *HandleType, receiver *handleData, intKey int64, cpuCost uint64) (rt.Value, error) {
	var hostCall *HostCall
	defer func() {
		if hostCall != nil {
			bridge.releaseHostCall(hostCall)
			hostCall = nil
		}
		if recovered := recover(); recovered != nil {
			bridge.machine.CaptureUsage()
			if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
				panic(recovered)
			}
			if _, isHostPanic := recovered.(*vm.PanicError); isHostPanic {
				panic(recovered)
			}
			panic(&vm.PanicError{
				Value: recovered,
				Stack: debug.Stack(),
			})
		}
	}()
	thread.RequireCPU(cpuCost)
	hostCall = bridge.acquireHostCall(thread.Runtime, nil, nil, receiver)
	result, err := handleType.indexInt(hostCall, intKey)
	bridge.releaseHostCall(hostCall)
	hostCall = nil
	thread.CheckCanceledSync()
	if err != nil {
		bridge.recordHandleCallbackError(thread, continuation, err)
		return rt.NilValue, err
	}
	return bridge.convertHandleReturnValue(thread, continuation, result)
}

func (bridge *valueBridge) dispatchHandleIndex(thread *rt.Thread, continuation rt.Cont, handleType *HandleType, methodTable *rt.Table, rawSelf, rawKey rt.Value, hint *uint16, cpuCost uint64) (rt.Value, error) {
	if rawKey.Type() == rt.StringType {
		if methodTable != nil {
			if methodValue := thread.TableGetHinted(methodTable, rawKey, hint); !methodValue.IsNil() {
				return methodValue, nil
			}
		}
		if handleType.index == nil {
			return rt.NilValue, nil
		}
		receiver, ok := extractHandleReceiver(rawSelf, handleType)
		if !ok {
			return rt.NilValue, nil
		}
		return bridge.invokeHandleIndexString(thread, continuation, handleType, receiver, rawKey.AsString(), cpuCost)
	}
	if intKey, isInt := rt.ToIntNoString(rawKey); isInt {
		if handleType.indexInt == nil {
			return rt.NilValue, nil
		}
		receiver, ok := extractHandleReceiver(rawSelf, handleType)
		if !ok {
			return rt.NilValue, nil
		}
		return bridge.invokeHandleIndexInt(thread, continuation, handleType, receiver, intKey, cpuCost)
	}
	return rt.NilValue, nil
}

func (bridge *valueBridge) newHandleIndexGoFunction(handleType *HandleType, methodTable *rt.Table) *rt.GoFunction {
	functionName := handleType.name + ".__index"
	fastIndex := func(thread *rt.Thread, rawSelf, rawKey rt.Value, hint *uint16) (rt.Value, error) {
		return bridge.dispatchHandleIndex(thread, thread.CurrentCont(), handleType, methodTable, rawSelf, rawKey, hint, 2)
	}
	return bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		rawArgs := continuation.Etc()
		if len(rawArgs) < 2 {
			return continuation.PushingNext1(thread.Runtime, rt.NilValue), nil
		}
		val, err := bridge.dispatchHandleIndex(thread, continuation, handleType, methodTable, rawArgs[0], rawArgs[1], nil, uint64(len(rawArgs)))
		if err != nil {
			return nil, err
		}
		return continuation.PushingNext1(thread.Runtime, val), nil
	}, rt.WithFastIndex(fastIndex))
}

func (bridge *valueBridge) newHandleLenGoFunction(handleType *HandleType) *rt.GoFunction {
	functionName := handleType.name + ".__len"
	bridge.machine.Runtime().RequireBytes(len(functionName))
	return bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		var hostCall *HostCall
		defer func() {
			if hostCall != nil {
				bridge.releaseHostCall(hostCall)
				hostCall = nil
			}
			if recovered := recover(); recovered != nil {
				bridge.machine.CaptureUsage()
				if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
					panic(recovered)
				}
				if _, isHostPanic := recovered.(*vm.PanicError); isHostPanic {
					panic(recovered)
				}
				panic(&vm.PanicError{
					Value: recovered,
					Stack: debug.Stack(),
				})
			}
		}()
		rawArgs := continuation.Etc()
		if len(rawArgs) < 1 {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		receiver, ok := extractHandleReceiver(rawArgs[0], handleType)
		if !ok {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		thread.RequireCPU(1)
		hostCall = bridge.acquireHostCall(thread.Runtime, nil, nil, receiver)
		length, err := handleType.len(hostCall)
		bridge.releaseHostCall(hostCall)
		hostCall = nil
		thread.CheckCanceledSync()
		if err != nil {
			bridge.recordHandleCallbackError(thread, continuation, err)
			return nil, err
		}
		if length < 0 {
			return nil, errNegativeHandleLen
		}
		return continuation.PushingNext1(thread.Runtime, rt.IntValue(length)), nil
	})
}

func iterateReferenceLookupKey(runtimeValue rt.Value) (any, bool) {
	if table, ok := runtimeValue.TryTable(); ok && table != nil {
		return table, true
	}
	if callable, ok := runtimeValue.TryCallable(); ok {
		if goFunc, ok := callable.(*rt.GoFunction); ok && goFunc != nil {
			return goFunc, true
		}
	}
	if userData, ok := runtimeValue.TryUserData(); ok && userData != nil {
		return userData, true
	}
	return nil, false
}

func (bridge *valueBridge) newHandleIterateGoFunction(handleType *HandleType, functionName string) *rt.GoFunction {
	var yieldedKeys map[any]Value
	return bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		var hostCall *HostCall
		defer func() {
			if hostCall != nil {
				bridge.releaseHostCall(hostCall)
				hostCall = nil
			}
			if recovered := recover(); recovered != nil {
				bridge.machine.CaptureUsage()
				if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
					panic(recovered)
				}
				if _, isHostPanic := recovered.(*vm.PanicError); isHostPanic {
					panic(recovered)
				}
				panic(&vm.PanicError{
					Value: recovered,
					Stack: debug.Stack(),
				})
			}
		}()
		rawArgs := continuation.Etc()
		if len(rawArgs) < 1 {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		receiver, ok := extractHandleReceiver(rawArgs[0], handleType)
		if !ok {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		thread.RequireCPU(1)
		previousKey := Nil()
		if len(rawArgs) >= 2 && !rawArgs[1].IsNil() {
			if len(yieldedKeys) > 0 {
				if lookupKey, ok := iterateReferenceLookupKey(rawArgs[1]); ok {
					if hostKey, found := yieldedKeys[lookupKey]; found {
						previousKey = hostKey
					}
				}
			}
			if previousKey.IsNil() {
				decoder := newValueDecoder(thread.Runtime, bridge.strict)
				var err error
				previousKey, err = decoder.convert(rawArgs[1], 0)
				if err != nil {
					if bridge.strict {
						caught := isInsideProtectedCall(thread, continuation)
						argErr := &HostArgumentError{
							Function: functionName,
							Index:    2,
							Err:      err,
							Caught:   caught,
						}
						if bridge.argumentError == nil {
							bridge.argumentError = argErr
							if !caught {
								bridge.machine.MarkPendingArgError()
							}
						} else if bridge.secondArgumentError == nil {
							bridge.secondArgumentError = argErr
						}
					}
					return nil, err
				}
			}
		}
		hostCall = bridge.acquireHostCall(thread.Runtime, nil, nil, receiver)
		nextKey, nextValue, err := handleType.iterate(hostCall, previousKey)
		bridge.releaseHostCall(hostCall)
		hostCall = nil
		thread.CheckCanceledSync()
		if err != nil {
			bridge.recordHandleCallbackError(thread, continuation, err)
			return nil, err
		}
		if nextKey.IsNil() {
			return continuation.PushingNext1(thread.Runtime, rt.NilValue), nil
		}
		convertedKey, err := bridge.convertHandleReturnValue(thread, continuation, nextKey)
		if err != nil {
			return nil, err
		}
		if convertedKey.IsNil() {
			return continuation.PushingNext1(thread.Runtime, rt.NilValue), nil
		}
		convertedValue, err := bridge.convertHandleReturnValue(thread, continuation, nextValue)
		if err != nil {
			return nil, err
		}
		if lookupKey, ok := iterateReferenceLookupKey(convertedKey); ok {
			if yieldedKeys == nil {
				thread.RequireMem(decodedTableHeaderBytes)
				yieldedKeys = make(map[any]Value)
			}
			if _, exists := yieldedKeys[lookupKey]; !exists {
				thread.RequireMem(iterateKeyEntryBytes)
			}
			yieldedKeys[lookupKey] = nextKey
		}
		return continuation.PushingNext(thread.Runtime, convertedKey, convertedValue), nil
	})
}

func (bridge *valueBridge) newHandlePairsGoFunction(handleType *HandleType) *rt.GoFunction {
	functionName := handleType.name + ".__pairs"
	iteratorName := handleType.name + ".__pairs.next"
	runtimeInstance := bridge.machine.Runtime()
	runtimeInstance.RequireBytes(len(functionName))
	runtimeInstance.RequireBytes(len(iteratorName))
	return bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		rawArgs := continuation.Etc()
		if len(rawArgs) < 1 {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		if _, ok := extractHandleReceiver(rawArgs[0], handleType); !ok {
			return nil, fmt.Errorf("expected %s handle", handleType.name)
		}
		iteratorFunc := bridge.newHandleIterateGoFunction(handleType, iteratorName)
		return continuation.PushingNext(thread.Runtime, rt.FunctionValue(iteratorFunc), rawArgs[0], rt.NilValue), nil
	})
}

func (bridge *valueBridge) buildHandleMetatable(handleType *HandleType, readOnly *rt.GoFunction) *rt.Table {
	runtimeInstance := bridge.machine.Runtime()

	metaCapacity := 4
	if handleType.len != nil {
		metaCapacity++
	}
	if handleType.iterate != nil {
		metaCapacity++
	}
	meta := runtimeInstance.NewTableWithCapacity(0, metaCapacity)
	runtimeInstance.RequireBytes(len(handleType.name))
	runtimeInstance.SetTable(meta, metatableNameKey, handleType.nameValue)
	runtimeInstance.SetTable(meta, metatableProtectedKey, handleType.nameValue)
	if handleType.index == nil && handleType.indexInt == nil {
		methodTable := bridge.buildHandleMethodTable(handleType)
		runtimeInstance.SetTable(meta, metatableIndexKey, rt.TableValue(methodTable))
	} else {
		var methodTable *rt.Table
		if len(handleType.methods) > 0 {
			methodTable = bridge.buildHandleMethodTable(handleType)
		}
		indexFunc := bridge.newHandleIndexGoFunction(handleType, methodTable)
		runtimeInstance.SetTable(meta, metatableIndexKey, rt.FunctionValue(indexFunc))
	}
	runtimeInstance.SetTable(meta, metatableNewIndexKey, rt.FunctionValue(readOnly))
	if handleType.len != nil {
		lenFunc := bridge.newHandleLenGoFunction(handleType)
		runtimeInstance.SetTable(meta, metatableLenKey, rt.FunctionValue(lenFunc))
	}
	if handleType.iterate != nil {
		pairsFunc := bridge.newHandlePairsGoFunction(handleType)
		runtimeInstance.SetTable(meta, metatablePairsKey, rt.FunctionValue(pairsFunc))
	}
	meta.Freeze()
	return meta
}

func (bridge *valueBridge) handleMetatable(handleType *HandleType) *rt.Table {
	readOnly := bridge.readOnlyNewIndexFunc()
	if entry, ok := bridge.handleMetatables[handleType]; ok {
		if !bridge.pinning && entry.lastChargedCall != bridge.callSequence {
			entry.lastChargedCall = bridge.callSequence
			runtimeInstance := bridge.machine.Runtime()
			if entry.cpuCost > 0 {
				runtimeInstance.RequireCPU(entry.cpuCost)
			}
			if entry.memCost > 0 {
				runtimeInstance.RequireMem(entry.memCost)
			}
		}
		return entry.meta
	}
	if (handleType.ephemeral && !bridge.pinning) || bridge.machine.PersistentObjectIDRemaining() == 0 {
		return bridge.buildHandleMetatable(handleType, readOnly)
	}
	runtimeInstance := bridge.machine.Runtime()
	before := runtimeInstance.TotalUsedResources()
	var meta *rt.Table
	bridge.machine.WithPersistentObjectIDs(func() {
		meta = bridge.buildHandleMetatable(handleType, readOnly)
	})
	after := runtimeInstance.TotalUsedResources()
	lastCharged := bridge.callSequence
	if bridge.pinning {
		lastCharged = 0
	}
	if bridge.handleMetatables == nil {
		bridge.handleMetatables = make(map[*HandleType]*cachedHandleMetatable)
	}
	bridge.handleMetatables[handleType] = &cachedHandleMetatable{
		meta:            meta,
		cpuCost:         after.Cpu - before.Cpu,
		memCost:         after.Memory - before.Memory,
		lastChargedCall: lastCharged,
	}
	return meta
}

func (bridge *valueBridge) acquireUserDataValue(runtimeInstance *rt.Runtime, payload runtimeHandlePayload, meta *rt.Table) rt.Value {
	var userData *rt.UserData
	if bridge.userDataPoolUsed < len(bridge.userDataPool) {
		userData = bridge.userDataPool[bridge.userDataPoolUsed]
		bridge.userDataPoolUsed++
	} else {
		userData = &rt.UserData{}
		bridge.userDataPool = append(bridge.userDataPool, userData)
		bridge.userDataPoolUsed = len(bridge.userDataPool)
	}
	return runtimeInstance.ReuseUserDataValue(userData, payload, meta)
}

func (bridge *valueBridge) handleToRuntimeValue(value Value) (rt.Value, error) {
	data, _ := value.ref.(*handleData)
	if data == nil {
		return rt.NilValue, nil
	}
	if pinned := data.pinned; pinned != nil {
		if pinned.owner != bridge || pinned.released {
			return rt.NilValue, ErrStaleHandle
		}
		if pinned.lastChargedCall != bridge.callSequence {
			bridge.chargePinnedHandle(pinned)
		}
		return pinned.runtimeValue, nil
	}
	if data.pool != nil {
		if data.pool != bridge || data.isStale(value.scalar) {
			return rt.NilValue, ErrStaleHandle
		}
	}
	if data.handleType == nil {
		return rt.NilValue, nil
	}
	comparable := isComparableHandleValue(data.value)
	if comparable {
		if bridge.handleByValue != nil {
			if existing, ok := bridge.handleByValue[handleIdentityKey{handleType: data.handleType, value: data.value}]; ok {
				return rt.UserDataValue(existing), nil
			}
		}
	} else if bridge.handleByData != nil {
		if existing, ok := bridge.handleByData[data]; ok {
			return rt.UserDataValue(existing), nil
		}
	}

	meta := bridge.handleMetatable(data.handleType)
	runtimeInstance := bridge.machine.Runtime()
	userDataValue := bridge.acquireUserDataValue(runtimeInstance, runtimeHandlePayload{data: data}, meta)
	userData := userDataValue.AsUserData()
	if comparable {
		if bridge.handleByValue == nil {
			bridge.handleByValue = make(map[handleIdentityKey]*rt.UserData)
		}
		bridge.handleByValue[handleIdentityKey{handleType: data.handleType, value: data.value}] = userData
	}
	if bridge.handleByData == nil {
		bridge.handleByData = make(map[*handleData]*rt.UserData)
	}
	bridge.handleByData[data] = userData
	return userDataValue, nil
}
