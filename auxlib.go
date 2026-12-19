package luatogo

import (
	"fmt"
	"strings"
)

// Helpers for Go functions implementing Lua libraries. They raise Lua
// errors (by panicking) with messages matching the reference
// implementation.

// curFuncName returns the name and kind of the running Go function as seen
// from its call site.
func (L *State) curSite() *callSite {
	ci := L.cur.ci
	if ci != nil && ci.site != nil && ci.site.namewhat != "" {
		return ci.site
	}
	return nil
}

// ArgError raises a "bad argument" error for argument n (1-based).
func (L *State) ArgError(n int, msg string) {
	site := L.curSite()
	name := "?"
	argword := "argument"
	if ci := L.cur.ci; ci != nil && ci.extra > 0 {
		if n <= ci.extra {
			argword = "extra argument"
		} else {
			n -= ci.extra
		}
	}
	if site != nil {
		name = site.name
		if site.namewhat == "method" {
			n--
			if n == 0 {
				L.errorf("calling '%s' on bad self (%s)", name, msg)
			}
		}
	} else if ci := L.cur.ci; ci != nil {
		if gn := L.globalFuncName(ci.fn); gn != "" {
			name = gn
		}
	}
	L.errorf("bad %s #%d to '%s' (%s)", argword, n, name, msg)
}

// typeNameArg returns the type name of args[n-1] for error messages.
func (L *State) typeNameArg(args []Value, n int) string {
	if n > len(args) {
		return "no value"
	}
	v := args[n-1]
	if mt := L.getMeta(v); mt != nil {
		if s, ok := mt.GetStr("__name").(string); ok {
			return s
		}
	}
	if _, ok := v.(LightUserdata); ok {
		return "light userdata"
	}
	return TypeName(v)
}

// TypeError raises a "bad argument" error for a wrong argument type.
func (L *State) TypeError(args []Value, n int, expected string) {
	L.ArgError(n, fmt.Sprintf("%s expected, got %s", expected, L.typeNameArg(args, n)))
}

func arg(args []Value, n int) Value {
	if n <= len(args) {
		return args[n-1]
	}
	return nil
}

// CheckAny checks that argument n is present.
func (L *State) CheckAny(args []Value, n int) Value {
	if n > len(args) {
		L.ArgError(n, "value expected")
	}
	return args[n-1]
}

// CheckTable checks that argument n is a table.
func (L *State) CheckTable(args []Value, n int) *Table {
	if t, ok := arg(args, n).(*Table); ok {
		return t
	}
	L.TypeError(args, n, "table")
	return nil
}

// CheckInt checks that argument n is an integer (or convertible).
func (L *State) CheckInt(args []Value, n int) int64 {
	v := arg(args, n)
	if i, ok := v.(int64); ok {
		return i
	}
	if i, ok := toInteger(v); ok {
		return i
	}
	if _, ok := toNumber(v); ok {
		L.ArgError(n, "number has no integer representation")
	}
	L.TypeError(args, n, "number")
	return 0
}

// OptInt returns argument n as an integer, or def if absent or nil.
func (L *State) OptInt(args []Value, n int, def int64) int64 {
	if arg(args, n) == nil {
		return def
	}
	return L.CheckInt(args, n)
}

// CheckNumber checks that argument n is a number (or convertible string)
// and returns it as int64 or float64.
func (L *State) CheckNumber(args []Value, n int) Value {
	v := arg(args, n)
	switch v.(type) {
	case int64, float64:
		return v
	}
	if x, ok := toNumber(v); ok {
		return x
	}
	L.TypeError(args, n, "number")
	return nil
}

// CheckFloat checks that argument n is a number and returns it as float.
func (L *State) CheckFloat(args []Value, n int) float64 {
	f, _ := toFloat(L.CheckNumber(args, n))
	return f
}

// OptFloat returns argument n as a float, or def if absent or nil.
func (L *State) OptFloat(args []Value, n int, def float64) float64 {
	if arg(args, n) == nil {
		return def
	}
	return L.CheckFloat(args, n)
}

// CheckString checks that argument n is a string (numbers are converted).
func (L *State) CheckString(args []Value, n int) string {
	v := arg(args, n)
	if s, ok := v.(string); ok {
		return s
	}
	if s, ok := toStringCoerce(v); ok {
		return s
	}
	L.TypeError(args, n, "string")
	return ""
}

// OptString returns argument n as a string, or def if absent or nil.
func (L *State) OptString(args []Value, n int, def string) string {
	if arg(args, n) == nil {
		return def
	}
	return L.CheckString(args, n)
}

// CheckFunction checks that argument n is a function.
func (L *State) CheckFunction(args []Value, n int) *Function {
	if f, ok := arg(args, n).(*Function); ok {
		return f
	}
	L.TypeError(args, n, "function")
	return nil
}

// checkOption checks that argument n is one of the options.
func (L *State) checkOption(args []Value, n int, def string, opts []string) int {
	var s string
	if def != "" && arg(args, n) == nil {
		s = def
	} else {
		s = L.CheckString(args, n)
	}
	for i, o := range opts {
		if o == s {
			return i
		}
	}
	L.ArgError(n, fmt.Sprintf("invalid option '%s'", s))
	return -1
}

// ToString converts any value to a string as the tostring function does
// (using __tostring and __name). Like Index, it raises Lua errors as panics.
func (L *State) ToString(v Value) string {
	if tm := L.metafield(v, "__tostring"); tm != nil {
		L.cur.nny++
		r := L.call1(tm, v)
		L.cur.nny--
		s, ok := r.(string)
		if !ok {
			if n, isnum := r.(int64); isnum {
				return fmt.Sprint(n)
			}
			if f, isf := r.(float64); isf {
				return fmtFloat(f)
			}
			L.errorf("'__tostring' must return a string")
		}
		return s
	}
	switch x := v.(type) {
	case nil:
		return "nil"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int64, float64, string:
		s, _ := toStringCoerce(x)
		return s
	}
	kind := TypeName(v)
	if mt := L.getMeta(v); mt != nil {
		if s, ok := mt.GetStr("__name").(string); ok {
			kind = s
		}
	}
	switch x := v.(type) {
	case *goProxy:
		return fmt.Sprintf("%s: %p", kind, x)
	}
	return fmt.Sprintf("%s: %p", kind, v)
}

// Register sets a global Go function. fn may be a GoFunc (or a function
// with the same signature) or any Go function, which is wrapped using
// reflection to convert arguments and results. name may be a dotted path;
// errors are those of Set.
func (L *State) Register(name string, fn any) error {
	return L.Set(name, L.NewGoFunction(name, fn))
}

// NewGoFunction creates a Lua function from a Go function. See Register.
func (L *State) NewGoFunction(name string, fn any) *Function {
	switch f := fn.(type) {
	case GoFunc:
		return NewFunction(name, f)
	case func(*State, []Value) ([]Value, error):
		return NewFunction(name, f)
	case *Function:
		return f
	}
	return wrapReflectFunc(name, fn)
}

// newLib creates a table of library functions.
func newLib(funcs map[string]GoFunc) *Table {
	t := NewTable(0, len(funcs))
	for name, f := range funcs {
		t.RawSet(name, NewFunction(name, f))
	}
	return t
}

func lowerIndex(s string) string { return strings.ToLower(s) }
