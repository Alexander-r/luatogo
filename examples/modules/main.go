// Modules provides modules that scripts load with require: a module built
// from a map of Go values, one from the methods of a Go object, one built
// only when first required, and Lua scripts embedded in the program.
package main

import (
	"embed"
	"fmt"
	"math"

	"github.com/Alexander-r/luatogo"
)

//go:embed scripts
var scripts embed.FS

type AudioSystem struct{ played []string }

// Exported methods become module functions with lowercase names:
// Play -> audio.play, StopAll -> audio.stopAll.
func (a *AudioSystem) Play(sound string) { a.played = append(a.played, sound) }
func (a *AudioSystem) StopAll()          { a.played = nil }

func main() {
	L := luatogo.New()

	// A module from a map: functions are wrapped, pointers stay live,
	// other values are copied.
	gravity := 9.81
	L.RegisterModule("physics", map[string]any{
		"distance": func(a, b float64) float64 { return math.Abs(a - b) },
		"gravity":  &gravity,
		"VERSION":  "2.1",
	})

	// A module from the methods of a Go object.
	audio := &AudioSystem{}
	L.RegisterModule("audio", luatogo.MethodsOf(audio))

	// A module built only when a script first requires it.
	L.Preload("navmesh", func(L *luatogo.State) (luatogo.Value, error) {
		fmt.Println("(building the navmesh)")
		return luatogo.ModuleOf(L, map[string]any{
			"nodes": func() int { return 128 },
		})
	})

	// Lua modules from the embedded files: require("ai.enemy") loads
	// scripts/ai/enemy.lua, require("ai") loads scripts/ai/init.lua.
	L.AddScriptSource(scripts, "scripts/?.lua;scripts/?/init.lua")

	_, err := L.DoString(`
		local physics = require("physics")
		print("physics", physics.VERSION, "gravity", physics.gravity)
		physics.gravity = 1.62           -- the moon: changes the Go variable

		local Enemy = require("ai.enemy")
		print("ai version", require("ai").version)
		local orc = Enemy.new("orc", 0)
		for frame = 1, 5 do
			orc:update(0.1, 1.5)
		end
		print(string.format("orc at %.1f", orc.x))

		print("navmesh not built yet")
		print("nodes", require("navmesh").nodes())
		print("same module", require("navmesh") == require("navmesh"))
	`)
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("gravity in Go:", gravity)
	fmt.Println("sounds played:", audio.played)
}
