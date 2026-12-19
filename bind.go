package luatogo

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
)

// Binding Go values into Lua.
//
// A goProxy is a live view of a Go value: reading a field, element or map
// entry from Lua reads the Go value, and assigning writes it. Composite
// values (structs, slices, arrays, maps, pointers) are returned to Lua as
// further proxies, so nested data stays live too. Scalars are returned as
// Lua values (copies).

type goProxy struct {
	v reflect.Value
	// writeback stores the (modified) value back into its container when
	// v is a copy (e.g. a struct stored in a map).
	writeback func(reflect.Value)
}

func (p *goProxy) equal(o *goProxy) bool {
	if p == o {
		return true
	}
	if p.v.Type() != o.v.Type() {
		return false
	}
	if p.v.CanAddr() && o.v.CanAddr() {
		return p.v.Addr().UnsafePointer() == o.v.Addr().UnsafePointer()
	}
	switch p.v.Kind() {
	case reflect.Map, reflect.Pointer, reflect.Slice, reflect.Func, reflect.Chan:
		if p.v.IsNil() || o.v.IsNil() {
			return p.v.IsNil() == o.v.IsNil()
		}
		if p.v.Kind() == reflect.Slice {
			return p.v.Len() == o.v.Len() && p.v.Pointer() == o.v.Pointer()
		}
		return p.v.Pointer() == o.v.Pointer()
	}
	return false
}

// GoValue returns the Go value a proxy refers to.
func (p *goProxy) GoValue() any { return p.v.Interface() }

func (p *goProxy) commit() {
	if p.writeback != nil {
		p.writeback(p.v)
	}
}

// ---------------------------------------------------------------------
// Struct field cache

type fieldInfo struct {
	index []int
}

var fieldCache sync.Map // reflect.Type -> map[string]fieldInfo

func structFields(t reflect.Type) map[string]fieldInfo {
	if m, ok := fieldCache.Load(t); ok {
		return m.(map[string]fieldInfo)
	}
	m := map[string]fieldInfo{}
	for _, f := range reflect.VisibleFields(t) {
		if !f.IsExported() || f.Anonymous && f.Type.Kind() == reflect.Struct && f.Tag.Get("lua") == "" {
			if !f.IsExported() {
				continue
			}
		}
		name := f.Name
		if tag := f.Tag.Get("lua"); tag != "" {
			if tag == "-" {
				continue
			}
			name = tag
		}
		if _, dup := m[name]; !dup || len(f.Index) == 1 {
			m[name] = fieldInfo{index: f.Index}
		}
	}
	fieldCache.Store(t, m)
	return m
}

// orderedFields returns the Lua names of a struct's fields in declaration
// order (for pairs).
func orderedFields(t reflect.Type) []string {
	var names []string
	seen := map[string]bool{}
	for _, f := range reflect.VisibleFields(t) {
		if !f.IsExported() {
			continue
		}
		name := f.Name
		if tag := f.Tag.Get("lua"); tag != "" {
			if tag == "-" {
				continue
			}
			name = tag
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// ---------------------------------------------------------------------
// Go -> Lua

// goToLua converts a reflected Go value to a Lua value. Composite values
// become proxies (live views); writeback is used for values that are
// copies stored in a container.
func (L *State) goToLua(rv reflect.Value, writeback func(reflect.Value)) Value {
	if !rv.IsValid() {
		return nil
	}
	switch rv.Kind() {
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
	case reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		inner := rv.Elem()
		switch x := inner.Interface().(type) {
		case *Table, *Function, *Coroutine, *Userdata, *goProxy, LightUserdata:
			return x
		}
		return L.goToLua(inner, nil)
	case reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		switch x := rv.Interface().(type) {
		case *Table, *Function, *Coroutine, *Userdata, *goProxy:
			return x
		}
		switch rv.Elem().Kind() {
		case reflect.Struct, reflect.Array, reflect.Slice, reflect.Map:
			return &goProxy{v: rv.Elem()}
		case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Chan, reflect.UnsafePointer:
			return &goProxy{v: rv}
		}
		return L.goToLua(rv.Elem(), nil) // pointer to a scalar: its value
	case reflect.Func:
		if rv.IsNil() {
			return nil
		}
		return L.wrapFunc("?", rv)
	case reflect.Slice:
		if rv.IsNil() && writeback == nil && !rv.CanSet() {
			return nil
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 && !rv.CanSet() {
			return string(rv.Bytes())
		}
		return &goProxy{v: rv, writeback: writeback}
	case reflect.Map:
		if rv.IsNil() && !rv.CanSet() {
			return nil
		}
		return &goProxy{v: rv, writeback: writeback}
	case reflect.Struct, reflect.Array:
		if rv.CanAddr() {
			return &goProxy{v: rv, writeback: writeback}
		}
		// make an addressable copy
		cp := reflect.New(rv.Type()).Elem()
		cp.Set(rv)
		return &goProxy{v: cp, writeback: writeback}
	}
	return &goProxy{v: rv, writeback: writeback}
}

// ---------------------------------------------------------------------
// Lua -> Go

var (
	valueType    = reflect.TypeOf((*Value)(nil)).Elem()
	stateType    = reflect.TypeOf((*State)(nil))
	errorType    = reflect.TypeOf((*error)(nil)).Elem()
	tableType    = reflect.TypeOf((*Table)(nil))
	functionType = reflect.TypeOf((*Function)(nil))
)

// luaToGo converts a Lua value to a Go value of type t.
func (L *State) luaToGo(v Value, t reflect.Type) (reflect.Value, error) {
	if p, ok := v.(*goProxy); ok {
		if p.v.Type().AssignableTo(t) {
			return p.v, nil
		}
		if p.v.CanAddr() && p.v.Addr().Type().AssignableTo(t) {
			return p.v.Addr(), nil
		}
		if p.v.Type().ConvertibleTo(t) && p.v.Kind() == t.Kind() {
			return p.v.Convert(t), nil
		}
	}
	if u, ok := v.(*Userdata); ok && u.Value != nil {
		uv := reflect.ValueOf(u.Value)
		if uv.Type().AssignableTo(t) {
			return uv, nil
		}
	}
	if t == valueType {
		if v == nil {
			return reflect.Zero(t), nil
		}
		return reflect.ValueOf(&v).Elem(), nil
	}
	switch t {
	case tableType, functionType:
		if v == nil {
			return reflect.Zero(t), nil
		}
		rv := reflect.ValueOf(v)
		if rv.Type() == t {
			return rv, nil
		}
		return reflect.Value{}, fmt.Errorf("%s expected, got %s", strings.TrimPrefix(t.String(), "*luatogo."), L.typeNameMeta(v))
	}
	bad := func() (reflect.Value, error) {
		return reflect.Value{}, fmt.Errorf("%s expected, got %s", t.String(), L.typeNameMeta(v))
	}
	switch t.Kind() {
	case reflect.Bool:
		b, ok := v.(bool)
		if !ok {
			return bad()
		}
		return reflect.ValueOf(b).Convert(t), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, ok := toInteger(v)
		if !ok {
			if _, isnum := toNumber(v); isnum {
				return reflect.Value{}, fmt.Errorf("number has no integer representation")
			}
			return bad()
		}
		rv := reflect.New(t).Elem()
		if rv.OverflowInt(i) {
			return reflect.Value{}, fmt.Errorf("value %d out of range for %s", i, t)
		}
		rv.SetInt(i)
		return rv, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		i, ok := toInteger(v)
		if !ok {
			return bad()
		}
		rv := reflect.New(t).Elem()
		if i < 0 && t.Kind() != reflect.Uint64 || rv.OverflowUint(uint64(i)) {
			return reflect.Value{}, fmt.Errorf("value %d out of range for %s", i, t)
		}
		rv.SetUint(uint64(i))
		return rv, nil
	case reflect.Float32, reflect.Float64:
		f, ok := toFloat(v)
		if !ok {
			return bad()
		}
		rv := reflect.New(t).Elem()
		if t.Kind() == reflect.Float32 && !math.IsInf(f, 0) && rv.OverflowFloat(f) {
			return reflect.Value{}, fmt.Errorf("value out of range for %s", t)
		}
		rv.SetFloat(f)
		return rv, nil
	case reflect.String:
		s, ok := toStringCoerce(v)
		if !ok {
			return bad()
		}
		return reflect.ValueOf(s).Convert(t), nil
	case reflect.Interface:
		if v == nil {
			return reflect.Zero(t), nil
		}
		g := ToGo(v)
		gv := reflect.ValueOf(g)
		if gv.Type().AssignableTo(t) {
			out := reflect.New(t).Elem()
			out.Set(gv)
			return out, nil
		}
		rv := reflect.ValueOf(v)
		if rv.Type().AssignableTo(t) {
			out := reflect.New(t).Elem()
			out.Set(rv)
			return out, nil
		}
		return bad()
	case reflect.Pointer:
		if v == nil {
			return reflect.Zero(t), nil
		}
		elem, err := L.luaToGo(v, t.Elem())
		if err != nil {
			return reflect.Value{}, err
		}
		ptr := reflect.New(t.Elem())
		ptr.Elem().Set(elem)
		return ptr, nil
	case reflect.Slice:
		if v == nil {
			return reflect.Zero(t), nil
		}
		if s, ok := v.(string); ok && t.Elem().Kind() == reflect.Uint8 {
			return reflect.ValueOf([]byte(s)).Convert(t), nil
		}
		tab, ok := v.(*Table)
		if !ok {
			return bad()
		}
		n := int(tab.Len())
		out := reflect.MakeSlice(t, n, n)
		for i := 0; i < n; i++ {
			e, err := L.luaToGo(tab.GetInt(int64(i+1)), t.Elem())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("element %d: %w", i+1, err)
			}
			out.Index(i).Set(e)
		}
		return out, nil
	case reflect.Array:
		tab, ok := v.(*Table)
		if !ok {
			return bad()
		}
		out := reflect.New(t).Elem()
		for i := 0; i < t.Len(); i++ {
			ev := tab.GetInt(int64(i + 1))
			if ev == nil {
				continue
			}
			e, err := L.luaToGo(ev, t.Elem())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("element %d: %w", i+1, err)
			}
			out.Index(i).Set(e)
		}
		return out, nil
	case reflect.Map:
		if v == nil {
			return reflect.Zero(t), nil
		}
		tab, ok := v.(*Table)
		if !ok {
			return bad()
		}
		out := reflect.MakeMapWithSize(t, 0)
		var err error
		tab.ForEach(func(k, e Value) bool {
			var gk, ge reflect.Value
			if gk, err = L.luaToGo(k, t.Key()); err != nil {
				return false
			}
			if ge, err = L.luaToGo(e, t.Elem()); err != nil {
				return false
			}
			out.SetMapIndex(gk, ge)
			return true
		})
		if err != nil {
			return reflect.Value{}, err
		}
		return out, nil
	case reflect.Struct:
		tab, ok := v.(*Table)
		if !ok {
			return bad()
		}
		out := reflect.New(t).Elem()
		fields := structFields(t)
		var err error
		tab.ForEach(func(k, e Value) bool {
			ks, ok := k.(string)
			if !ok {
				return true
			}
			fi, ok := fields[ks]
			if !ok {
				return true
			}
			f := out.FieldByIndex(fi.index)
			var gv reflect.Value
			if gv, err = L.luaToGo(e, f.Type()); err != nil {
				err = fmt.Errorf("field '%s': %w", ks, err)
				return false
			}
			f.Set(gv)
			return true
		})
		if err != nil {
			return reflect.Value{}, err
		}
		return out, nil
	case reflect.Func:
		if v == nil {
			return reflect.Zero(t), nil
		}
		fn := v
		return reflect.MakeFunc(t, func(in []reflect.Value) []reflect.Value {
			out := make([]reflect.Value, t.NumOut())
			if L.fromHost() {
				// called later by the program, not while Lua runs: the
				// error can only go to an error result
				err := L.protect(func() { L.callback(fn, in, out, t) })
				if err != nil {
					n := len(out) - 1
					if n < 0 || t.Out(n) != errorType {
						panic(err)
					}
					for i := range n {
						out[i] = reflect.Zero(t.Out(i))
					}
					out[n] = reflect.ValueOf(&err).Elem()
				}
				return out
			}
			L.callback(fn, in, out, t)
			return out
		}), nil
	}
	return bad()
}

// callback calls the Lua function fn for a Go function of type t.
func (L *State) callback(fn Value, in, out []reflect.Value, t reflect.Type) {
	args := make([]Value, len(in))
	for i, a := range in {
		args[i] = L.goToLua(a, nil)
	}
	rets := L.cur.call(fn, args, nil)
	for i := range out {
		ot := t.Out(i)
		if ot == errorType {
			out[i] = reflect.Zero(ot)
			continue
		}
		var r Value
		if i < len(rets) {
			r = rets[i]
		}
		gv, err := L.luaToGo(r, ot)
		if err != nil {
			L.errorf("bad result #%d from Lua callback (%s)", i+1, err)
		}
		out[i] = gv
	}
}

// ---------------------------------------------------------------------
// Proxy operations

func (L *State) proxyKeyName(k Value) (string, bool) {
	s, ok := k.(string)
	return s, ok
}

// proxyIndex implements p[k].
func (L *State) proxyIndex(p *goProxy, k Value) Value {
	v := p.v
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			L.runError(nil, "attempt to index a nil %s", p.v.Type())
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		if name, ok := k.(string); ok {
			if fi, ok := structFields(v.Type())[name]; ok {
				f := v.FieldByIndex(fi.index)
				var wb func(reflect.Value)
				if p.writeback != nil {
					wb = func(reflect.Value) { p.commit() }
				}
				return L.goToLua(f, wb)
			}
			if m := L.proxyMethod(v, name); m != nil {
				return m
			}
		}
		return nil
	case reflect.Slice, reflect.Array:
		if i, ok := toIntStrict(k); ok {
			if i >= 1 && i <= int64(v.Len()) {
				e := v.Index(int(i - 1))
				var wb func(reflect.Value)
				if p.writeback != nil {
					wb = func(reflect.Value) { p.commit() }
				}
				return L.goToLua(e, wb)
			}
			return nil
		}
		if name, ok := k.(string); ok {
			return L.proxyMethod(v, name)
		}
		return nil
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		gk, err := L.luaToGo(k, v.Type().Key())
		if err != nil {
			if name, ok := k.(string); ok {
				return L.proxyMethod(v, name)
			}
			return nil
		}
		e := v.MapIndex(gk)
		if !e.IsValid() {
			if name, ok := k.(string); ok {
				return L.proxyMethod(v, name)
			}
			return nil
		}
		m := v
		return L.goToLua(e, func(nv reflect.Value) { m.SetMapIndex(gk, nv) })
	}
	if name, ok := k.(string); ok {
		return L.proxyMethod(v, name)
	}
	return nil
}

// proxyMethod returns a method of the value (or its address) as a Lua
// function taking the receiver as its first argument (obj:Method()).
func (L *State) proxyMethod(v reflect.Value, name string) Value {
	var m reflect.Value
	if v.CanAddr() {
		m = v.Addr().MethodByName(name)
	}
	if !m.IsValid() {
		m = v.MethodByName(name)
	}
	if !m.IsValid() {
		return nil
	}
	inner := L.wrapFunc(name, m)
	return NewFunction(name, func(L *State, args []Value) ([]Value, error) {
		if len(args) > 0 {
			args = args[1:] // drop self
		}
		return inner.gofn(L, args)
	})
}

// proxySetIndex implements p[k] = val.
func (L *State) proxySetIndex(p *goProxy, k, val Value) {
	v := p.v
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			L.runError(nil, "attempt to index a nil %s", p.v.Type())
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		name, ok := k.(string)
		if !ok {
			L.runError(nil, "invalid field name for %s", v.Type())
		}
		fi, ok := structFields(v.Type())[name]
		if !ok {
			L.runError(nil, "%s has no field '%s'", v.Type(), name)
		}
		f := v.FieldByIndex(fi.index)
		if !f.CanSet() {
			L.runError(nil, "cannot assign to field '%s' of %s", name, v.Type())
		}
		gv, err := L.luaToGo(val, f.Type())
		if err != nil {
			L.runError(nil, "cannot assign to field '%s' (%s)", name, err)
		}
		f.Set(gv)
		p.commit()
	case reflect.Slice:
		i, ok := toIntStrict(k)
		if !ok {
			L.runError(nil, "invalid index for %s", v.Type())
		}
		n := int64(v.Len())
		switch {
		case i >= 1 && i <= n:
			if val == nil && i == n && v.CanSet() {
				v.Set(v.Slice(0, int(n-1))) // remove the last element
				p.commit()
				return
			}
			gv, err := L.luaToGo(val, v.Type().Elem())
			if err != nil {
				L.runError(nil, "cannot assign to element %d (%s)", i, err)
			}
			v.Index(int(i - 1)).Set(gv)
		case i == n+1:
			if val == nil {
				return
			}
			if !v.CanSet() {
				L.runError(nil, "cannot append to an unbound slice")
			}
			gv, err := L.luaToGo(val, v.Type().Elem())
			if err != nil {
				L.runError(nil, "cannot assign to element %d (%s)", i, err)
			}
			v.Set(reflect.Append(v, gv))
		default:
			L.runError(nil, "index %d out of range (length %d)", i, n)
		}
		p.commit()
	case reflect.Array:
		i, ok := toIntStrict(k)
		if !ok || i < 1 || i > int64(v.Len()) {
			L.runError(nil, "index out of range for %s", v.Type())
		}
		gv, err := L.luaToGo(val, v.Type().Elem())
		if err != nil {
			L.runError(nil, "cannot assign to element %d (%s)", i, err)
		}
		v.Index(int(i - 1)).Set(gv)
		p.commit()
	case reflect.Map:
		if v.IsNil() {
			if !v.CanSet() {
				L.runError(nil, "assignment to entry in nil map")
			}
			v.Set(reflect.MakeMap(v.Type()))
		}
		gk, err := L.luaToGo(k, v.Type().Key())
		if err != nil {
			L.runError(nil, "invalid key for %s (%s)", v.Type(), err)
		}
		if val == nil {
			v.SetMapIndex(gk, reflect.Value{})
		} else {
			gv, err := L.luaToGo(val, v.Type().Elem())
			if err != nil {
				L.runError(nil, "cannot assign map entry (%s)", err)
			}
			v.SetMapIndex(gk, gv)
		}
		p.commit()
	default:
		L.runError(nil, "attempt to index a %s value", v.Type())
	}
}

func (L *State) proxyLen(p *goProxy) Value {
	v := p.v
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map, reflect.String, reflect.Chan:
		return int64(v.Len())
	}
	L.runError(nil, "attempt to get length of a %s value", v.Type())
	return nil
}

// proxyPairs returns an iterator over the proxy's fields, elements or
// map entries.
func (L *State) proxyPairs(p *goProxy) []Value {
	v := p.v
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	var keys []Value
	switch v.Kind() {
	case reflect.Struct:
		for _, n := range orderedFields(v.Type()) {
			keys = append(keys, n)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			keys = append(keys, int64(i+1))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			keys = append(keys, L.goToLua(k, nil))
		}
	}
	i := 0
	iter := NewFunction("proxy_next", func(L *State, args []Value) ([]Value, error) {
		for i < len(keys) {
			k := keys[i]
			i++
			if val := L.proxyIndex(p, k); val != nil {
				return []Value{k, val}, nil
			}
		}
		return []Value{nil}, nil
	})
	return []Value{iter, p, nil}
}

// proxyMeta returns the metatable shared by all proxies of the state.
func (L *State) proxyMeta(p *goProxy) *Table {
	if mt, ok := L.proxyMetas[nil]; ok {
		return mt
	}
	if L.proxyMetas == nil {
		L.proxyMetas = map[any]*Table{}
	}
	mt := NewTable(0, 8)
	mt.RawSet("__index", NewFunction("__index", func(L *State, args []Value) ([]Value, error) {
		return []Value{L.proxyIndex(args[0].(*goProxy), arg(args, 2))}, nil
	}))
	mt.RawSet("__newindex", NewFunction("__newindex", func(L *State, args []Value) ([]Value, error) {
		L.proxySetIndex(args[0].(*goProxy), arg(args, 2), arg(args, 3))
		return nil, nil
	}))
	mt.RawSet("__len", NewFunction("__len", func(L *State, args []Value) ([]Value, error) {
		return []Value{L.proxyLen(args[0].(*goProxy))}, nil
	}))
	mt.RawSet("__pairs", NewFunction("__pairs", func(L *State, args []Value) ([]Value, error) {
		return L.proxyPairs(args[0].(*goProxy)), nil
	}))
	mt.RawSet("__tostring", NewFunction("__tostring", func(L *State, args []Value) ([]Value, error) {
		p := args[0].(*goProxy)
		v := p.v
		switch v.Kind() {
		case reflect.Struct, reflect.Array:
			if v.CanAddr() {
				return []Value{fmt.Sprintf("%s: %p", v.Type(), v.Addr().UnsafePointer())}, nil
			}
		case reflect.Slice, reflect.Map, reflect.Pointer, reflect.Func, reflect.Chan:
			return []Value{fmt.Sprintf("%s: %#x", v.Type(), v.Pointer())}, nil
		}
		return []Value{fmt.Sprintf("%s: %v", v.Type(), v.Interface())}, nil
	}))
	mt.RawSet("__call", NewFunction("__call", func(L *State, args []Value) ([]Value, error) {
		p := args[0].(*goProxy)
		if p.v.Kind() != reflect.Func {
			L.runError(nil, "attempt to call a %s value", p.v.Type())
		}
		return L.wrapFunc("?", p.v).gofn(L, args[1:])
	}))
	L.proxyMetas[nil] = mt
	return mt
}

// ---------------------------------------------------------------------
// Binding variables

// Bind makes the Go variable pointed to by ptr available to Lua under the
// dotted path (e.g. "player" or "game.score"). The binding is live in both
// directions: Lua reads the current Go value, and Lua assignments write
// to the Go variable (with type conversion; an assignment that cannot be
// converted raises a Lua error).
//
// For pointers to structs, slices, arrays and maps, Lua sees a proxy:
// fields, elements and entries are read and written in place, nested
// composite values are proxies too, and the methods of the struct can be
// called with obj:Method(...). Struct fields can be renamed with a
// `lua:"name"` tag (`lua:"-"` hides a field).
//
// For pointers to scalars (int, float, string, bool...), the Lua variable
// itself is bound: reading it returns the current Go value, assigning it
// sets the Go variable.
func (L *State) Bind(path string, ptr any) error {
	rv := reflect.ValueOf(ptr)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("luatogo: Bind requires a non-nil pointer, got %T", ptr)
	}
	parts := splitPath(path)
	if len(parts) == 0 {
		return errEmptyPath
	}
	parentPath := strings.Join(parts[:len(parts)-1], ".")
	var parent Value = L.globals
	if parentPath != "" {
		parent = L.Get(parentPath)
		if parent == nil {
			t := &Table{}
			if err := L.Set(parentPath, t); err != nil {
				return err
			}
			parent = t
		}
	}
	t, ok := parent.(*Table)
	if !ok {
		return fmt.Errorf("luatogo: %s is not a table", parentPath)
	}
	name := parts[len(parts)-1]
	L.bindVar(t, name, rv.Elem())
	return nil
}

// Proxy returns a live Lua view of the Go value ptr points to (as Bind
// does for variables), e.g. to pass a Go object to a Lua function:
//
//	L.PCall(onHit, L.Proxy(player), 10)
func (L *State) Proxy(ptr any) Value {
	return L.goToLua(reflect.ValueOf(ptr), nil)
}

// Unbind removes a binding created by Bind; the variable becomes nil.
func (L *State) Unbind(path string) {
	parts := splitPath(path)
	if len(parts) == 0 {
		return
	}
	var parent Value = L.globals
	if len(parts) > 1 {
		parent = L.Get(strings.Join(parts[:len(parts)-1], "."))
	}
	t, ok := parent.(*Table)
	if !ok || t.meta == nil {
		return
	}
	if b, ok := t.meta.RawGet(bindingsKey).(*Userdata); ok {
		delete(b.Value.(map[string]reflect.Value), parts[len(parts)-1])
	}
}

// bindingsKey is the metatable field holding the bindings of a table.
const bindingsKey = "__luatogo_bindings"

// bindVar installs (or reuses) a metatable on t that redirects reads and
// writes of name to the Go variable v.
func (L *State) bindVar(t *Table, name string, v reflect.Value) {
	t.RawSet(name, nil) // accesses must miss the raw table
	mt := t.meta
	if mt == nil {
		mt = &Table{}
		t.SetMetatable(mt)
	}
	ud, ok := mt.RawGet(bindingsKey).(*Userdata)
	if !ok {
		bindings := map[string]reflect.Value{}
		ud = &Userdata{Value: bindings}
		mt.RawSet(bindingsKey, ud)
		prevIndex := mt.RawGet("__index")
		prevNewindex := mt.RawGet("__newindex")
		mt.RawSet("__index", NewFunction("__index", func(L *State, args []Value) ([]Value, error) {
			if k, ok := arg(args, 2).(string); ok {
				if bv, ok := bindings[k]; ok {
					return []Value{L.goToLua(bv, nil)}, nil
				}
			}
			switch h := prevIndex.(type) {
			case nil:
				return []Value{nil}, nil
			case *Function:
				return []Value{L.call1(h, args[0], arg(args, 2))}, nil
			default:
				return []Value{L.index(h, arg(args, 2), nil)}, nil
			}
		}))
		mt.RawSet("__newindex", NewFunction("__newindex", func(L *State, args []Value) ([]Value, error) {
			key, val := arg(args, 2), arg(args, 3)
			if k, ok := key.(string); ok {
				if bv, ok := bindings[k]; ok {
					gv, err := L.luaToGo(val, bv.Type())
					if err != nil {
						L.runError(nil, "cannot assign to '%s' (%s)", k, err)
					}
					bv.Set(gv)
					return nil, nil
				}
			}
			switch h := prevNewindex.(type) {
			case nil:
				L.rawSetChecked(args[0].(*Table), key, val, nil)
			case *Function:
				L.cur.call(h, args, nil)
			default:
				L.setIndex(h, key, val, nil)
			}
			return nil, nil
		}))
	}
	ud.Value.(map[string]reflect.Value)[name] = v
}

// ---------------------------------------------------------------------
// Wrapping Go functions

func wrapReflectFunc(name string, fn any) *Function {
	rv := reflect.ValueOf(fn)
	if rv.Kind() != reflect.Func {
		panic(fmt.Sprintf("luatogo: %T is not a function", fn))
	}
	return (*State)(nil).wrapFunc(name, rv)
}

// wrapFunc wraps a Go function of any signature. Arguments are converted
// from Lua (a first parameter of type *State receives the state); results
// are converted to Lua. If the last result is an error and it is not nil,
// it is raised as a Lua error.
func (_ *State) wrapFunc(name string, fn reflect.Value) *Function {
	ft := fn.Type()
	nin := ft.NumIn()
	first := 0
	if nin > 0 && ft.In(0) == stateType {
		first = 1
	}
	variadic := ft.IsVariadic()
	nout := ft.NumOut()
	hasErr := nout > 0 && ft.Out(nout-1) == errorType
	return NewFunction(name, func(L *State, args []Value) ([]Value, error) {
		in := make([]reflect.Value, 0, nin)
		if first == 1 {
			in = append(in, reflect.ValueOf(L))
		}
		fixed := nin - first
		if variadic {
			fixed--
		}
		for i := 0; i < fixed; i++ {
			gv, err := L.luaToGo(arg(args, i+1), ft.In(i+first))
			if err != nil {
				L.ArgError(i+1, err.Error())
			}
			in = append(in, gv)
		}
		if variadic {
			et := ft.In(nin - 1).Elem()
			for i := fixed; i < len(args); i++ {
				gv, err := L.luaToGo(args[i], et)
				if err != nil {
					L.ArgError(i+1, err.Error())
				}
				in = append(in, gv)
			}
		}
		out := fn.Call(in)
		if hasErr {
			if e := out[nout-1]; !e.IsNil() {
				err := e.Interface().(error)
				if le, ok := err.(*Error); ok {
					return nil, le
				}
				return nil, err
			}
			out = out[:nout-1]
		}
		rets := make([]Value, len(out))
		for i, o := range out {
			rets[i] = L.goToLua(o, nil)
		}
		return rets, nil
	})
}
