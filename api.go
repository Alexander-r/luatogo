package luatogo

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// This file holds the Go-facing API of a State: loading and calling code,
// and properties-style access to Lua variables with dotted paths
// ("player.pos.x").

// ErrWrongType is returned by the typed getters when a value has another
// type.
var ErrWrongType = errors.New("wrong type")

// ErrNotFound is returned by the typed getters when a path does not exist.
var ErrNotFound = errors.New("not found")

// LoadFile compiles a Lua file (or standard input when path is "") and
// returns it as a function. A first line starting with '#' is ignored.
func (L *State) LoadFile(path string) (*Function, error) {
	fn, err := L.loadFile(path, "bt", L.globals)
	if err != nil {
		return nil, err
	}
	return fn, nil
}

// LoadText compiles a chunk of Lua source text with the given chunk name
// (as load does: "=name" or "@file" or the text itself).
func (L *State) LoadText(src, chunkname string) (*Function, error) {
	fn, err := L.loadChunk(src, chunkname, "t", L.globals)
	if err != nil {
		return nil, err
	}
	return fn, nil
}

// GetMetafield returns the metamethod event of v (or nil).
func (L *State) GetMetafield(v Value, event string) Value {
	return L.metafield(v, event)
}

// XPCall calls f in protected mode with a message handler, which receives
// the error value at the point of the error (with the stack still
// available, e.g. for tracebacks) and returns the value reported in the
// resulting *Error.
func (L *State) XPCall(f Value, handler Value, args ...any) (rets []Value, err error) {
	vals := make([]Value, len(args))
	for i, a := range args {
		vals[i] = ToValue(a)
	}
	th := L.cur
	ci := th.ci
	th.ci = &callInfo{parent: ci, fn: hostFunction}
	defer func() {
		th.ci = ci
		if r := recover(); r != nil {
			e := L.exitError(r)
			if e == nil {
				panic(r)
			}
			rets, err = nil, e
		}
	}()
	rets, ok, errv := L.protectedCall(f, vals, handler)
	if !ok {
		return nil, &Error{Value: errv}
	}
	return rets, nil
}

// Traceback returns a traceback of the running thread, starting at level
// (0 is the running function), preceded by msg if not empty.
func (L *State) Traceback(msg string, level int) string {
	return L.traceback(L.cur, msg, level)
}

// SetWarnings turns the output of warn() on or off.
func (L *State) SetWarnings(on bool) { L.warnOn = on }

// ---------------------------------------------------------------------
// Paths

func splitPath(path string) []string {
	if path == "" {
		return nil
	}
	return strings.Split(path, ".")
}

// pathKey converts a path element to a table key: integers are used for
// numeric elements ("list.1"), strings otherwise.
func pathKey(s string) Value {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	return s
}

// Get returns the value at a dotted path starting at the globals, e.g.
// L.Get("player.pos.x"). It returns nil if the path does not exist or
// cannot be read (a value on the way is not a table, or a metamethod
// fails). Indexing goes through metamethods (and bound Go values).
func (L *State) Get(path string) Value {
	var v Value
	if L.protect(func() { v = L.walkPath(splitPath(path)) }) != nil {
		return nil
	}
	return v
}

// walkPath returns the value at a path starting at the globals, or nil if
// the path does not exist. Other failures raise a Lua error.
func (L *State) walkPath(parts []string) Value {
	var v Value = L.globals
	for i, p := range parts {
		if v == nil {
			return nil
		}
		v = L.index(v, pathKey(p), pathInfo(parts[:i]))
	}
	return v
}

// pathInfo describes the value at a path, for errors about indexing it.
func pathInfo(parts []string) *opInfo {
	switch len(parts) {
	case 0:
		return nil
	case 1:
		return &opInfo{d1: "global '" + parts[0] + "'"}
	}
	return &opInfo{d1: "field '" + strings.Join(parts, ".") + "'"}
}

var errEmptyPath = errors.New("luatogo: empty path")

// Set sets the value at a dotted path starting at the globals, e.g.
// L.Set("config.width", 800). Missing intermediate tables are created.
// Go values are converted with ToValue: numbers become int64 or float64,
// slices and maps become new tables (copies). To share a Go variable with
// Lua use Bind instead.
//
// It returns an error, and leaves the value unset, if a value on the path
// is not a table (a script may have replaced it), if a bound Go variable
// cannot hold the value, or if a metamethod fails. In a Go function called
// by Lua, return that error to raise it in the script.
func (L *State) Set(path string, v any) error {
	parts := splitPath(path)
	if len(parts) == 0 {
		return errEmptyPath
	}
	return L.protect(func() {
		val := ToValue(v)
		last := len(parts) - 1
		var t Value = L.globals
		for i, p := range parts[:last] {
			info := pathInfo(parts[:i])
			next := L.index(t, pathKey(p), info)
			if next == nil {
				next = &Table{}
				L.setIndex(t, pathKey(p), next, info)
			}
			t = next
		}
		L.setIndex(t, pathKey(parts[last]), val, pathInfo(parts[:last]))
	})
}

// Delete removes the value at a dotted path (sets it to nil). Deleting a
// path that does not exist does nothing. Errors are those of Set.
func (L *State) Delete(path string) error {
	parts := splitPath(path)
	if len(parts) == 0 {
		return errEmptyPath
	}
	return L.protect(func() {
		last := len(parts) - 1
		if parent := L.walkPath(parts[:last]); parent != nil {
			L.setIndex(parent, pathKey(parts[last]), nil, pathInfo(parts[:last]))
		}
	})
}

// IsSet reports whether the path holds a non-nil value.
func (L *State) IsSet(path string) bool { return L.Get(path) != nil }

// GetString returns the string at path (numbers are converted).
func (L *State) GetString(path string) (string, error) {
	v := L.Get(path)
	if v == nil {
		return "", ErrNotFound
	}
	if s, ok := toStringCoerce(v); ok {
		return s, nil
	}
	return "", ErrWrongType
}

// GetInt returns the integer at path (floats with an integral value and
// numeric strings are converted).
func (L *State) GetInt(path string) (int64, error) {
	v := L.Get(path)
	if v == nil {
		return 0, ErrNotFound
	}
	if i, ok := toInteger(v); ok {
		return i, nil
	}
	return 0, ErrWrongType
}

// GetFloat returns the number at path as a float64.
func (L *State) GetFloat(path string) (float64, error) {
	v := L.Get(path)
	if v == nil {
		return 0, ErrNotFound
	}
	if f, ok := toFloat(v); ok {
		return f, nil
	}
	return 0, ErrWrongType
}

// GetBool returns the boolean at path.
func (L *State) GetBool(path string) (bool, error) {
	v := L.Get(path)
	if v == nil {
		return false, ErrNotFound
	}
	if b, ok := v.(bool); ok {
		return b, nil
	}
	return false, ErrWrongType
}

// GetTable returns the table at path.
func (L *State) GetTable(path string) (*Table, error) {
	v := L.Get(path)
	if v == nil {
		return nil, ErrNotFound
	}
	if t, ok := v.(*Table); ok {
		return t, nil
	}
	return nil, ErrWrongType
}

// GetFunction returns the function at path.
func (L *State) GetFunction(path string) (*Function, error) {
	v := L.Get(path)
	if v == nil {
		return nil, ErrNotFound
	}
	if f, ok := v.(*Function); ok {
		return f, nil
	}
	return nil, ErrWrongType
}

// MustString returns the string at path, or "" if missing or wrong type.
func (L *State) MustString(path string) string { s, _ := L.GetString(path); return s }

// MustInt returns the integer at path, or 0.
func (L *State) MustInt(path string) int64 { i, _ := L.GetInt(path); return i }

// MustFloat returns the number at path, or 0.
func (L *State) MustFloat(path string) float64 { f, _ := L.GetFloat(path); return f }

// MustBool returns the boolean at path, or false.
func (L *State) MustBool(path string) bool { b, _ := L.GetBool(path); return b }

// MustTable returns the table at path, or nil.
func (L *State) MustTable(path string) *Table { t, _ := L.GetTable(path); return t }

// ---------------------------------------------------------------------
// Conversions

// ToValue converts a Go value to a Lua value. Lua values are returned
// unchanged; all integer types become int64, float32 becomes float64;
// slices, arrays and maps are copied into new tables (recursively);
// structs (and pointers to structs) are copied into tables with one field
// per exported struct field; Go functions are wrapped (see
// NewGoFunction). nil pointers become nil. Other values (channels, ...)
// become userdata holding the value.
func ToValue(v any) Value {
	switch x := v.(type) {
	case nil, bool, int64, float64, string, *Table, *Function, *Coroutine, *Userdata, *goProxy, LightUserdata:
		return x
	case int:
		return int64(x)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case uint:
		return int64(x)
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case uint64:
		return int64(x)
	case float32:
		return float64(x)
	case []byte:
		return string(x)
	case GoFunc:
		return NewFunction("?", x)
	case func(*State, []Value) ([]Value, error):
		return NewFunction("?", x)
	case []Value:
		t := NewTable(len(x), 0)
		t.setArray(append([]Value(nil), x...))
		return t
	case map[string]any:
		t := NewTable(0, len(x))
		for k, e := range x {
			t.RawSet(k, ToValue(e))
		}
		return t
	case error:
		return x.Error()
	}
	return reflectToValue(reflect.ValueOf(v))
}

func reflectToValue(rv reflect.Value) Value {
	switch rv.Kind() {
	case reflect.Invalid:
		return nil
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return int64(rv.Uint())
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	case reflect.String:
		return rv.String()
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return reflectToValue(rv.Elem())
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		n := rv.Len()
		vals := make([]Value, n)
		for i := 0; i < n; i++ {
			vals[i] = reflectToValue(rv.Index(i))
		}
		t := NewTable(n, 0)
		t.setArray(vals)
		return t
	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		t := NewTable(0, rv.Len())
		it := rv.MapRange()
		for it.Next() {
			k := reflectToValue(it.Key())
			if k == nil {
				continue
			}
			t.RawSet(k, reflectToValue(it.Value()))
		}
		return t
	case reflect.Struct:
		tp := rv.Type()
		t := NewTable(0, tp.NumField())
		for i := 0; i < tp.NumField(); i++ {
			f := tp.Field(i)
			if !f.IsExported() {
				continue
			}
			t.RawSet(f.Name, reflectToValue(rv.Field(i)))
		}
		return t
	case reflect.Func:
		if rv.IsNil() {
			return nil
		}
		return wrapReflectFunc("?", rv.Interface())
	}
	return &Userdata{Value: rv.Interface()}
}

// ToGo converts a Lua value to a plain Go value: tables become
// map[string]any (string keys) or []any (sequences), other values are
// returned as they are.
func ToGo(v Value) any {
	return toGo(v, map[*Table]bool{})
}

func toGo(v Value, seen map[*Table]bool) any {
	t, ok := v.(*Table)
	if !ok {
		if p, isProxy := v.(*goProxy); isProxy {
			return p.v.Interface()
		}
		return v
	}
	if seen[t] {
		return nil
	}
	seen[t] = true
	defer delete(seen, t)
	n := t.Len()
	count := 0
	t.ForEach(func(k, v Value) bool { count++; return true })
	if int64(count) == n && n > 0 {
		arr := make([]any, n)
		for i := int64(1); i <= n; i++ {
			arr[i-1] = toGo(t.GetInt(i), seen)
		}
		return arr
	}
	m := make(map[string]any, count)
	t.ForEach(func(k, e Value) bool {
		ks, ok := toStringCoerce(k)
		if !ok {
			ks = fmt.Sprint(k)
		}
		m[ks] = toGo(e, seen)
		return true
	})
	return m
}
