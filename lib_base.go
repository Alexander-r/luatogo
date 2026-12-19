package luatogo

import (
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/Alexander-r/luatogo/syntax"
)

// OpenLibs opens all standard libraries.
func (L *State) OpenLibs() {
	L.openBase()
	L.openPackage()
	L.openCoroutine()
	L.openTable()
	L.openIO()
	L.openOS()
	L.openString()
	L.openMath()
	L.openUTF8()
	L.openDebug()
}

func (L *State) setLoaded(name string, lib *Table) {
	L.loaded.RawSet(name, lib)
	L.globals.RawSet(name, lib)
}

func (L *State) openBase() {
	G := L.globals
	funcs := map[string]GoFunc{
		"assert":         baseAssert,
		"collectgarbage": baseCollectGarbage,
		"dofile":         baseDofile,
		"error":          baseError,
		"getmetatable":   baseGetmetatable,
		"ipairs":         baseIpairs,
		"load":           baseLoad,
		"loadfile":       baseLoadfile,
		"pairs":          basePairs,
		"pcall":          basePcall,
		"print":          basePrint,
		"rawequal":       baseRawequal,
		"rawget":         baseRawget,
		"rawlen":         baseRawlen,
		"rawset":         baseRawset,
		"select":         baseSelect,
		"setmetatable":   baseSetmetatable,
		"tonumber":       baseTonumber,
		"tostring":       baseTostring,
		"type":           baseType,
		"warn":           baseWarn,
		"xpcall":         baseXpcall,
	}
	for name, f := range funcs {
		G.RawSet(name, NewFunction(name, f))
	}
	L.nextFn = NewFunction("next", baseNext)
	G.RawSet("next", L.nextFn)
	L.ipairsAux = NewFunction("ipairs_aux", ipairsAux)
	G.RawSet("_VERSION", "Lua 5.5")
	L.loaded.RawSet("_G", G)
}

func basePrint(L *State, args []Value) ([]Value, error) {
	var sb strings.Builder
	for i, a := range args {
		if i > 0 {
			sb.WriteByte('\t')
		}
		sb.WriteString(L.ToString(a))
	}
	sb.WriteByte('\n')
	L.writeStdout(sb.String())
	return nil, nil
}

func baseType(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	return []Value{TypeName(v)}, nil
}

func baseTostring(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	return []Value{L.ToString(v)}, nil
}

func baseTonumber(L *State, args []Value) ([]Value, error) {
	if arg(args, 2) == nil {
		v := L.CheckAny(args, 1)
		switch x := v.(type) {
		case int64, float64:
			return []Value{x}, nil
		case string:
			if n, ok := syntax.StrToNumber(x); ok {
				return []Value{n}, nil
			}
		}
		return []Value{nil}, nil
	}
	base := L.CheckInt(args, 2)
	v := arg(args, 1)
	s, ok := v.(string)
	if !ok {
		L.TypeError(args, 1, "string")
	}
	if base < 2 || base > 36 {
		L.ArgError(2, "base out of range")
	}
	s = strings.TrimFunc(s, func(r rune) bool { return r < 256 && syntax.IsSpace(byte(r)) })
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return []Value{nil}, nil
	}
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d int64
		switch {
		case c >= '0' && c <= '9':
			d = int64(c - '0')
		case c >= 'a' && c <= 'z':
			d = int64(c-'a') + 10
		case c >= 'A' && c <= 'Z':
			d = int64(c-'A') + 10
		default:
			return []Value{nil}, nil
		}
		if d >= base {
			return []Value{nil}, nil
		}
		n = n*base + d
	}
	if neg {
		n = -n
	}
	return []Value{n}, nil
}

func baseNext(L *State, args []Value) ([]Value, error) {
	t := L.CheckTable(args, 1)
	k, v, ok := t.Next(arg(args, 2))
	if !ok {
		L.runError(nil, "invalid key to 'next'")
	}
	if k == nil {
		return []Value{nil}, nil
	}
	return []Value{k, v}, nil
}

func basePairs(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	if tm := L.metafield(v, "__pairs"); tm != nil {
		r := L.cur.call(tm, []Value{v}, nil)
		out := make([]Value, 4)
		copy(out, r)
		return out, nil
	}
	return []Value{L.nextFn, v, nil}, nil
}

func ipairsAux(L *State, args []Value) ([]Value, error) {
	i := L.CheckInt(args, 2) + 1
	var v Value
	if t, ok := args[0].(*Table); ok && t.meta == nil {
		v = t.GetInt(i)
	} else {
		v = L.index(args[0], i, nil)
	}
	if v == nil {
		return []Value{nil}, nil
	}
	return []Value{i, v}, nil
}

func baseIpairs(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	return []Value{L.ipairsAux, v, int64(0)}, nil
}

func baseRawequal(L *State, args []Value) ([]Value, error) {
	a := L.CheckAny(args, 1)
	b := L.CheckAny(args, 2)
	return []Value{rawEqual(a, b)}, nil
}

func baseRawlen(L *State, args []Value) ([]Value, error) {
	switch x := arg(args, 1).(type) {
	case *Table:
		return []Value{x.Len()}, nil
	case string:
		return []Value{int64(len(x))}, nil
	}
	L.TypeError(args, 1, "table or string")
	return nil, nil
}

func baseRawget(L *State, args []Value) ([]Value, error) {
	t := L.CheckTable(args, 1)
	k := L.CheckAny(args, 2)
	return []Value{t.RawGet(k)}, nil
}

func baseRawset(L *State, args []Value) ([]Value, error) {
	t := L.CheckTable(args, 1)
	L.CheckAny(args, 2)
	L.CheckAny(args, 3)
	L.rawSetChecked(t, args[1], args[2], nil)
	return []Value{t}, nil
}

func baseSelect(L *State, args []Value) ([]Value, error) {
	if s, ok := arg(args, 1).(string); ok && s == "#" {
		return []Value{int64(len(args) - 1)}, nil
	}
	n := L.CheckInt(args, 1)
	nargs := int64(len(args))
	if n < 0 {
		n = nargs + n
	} else if n > nargs {
		n = nargs
	}
	if n < 1 {
		L.ArgError(1, "index out of range")
	}
	return args[n:], nil
}

func baseSetmetatable(L *State, args []Value) ([]Value, error) {
	t, ok := arg(args, 1).(*Table)
	if !ok {
		L.TypeError(args, 1, "table")
	}
	var mt *Table
	switch m := arg(args, 2).(type) {
	case nil:
		if len(args) < 2 {
			L.TypeError(args, 2, "nil or table")
		}
	case *Table:
		mt = m
	default:
		L.TypeError(args, 2, "nil or table")
	}
	if t.meta != nil && t.meta.GetStr("__metatable") != nil {
		L.errorf("cannot change a protected metatable")
	}
	t.SetMetatable(mt)
	if mt != nil && mt.GetStr("__gc") != nil {
		L.registerFinalizer(t)
	}
	return []Value{t}, nil
}

func baseGetmetatable(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	mt := L.getMeta(v)
	if mt == nil {
		return []Value{nil}, nil
	}
	if p := mt.GetStr("__metatable"); p != nil {
		return []Value{p}, nil
	}
	return []Value{mt}, nil
}

func baseAssert(L *State, args []Value) ([]Value, error) {
	v := L.CheckAny(args, 1)
	if truthy(v) {
		return args, nil
	}
	var msg Value = "assertion failed!"
	if len(args) >= 2 {
		msg = args[1]
	}
	if s, ok := msg.(string); ok {
		msg = L.where(1) + s
	}
	panic(&Error{Value: msg})
}

func baseError(L *State, args []Value) ([]Value, error) {
	v := arg(args, 1)
	level := L.OptInt(args, 2, 1)
	if s, ok := v.(string); ok && level > 0 {
		v = L.where(int(level)) + s
	}
	panic(&Error{Value: v})
}

// protectedCall calls f in protected mode. handler, if not nil, is called
// with the error value before the stack is unwound.
func (L *State) protectedCall(f Value, args []Value, handler Value) (rets []Value, ok bool, errv Value) {
	th := L.cur
	ci, depth, cdepth, nny, prot := th.ci, th.depth, th.cdepth, th.nny, th.protCI
	th.protCI = th.ci
	defer func() {
		th.protCI = prot
		if r := recover(); r != nil {
			if k, isKill := r.(*coKill); isKill {
				panic(k)
			}
			e := toLuaError(L, r)
			ev := e.Value
			if handler != nil {
				if th.errCI != nil {
					th.ci = th.errCI
				}
				ev = L.callHandler(handler, ev, 0)
			}
			if ev == nil {
				ev = "<no error object>"
			}
			th.errCI = nil
			th.ci, th.depth, th.cdepth, th.nny = ci, depth, cdepth, nny
			th.overflowing = false
			rets, ok, errv = nil, false, ev
		}
	}()
	rets = th.call(f, args, nil)
	return rets, true, nil
}

// callHandler runs an xpcall message handler. Errors in the handler are
// handled by calling it again, up to a limit.
func (L *State) callHandler(handler Value, ev Value, n int) (res Value) {
	th := L.cur
	base := th.cdepth
	level := base + n
	if level >= maxCCalls/10*11 {
		return "error in error handling"
	}
	if level >= maxCCalls {
		ev = "C stack overflow"
	}
	ci, depth := th.ci, th.depth
	th.cdepth = level + 1
	defer func() {
		th.cdepth = base
		if r := recover(); r != nil {
			if k, isKill := r.(*coKill); isKill {
				panic(k)
			}
			th.ci, th.depth = ci, depth
			e := toLuaError(L, r)
			res = L.callHandler(handler, e.Value, n+1)
		}
	}()
	return first(th.call(handler, []Value{ev}, nil))
}

func basePcall(L *State, args []Value) ([]Value, error) {
	f := L.CheckAny(args, 1)
	rets, ok, errv := L.protectedCall(f, args[1:], nil)
	if !ok {
		return []Value{false, errv}, nil
	}
	out := make([]Value, len(rets)+1)
	out[0] = true
	copy(out[1:], rets)
	return out, nil
}

func baseXpcall(L *State, args []Value) ([]Value, error) {
	if len(args) < 2 {
		L.ArgError(2, "value expected")
	}
	rets, ok, errv := L.protectedCall(args[0], args[2:], args[1])
	if !ok {
		return []Value{false, errv}, nil
	}
	out := make([]Value, len(rets)+1)
	out[0] = true
	copy(out[1:], rets)
	return out, nil
}

func baseLoad(L *State, args []Value) ([]Value, error) {
	var src string
	chunkname := ""
	switch c := arg(args, 1).(type) {
	case string:
		src = c
		chunkname = L.OptString(args, 2, c)
	case *Function:
		chunkname = L.OptString(args, 2, "=(load)")
		var sb strings.Builder
		for {
			rets, ok, errv := L.protectedCall(c, nil, nil)
			if !ok {
				return []Value{nil, errv}, nil
			}
			r := first(rets)
			if r == nil {
				break
			}
			s, ok := r.(string)
			if !ok {
				return []Value{nil, "reader function must return a string"}, nil
			}
			if s == "" {
				break
			}
			sb.WriteString(s)
		}
		src = sb.String()
	default:
		L.TypeError(args, 1, "string")
	}
	mode := L.OptString(args, 3, "bt")
	if strings.IndexByte(mode, 'B') >= 0 {
		L.ArgError(3, "invalid mode")
	}
	var env Value = L.globals
	if len(args) >= 4 {
		env = args[3]
	}
	fn, err := L.loadChunk(src, chunkname, mode, env)
	if err != nil {
		return []Value{nil, err.Value}, nil
	}
	return []Value{fn}, nil
}

// loadChunk loads text or "binary" (dumped) chunks.
func (L *State) loadChunk(src, chunkname, mode string, env Value) (*Function, *Error) {
	if strings.HasPrefix(src, dumpSignature[:1]) {
		if !strings.Contains(mode, "b") {
			return nil, &Error{Value: fmt.Sprintf("attempt to load a binary chunk (mode is '%s')", mode)}
		}
		fn, err := L.undump(src, chunkname, env)
		if err != nil {
			return nil, err
		}
		return fn, nil
	}
	if !strings.Contains(mode, "t") {
		return nil, &Error{Value: fmt.Sprintf("attempt to load a text chunk (mode is '%s')", mode)}
	}
	fn, err := L.load(src, chunkname, env)
	if err != nil {
		return nil, err.(*Error)
	}
	return fn, nil
}

func (L *State) loadFile(filename string, mode string, env Value) (*Function, *Error) {
	var data []byte
	var err error
	chunkname := "=stdin"
	if filename == "" {
		data, err = io.ReadAll(L.Stdin)
	} else {
		chunkname = "@" + filename
		data, err = L.fsReadFile(filename)
	}
	if err != nil {
		name := filename
		if name == "" {
			name = "stdin"
		}
		_, msg := errnoOf(err)
		return nil, &Error{Value: fmt.Sprintf("cannot open %s: %s", name, msg)}
	}
	src := string(data)
	if strings.HasPrefix(src, "\xEF\xBB\xBF") {
		src = src[3:]
	}
	if strings.HasPrefix(src, "#") {
		// skip the first line; keep its newline for text chunks
		i := strings.IndexByte(src, '\n')
		if i < 0 {
			src = ""
		} else if strings.HasPrefix(src[i+1:], dumpSignature[:1]) {
			src = src[i+1:]
		} else {
			src = src[i:]
		}
	}
	return L.loadChunk(src, chunkname, mode, env)
}

func baseLoadfile(L *State, args []Value) ([]Value, error) {
	fname := L.OptString(args, 1, "")
	mode := L.OptString(args, 2, "bt")
	if strings.IndexByte(mode, 'B') >= 0 {
		L.ArgError(2, "invalid mode")
	}
	var env Value = L.globals
	if len(args) >= 3 {
		env = args[2]
	}
	fn, err := L.loadFile(fname, mode, env)
	if err != nil {
		return []Value{nil, err.Value}, nil
	}
	return []Value{fn}, nil
}

func baseDofile(L *State, args []Value) ([]Value, error) {
	fname := L.OptString(args, 1, "")
	fn, err := L.loadFile(fname, "bt", L.globals)
	if err != nil {
		panic(err)
	}
	return L.cur.call(fn, nil, nil), nil
}

var gcParamNames = []string{"minormul", "majorminor", "minormajor", "pause", "stepmul", "stepsize"}

func baseCollectGarbage(L *State, args []Value) ([]Value, error) {
	opts := []string{"stop", "restart", "collect", "count", "step", "isrunning",
		"generational", "incremental", "param"}
	o := L.checkOption(args, 1, "collect", opts)
	if L.inFinalizer && opts[o] != "count" {
		return []Value{nil}, nil // invalid call inside a finalizer
	}
	switch opts[o] {
	case "collect":
		L.fullGC()
		return []Value{int64(0)}, nil
	case "count":
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return []Value{float64(ms.HeapAlloc) / 1024}, nil
	case "step":
		// Go has no incremental steps: emulate them by accumulating work
		// and running a full collection when it reaches a fraction of the
		// heap size (larger steps finish a cycle sooner).
		n := L.OptInt(args, 2, 0)
		if L.gcMode == "generational" {
			L.fullGC() // a step is a (minor) collection
			return []Value{true}, nil
		}
		if n <= 0 {
			n = 1
		}
		if L.gcStepGoal == 0 {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			L.gcStepGoal = max(int64(ms.HeapAlloc/1024/8), 8)
		}
		L.gcStepWork += n
		if L.gcStepWork < L.gcStepGoal {
			return []Value{false}, nil
		}
		L.gcStepWork, L.gcStepGoal = 0, 0
		L.fullGC()
		return []Value{true}, nil
	case "isrunning":
		return []Value{!L.gcStopped}, nil
	case "stop":
		L.stopGC()
		return []Value{int64(0)}, nil
	case "restart":
		L.restartGC()
		return []Value{int64(0)}, nil
	case "generational", "incremental":
		prev := L.gcMode
		if prev == "" {
			prev = "incremental"
		}
		L.gcMode = opts[o]
		return []Value{prev}, nil
	case "param":
		p := L.checkOption(args, 2, "", gcParamNames)
		value := L.OptInt(args, 3, -1)
		if L.gcParams == nil {
			L.gcParams = map[string]int64{"minormul": 20, "majorminor": 50, "minormajor": 70,
				"pause": 250, "stepmul": 200, "stepsize": 200 * 56}
		}
		name := gcParamNames[p]
		old := L.gcParams[name]
		if value >= 0 {
			L.gcParams[name] = value
		}
		return []Value{old}, nil
	}
	return []Value{int64(0)}, nil
}

func baseWarn(L *State, args []Value) ([]Value, error) {
	if len(args) == 0 {
		L.ArgError(1, "string expected, got no value")
	}
	for i := range args {
		L.CheckString(args, i+1)
	}
	var sb strings.Builder
	for _, a := range args {
		s, _ := toStringCoerce(a)
		sb.WriteString(s)
	}
	msg := sb.String()
	if len(args) == 1 && strings.HasPrefix(msg, "@") {
		switch msg {
		case "@on":
			L.warnOn = true
		case "@off":
			L.warnOn = false
		}
		return nil, nil
	}
	if L.warnOn {
		fmt.Fprintf(L.Stderr, "Lua warning: %s\n", msg)
	}
	return nil, nil
}
