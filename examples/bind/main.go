// Bind shares Go variables with Lua: a script reads and changes a Go
// struct directly, with no copying, and Go sees the changes immediately.
// Methods of the struct can be called from Lua, and L.Proxy passes a live
// Go object to a Lua function.
package main

import (
	"fmt"

	"github.com/Alexander-r/luatogo"
)

type Vec struct{ X, Y float64 }

type Player struct {
	Name      string
	HP        int
	Pos       Vec
	Inventory []string
	Gold      int    `lua:"coins"` // renamed in Lua
	Password  string `lua:"-"`     // hidden from Lua
}

// Exported methods can be called from Lua as player:Heal(5).
func (p *Player) Heal(n int) int {
	p.HP += n
	return p.HP
}

type Enemy struct {
	Kind string
	HP   int
}

func main() {
	L := luatogo.New()

	player := &Player{Name: "hero", HP: 20, Pos: Vec{1, 2}, Gold: 10, Password: "secret"}
	difficulty := 2

	// Bind gives Lua live access to the Go values.
	L.Bind("player", player)
	L.Bind("settings.difficulty", &difficulty)

	_, err := L.DoString(`
		player.HP = player.HP - 5 * settings.difficulty   -- writes the Go field
		player.Pos.X = player.Pos.X + 0.5                  -- nested structs are live
		player.Inventory[#player.Inventory + 1] = "sword"  -- appends to the Go slice
		player.coins = player.coins + 25                   -- the field tagged lua:"coins"
		print("after heal:", player:Heal(3))
		print("password visible:", player.Password ~= nil)
		settings.difficulty = 3                            -- writes the Go int

		-- an event handler that Go calls with live objects
		function onHit(target, damage)
			target.HP = target.HP - damage
			return target.HP <= 0
		end
	`)
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	// Go sees every change made by Lua.
	fmt.Printf("player: HP=%d Pos=%v Inventory=%v Gold=%d\n", player.HP, player.Pos, player.Inventory, player.Gold)
	fmt.Println("difficulty:", difficulty)

	// Changes made by Go are visible to Lua too.
	player.Name = "hero of the forest"
	rets, _ := L.DoString(`return player.Name`)
	fmt.Println("Lua sees name:", rets[0])

	// L.Proxy passes a live view of a Go value; plain arguments are copied.
	orc := &Enemy{Kind: "orc", HP: 12}
	for i := 0; i < 3; i++ {
		rets, err := L.Call("onHit", L.Proxy(orc), 5)
		if err != nil {
			fmt.Println("error:", err)
			return
		}
		fmt.Printf("hit %d: orc HP=%d dead=%v\n", i+1, orc.HP, rets[0])
	}
}
