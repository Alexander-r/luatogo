package luatogo

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func run(t *testing.T, L *State, src string) []Value {
	t.Helper()
	rets, err := L.DoString(src)
	if err != nil {
		t.Fatalf("DoString(%q): %v", src, err)
	}
	return rets
}

func TestDoStringResults(t *testing.T) {
	L := New()
	rets := run(t, L, "return 1 + 2, 'x' .. 'y', 7 / 2, nil, true")
	want := []Value{int64(3), "xy", 3.5, nil, true}
	if len(rets) != len(want) {
		t.Fatalf("got %v, want %v", rets, want)
	}
	for i := range want {
		if rets[i] != want[i] {
			t.Errorf("result %d: got %#v, want %#v", i, rets[i], want[i])
		}
	}
}

func TestPrintGoesToStdout(t *testing.T) {
	L := New()
	var out bytes.Buffer
	L.Stdout = &out
	run(t, L, "print('hello', 42, 1.5)")
	if got := out.String(); got != "hello\t42\t1.5\n" {
		t.Errorf("got %q", got)
	}
}

func TestSetGetPaths(t *testing.T) {
	L := New()
	L.Set("config.window.width", 800)
	L.Set("config.title", "game")
	L.Set("list", []string{"a", "b"})
	run(t, L, `
		assert(config.window.width == 800 and math.type(config.window.width) == "integer")
		assert(config.title == "game" and list[2] == "b" and #list == 2)
		config.window.height = config.window.width * 0.75
	`)
	if h := L.MustFloat("config.window.height"); h != 600 {
		t.Errorf("height = %v", h)
	}
	if s := L.MustString("list.1"); s != "a" {
		t.Errorf("list.1 = %q", s)
	}
	if _, err := L.GetInt("config.title"); !errors.Is(err, ErrWrongType) {
		t.Errorf("GetInt on string: %v", err)
	}
	if _, err := L.GetInt("missing.path"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetInt on missing: %v", err)
	}
	// Go sees changes made by Lua through the table directly
	tab := L.MustTable("config.window")
	run(t, L, "config.window.width = 1024")
	if v := tab.GetStr("width"); v != int64(1024) {
		t.Errorf("width = %v", v)
	}
	L.Delete("config.title")
	if L.IsSet("config.title") {
		t.Error("config.title still set")
	}
}

func TestRegisterRawFunction(t *testing.T) {
	L := New()
	L.Register("sum", func(L *State, args []Value) ([]Value, error) {
		var s int64
		for i := range args {
			s += L.CheckInt(args, i+1)
		}
		return []Value{s, len(args)}, nil
	})
	rets := run(t, L, "return sum(1, 2, 3)")
	if rets[0] != int64(6) || rets[1] != int64(3) {
		t.Errorf("got %v", rets)
	}
	_, err := L.DoString("sum(1, 'x')")
	if err == nil || !strings.Contains(err.Error(), "bad argument #2 to 'sum' (number expected, got string)") {
		t.Errorf("error = %v", err)
	}
}

func TestRegisterReflectFunction(t *testing.T) {
	L := New()
	L.Register("scale", func(v []float64, k float64) []float64 {
		out := make([]float64, len(v))
		for i := range v {
			out[i] = v[i] * k
		}
		return out
	})
	L.Register("fail", func(msg string) (int, error) {
		return 0, errors.New(msg)
	})
	L.Register("join", func(sep string, parts ...string) string {
		return strings.Join(parts, sep)
	})
	run(t, L, `
		local r = scale({1, 2, 3}, 2)
		assert(r[1] == 2 and r[3] == 6 and #r == 3)
		assert(join("-", "a", "b", "c") == "a-b-c")
		local ok, err = pcall(fail, "boom")
		assert(not ok and err:find("boom"))
	`)
}

func TestCallLuaFromGo(t *testing.T) {
	L := New()
	run(t, L, `
		function add(a, b) return a + b end
		game = {}
		function game.update(dt) return dt * 2 end
		function bad() error("oops") end
	`)
	rets, err := L.Call("add", 40, 2)
	if err != nil || rets[0] != int64(42) {
		t.Fatalf("add: %v %v", rets, err)
	}
	rets, err = L.Call("game.update", float32(0.5))
	if err != nil || rets[0] != 1.0 {
		t.Fatalf("game.update: %v %v", rets, err)
	}
	_, err = L.Call("bad")
	var le *Error
	if !errors.As(err, &le) || !strings.Contains(err.Error(), "oops") {
		t.Fatalf("bad: %v", err)
	}
	if !strings.Contains(le.Traceback, "stack traceback:") {
		t.Errorf("no traceback: %q", le.Traceback)
	}
	if _, err := L.Call("missing"); err == nil {
		t.Error("calling a missing function did not fail")
	}
}

type Vec struct{ X, Y float64 }

type Player struct {
	Name   string
	HP     int
	Pos    Vec
	Items  []string
	Stats  map[string]int
	secret int
	Alias  string `lua:"nick"`
}

func (p *Player) Heal(n int) int { p.HP += n; return p.HP }

func TestBindStruct(t *testing.T) {
	L := New()
	p := &Player{Name: "hero", HP: 10, Stats: map[string]int{"str": 5}}
	if err := L.Bind("player", p); err != nil {
		t.Fatal(err)
	}
	run(t, L, `
		assert(player.Name == "hero" and player.HP == 10)
		player.HP = player.HP + 5
		player.Pos.X = 3.5
		player.Items[#player.Items + 1] = "sword"
		player.Stats.dex = 7
		player.nick = "h"
		assert(player:Heal(5) == 20)
		assert(player.secret == nil)
		local n = 0
		for k, v in pairs(player) do n = n + 1 end
		assert(n == 6)
	`)
	if p.HP != 20 || p.Pos.X != 3.5 || len(p.Items) != 1 || p.Items[0] != "sword" ||
		p.Stats["dex"] != 7 || p.Alias != "h" {
		t.Errorf("Go value not updated: %+v", *p)
	}
	// changes made in Go are visible to Lua
	p.HP = 99
	p.Pos = Vec{1, 2}
	run(t, L, "assert(player.HP == 99 and player.Pos.Y == 2)")

	_, err := L.DoString("player.HP = 'lots'")
	if err == nil || !strings.Contains(err.Error(), "cannot assign to field 'HP'") {
		t.Errorf("error = %v", err)
	}
	_, err = L.DoString("player.Missing = 1")
	if err == nil || !strings.Contains(err.Error(), "has no field 'Missing'") {
		t.Errorf("error = %v", err)
	}
}

func TestBindScalarsAndSlices(t *testing.T) {
	L := New()
	score := 10
	name := "x"
	scores := []int{1, 2, 3}
	L.Bind("score", &score)
	L.Bind("game.name", &name)
	L.Bind("scores", &scores)
	run(t, L, `
		assert(score == 10 and math.type(score) == "integer")
		score = score * 2
		game.name = game.name .. "y"
		assert(#scores == 3)
		scores[2] = 20
		scores[#scores] = nil -- remove the last element
		other = 5             -- unbound globals keep working
	`)
	if score != 20 || name != "xy" || len(scores) != 2 || scores[1] != 20 {
		t.Errorf("score=%d name=%q scores=%v", score, name, scores)
	}
	score = 7
	run(t, L, "assert(score == 7 and other == 5)")
	_, err := L.DoString("score = 'a'")
	if err == nil {
		t.Error("assigning a string to an int binding did not fail")
	}
	L.Unbind("score")
	run(t, L, "assert(score == nil)")
}

func TestGoValueRoundTrip(t *testing.T) {
	L := New()
	L.Set("data", map[string]any{"a": 1, "b": []any{"x", 2.5}})
	run(t, L, "assert(data.a == 1 and data.b[1] == 'x' and data.b[2] == 2.5)")
	g := ToGo(L.Get("data")).(map[string]any)
	if g["a"] != int64(1) {
		t.Errorf("got %#v", g)
	}
	if arr := g["b"].([]any); arr[1] != 2.5 {
		t.Errorf("got %#v", arr)
	}
}

func TestLuaCallbackAsGoFunc(t *testing.T) {
	L := New()
	var cb func(int) int
	L.Register("setCallback", func(f func(int) int) { cb = f })
	run(t, L, "setCallback(function(x) return x * 3 end)")
	if cb == nil || cb(5) != 15 {
		t.Fatalf("callback result wrong")
	}
}

func TestCoroutinesFromGo(t *testing.T) {
	L := New()
	run(t, L, `
		function gen(n)
			for i = 1, n do coroutine.yield(i) end
			return "done"
		end
	`)
	co := L.NewCoroutine(L.Get("gen"))
	var got []Value
	for {
		rets, ok := L.Resume(co, int64(3))
		if !ok {
			t.Fatalf("resume error: %v", rets)
		}
		if co.Status() == "dead" {
			got = append(got, rets[0])
			break
		}
		got = append(got, rets[0])
	}
	if len(got) != 4 || got[0] != int64(1) || got[3] != "done" {
		t.Errorf("got %v", got)
	}
}

func TestSyntaxError(t *testing.T) {
	L := New()
	_, err := L.DoString("x = = 1")
	if err == nil || !strings.Contains(err.Error(), "unexpected symbol near '='") {
		t.Errorf("error = %v", err)
	}
}

func TestStatesAreIndependent(t *testing.T) {
	a, b := New(), New()
	run(t, a, "x = 1")
	run(t, b, "assert(x == nil)")
}

func TestProxyArgument(t *testing.T) {
	L := New()
	p := &Player{HP: 1}
	run(t, L, "function hit(pl, n) pl.HP = pl.HP - n end")
	if _, err := L.Call("hit", L.Proxy(p), 1); err != nil {
		t.Fatal(err)
	}
	if p.HP != 0 {
		t.Errorf("HP = %d", p.HP)
	}
}
