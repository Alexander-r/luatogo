package luatogo

import (
	"runtime"
	"weak"
)

// Coroutine is a Lua thread. Each coroutine runs on its own goroutine;
// control is handed back and forth over channels so only one of them runs
// at any time.
type Coroutine struct {
	c   *coState
	eph ephemerons
}

const (
	coSuspended = iota
	coRunning
	coNormal
	coDead
)

type coMsg struct {
	vals []Value
	err  *Error
	done bool
	kill bool
	exit *coKill // os.exit or a stop: the resumer goes on unwinding
}

// coKill is the panic value used to unwind code that Lua cannot keep
// running: a coroutine being closed, os.exit, or a stop (see limit.go).
// When silent is set (garbage-collected coroutine, stop) no Lua code runs.
type coKill struct {
	silent bool
	stop   *Error // time limit or interrupt: unwind everything up to the host
	exit   bool   // os.exit: unwind everything up to the host
	close  bool   // os.exit(code, true): then close the state
	code   int
}

type coState struct {
	L       *State
	fn      Value
	th      *thread
	status  int
	started bool
	resume  chan coMsg
	yield   chan coMsg
	handle  weak.Pointer[Coroutine]
	isMain  bool
	errVal  Value // error that killed the coroutine
	hasErr  bool
}

// NewCoroutine creates a coroutine running f.
func (L *State) NewCoroutine(f Value) *Coroutine {
	cs := &coState{L: L, fn: f, status: coSuspended}
	cs.th = &thread{L: L, ci: &callInfo{}}
	cs.th.protCI = cs.th.ci
	co := &Coroutine{c: cs}
	cs.handle = weak.Make(co)
	cs.th.co = cs
	runtime.AddCleanup(co, func(cs *coState) {
		if cs.started && cs.status == coSuspended {
			cs.status = coDead
			cs.resume <- coMsg{kill: true}
			<-cs.yield
		}
	}, cs)
	return co
}

func (L *State) mainCoroutine() *Coroutine {
	if L.mainCo == nil {
		cs := &coState{L: L, th: L.main, status: coRunning, isMain: true}
		L.mainCo = &Coroutine{c: cs}
		cs.handle = weak.Make(L.mainCo)
		L.main.co = cs
	}
	return L.mainCo
}

// runningCoroutine returns the running coroutine (the main one when not
// inside a coroutine).
func (L *State) runningCoroutine() *Coroutine {
	th := L.cur
	if th.co == nil || th.co.isMain {
		return L.mainCoroutine()
	}
	return th.co.handle.Value()
}

// Status returns the coroutine status: "running", "suspended", "normal"
// or "dead".
func (co *Coroutine) Status() string {
	switch co.c.status {
	case coSuspended:
		return "suspended"
	case coRunning:
		return "running"
	case coNormal:
		return "normal"
	}
	return "dead"
}

func (cs *coState) run(args []Value) {
	defer func() {
		if r := recover(); r != nil {
			if k, ok := r.(*coKill); ok {
				if k.exit || k.stop != nil {
					cs.yield <- coMsg{done: true, exit: k}
					return
				}
				if k.silent {
					cs.yield <- coMsg{done: true}
					return
				}
				cs.yield <- coMsg{done: true}
				return
			}
			e := toLuaErrorNoPanic(r)
			if e.Value == nil {
				e = &Error{Value: "<no error object>"}
			}
			cs.yield <- coMsg{done: true, err: e}
		}
	}()
	rets := cs.th.call(cs.fn, args, nil)
	cs.yield <- coMsg{done: true, vals: rets}
}

func toLuaErrorNoPanic(r any) *Error {
	switch e := r.(type) {
	case *Error:
		return e
	case error:
		return &Error{Value: e.Error()}
	}
	return &Error{Value: r}
}

// Resume resumes the coroutine with the given arguments. ok is false if
// the coroutine raised an error, in which case the results hold the error
// value. If the coroutine calls os.exit or is stopped (see MaxRunTime and
// Interrupt) and Resume was called by the host (not from Lua code), the
// coroutine is dead and the results hold the message of the *Error that
// PCall would return.
func (L *State) Resume(co *Coroutine, args ...Value) (rets []Value, ok bool) {
	if !L.fromHost() {
		return L.resume(co, args...)
	}
	err := L.protect(func() { rets, ok = L.resume(co, args...) })
	if e, isErr := err.(*Error); isErr {
		return []Value{e.Value}, false
	}
	return rets, ok
}

func (L *State) resume(co *Coroutine, args ...Value) (rets []Value, ok bool) {
	cs := co.c
	switch cs.status {
	case coDead:
		return []Value{"cannot resume dead coroutine"}, false
	case coRunning:
		if cs.isMain {
			return []Value{"cannot resume non-suspended coroutine"}, false
		}
		return []Value{"cannot resume non-suspended coroutine"}, false
	case coNormal:
		return []Value{"cannot resume non-suspended coroutine"}, false
	}
	prev := L.cur
	if prev.cdepth >= maxCCalls {
		return []Value{"C stack overflow"}, false
	}
	cs.th.cdepth = prev.cdepth + 1
	if prev.co != nil {
		prev.co.status = coNormal
	}
	cs.status = coRunning
	L.cur = cs.th
	var msg coMsg
	if !cs.started {
		cs.started = true
		cs.resume = make(chan coMsg)
		cs.yield = make(chan coMsg)
		go cs.run(args)
	} else {
		cs.resume <- coMsg{vals: args}
	}
	msg = <-cs.yield
	L.cur = prev
	if prev.co != nil {
		prev.co.status = coRunning
	}
	if msg.exit != nil {
		cs.status = coDead
		panic(msg.exit) // continue unwinding in the resumer
	}
	if msg.done {
		cs.status = coDead
		if msg.err != nil {
			cs.errVal = msg.err.Value
			cs.hasErr = true
			return []Value{msg.err.Value}, false
		}
		return msg.vals, true
	}
	cs.status = coSuspended
	return msg.vals, true
}

// Yield suspends the running coroutine. It must be called from a Go
// function running inside a coroutine; it returns the values passed to
// the next resume.
func (L *State) Yield(vals ...Value) []Value {
	th := L.cur
	cs := th.co
	if cs == nil || cs.isMain {
		L.errorf("attempt to yield from outside a coroutine")
	}
	if th.nny > 0 {
		L.errorf("attempt to yield across a C-call boundary")
	}
	cs.yield <- coMsg{vals: vals}
	msg := <-cs.resume
	if msg.kill {
		panic(&coKill{silent: cs.status == coDead})
	}
	return msg.vals
}

// closeCoroutine closes a suspended or dead coroutine, running its
// pending to-be-closed variables.
func (L *State) closeCoroutine(co *Coroutine) (bool, Value) {
	cs := co.c
	switch cs.status {
	case coSuspended:
		if cs.started {
			prev := L.cur
			if prev.cdepth >= maxCCalls {
				return false, "C stack overflow"
			}
			cs.th.cdepth = prev.cdepth + 1
			cs.status = coRunning
			L.cur = cs.th
			cs.resume <- coMsg{kill: true}
			msg := <-cs.yield
			L.cur = prev
			cs.status = coDead
			if msg.exit != nil {
				panic(msg.exit) // continue unwinding in the closer
			}
			if msg.err != nil {
				return false, msg.err.Value
			}
			return true, nil
		}
		cs.status = coDead
		return true, nil
	case coDead:
		if cs.hasErr {
			cs.hasErr = false
			ev := cs.errVal
			cs.errVal = nil
			return false, ev
		}
		return true, nil
	case coRunning:
		if cs.isMain {
			L.errorf("cannot close main thread")
		}
		// a coroutine closing itself: unwind it, closing its variables
		cs.th.nny++
		panic(&coKill{})
	default:
		L.errorf("cannot close a normal coroutine")
	}
	return false, nil
}

func (L *State) openCoroutine() {
	lib := newLib(map[string]GoFunc{
		"create": func(L *State, args []Value) ([]Value, error) {
			f := L.CheckFunction(args, 1)
			return []Value{L.NewCoroutine(f)}, nil
		},
		"resume": func(L *State, args []Value) ([]Value, error) {
			co, ok := arg(args, 1).(*Coroutine)
			if !ok {
				L.TypeError(args, 1, "thread")
			}
			rets, ok := L.resume(co, args[1:]...)
			out := make([]Value, len(rets)+1)
			out[0] = ok
			copy(out[1:], rets)
			return out, nil
		},
		"yield": func(L *State, args []Value) ([]Value, error) {
			return L.Yield(args...), nil
		},
		"status": func(L *State, args []Value) ([]Value, error) {
			co, ok := arg(args, 1).(*Coroutine)
			if !ok {
				L.TypeError(args, 1, "thread")
			}
			return []Value{co.Status()}, nil
		},
		"running": func(L *State, args []Value) ([]Value, error) {
			co := L.runningCoroutine()
			return []Value{co, co.c.isMain}, nil
		},
		"isyieldable": func(L *State, args []Value) ([]Value, error) {
			var cs *coState
			if len(args) > 0 {
				co, ok := args[0].(*Coroutine)
				if !ok {
					L.TypeError(args, 1, "thread")
				}
				cs = co.c
			} else {
				cs = L.cur.co
			}
			return []Value{cs != nil && !cs.isMain && cs.th.nny == 0}, nil
		},
		"wrap": func(L *State, args []Value) ([]Value, error) {
			f := L.CheckFunction(args, 1)
			co := L.NewCoroutine(f)
			return []Value{NewFunction("wrap", func(L *State, args []Value) ([]Value, error) {
				rets, ok := L.resume(co, args...)
				if !ok {
					ev := first(rets)
					if co.c.status == coDead {
						L.closeCoroutine(co)
					}
					if s, isStr := ev.(string); isStr {
						ev = L.where(1) + s
					}
					panic(&Error{Value: ev})
				}
				return rets, nil
			})}, nil
		},
		"close": func(L *State, args []Value) ([]Value, error) {
			var co *Coroutine
			if len(args) == 0 {
				co = L.runningCoroutine()
			} else {
				var ok bool
				co, ok = args[0].(*Coroutine)
				if !ok {
					L.TypeError(args, 1, "thread")
				}
			}
			ok, ev := L.closeCoroutine(co)
			if ok {
				return []Value{true}, nil
			}
			return []Value{false, ev}, nil
		},
	})
	L.setLoaded("coroutine", lib)
}
