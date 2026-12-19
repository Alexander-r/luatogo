local parts = {}
for i = 1, 300000 do parts[#parts+1] = string.format("%d:%s", i, tostring(i*1.5)) end
local s = table.concat(parts, ",")
local n = 0
for w in s:gmatch("%d+:") do n = n + 1 end
local r = s:gsub("%d", "x")
print(n, #r)
