package luatogo

import (
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
	"weak"
)

// Garbage collection is done by Go. Weak tables store their weak keys and
// values as weak pointers; __gc finalizers use runtime.SetFinalizer and
// run at safe points of the interpreter (never concurrently with Lua code).

type weakMode uint8

const (
	weakKeys   weakMode = 1
	weakValues weakMode = 2
)

type gcState struct {
	gcStopped              bool
	gcMode                 string
	gcParams               map[string]int64
	gcStepWork, gcStepGoal int64
	gcPercent              int
	ticks                  int
	nextFn                 *Function
	ipairsAux              *Function
	mainCo                 *Coroutine

	finObjs     []weakRef        // objects marked for finalization
	finDone     map[weakRef]bool // objects already finalized
	finMu       sync.Mutex
	finQueue    []pendingFin
	finPending  atomic.Int32 // attention flag: finalizers queued or interrupt
	interrupted atomic.Bool
	inFinalizer bool
	finSeq      int64            // marking order of finalizable objects
	finLive     map[uintptr]bool // addresses of objects with a pending Go finalizer
	closing     bool             // the state is being closed
}

// weakRef holds a weak reference to a collectable Lua object. It is
// comparable, so it can be used as a map key.
type weakRef struct {
	t weak.Pointer[Table]
	f weak.Pointer[Function]
	u weak.Pointer[Userdata]
	c weak.Pointer[Coroutine]
}

func makeWeak(v Value) Value {
	switch x := v.(type) {
	case *Table:
		return weakRef{t: weak.Make(x)}
	case *Function:
		return weakRef{f: weak.Make(x)}
	case *Userdata:
		return weakRef{u: weak.Make(x)}
	case *Coroutine:
		return weakRef{c: weak.Make(x)}
	}
	return v
}

func (w weakRef) get() Value {
	if p := w.t.Value(); p != nil {
		return p
	}
	if p := w.f.Value(); p != nil {
		return p
	}
	if p := w.u.Value(); p != nil {
		return p
	}
	if p := w.c.Value(); p != nil {
		return p
	}
	return nil
}

// ephemerons holds, on an object used as a key in weak-keyed tables, the
// values associated with it in each of those tables. A value is thus
// reachable only through its key, which gives ephemeron semantics with
// Go's garbage collector: an entry whose key is otherwise unreachable is
// collected together with its value, even if the value refers to the key.
type ephemerons map[weak.Pointer[Table]]Value

// ephemMark is stored as the value of weak-keyed entries whose value lives
// in the key's ephemerons.
type ephemMarker struct{}

var ephemMark Value = ephemMarker{}

func ephemOf(k Value) *ephemerons {
	switch x := k.(type) {
	case *Table:
		return &x.eph
	case *Function:
		return &x.eph
	case *Userdata:
		return &x.eph
	case *Coroutine:
		return &x.eph
	}
	return nil
}

// ephemGet returns the value of key k (a strong reference) in table t.
func (t *Table) ephemGet(k Value) Value {
	e := ephemOf(k)
	if e == nil || *e == nil {
		return nil
	}
	return unweak((*e)[weak.Make(t)])
}

func (t *Table) ephemSet(k Value, v Value) {
	e := ephemOf(k)
	if v == nil {
		if *e != nil {
			delete(*e, weak.Make(t))
		}
		return
	}
	if *e == nil {
		*e = ephemerons{}
	}
	if t.weak&weakValues != 0 {
		v = makeWeak(v)
	}
	(*e)[weak.Make(t)] = v
}

// resolve returns the strong key and value of an entry (nil if collected).
func (t *Table) resolve(e *tableEntry) (Value, Value) {
	if t.weak == 0 {
		return e.key, e.val
	}
	k := unweak(e.key)
	if k == nil {
		return nil, nil
	}
	if e.val == ephemMark {
		return k, t.ephemGet(k)
	}
	return k, unweak(e.val)
}

// unweak returns the strong value of a possibly weak slot.
func unweak(v Value) Value {
	if w, ok := v.(weakRef); ok {
		return w.get()
	}
	return v
}

// syncGCInterval is the number of calls and loop iterations between
// synchronous collections when weak tables exist (see tick).
const syncGCInterval = 1 << 20

// tick is called at calls and loop iterations. Go's collector runs
// concurrently with the program, and reading a weak pointer while a cycle
// is marking keeps its object alive for that cycle; Lua code that polls a
// weak table in a loop could thus keep its entries alive forever. When
// weak tables exist, a collection is run synchronously from time to time
// (with Lua code paused), so that weak entries are eventually cleared.
func (L *State) tick() {
	L.ticks++
	if L.ticks >= syncGCInterval {
		L.ticks = 0
		if weakTables.Load() > 0 && !L.gcStopped {
			runtime.GC()
		}
	}
}

// weakTables counts the tables that ever became weak (process-wide, as
// Go's collector is).
var weakTables atomic.Int64

// updateWeak reads __mode from the metatable and converts the storage.
func (t *Table) updateWeak() {
	var mode weakMode
	if t.meta != nil {
		if s, ok := t.meta.GetStr("__mode").(string); ok {
			if strings.IndexByte(s, 'k') >= 0 {
				mode |= weakKeys
			}
			if strings.IndexByte(s, 'v') >= 0 {
				mode |= weakValues
			}
		}
	}
	if mode == t.weak {
		return
	}
	if mode != 0 {
		weakTables.Add(1)
	}
	// rebuild contents with the new mode
	var keys, vals []Value
	t.weak, mode = mode, t.weak
	old := *t
	old.weak = mode
	old.ForEach(func(k, v Value) bool {
		keys = append(keys, k)
		vals = append(vals, v)
		return true
	})
	clear(t.arr)
	clear(t.entries) // may be inline storage that outlives this slice
	t.arr = nil
	t.index = nil
	t.entries = nil
	t.deleted = 0
	for i, k := range keys {
		t.RawSet(k, vals[i])
	}
}

func (t *Table) wrapVal(v Value) Value {
	if t.weak&weakValues != 0 {
		return makeWeak(v)
	}
	return v
}

func isCollectable(v Value) bool {
	switch v.(type) {
	case *Table, *Function, *Userdata, *Coroutine:
		return true
	}
	return false
}

func (t *Table) wrapKey(k Value) Value {
	if t.weak&weakKeys != 0 {
		return makeWeak(k)
	}
	return k
}

// registerFinalizer marks t for finalization (its metatable has __gc).
func (L *State) registerFinalizer(v Value) {
	if w, ok := makeWeak(v).(weakRef); ok {
		L.finObjs = append(L.finObjs, w)
		if L.finDone != nil {
			delete(L.finDone, w)
		}
	}
	L.finSeq++
	seq := L.finSeq
	L.finMu.Lock()
	if L.finLive == nil {
		L.finLive = map[uintptr]bool{}
	}
	switch x := v.(type) {
	case *Table:
		L.finLive[uintptr(unsafe.Pointer(x))] = true
		runtime.SetFinalizer(x, func(t *Table) { L.queueFinalizer(t, seq) })
	case *Userdata:
		L.finLive[uintptr(unsafe.Pointer(x))] = true
		runtime.SetFinalizer(x, func(u *Userdata) { L.queueFinalizer(u, seq) })
	}
	L.finMu.Unlock()
}

type pendingFin struct {
	v   Value
	seq int64 // marking order
}

func (L *State) queueFinalizer(v Value, seq int64) {
	L.finMu.Lock()
	switch x := v.(type) {
	case *Table:
		delete(L.finLive, uintptr(unsafe.Pointer(x)))
	case *Userdata:
		delete(L.finLive, uintptr(unsafe.Pointer(x)))
	}
	L.finQueue = append(L.finQueue, pendingFin{v, seq})
	L.finMu.Unlock()
	L.finPending.Store(1)
}

// popFinalizer removes and returns the pending object marked last
// (finalizers run in the reverse order of marking).
func (L *State) popFinalizer() (Value, bool) {
	L.finMu.Lock()
	defer L.finMu.Unlock()
	if len(L.finQueue) == 0 {
		if !L.interrupted.Load() {
			L.finPending.Store(0)
		}
		return nil, false
	}
	best := 0
	for i, p := range L.finQueue {
		if p.seq > L.finQueue[best].seq {
			best = i
		}
	}
	v := L.finQueue[best].v
	n := len(L.finQueue) - 1
	copy(L.finQueue[best:], L.finQueue[best+1:])
	L.finQueue[n] = pendingFin{} // do not keep the object alive
	L.finQueue = L.finQueue[:n]
	return v, true
}

var gcSite = &callSite{name: "__gc", namewhat: "metamethod"}

// Interrupt asks the running Lua code to stop: an "interrupted!" error is
// raised at the next function call or loop iteration. It is safe to call
// from another goroutine (e.g. a signal handler).
func (L *State) Interrupt() {
	L.interrupted.Store(true)
	L.finPending.Store(1)
}

// runPendingFinalizers handles the attention flag: it raises a pending
// interrupt and calls __gc for objects collected by Go.
func (L *State) runPendingFinalizers() {
	if L.interrupted.Swap(false) {
		L.runError(nil, "interrupted!")
	}
	L.runFinalizers(false)
}

// runFinalizers runs the queued finalizers. force is used when closing the
// state (also re-entrantly, from os.exit inside a finalizer).
func (L *State) runFinalizers(force bool) {
	if !force && (L.inFinalizer || L.gcStopped) {
		return
	}
	saved := L.inFinalizer
	L.inFinalizer = true
	defer func() { L.inFinalizer = saved }()
	for {
		v, ok := L.popFinalizer()
		if !ok {
			return
		}
		L.callFinalizer(v)
	}
}

func (L *State) callFinalizer(v Value) {
	if w, ok := makeWeak(v).(weakRef); ok {
		if L.finDone == nil {
			L.finDone = map[weakRef]bool{}
		}
		if L.finDone[w] {
			return
		}
		L.finDone[w] = true
	}
	tm := L.metafield(v, "__gc")
	if tm == nil {
		return
	}
	if _, ok := tm.(*Function); !ok {
		if L.getMeta(tm) == nil || L.metafield(tm, "__call") == nil {
			return
		}
	}
	th := L.cur
	ci, depth, cdepth, nny := th.ci, th.depth, th.cdepth, th.nny
	func() {
		defer func() {
			if r := recover(); r != nil {
				if k, ok := r.(*coKill); ok {
					if !(k.exit && L.closing && !L.ExitProcess) {
						panic(r)
					}
					// os.exit while the host closes the state: it only
					// ends this finalizer
					th.ci, th.depth, th.cdepth, th.nny = ci, depth, cdepth, nny
					return
				}
				th.ci, th.depth, th.cdepth, th.nny = ci, depth, cdepth, nny
				e := toLuaError(L, r)
				msg, ok := e.Value.(string)
				if !ok {
					msg = "error object is a " + TypeName(e.Value) + " value"
				}
				L.warn("error in __gc metamethod (" + msg + ")")
			}
		}()
		th.call(tm, []Value{v}, gcSite)
	}()
}

func (L *State) warn(msg string) {
	if L.warnOn {
		L.flushStdio()
		L.Stderr.Write([]byte("Lua warning: " + msg + "\n"))
	}
}

// stopGC implements collectgarbage("stop"). Go's collector is global to
// the process, so this pauses automatic collection for the whole program
// until restartGC.
func (L *State) stopGC() {
	if L.gcStopped {
		return
	}
	L.gcStopped = true
	L.gcPercent = debug.SetGCPercent(-1)
}

func (L *State) restartGC() {
	if !L.gcStopped {
		return
	}
	L.gcStopped = false
	debug.SetGCPercent(L.gcPercent)
}

// fullGC runs a complete Go collection and the resulting finalizers.
func (L *State) fullGC() {
	L.finMu.Lock()
	waiting := len(L.finLive) > 0
	L.finMu.Unlock()
	if !waiting {
		// no object waits for finalization: a plain collection clears
		// the weak references
		runtime.GC()
		if !L.inFinalizer {
			L.runFinalizers(true)
		}
		return
	}
	// two rounds: Go runs finalizers in batches, in order; the second
	// sentinel fires only after all finalizers of the first cycle ran
	for i := 0; i < 2; i++ {
		done := make(chan struct{})
		sentinel := new([64]byte) // not a tiny allocation
		runtime.SetFinalizer(sentinel, func(*[64]byte) { close(done) })
		sentinel = nil
		runtime.GC()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
		}
		runtime.Gosched()
	}
	// Go runs finalizers in its own goroutine, in no particular order:
	// wait until the queue stops growing so that they can be run in the
	// reverse order of marking
	last, stable := -1, 0
	for i := 0; i < 1000 && stable < 20; i++ {
		L.finMu.Lock()
		n := len(L.finQueue)
		L.finMu.Unlock()
		if n == last {
			stable++
		} else {
			stable = 0
		}
		last = n
		runtime.Gosched()
	}
	if !L.inFinalizer {
		L.runFinalizers(true) // explicit collections run finalizers even when stopped
	}
}

// runAllFinalizers calls the finalizers of all objects still marked (used
// when closing the state).
func (L *State) runAllFinalizers() {
	if L.closing {
		// re-entered (os.exit(..., true) from a finalizer): finish the
		// pending ones
		L.runFinalizers(true)
		return
	}
	L.closing = true
	L.fullGC()
	L.runFinalizers(true)
	// call the finalizers of objects still alive, in reverse order of
	// marking (as lua_close does)
	for round := 0; round < 1 && len(L.finObjs) > 0; round++ {
		objs := L.finObjs
		L.finObjs = nil
		for i := len(objs) - 1; i >= 0; i-- {
			if v := objs[i].get(); v != nil {
				L.finMu.Lock()
				switch x := v.(type) {
				case *Table:
					runtime.SetFinalizer(x, nil)
					delete(L.finLive, uintptr(unsafe.Pointer(x)))
				case *Userdata:
					runtime.SetFinalizer(x, nil)
					delete(L.finLive, uintptr(unsafe.Pointer(x)))
				}
				L.finMu.Unlock()
				L.inFinalizer = true
				L.callFinalizer(v)
				L.inFinalizer = false
			}
		}
	}
}
