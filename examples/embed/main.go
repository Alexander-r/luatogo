// Embed runs Lua code from Go: it executes a chunk, reads and writes Lua
// variables with dotted paths, calls a Lua function and handles a Lua error.
package main

import (
	"errors"
	"fmt"

	"github.com/Alexander-r/luatogo"
)

const script = `
-- Lua sees the config that Go set before running it
local w, h = config.window.width, config.window.height
config.window.aspect = w / h          -- Go reads this back

function greet(name, times)
  return string.rep("hello " .. name .. "! ", times), times * 2
end

return "loaded", 42
`

func main() {
	L := luatogo.New()

	// Go writes variables before the script runs. Missing tables on the
	// path are created.
	L.Set("config.window.width", 1280)
	L.Set("config.window.height", 720)
	L.Set("config.title", "My Game")

	// DoString runs a chunk and returns what it returns.
	rets, err := L.DoString(script)
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("chunk returned:", rets[0], rets[1])

	// Read what the script wrote, with typed getters.
	fmt.Printf("aspect: %.3f\n", L.MustFloat("config.window.aspect"))
	title, _ := L.GetString("config.title")
	fmt.Println("title:", title)

	// Call a Lua function by name; Go arguments are converted.
	rets, err = L.Call("greet", "world", 2)
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Printf("greet returned %q and %v\n", rets[0], rets[1])

	// Lua errors come back as *luatogo.Error, with the position in the
	// message and a traceback.
	_, err = L.DoString(`local t = nil; return t.field`)
	var lerr *luatogo.Error
	if errors.As(err, &lerr) {
		fmt.Println("lua error:", lerr.Value)
	}
}
