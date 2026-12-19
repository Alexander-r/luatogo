// Extend registers Go functions that Lua scripts can call: a raw function
// that handles Lua values itself, ordinary Go functions converted
// automatically, a Go function that calls back into Lua, and Go errors
// raised as Lua errors.
package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Alexander-r/luatogo"
)

func main() {
	L := luatogo.New()

	// The raw form gets Lua values and returns Lua values. It is the
	// fastest; the Check helpers raise standard "bad argument" errors.
	L.Register("sum", func(L *luatogo.State, args []luatogo.Value) ([]luatogo.Value, error) {
		var total int64
		for i := range args {
			total += L.CheckInt(args, i+1)
		}
		return []luatogo.Value{total}, nil
	})

	// Any Go function works too: arguments and results are converted.
	L.Register("shout", strings.ToUpper)
	L.Register("distance", func(x1, y1, x2, y2 float64) float64 {
		dx, dy := x2-x1, y2-y1
		return dx*dx + dy*dy
	})

	// A trailing error result becomes a Lua error.
	L.Register("loadLevel", func(name string) (int, error) {
		if name != "forest" {
			return 0, errors.New("unknown level " + name)
		}
		return 12, nil // number of enemies
	})

	// A func parameter receives a Lua function: Go calls back into Lua.
	L.Register("forEachEnemy", func(n int, visit func(int) string) []string {
		var out []string
		for i := 1; i <= n; i++ {
			out = append(out, visit(i))
		}
		return out
	})

	_, err := L.DoString(`
		print("sum:", sum(1, 2, 3, 4))
		print("shout:", shout("go functions"))
		print("distance:", distance(0, 0, 3, 4))

		print("enemies:", loadLevel("forest"))
		print(pcall(loadLevel, "moon"))
		print(pcall(sum, 1, "two"))

		local names = forEachEnemy(3, function(i) return "orc" .. i end)
		print("visited:", table.concat(names, ", "))
	`)
	if err != nil {
		fmt.Println("error:", err)
	}
}
