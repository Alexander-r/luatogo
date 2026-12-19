package luatogo

import (
	"strings"
	"testing"
)

// Assignment semantics around the store fast paths: __newindex applies only
// to absent keys; multiple assignment evaluates all targets and values
// first. Expected output is from C Lua 5.5.1.
const assignScript = `local log = {}
local mt = {__newindex = function(t, k, v) log[#log+1] = tostring(k).."="..tostring(v); rawset(t, k, v) end}
local o = setmetatable({x = 1}, mt)
o.x = 2          -- existing: no __newindex
o.y = 3          -- absent: __newindex
o.y = 4          -- now existing
o.x = nil        -- existing, set to nil: raw
o.x = 5          -- absent again: __newindex
o[1] = "a"       -- absent int: __newindex
o[1] = "b"       -- existing int
local k = "z"
o[k] = 6         -- absent via variable key
print(table.concat(log, " "), o.x, o.y, o[1], o.z)

-- class instances: metatable without __newindex
local C = {}; C.__index = C
local p = setmetatable({}, C)
p.a = 1; p.a = p.a + 1; p[2] = "two"
print(p.a, p[2], rawget(C, "a"))

-- __newindex as a table
local store = {}
local q = setmetatable({}, {__newindex = store})
q.m = 1; q[7] = 2
print(rawget(q, "m"), store.m, store[7])

-- swaps and multiple assignment
local a = {1, 2, 3, 4}
a[1], a[4] = a[4], a[1]
local i, j = 2, 3
a[i], a[j] = a[j], a[i]
print(table.concat(a, ","))
local x, y, z = 1, 2
x, y = y, x
print(x, y, z)
local t = {}
local n = 1
n, t[n] = n + 1, "v"   -- t[1]: the key is evaluated before the assignment
print(n, t[1], t[2])
local calls = 0
local function f() calls = calls + 1 return 9 end
local u, v = 1, 2, f()   -- extra values are still evaluated
x, y = 3, 4, f()
print(u, v, x, y, calls)
local g = setmetatable({}, {__newindex = function(t, k, v) rawset(t, k, v * 10) end})
g.a, g.b, g[3] = 1, 2, 3
print(g.a, g.b, g[3])
-- globals with a metatable
setmetatable(_G, {__newindex = function(t, k, v) rawset(t, k, "G:"..tostring(v)) end})
newglobal = 1
newglobal = 2
print(newglobal)
setmetatable(_G, nil)
`

const assignWant = `y=3 x=5 1=a z=6	5	4	b	6
2	two	nil
nil	1	2
4,3,2,1
2	1	nil
2	v	nil
1	2	3	4	2
10	20	30
2
`

func TestAssignSemantics(t *testing.T) {
	L := New()
	var out strings.Builder
	L.Stdout = &out
	if _, err := L.DoString(assignScript); err != nil {
		t.Fatal(err)
	}
	if out.String() != assignWant {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), assignWant)
	}
}
