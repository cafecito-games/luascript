package stdlib

import (
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/base"
	"github.com/cafecito-games/luascript/internal/stdlib/coroutinelib"
	"github.com/cafecito-games/luascript/internal/stdlib/mathlib"
	"github.com/cafecito-games/luascript/internal/stdlib/stringlib"
	"github.com/cafecito-games/luascript/internal/stdlib/tablelib"
	"github.com/cafecito-games/luascript/internal/stdlib/utf8lib"
)

// Bundle holds frozen, shared standard library tables built once for a VM.
type Bundle struct {
	BaseEnv   *rt.Table
	Coroutine *rt.Table
	Math      *rt.Table
	Table     *rt.Table
	String    *rt.Table
	UTF8      *rt.Table
}

// NewBundle builds and freezes all pure standard library tables on r.
// The resulting BaseEnv is frozen and can be shared safely across fresh per-call
// environments via an __index metatable.
func NewBundle(r *rt.Runtime) *Bundle {
	baseEnv := r.NewTable()
	base.Load(r, baseEnv)

	coroutineTable := coroutinelib.Load(r)
	mathTable := mathlib.Load(r)
	tableTable := tablelib.Load(r)
	stringTable := stringlib.Load(r)
	utf8Table := utf8lib.Load(r)

	r.SetEnv(baseEnv, "coroutine", rt.TableValue(coroutineTable))
	r.SetEnv(baseEnv, "math", rt.TableValue(mathTable))
	r.SetEnv(baseEnv, "table", rt.TableValue(tableTable))
	r.SetEnv(baseEnv, "string", rt.TableValue(stringTable))
	r.SetEnv(baseEnv, "utf8", rt.TableValue(utf8Table))
	baseEnv.Freeze()

	return &Bundle{
		BaseEnv:   baseEnv,
		Coroutine: coroutineTable,
		Math:      mathTable,
		Table:     tableTable,
		String:    stringTable,
		UTF8:      utf8Table,
	}
}
