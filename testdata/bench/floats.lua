local x, y = 0.0, 0.0
for i = 1, 10000000 do x = x + i * 0.5; y = y * 0.999 + x * 0.001 end
print(x, y)
