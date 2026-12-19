package luatogo

import (
	"strings"
	"testing"
)

// Behaviour checked against C Lua 5.5.1, found by running the reference
// golua project's Lua tests: positions of errors in tail calls, library
// error messages, debug hooks and how functions print. The expected output
// is C Lua's, for the script loaded as chunk "=compat".
const compatScript = `-- errors in tail calls keep the position of the calling function
local function method(o) return o:who() end
print(pcall(method, {}))
local function callt(t) return t(1) end
print(pcall(callt, {}))
local function gofn(...) return string.rep(...) end
print(pcall(gofn))
local function check(x) if not x then return error("bad x") end return x end
print(pcall(check, false))
-- library messages
print(pcall(coroutine.resume, {}))
print(pcall(coroutine.status, print))
print(pcall(rawlen))
print(pcall(rawlen, 5))
print(pcall(debug.getinfo))
print(pcall(debug.getinfo, true))
print(pcall(debug.getinfo, 1.5))
print(pcall(string.dump, 1))
print(pcall(string.dump, print))
print(pcall(debug.setmetatable, {}))
print(pcall(debug.sethook, 123))
print(pcall(debug.sethook, coroutine.create(print), print))
print(select(2, pcall(dofile, "/nonexistent/file.lua")))
print(os.rename("/nonexistent/a", "/nonexistent/b"))
print(pcall(load("local _ENV = 1 global x = 2")))
print(math.abs("-123"), math.abs(-123), math.abs(-1.5))
print(pcall(table.concat, "abc"))
-- debug library
local function hook() end
debug.sethook(hook, "lrc", 10)
print(select(2, debug.gethook()), select(3, debug.gethook()))
debug.sethook()
local events = {}
local function f() local x = 1 end
debug.sethook(function(...) events[#events + 1] = select("#", ...) end, "c")
f()
debug.sethook()
print(events[1])
local function up() return f end
print(select("#", debug.getupvalue(up, 2)), select("#", debug.setupvalue(up, 2, 1)))
-- functions print as "function: 0x...", Go ones included
print(tostring(print):match("^function: 0x%x+$") ~= nil, tostring(f):match("^function: 0x%x+$") ~= nil)
`

const compatWant = `false	compat:2: attempt to call a nil value (method 'who')
false	compat:4: attempt to call a table value (local 't')
false	compat:6: bad argument #1 to 'rep' (string expected, got no value)
false	compat:8: bad x
false	bad argument #1 to 'coroutine.resume' (thread expected, got table)
false	bad argument #1 to 'coroutine.status' (thread expected, got function)
false	bad argument #1 to 'rawlen' (table or string expected, got no value)
false	bad argument #1 to 'rawlen' (table or string expected, got number)
false	bad argument #1 to 'debug.getinfo' (number expected, got no value)
false	bad argument #1 to 'debug.getinfo' (number expected, got boolean)
false	bad argument #1 to 'debug.getinfo' (number has no integer representation)
false	bad argument #1 to 'string.dump' (Lua function expected)
false	bad argument #1 to 'string.dump' (Lua function expected)
false	bad argument #2 to 'debug.setmetatable' (nil or table expected, got no value)
false	bad argument #2 to 'debug.sethook' (string expected, got no value)
false	bad argument #3 to 'debug.sethook' (string expected, got no value)
cannot open /nonexistent/file.lua: No such file or directory
nil	No such file or directory	2
false	[string "local _ENV = 1 global x = 2"]:1: attempt to index a number value (local '_ENV')
123.0	123	1.5
false	invalid value (nil) at index 1 in table for 'concat'
crl	10
2
0	0
true	true
`

func TestCompatWithC(t *testing.T) {
	L := New()
	var out strings.Builder
	L.Stdout = &out
	f, err := L.LoadText(compatScript, "=compat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.PCall(f); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != compatWant {
		t.Errorf("got:\n%s\nwant:\n%s", got, compatWant)
	}
}
