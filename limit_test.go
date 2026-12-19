package luatogo

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// stopped runs f, which must end soon with an error matching want.
func stopped(t *testing.T, f func() error, want func(*Error) bool) {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		var e *Error
		if !errors.As(err, &e) || !want(e) {
			t.Errorf("got error %v", err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("stopped only after %v", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not stopped")
	}
}

func isTimeout(e *Error) bool { return e.TimedOut && !e.Interrupted }

var endless = map[string]string{
	"while":              `while true do end`,
	"repeat":             `repeat until false`,
	"for":                `for i = 1, math.maxinteger do end`,
	"float for":          `for i = 1, math.huge do end`,
	"goto":               `::a:: goto a`,
	"goto from loop":     `::a:: while true do goto a end`,
	"pairs of growing":   `local t = {1} for k in pairs(t) do t[k + 1] = 1; if k > 1e5 then t = {1}; goto out end end ::out:: while true do for k in pairs(t) do end end`,
	"go iterator":        `for _ in os.time do end`,
	"recursion":          `local function f() return f() end f()`,
	"pcall":              `while true do pcall(function() while true do end end) end`,
	"pcall of error":     `while true do pcall(error) end`,
	"xpcall handler":     `xpcall(error, function() while true do end end)`,
	"coroutine":          `coroutine.wrap(function() while true do end end)()`,
	"coroutines":         `while true do coroutine.resume(coroutine.create(function() while true do end end)) end`,
	"close":              `local x <close> = setmetatable({}, {__close = function() while true do end end})`,
	"close on error":     `pcall(function() local x <close> = setmetatable({}, {__close = function() while true do end end}) error("x") end) while true do end`,
	"coroutine.close":    `local co = coroutine.create(function() local x <close> = setmetatable({}, {__close = function() while true do end end}) coroutine.yield() end) coroutine.resume(co) coroutine.close(co)`,
	"gc":                 `setmetatable({}, {__gc = function() while true do end end}) collectgarbage() collectgarbage() while true do end`,
	"hook":               "debug.sethook(function() while true do end end, 'l')\nlocal x = 1",
	"metamethod":         `local t = setmetatable({}, {__index = function() while true do end end}) return t.x`,
	"ipairs":             `for _ in ipairs(setmetatable({}, {__index = function(_, k) return k end})) do end`,
	"pattern":            `string.find(string.rep("a", 3000), ".-.-.-.-b")`,
	"pattern backtrack":  `string.find(string.rep("a", 40), string.rep("a-", 20) .. "b")`,
	"gmatch":             `for _ in string.gmatch(string.rep("a", 3000), ".-.-.-.-b") do end`,
	"gsub":               `string.gsub(string.rep("a", 3000), ".-.-.-.-b", "")`,
	"table.move":         `table.move({}, 1, 1e15, 2, {})`,
	"table.insert":       `table.insert(setmetatable({}, {__len = function() return 1 << 60 end}), 1, 1)`,
	"table.remove":       `table.remove(setmetatable({}, {__len = function() return 1 << 60 end}), 1)`,
	"sort":               `local t = {} for i = 1, 1000 do t[i] = i end while true do table.sort(t) end`,
	"load":               `load(function() return " " end)`,
	"load of go":         `load(os.date)`,
	"gsub of go":         `while true do string.gsub("a", "a", tostring) end`,
	"error in to string": `tostring(setmetatable({}, {__tostring = function() while true do end end}))`,
}

func TestMaxRunTime(t *testing.T) {
	for name, src := range endless {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			L := New()
			L.MaxRunTime = 50 * time.Millisecond
			stopped(t, func() error { _, err := L.DoString(src); return err }, isTimeout)
			// the state is as good as new
			th := L.main
			if th.depth != 0 || th.cdepth != 0 || th.nny != 0 || th.ci.parent != nil || L.cur != th || L.inFinalizer {
				t.Errorf("state not restored: %+v", th)
			}
			th.hook = nil
			run(t, L, `assert(select(2, pcall(string.rep, "x", 2)) == "xx")`)
		})
	}
}

func TestInterruptCannotBeCaught(t *testing.T) {
	for _, name := range []string{"while", "goto", "pcall", "coroutines", "close", "pattern"} {
		L := New()
		time.AfterFunc(30*time.Millisecond, L.Interrupt)
		stopped(t, func() error { _, err := L.DoString(endless[name]); return err },
			func(e *Error) bool {
				return e.Interrupted && !e.TimedOut && strings.HasSuffix(e.Error(), "interrupted!")
			})
		run(t, L, `for i = 1, 10 do end`)
	}
	// as in the standalone interpreter
	L := New()
	L.InterruptAsError = true
	time.AfterFunc(30*time.Millisecond, L.Interrupt)
	run(t, L, `
		local ok, msg = pcall(function() while true do end end)
		assert(not ok and msg:find("interrupted!$"), msg)
		for i = 1, 10 do end`)
	// while nothing runs: the next call is stopped, and only that one
	L = New()
	L.Interrupt()
	if _, err := L.DoString(`for i = 1, 10 do end`); err == nil {
		t.Error("pending interrupt ignored")
	}
	run(t, L, `for i = 1, 10 do end`)
}

func TestStopPosition(t *testing.T) {
	L := New()
	L.MaxRunTime = 20 * time.Millisecond
	for src, pos := range map[string]string{
		"local x\nwhile true do\nend":                      "c:2: ",
		"local x\n::a::\nx = 1\ngoto a":                    "c:4: ",
		"\n\nstring.find(('a'):rep(3000), '.-.-.-.-b')":    "c:3: ",
		"local function f()\nwhile true do end end\n\nf()": "c:2: ",
	} {
		_, err := L.DoChunk(src, "=c")
		if err == nil || err.Error() != pos+"time limit exceeded" {
			t.Errorf("%q: got %v", src, err)
		}
		if e, ok := err.(*Error); ok && !strings.Contains(e.Traceback, "main chunk") {
			t.Errorf("traceback: %q", e.Traceback)
		}
	}
}

// Every way to run Lua from Go is limited.
func TestMaxRunTimeAllCalls(t *testing.T) {
	L := New()
	run(t, L, `
		function forever() while true do end end
		obj = setmetatable({}, {__index = forever, __newindex = forever})
		kept = nil`)
	var cb func()
	var cbErr func() (int, error)
	L.Register("keep", func(a func(), b func() (int, error)) { cb, cbErr = a, b })
	run(t, L, `keep(forever, forever)`)
	f := L.Get("forever")
	L.MaxRunTime = 20 * time.Millisecond
	for name, call := range map[string]func() error{
		"Call":       func() error { _, err := L.Call("forever"); return err },
		"PCall":      func() error { _, err := L.PCall(f); return err },
		"XPCall":     func() error { _, err := L.XPCall(f, f); return err },
		"Set":        func() error { return L.Set("obj.x", 1) },
		"Delete":     func() error { return L.Delete("obj.x") },
		"callback":   func() error { _, err := cbErr(); return err },
		"callback 2": func() (err error) { defer func() { err = recover().(error) }(); cb(); return nil },
	} {
		t.Run(name, func(t *testing.T) { stopped(t, call, isTimeout) })
	}
	stopped(t, func() error { L.Get("obj.x"); return &Error{TimedOut: true} }, isTimeout)
	stopped(t, func() error {
		rets, ok := L.Resume(L.NewCoroutine(f))
		if ok || len(rets) != 1 || !strings.Contains(rets[0].(string), "time limit exceeded") {
			t.Errorf("Resume: %v %v", rets, ok)
		}
		return &Error{TimedOut: true}
	}, isTimeout)
	// closing the state, also through os.exit
	run(t, L, `keepalive = setmetatable({}, {__gc = forever})`)
	stopped(t, func() error { L.Close(); return &Error{TimedOut: true} }, isTimeout)
	L = New()
	L.MaxRunTime = 50 * time.Millisecond
	stopped(t, func() error {
		_, err := L.DoString(`keepalive = setmetatable({}, {__gc = function() while true do end end}) os.exit(3, true)`)
		return err
	}, func(e *Error) bool { return e.Exited && e.ExitCode == 3 })
}

func TestWithMaxRunTime(t *testing.T) {
	L := New()
	L.MaxRunTime = 30 * time.Millisecond
	L.Register("sleep", func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) })
	slow := `sleep(60) for i = 1, 10 do end return "done"`
	if _, err := L.DoString(slow); err == nil || !err.(*Error).TimedOut {
		t.Errorf("default limit: %v", err)
	}
	// a longer limit, for each of the calls; none at all; a shorter one
	for _, d := range []time.Duration{5 * time.Second, 0} {
		err := L.WithMaxRunTime(d, func() error {
			for range 3 {
				if _, err := L.DoString(slow); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Errorf("limit %v: %v", d, err)
		}
	}
	func() {
		defer func() { recover() }()
		L.WithMaxRunTime(time.Hour, func() error { panic("x") })
	}()
	if L.MaxRunTime != 30*time.Millisecond {
		t.Errorf("limit not restored: %v", L.MaxRunTime)
	}
	if _, err := L.DoString(slow); err == nil {
		t.Error("old limit not applied")
	}
	// time between calls does not count
	for range 5 {
		run(t, L, `for i = 1, 10 do end`)
		time.Sleep(10 * time.Millisecond)
	}
}

// Calls made by Go functions that Lua called share the outer limit, even
// if these functions set another one or ignore the errors.
func TestNestedCallsShareLimit(t *testing.T) {
	L := New()
	L.Register("nested", func(f *Function) {
		L.WithMaxRunTime(time.Hour, func() error { _, err := L.PCall(f); return err })
	})
	L.Register("passed", func(L *State, args []Value) ([]Value, error) { return L.PCall(args[0]) })
	L.MaxRunTime = 50 * time.Millisecond
	for _, src := range []string{
		`nested(function() while true do end end) while true do end`,
		`while true do nested(function() while true do end end) end`,
		`while true do pcall(passed, function() while true do end end) end`,
		`coroutine.wrap(function() while true do nested(function() while true do end end) end end)()`,
	} {
		stopped(t, func() error { _, err := L.DoString(src); return err }, isTimeout)
	}
	run(t, L, `nested(function() end)`)

	// a coroutine suspended inside such a call does not confuse the clock
	run(t, L, `co = coroutine.wrap(function() passed(function() coroutine.yield() end) end) co()`)
	stopped(t, func() error { _, err := L.DoString(`while true do end`); return err }, isTimeout)
}

// Each Resume from Go has its own limit, so long work can be split.
func TestResumeLimit(t *testing.T) {
	L := New()
	L.MaxRunTime = 200 * time.Millisecond
	L.Register("sleep", func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) })
	fn, err := L.Load(`for i = 1, 10 do sleep(40) coroutine.yield(i) end return "end"`, "=co")
	if err != nil {
		t.Fatal(err)
	}
	co := L.NewCoroutine(fn)
	for i := 1; i <= 10; i++ {
		if rets, ok := L.Resume(co); !ok || rets[0] != int64(i) {
			t.Fatalf("step %d: %v %v", i, rets, ok)
		}
	}
	if rets, ok := L.Resume(co); !ok || rets[0] != "end" {
		t.Errorf("end: %v %v", rets, ok)
	}
}

// Calls that end just as the limit fires must not disturb the next ones.
func TestLimitRace(t *testing.T) {
	L := New()
	f, _ := L.Load(`for i = 1, ... do end`, "=f")
	timeouts := 0
	for i := range 3000 {
		err := L.WithMaxRunTime(20*time.Microsecond, func() error { _, err := L.PCall(f, i%1000*5); return err })
		if err != nil {
			if !err.(*Error).TimedOut {
				t.Fatal(err)
			}
			timeouts++
		}
		if _, err := L.PCall(f, 5); err != nil {
			t.Fatalf("call %d without limit: %v", i, err)
		}
	}
	t.Logf("%d of 3000 timed out", timeouts)
}
