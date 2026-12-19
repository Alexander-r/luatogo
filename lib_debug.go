package luatogo

import (
	"bufio"
	"fmt"
	"strings"
	"unsafe"
)

// LightUserdata is a light userdata value (an opaque pointer), compared
// by pointer identity.
type LightUserdata struct {
	Ptr unsafe.Pointer
}

func (L *State) openDebug() {
	lib := newLib(map[string]GoFunc{
		"getinfo":     dbGetinfo,
		"getlocal":    dbGetlocal,
		"setlocal":    dbSetlocal,
		"getupvalue":  dbGetupvalue,
		"setupvalue":  dbSetupvalue,
		"upvalueid":   dbUpvalueid,
		"upvaluejoin": dbUpvaluejoin,
		"sethook":     dbSethook,
		"gethook":     dbGethook,
		"traceback":   dbTraceback,
		"getregistry": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.registry}, nil
		},
		"getmetatable": func(L *State, args []Value) ([]Value, error) {
			L.CheckAny(args, 1)
			mt := L.getMeta(args[0])
			if mt == nil {
				return []Value{nil}, nil
			}
			return []Value{mt}, nil
		},
		"setmetatable": func(L *State, args []Value) ([]Value, error) {
			var mt *Table
			if len(args) < 2 {
				L.TypeError(args, 2, "nil or table")
			}
			switch m := arg(args, 2).(type) {
			case nil:
			case *Table:
				mt = m
			default:
				L.TypeError(args, 2, "nil or table")
			}
			switch v := arg(args, 1).(type) {
			case *Table:
				v.SetMetatable(mt)
				if mt != nil && mt.GetStr("__gc") != nil {
					L.registerFinalizer(v)
				}
			case *Userdata:
				v.meta = mt
				if mt != nil && mt.GetStr("__gc") != nil {
					L.registerFinalizer(v)
				}
			default:
				name := TypeName(v)
				if mt == nil {
					delete(L.typeMeta, name)
				} else {
					L.typeMeta[name] = mt
				}
				if name == "string" {
					L.stringMeta = mt
				}
			}
			return []Value{arg(args, 1)}, nil
		},
		"getuservalue": func(L *State, args []Value) ([]Value, error) {
			n := L.OptInt(args, 2, 1)
			u, ok := arg(args, 1).(*Userdata)
			if !ok || n < 1 || int(n) > len(u.userVals) {
				return []Value{nil, false}, nil
			}
			return []Value{u.userVals[n-1], true}, nil
		},
		"setuservalue": func(L *State, args []Value) ([]Value, error) {
			u, ok := arg(args, 1).(*Userdata)
			if !ok {
				L.TypeError(args, 1, "userdata")
			}
			L.CheckAny(args, 2)
			n := L.OptInt(args, 3, 1)
			if n < 1 || int(n) > len(u.userVals) {
				return []Value{nil}, nil
			}
			u.userVals[n-1] = args[1]
			return []Value{u}, nil
		},
		"debug": func(L *State, args []Value) ([]Value, error) {
			in := bufio.NewReader(L.Stdin)
			for {
				fmt.Fprint(L.Stderr, "lua_debug> ")
				line, err := in.ReadString('\n')
				if err != nil || strings.TrimSpace(line) == "cont" {
					return nil, nil
				}
				if fn, err := L.load(line, "=(debug command)", L.globals); err != nil {
					fmt.Fprintln(L.Stderr, err)
				} else if _, err := L.PCall(fn); err != nil {
					fmt.Fprintln(L.Stderr, err)
				}
			}
		},
	})
	L.setLoaded("debug", lib)
}

// threadArg handles the optional thread first argument.
func (L *State) threadArg(args []Value) (*thread, []Value) {
	if co, ok := arg(args, 1).(*Coroutine); ok {
		return co.c.th, args[1:]
	}
	return L.cur, args
}

// ciAtLevel returns the call info at a level of th (0 = top).
func ciAtLevel(th *thread, level int64) *callInfo {
	if level < 0 {
		return nil
	}
	ci := th.ci
	for ; level > 0 && ci != nil; level-- {
		ci = ci.parent
	}
	if ci == nil || ci.fn == nil {
		return nil
	}
	return ci
}

func dbGetinfo(L *State, args []Value) ([]Value, error) {
	th, args := L.threadArg(args)
	what := L.OptString(args, 2, "flnSrtu")
	for _, c := range what {
		if !strings.ContainsRune("SlnrutfL", c) {
			L.ArgError(2+boolInt(th != L.cur), "invalid option")
		}
	}
	var ci *callInfo
	var fn *Function
	switch f := arg(args, 1).(type) {
	case *Function:
		fn = f
	default:
		if _, ok := toInteger(f); !ok {
			n := 1 + boolInt(th != L.cur)
			if _, ok := toNumber(f); ok {
				L.ArgError(n, "number has no integer representation")
			}
			L.ArgError(n, fmt.Sprintf("number expected, got %s", L.typeNameArg(args, 1)))
		}
		level := L.CheckInt(args, 1)
		ci = ciAtLevel(th, level)
		if ci == nil {
			return []Value{nil}, nil
		}
		fn = ci.fn
	}
	t := NewTable(0, 12)
	code := fn.code
	if strings.ContainsRune(what, 'S') {
		if code == nil {
			t.RawSet("source", "=[C]")
			t.RawSet("short_src", "[C]")
			t.RawSet("linedefined", int64(-1))
			t.RawSet("lastlinedefined", int64(-1))
			t.RawSet("what", "C")
		} else {
			if code.stripped {
				t.RawSet("source", "=?")
				t.RawSet("short_src", "?")
			} else {
				t.RawSet("source", code.chunkName)
				t.RawSet("short_src", code.chunkID)
			}
			if code.proto.IsMain {
				t.RawSet("linedefined", int64(0))
				t.RawSet("lastlinedefined", int64(0))
				t.RawSet("what", "main")
			} else {
				t.RawSet("linedefined", int64(code.proto.Line))
				if code.stripped {
					t.RawSet("lastlinedefined", int64(code.proto.Line))
				} else {
					t.RawSet("lastlinedefined", int64(code.proto.LastLine))
				}
				t.RawSet("what", "Lua")
			}
		}
	}
	if strings.ContainsRune(what, 'l') {
		if ci != nil && code != nil && !code.stripped {
			t.RawSet("currentline", int64(ci.line))
		} else {
			t.RawSet("currentline", int64(-1))
		}
	}
	if strings.ContainsRune(what, 'u') {
		if code == nil {
			t.RawSet("nups", int64(0))
			t.RawSet("nparams", int64(0))
			t.RawSet("isvararg", true)
		} else {
			t.RawSet("nups", int64(len(fn.upvals)))
			t.RawSet("nparams", int64(len(code.params)))
			t.RawSet("isvararg", code.isVararg)
		}
	}
	if strings.ContainsRune(what, 'n') {
		callerStripped := ci != nil && ci.parent != nil && ci.parent.fn != nil &&
			ci.parent.fn.code != nil && ci.parent.fn.code.stripped
		if ci != nil && ci.site != nil && ci.site.namewhat != "" && !callerStripped {
			t.RawSet("name", ci.site.name)
			t.RawSet("namewhat", ci.site.namewhat)
		} else {
			t.RawSet("namewhat", "")
		}
	}
	if strings.ContainsRune(what, 'r') {
		ft, nt := 0, 0
		if ci != nil && ci.xfer != nil {
			ft, nt = ci.xfer.ftransfer, ci.xfer.ntransfer
		}
		t.RawSet("ftransfer", int64(ft))
		t.RawSet("ntransfer", int64(nt))
	}
	if strings.ContainsRune(what, 't') {
		t.RawSet("istailcall", ci != nil && ci.tailcall)
		extra := 0
		if ci != nil {
			extra = ci.extra
		}
		t.RawSet("extraargs", int64(extra))
	}
	if strings.ContainsRune(what, 'L') {
		if code != nil && code.stripped {
			t.RawSet("activelines", NewTable(0, 0))
		} else if code != nil {
			lines := NewTable(0, len(code.proto.Lines)+1)
			for _, l := range code.proto.Lines {
				if code.isVararg && !code.proto.IsMain && l == code.proto.Line {
					continue
				}
				lines.RawSet(int64(l), true)
			}
			// the implicit return at the function's 'end'
			if !code.proto.IsMain {
				lines.RawSet(int64(code.proto.LastLine), true)
			}
			t.RawSet("activelines", lines)
		}
	}
	if strings.ContainsRune(what, 'f') {
		t.RawSet("func", fn)
	}
	return []Value{t}, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// localAt returns the name and a getter/setter for local n of ci.
func localAt(ci *callInfo, n int64) (string, *Value) {
	if ci.fr == nil {
		if n >= 1 && n <= int64(len(ci.args)) {
			return "(C temporary)", &ci.args[n-1]
		}
		if k := n - int64(len(ci.args)) - 1; k >= 0 && k < int64(len(ci.retvals())) {
			return "(C temporary)", &ci.retvals()[k]
		}
		return "", nil
	}
	fr := ci.fr
	if n < 0 {
		k := -n - 1
		if k < int64(len(fr.varargs)) {
			return "(vararg)", &fr.varargs[k]
		}
		return "", nil
	}
	var vars []*localVarRef
	if ci.scope != nil {
		for _, v := range ci.scope.Vars {
			vars = append(vars, &localVarRef{slot: v.Slot, captured: v.Captured, name: v.Name, intSlot: v.IntSlot})
		}
	} else {
		for _, p := range fr.cl.code.params {
			vars = append(vars, &localVarRef{slot: p.Slot, captured: p.Captured, name: p.Name})
		}
	}
	if k := int(n) - len(vars) - 1; n >= 1 && k >= 0 && k < len(ci.retvals()) {
		return "(temporary)", &ci.retvals()[k]
	}
	if n < 1 || int(n) > len(vars) {
		return "", nil
	}
	v := vars[n-1]
	if fr.cl.code.stripped {
		v.name = "(temporary)"
	}
	if v.intSlot > 0 {
		val := boxInt(fr.ints[v.intSlot-1]) // read-only copy
		return v.name, &val
	}
	if v.slot < 0 {
		var dummy Value
		return v.name, &dummy
	}
	if v.captured {
		if c, ok := fr.slots[v.slot].(*cell); ok {
			return v.name, &c.v
		}
		return "", nil
	}
	return v.name, &fr.slots[v.slot]
}

type localVarRef struct {
	slot     int
	captured bool
	name     string
	intSlot  int // unboxed integer loop counter (IntSlot of the variable)
}

func dbGetlocal(L *State, args []Value) ([]Value, error) {
	th, args := L.threadArg(args)
	n := L.CheckInt(args, 2)
	if f, ok := arg(args, 1).(*Function); ok {
		if f.code != nil && n >= 1 && int(n) <= len(f.code.params) {
			return []Value{f.code.params[n-1].Name}, nil
		}
		return []Value{nil}, nil
	}
	level := L.CheckInt(args, 1)
	ci := ciAtLevel(th, level)
	if ci == nil {
		L.ArgError(1+boolInt(th != L.cur), "level out of range")
	}
	name, ref := localAt(ci, n)
	if ref == nil {
		return []Value{nil}, nil
	}
	return []Value{name, *ref}, nil
}

func dbSetlocal(L *State, args []Value) ([]Value, error) {
	th, args := L.threadArg(args)
	level := L.CheckInt(args, 1)
	n := L.CheckInt(args, 2)
	L.CheckAny(args, 3)
	ci := ciAtLevel(th, level)
	if ci == nil {
		L.ArgError(1+boolInt(th != L.cur), "level out of range")
	}
	name, ref := localAt(ci, n)
	if ref == nil {
		return []Value{nil}, nil
	}
	*ref = args[2]
	return []Value{name}, nil
}

func (L *State) checkUpval(args []Value, fi, ni int) (*Function, int) {
	f := L.CheckFunction(args, fi)
	n := L.CheckInt(args, ni)
	if n < 1 || int(n) > len(f.upvals) {
		return f, -1
	}
	return f, int(n - 1)
}

func upvalName(f *Function, i int) string {
	if f.code == nil {
		return ""
	}
	if f.code.stripped {
		return "(no name)"
	}
	if i < len(f.code.proto.Upvals) {
		return f.code.proto.Upvals[i].Name
	}
	return "?"
}

func dbGetupvalue(L *State, args []Value) ([]Value, error) {
	f, i := L.checkUpval(args, 1, 2)
	if i < 0 {
		return nil, nil
	}
	return []Value{upvalName(f, i), f.upvals[i].v}, nil
}

func dbSetupvalue(L *State, args []Value) ([]Value, error) {
	L.CheckAny(args, 3)
	f, i := L.checkUpval(args, 1, 2)
	if i < 0 {
		return nil, nil
	}
	f.upvals[i].v = args[2]
	return []Value{upvalName(f, i)}, nil
}

func dbUpvalueid(L *State, args []Value) ([]Value, error) {
	f, i := L.checkUpval(args, 1, 2)
	if i < 0 {
		return []Value{nil}, nil
	}
	return []Value{LightUserdata{Ptr: unsafe.Pointer(f.upvals[i])}}, nil
}

func dbUpvaluejoin(L *State, args []Value) ([]Value, error) {
	f1, i1 := L.checkUpval(args, 1, 2)
	f2, i2 := L.checkUpval(args, 3, 4)
	if f1.code == nil {
		L.ArgError(1, "Lua function expected")
	}
	if f2.code == nil {
		L.ArgError(3, "Lua function expected")
	}
	if i1 < 0 {
		L.ArgError(2, "invalid upvalue index")
	}
	if i2 < 0 {
		L.ArgError(4, "invalid upvalue index")
	}
	f1.upvals[i1] = f2.upvals[i2]
	return nil, nil
}

func dbSethook(L *State, args []Value) ([]Value, error) {
	th, rest := L.threadArg(args)
	off := len(args) - len(rest) // argument numbers count the thread
	if arg(rest, 1) == nil {
		th.hook = nil
		return nil, nil
	}
	mask := L.CheckString(args, off+2)
	f := L.CheckFunction(args, off+1)
	count := L.OptInt(args, off+3, 0)
	if mask == "" && count <= 0 {
		th.hook = nil
		return nil, nil
	}
	th.hook = &hookState{fn: f, mask: mask, count: int(count), counter: int(count)}
	// the line where the hook is set is not reported
	if ci := th.ci; ci != nil {
		if p := ci.parent; p != nil && p.fr != nil && th == L.cur {
			p.fr.hookLine = p.line
		}
	}
	return nil, nil
}

func dbGethook(L *State, args []Value) ([]Value, error) {
	th, _ := L.threadArg(args)
	h := th.hook
	if h == nil {
		return []Value{nil}, nil
	}
	mask := ""
	for _, c := range "crl" {
		if strings.ContainsRune(h.mask, c) {
			mask += string(c)
		}
	}
	return []Value{h.fn, mask, int64(h.count)}, nil
}

func dbTraceback(L *State, args []Value) ([]Value, error) {
	th, args := L.threadArg(args)
	msg := arg(args, 1)
	if msg != nil {
		if _, ok := msg.(string); !ok {
			if _, isnum := msg.(int64); !isnum {
				if _, isf := msg.(float64); !isf {
					return []Value{msg}, nil
				}
			}
		}
	}
	def := int64(1)
	if th != L.cur {
		def = 0
	}
	level := L.OptInt(args, 2, def)
	s := ""
	if msg != nil {
		s, _ = toStringCoerce(msg)
	}
	return []Value{L.traceback(th, s, int(level))}, nil
}
