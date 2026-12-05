package luascript

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

var (
	metatableIndexKey     = rt.StringValue("__index")
	metatableNewIndexKey  = rt.StringValue("__newindex")
	metatableProtectedKey = rt.StringValue("__metatable")
	errReadOnlyHandle     = errors.New("attempt to modify a read-only handle")
)

// HandleType defines an opaque host object type with a fixed, read-only method set.
// A HandleType is immutable after creation and safe to share across VMs and goroutines.
type HandleType struct {
	name    string
	methods []handleMethod
}

type handleMethod struct {
	name     string
	callback HostFunc
}

type handleData struct {
	handleType *HandleType
	value      any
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

// NewHandleType constructs a reusable HandleType with the given type name and method set.
// Returns an error if name is empty, any method name is empty, or any callback is nil.
func NewHandleType(name string, methods map[string]HostFunc) (*HandleType, error) {
	if name == "" {
		return nil, errors.New("luascript: handle type name must not be empty")
	}
	sorted := make([]handleMethod, 0, len(methods))
	for methodName, callback := range methods {
		if methodName == "" {
			return nil, errors.New("luascript: handle method name must not be empty")
		}
		if callback == nil {
			return nil, fmt.Errorf("luascript: handle method %q callback must not be nil", methodName)
		}
		sorted = append(sorted, handleMethod{
			name:     methodName,
			callback: callback,
		})
	}
	slices.SortFunc(sorted, func(left, right handleMethod) int {
		return cmp.Compare(left.name, right.name)
	})
	return &HandleType{
		name:    name,
		methods: sorted,
	}, nil
}

// Name returns the handle type name (also exposed as __name and __metatable in Lua).
func (handleType *HandleType) Name() string {
	if handleType == nil {
		return ""
	}
	return handleType.name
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
			name:     methodName,
			callback: callback,
		})
	}
	slices.SortFunc(sorted, func(left, right handleMethod) int {
		return cmp.Compare(left.name, right.name)
	})
	handleType := &HandleType{
		name:    name,
		methods: sorted,
	}
	return handleType.New(value)
}

// AsHandle returns the HandleValue and true if value is KindHandle.
func (value Value) AsHandle() (HandleValue, bool) {
	if value.kind != KindHandle {
		return HandleValue{}, false
	}
	data, _ := value.ref.(*handleData)
	if data == nil || data.handleType == nil {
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
	return reflect.ValueOf(value).Comparable()
}

func (bridge *valueBridge) readOnlyNewIndexFunc() *rt.GoFunction {
	if bridge.readOnlyNewIndex != nil {
		return bridge.readOnlyNewIndex
	}
	bridge.readOnlyNewIndex = bridge.machine.NewGoFunction("__newindex", func(_ *rt.Thread, _ *rt.GoCont) (rt.Cont, error) {
		return nil, errReadOnlyHandle
	})
	return bridge.readOnlyNewIndex
}

func (bridge *valueBridge) handleMetatable(handleType *HandleType) *rt.Table {
	if bridge.handleMetatables != nil {
		if existing, ok := bridge.handleMetatables[handleType]; ok {
			return existing
		}
	}
	runtimeInstance := bridge.machine.Runtime()
	methodTable := runtimeInstance.NewTableWithCapacity(0, len(handleType.methods))
	for _, method := range handleType.methods {
		functionName := handleType.name + "." + method.name
		goFunction := bridge.newHostGoFunction(functionName, method.callback)
		runtimeInstance.RequireBytes(len(method.name))
		runtimeInstance.SetTable(methodTable, rt.StringValue(method.name), rt.FunctionValue(goFunction))
	}
	methodTable.Freeze()

	meta := runtimeInstance.NewTableWithCapacity(0, 4)
	typeNameValue := rt.StringValue(handleType.name)
	runtimeInstance.RequireBytes(len(handleType.name))
	runtimeInstance.SetTable(meta, metatableNameKey, typeNameValue)
	runtimeInstance.SetTable(meta, metatableProtectedKey, typeNameValue)
	runtimeInstance.SetTable(meta, metatableIndexKey, rt.TableValue(methodTable))
	runtimeInstance.SetTable(meta, metatableNewIndexKey, rt.FunctionValue(bridge.readOnlyNewIndexFunc()))
	meta.Freeze()

	if bridge.handleMetatables == nil {
		bridge.handleMetatables = make(map[*HandleType]*rt.Table)
	}
	bridge.handleMetatables[handleType] = meta
	return meta
}

func (bridge *valueBridge) handleToRuntimeValue(value Value) (rt.Value, error) {
	data, _ := value.ref.(*handleData)
	if data == nil || data.handleType == nil {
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
	userDataValue := runtimeInstance.NewUserDataValue(runtimeHandlePayload{data: data}, meta)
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
