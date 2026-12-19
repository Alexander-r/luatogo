local t = {}
for i = 1, 3000000 do t[i] = i end
local s = 0
for r = 1, 5 do for i = 1, #t do s = s + t[i] end end
local h = {}
for i = 1, 300000 do h["k" .. i] = i end
for r = 1, 5 do for k, v in pairs(h) do s = s + v end end
print(s)
