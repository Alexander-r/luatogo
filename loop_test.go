package luatogo

import (
	"bytes"
	"strings"
	"testing"
)

// TestLoopCounters checks numeric for loops, whose integer counters are
// kept unboxed by the compiler, in many uses. The expected output comes
// from the reference implementation.
func TestLoopCounters(t *testing.T) {
	L := New()
	var out bytes.Buffer
	L.Stdout = &out
	if _, err := L.DoString(loopCountersSrc); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != loopCountersWant {
		t.Errorf("got\n%s\nwant\n%s", got, loopCountersWant)
	}
}

const loopCountersSrc = `local out = {}
local function add(...) for k = 1, select('#', ...) do out[#out+1] = tostring((select(k, ...))) end end
-- used as value, key, in calls, concat, comparisons with floats
local t = {}
for i = 1, 5 do t[i] = i * 2; t[i .. "k"] = i end
add(t[3], t["4k"], #t)
for i = 10, 1, -3 do add(i, i < 4.5, i == 4, i % 3, i / 4, i // 4, -i, ~i, i << 2) end
-- limit float, large ranges
for i = 1, 3.7 do add(i) end
for i = math.maxinteger - 2, math.maxinteger do add(i) end
for i = 5000, 5002 do add(i, i + 0.5, math.type(i)) end
-- nested deeper than the unboxed limit, break, goto
local n = 0
for a = 1, 2 do for b = 1, 2 do for c = 1, 2 do for d = 1, 2 do for e = 1, 2 do for f = 1, 2 do
  n = n + a + b + c + d + e + f
  if f == 2 and e == 2 then break end
end end end end end end
add(n)
-- captured by a closure (not unboxed)
local fs = {}
for i = 1, 3 do fs[i] = function() return i end end
add(fs[1](), fs[3]())
-- debug.getlocal sees the counter
for i = 7, 7 do
  local k = 1
  while true do
    local name, v = debug.getlocal(1, k)
    if not name then break end
    if name == "i" then add(name, v) end
    k = k + 1
  end
end
-- step not constant (stays boxed), float loop
local s = 2
for i = 1, 6, s do add(i) end
for i = 1.0, 2 do add(i) end
-- counter in a string method call and as table field key
for i = 1, 2 do add(("x"):rep(i), ({10, 20})[i]) end
print(table.concat(out, " "))
`

const loopCountersWant = `6 4 5 10 false false 1 2.5 2 -10 -11 40 7 false false 1 1.75 1 -7 -8 28 4 true true 1 1.0 1 -4 -5 16 1 true false 1 0.25 0 -1 -2 4 1 2 3 9223372036854775805 9223372036854775806 9223372036854775807 5000 5000.5 integer 5001 5001.5 integer 5002 5002.5 integer 576 1 3 i 7 1 3 5 1.0 2.0 x 10 xx 20`
