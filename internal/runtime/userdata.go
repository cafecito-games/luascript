package runtime

import "unsafe"

// UserData wraps a Go value for exposure to Lua with an optional metatable.
type UserData struct {
	id    uint64
	value any
	meta  *Table
}

func (d *UserData) objectID() uint64 {
	return d.id
}

// NewUserData returns a new UserData pointer without runtime memory accounting.
func NewUserData(v any, meta *Table) *UserData {
	return &UserData{value: v, meta: meta}
}

// Value returns the userdata's underlying Go value.
func (d *UserData) Value() any {
	return d.value
}

// Metatable returns the userdata's metatable.
func (d *UserData) Metatable() *Table {
	return d.meta
}

// SetMetatable sets d's metatable to m.
func (d *UserData) SetMetatable(m *Table) {
	d.meta = m
}

// Clear detaches d's value, metatable, and object ID so d can be reused without
// pinning host references across calls.
func (d *UserData) Clear() {
	d.id = 0
	d.value = nil
	d.meta = nil
}

// NewUserDataValue creates a Value containing UserData and charges memory to r.
func (r *Runtime) NewUserDataValue(iface any, meta *Table) Value {
	r.RequireSize(unsafe.Sizeof(UserData{}))
	return UserDataValue(&UserData{
		id:    r.nextID(),
		value: iface,
		meta:  meta,
	})
}

// ReuseUserDataValue reinitializes userData with a fresh per-call object ID,
// charges the same memory as NewUserDataValue, and returns it as a Value.
// If userData is nil, a new UserData is allocated.
func (r *Runtime) ReuseUserDataValue(userData *UserData, iface any, meta *Table) Value {
	r.RequireSize(unsafe.Sizeof(UserData{}))
	if userData == nil {
		userData = &UserData{}
	}
	userData.id = r.nextID()
	userData.value = iface
	userData.meta = meta
	return UserDataValue(userData)
}

// LightUserData wraps a comparable Go value for lightweight Lua storage.
type LightUserData struct {
	Data any
}
