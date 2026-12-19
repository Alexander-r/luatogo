-- An enemy behaviour, loaded with require("ai.enemy") from the files
-- embedded in the program.
local physics = require("physics")
local audio = require("audio")

local Enemy = {}
Enemy.__index = Enemy

function Enemy.new(kind, x)
  return setmetatable({kind = kind, x = x, speed = 2}, Enemy)
end

function Enemy:update(dt, playerX)
  local dir = playerX > self.x and 1 or -1
  self.x = self.x + dir * self.speed * dt
  if physics.distance(self.x, playerX) < 1 then
    audio.play(self.kind .. "_growl.ogg")
  end
end

return Enemy
