package luatogo

import (
	"fmt"
	"strings"
)

// Result modes of calls.
const (
	retAll  = iota // all results ([]Value)
	retOne         // the first result only
	retNone        // results discarded
)

// call calls fv with args and returns all its results.
func (th *thread) call(fv Value, args []Value, site *callSite) []Value {
	rets, _ := th.callMode(fv, args, site, retAll, false)
	return rets
}

// newFrame returns a frame for a call to the Lua function f, reusing one
// from the thread's pool when possible.
func (th *thread) newFrame(f *Function) *frame {
	var fr *frame
	if n := len(th.pool); n > 0 {
		fr = th.pool[n-1]
		th.pool[n-1] = nil // the frame may outlive this call (retAll)
		th.pool = th.pool[:n-1]
	} else {
		fr = new(frame)
	}
	fr.cl, fr.th = f, th
	n := f.code.nslots
	switch {
	case n <= len(fr.inline):
		fr.slots = fr.inline[:n]
	case n <= cap(fr.big):
		fr.slots = fr.big[:n]
	default:
		fr.big = make([]Value, n)
		fr.slots = fr.big
	}
	return fr
}

// freeFrame returns a finished frame to the pool. It must only be called
// when nothing refers to the frame anymore (its results were copied out).
func (th *thread) freeFrame(fr *frame) {
	clear(fr.slots)
	big := fr.big
	*fr = frame{}
	fr.big = big
	if len(th.pool) < 64 {
		th.pool = append(th.pool, fr)
	}
}

// bindArgs stores the arguments of a call in the parameters of a new frame.
func (fr *frame) bindArgs(args []Value) {
	code := fr.cl.code
	np := len(code.params)
	if code.captured {
		for i, p := range code.params {
			var v Value
			if i < len(args) {
				v = args[i]
			}
			if p.Captured {
				fr.slots[p.Slot] = &cell{v: v}
			} else {
				fr.slots[p.Slot] = v
			}
		}
	} else if len(args) >= np {
		copy(fr.slots, args[:np])
	} else {
		copy(fr.slots, args)
	}
	if code.isVararg {
		if len(args) > np {
			fr.varargs = args[np:]
		}
		if vv := code.varargVar; vv != nil {
			t := NewTable(len(fr.varargs), 1)
			t.setArray(append(make([]Value, 0, len(fr.varargs)), fr.varargs...))
			t.RawSet("n", int64(len(fr.varargs)))
			if vv.Captured {
				fr.slots[vv.Slot] = &cell{v: t}
			} else {
				fr.slots[vv.Slot] = t
			}
		}
	}
}

// callMode calls fv with args. mode selects how results are returned (in
// the slice, as one value, or not at all). tail marks a tail call.
func (th *thread) callMode(fv Value, args []Value, site *callSite, mode int, tail bool) ([]Value, Value) {
	extra := 0
	for {
		f, ok := fv.(*Function)
		if !ok {
			tm := th.L.metafield(fv, "__call")
			if tm == nil {
				th.callError(fv, site)
			}
			if extra == 15 {
				th.L.runError(nil, "'__call' chain too long")
			}
			nargs := make([]Value, len(args)+1)
			nargs[0] = fv
			copy(nargs[1:], args)
			args = nargs
			fv = tm
			extra++
			continue
		}
		if f.gofn != nil {
			rets := th.callGo(f, args, site, tail, extra)
			if mode == retOne {
				return nil, first(rets)
			}
			return rets, nil
		}
		fr := th.newFrame(f)
		fr.bindArgs(args)
		return th.callPrepared(fr, site, mode, tail, extra)
	}
}

// callPrepared runs a frame whose parameters are set, following tail
// calls.
func (th *thread) callPrepared(fr *frame, site *callSite, mode int, tail bool, extra ...int) ([]Value, Value) {
	ex := 0
	if len(extra) > 0 {
		ex = extra[0]
	}
	for {
		if done, rets, v := th.run(fr, site, tail, ex, mode); done {
			return rets, v
		}
		next, fv, args, s := fr.tailFrame, fr.tailFn, fr.tailArgs, fr.tailSite
		th.freeFrame(fr)
		if next == nil {
			return th.callMode(fv, args, s, mode, true)
		}
		fr, site, tail, ex = next, s, true, 0
	}
}

// run executes the body of a prepared frame. It returns done=false when
// the function ended with a tail call (described by the frame's tail
// fields), else its results according to mode.
func (th *thread) run(fr *frame, site *callSite, tail bool, extra int, mode int) (bool, []Value, Value) {
	f := fr.cl
	code := f.code
	th.depth++
	if th.depth >= th.L.MaxCallDepth {
		th.stackOverflow()
	}
	if th.L.finPending.Load() != 0 {
		th.L.runPendingFinalizers()
	}
	th.L.tick()
	fr.ci = callInfo{parent: th.ci, fn: f, fr: fr, site: site, line: code.proto.Line, tailcall: tail, extra: extra}
	th.ci = &fr.ci
	if th.hook != nil {
		th.hookCall(fr, tail)
	}
	if code.body(fr) != ctrlReturn && th.hook != nil {
		// implicit return at the end of the function
		th.lineHookScope(fr, code.proto.LastLine, code.proto.EndScope)
	}
	if th.hook != nil && !fr.isTail {
		th.hookReturn(fr)
	}
	th.ci = fr.ci.parent
	th.depth--
	if fr.isTail {
		return false, nil, nil
	}
	switch mode {
	case retAll:
		return true, fr.ret, nil // the frame is not reused: ret may point into it
	case retOne:
		v := first(fr.ret)
		th.freeFrame(fr)
		return true, nil, v
	}
	th.freeFrame(fr)
	return true, nil, nil
}

// cStackOverflow is called when cdepth >= maxCCalls. Like the reference
// implementation, the error is raised exactly at the limit; levels above it
// are extra room for error handling, up to a hard limit.
func (th *thread) cStackOverflow() {
	if th.cdepth == maxCCalls {
		th.L.runError(nil, "C stack overflow")
	} else if th.cdepth >= maxCCalls/10*11 {
		th.L.runError(nil, "error in error handling")
	}
}

func (th *thread) stackOverflow() {
	if th.overflowing {
		// already handling a stack overflow: no more extra space
		th.L.runError(nil, "error in error handling")
	}
	th.overflowing = true
	th.depth -= 50 // leave room for error handling
	if th.depth < 0 {
		th.depth = 0
	}
	th.L.runError(nil, "stack overflow")
}

func (th *thread) callGo(f *Function, args []Value, site *callSite, tail bool, extra int) []Value {
	th.L.poll()
	var ci *callInfo
	if n := len(th.ciPool); n > 0 {
		ci = th.ciPool[n-1]
		th.ciPool[n-1] = nil
		th.ciPool = th.ciPool[:n-1]
	} else {
		ci = new(callInfo)
	}
	*ci = callInfo{parent: th.ci, fn: f, site: site, tailcall: tail, extra: extra, args: args}
	th.ci = ci
	th.depth++
	if th.depth >= th.L.MaxCallDepth {
		th.stackOverflow()
	}
	th.cdepth++
	if th.cdepth >= maxCCalls {
		th.cStackOverflow()
	}
	if th.hook != nil {
		th.hookCallGo(ci)
	}
	rets, err := f.gofn(th.L, args)
	if err != nil {
		th.L.poll() // a stop passed on by a Go function must not become catchable
		if e, ok := err.(*Error); ok {
			panic(e)
		}
		panic(&Error{Value: th.L.where(1) + err.Error()})
	}
	for i, r := range rets {
		switch r.(type) {
		case nil, bool, int64, float64, string, *Table, *Function, *Coroutine, *Userdata, *goProxy, LightUserdata:
		default:
			rets[i] = ToValue(r) // e.g. a Go int returned by a raw function
		}
	}
	if th.hook != nil {
		th.hookReturnGo(ci, rets)
	}
	th.ci = ci.parent
	th.depth--
	th.cdepth--
	// the call info is reused (on errors it is not: it may still be
	// referenced while the error propagates)
	*ci = callInfo{}
	if len(th.ciPool) < 64 {
		th.ciPool = append(th.ciPool, ci)
	}
	return rets
}

func (th *thread) callError(fv Value, site *callSite) {
	desc := ""
	if site != nil && site.namewhat != "" {
		desc = site.namewhat + " '" + site.name + "'"
	}
	th.L.typeError(fv, "call", desc, nil)
}

// Call calls the global function (or dotted path) name with the given
// arguments and returns its results. Go values are converted as with Set.
func (L *State) Call(name string, args ...any) ([]Value, error) {
	f := L.Get(name)
	if f == nil {
		return nil, &Error{Value: fmt.Sprintf("attempt to call a nil value (global '%s')", name)}
	}
	return L.PCall(f, args...)
}

// CallValue calls a function value from inside a Go function invoked by
// Lua. Errors propagate as Lua errors: they are raised as panics, not
// returned. Outside such a function use PCall.
func (L *State) CallValue(f Value, args ...Value) []Value {
	return L.cur.call(f, args, nil)
}

// ---------------------------------------------------------------------
// Tracebacks

func (L *State) funcName(ci *callInfo) string {
	if ci.site != nil && ci.site.namewhat != "" {
		return ci.site.namewhat + " '" + ci.site.name + "'"
	}
	if ci.fn != nil && ci.fn.code != nil && ci.fn.code.proto.IsMain {
		return "main chunk"
	}
	if n := L.globalFuncName(ci.fn); n != "" {
		return "function '" + n + "'"
	}
	if ci.fn != nil && ci.fn.code != nil {
		return fmt.Sprintf("function <%s:%d>", ci.fn.code.chunkID, ci.fn.code.proto.Line)
	}
	return "?"
}

// globalFuncName searches package.loaded for the function, giving names
// like "string.format".
func (L *State) globalFuncName(f *Function) string {
	if f == nil {
		return ""
	}
	name := ""
	L.loaded.ForEach(func(k, v Value) bool {
		mod, ok := v.(*Table)
		ks, ok2 := k.(string)
		if !ok || !ok2 {
			return true
		}
		found := false
		mod.ForEach(func(fk, fv Value) bool {
			if fv == Value(f) {
				if fs, ok := fk.(string); ok {
					if ks == "_G" {
						name = fs
					} else {
						name = ks + "." + fs
					}
					found = true
					return false
				}
			}
			return true
		})
		return !found
	})
	return name
}

// traceback builds a stack traceback of th starting at the given level.
func (L *State) traceback(th *thread, msg string, level int) string {
	var sb strings.Builder
	if msg != "" {
		sb.WriteString(msg)
		sb.WriteString("\n")
	}
	sb.WriteString("stack traceback:")
	ci := th.ci
	for i := 0; i < level && ci != nil; i++ {
		ci = ci.parent
	}
	var cis []*callInfo
	for ; ci != nil && ci.fn != nil; ci = ci.parent {
		cis = append(cis, ci)
	}
	const levels1, levels2 = 10, 11
	for i, ci := range cis {
		if len(cis) > levels1+levels2 && i == levels1 {
			n := len(cis) - levels1 - levels2
			fmt.Fprintf(&sb, "\n\t...\t(skipping %d levels)", n)
		}
		if len(cis) > levels1+levels2 && i >= levels1 && i < len(cis)-levels2 {
			continue
		}
		sb.WriteString("\n\t")
		if ci.fn.code != nil {
			fmt.Fprintf(&sb, "%s:%d: in ", ci.fn.code.chunkID, ci.line)
		} else {
			sb.WriteString("[C]: in ")
		}
		sb.WriteString(L.funcName(ci))
		if ci.tailcall {
			sb.WriteString("\n\t(...tail calls...)")
		}
	}
	return sb.String()
}
