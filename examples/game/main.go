// Game shows luatogo as a game's scripting engine: entity behaviours written
// in Lua run every frame on live Go objects, a scripted sequence runs as a
// coroutine across frames, and a behaviour is replaced while the game runs.
package main

import (
	"fmt"

	"github.com/Alexander-r/luatogo"
)

// Entity is game state owned by Go; scripts change it directly.
type Entity struct {
	Name     string
	Kind     string
	X        float64
	Cooldown float64
}

const scripts = `
-- Behaviours: called every frame with a live Entity and the time step.
behaviors = {}

function behaviors.slime(e, dt)
  e.X = e.X + 2 * dt              -- crawls right
end

function behaviors.turret(e, dt)
  e.Cooldown = e.Cooldown - dt
  if e.Cooldown <= 0 then
    shoot(e.Name)                 -- a Go function
    e.Cooldown = 1.0
  end
end

-- A scripted sequence: it waits between lines without blocking the game,
-- because it runs as a coroutine that the game resumes every frame.
function wait(seconds)
  coroutine.yield(seconds + 0.0)
end

function intro()
  say("Welcome, hero!")
  wait(1.0)
  say("The slimes are coming...")
  wait(1.5)
  say("Good luck.")
end
`

// A new slime behaviour, loaded while the game runs (as a modder's
// change would be).
const reload = `
function behaviors.slime(e, dt)
  e.X = e.X - 1 * dt              -- now crawls back
end
`

func main() {
	L := luatogo.New()
	now := 0.0 // game time in seconds

	L.Register("say", func(text string) { fmt.Printf("[%.1fs] %s\n", now, text) })
	L.Register("shoot", func(name string) { fmt.Printf("[%.1fs] %s shoots\n", now, name) })

	if _, err := L.DoString(scripts); err != nil {
		fmt.Println("error:", err)
		return
	}

	entities := []*Entity{
		{Name: "slime-1", Kind: "slime"},
		{Name: "turret-1", Kind: "turret", Cooldown: 0.5},
	}
	// Live views of the entities, made once and passed to Lua every frame.
	views := make([]luatogo.Value, len(entities))
	for i, e := range entities {
		views[i] = L.Proxy(e)
	}
	// Look the behaviours up once; look them up again after a reload.
	behaviors := map[string]*luatogo.Function{}
	lookup := func() {
		for _, kind := range []string{"slime", "turret"} {
			behaviors[kind], _ = L.GetFunction("behaviors." + kind)
		}
	}
	lookup()

	intro, _ := L.GetFunction("intro")
	sequence := L.NewCoroutine(intro)
	resumeAt := 0.0

	const dt = 0.5
	for frame := 0; frame < 8; frame++ {
		now = float64(frame) * dt

		if frame == 5 {
			if _, err := L.DoString(reload); err != nil {
				fmt.Println("error:", err)
				return
			}
			lookup()
			fmt.Printf("[%.1fs] (slime behaviour reloaded)\n", now)
		}

		// Run the scripted sequence when its wait is over.
		if sequence.Status() == "suspended" && now >= resumeAt {
			rets, ok := L.Resume(sequence)
			if !ok {
				fmt.Println("sequence error:", rets[0])
			} else if sequence.Status() == "suspended" {
				resumeAt = now + rets[0].(float64)
			}
		}

		// Update every entity with its behaviour.
		for i, e := range entities {
			if _, err := L.PCall(behaviors[e.Kind], views[i], dt); err != nil {
				fmt.Println("behaviour error:", err)
			}
		}
	}

	for _, e := range entities {
		fmt.Printf("%s at x=%.1f\n", e.Name, e.X)
	}
}
