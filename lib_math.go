package luatogo

import (
	"math"
	"math/bits"
	"sync/atomic"
	"time"
)

type randState struct {
	s [4]uint64
}

func (r *randState) next() uint64 {
	s := &r.s
	state0, state1 := s[0], s[1]
	state2 := s[2] ^ state0
	state3 := s[3] ^ state1
	res := bits.RotateLeft64(state1*5, 7) * 9
	s[0] = state0 ^ state3
	s[1] = state1 ^ state2
	s[2] = state2 ^ (state1 << 17)
	s[3] = bits.RotateLeft64(state3, 45)
	return res
}

func (r *randState) seed(n1, n2 uint64) {
	r.s = [4]uint64{n1, 0xff, n2, 0}
	for i := 0; i < 16; i++ {
		r.next()
	}
}

func i2d(x uint64) float64 {
	return float64(x>>11) * (0.5 / float64(uint64(1)<<52))
}

func (r *randState) project(ran, n uint64) uint64 {
	lim := n
	for sh := uint(1); lim&(lim+1) != 0; sh *= 2 {
		lim |= lim >> sh
	}
	for {
		ran &= lim
		if ran <= n {
			return ran
		}
		ran = r.next()
	}
}

var seedCounter atomic.Uint64 // shared by all states

func randomSeed() uint64 {
	return uint64(time.Now().UnixNano()) ^ (seedCounter.Add(1) * 0x9E3779B97F4A7C15)
}

func (L *State) openMath() {
	rs := &randState{}
	rs.seed(randomSeed(), 0)
	lib := newLib(map[string]GoFunc{
		"abs": func(L *State, args []Value) ([]Value, error) {
			if i, ok := arg(args, 1).(int64); ok {
				if i < 0 {
					i = -i
				}
				return []Value{i}, nil
			}
			return []Value{math.Abs(L.CheckFloat(args, 1))}, nil
		},
		"sin":   mathF(math.Sin),
		"cos":   mathF(math.Cos),
		"tan":   mathF(math.Tan),
		"asin":  mathF(math.Asin),
		"acos":  mathF(math.Acos),
		"exp":   mathF(math.Exp),
		"sqrt":  mathF(math.Sqrt),
		"cosh":  mathF(math.Cosh),
		"sinh":  mathF(math.Sinh),
		"tanh":  mathF(math.Tanh),
		"log10": mathF(math.Log10),
		"atan": func(L *State, args []Value) ([]Value, error) {
			y := L.CheckFloat(args, 1)
			x := L.OptFloat(args, 2, 1)
			return []Value{math.Atan2(y, x)}, nil
		},
		"pow": func(L *State, args []Value) ([]Value, error) {
			return []Value{math.Pow(L.CheckFloat(args, 1), L.CheckFloat(args, 2))}, nil
		},
		"tointeger": func(L *State, args []Value) ([]Value, error) {
			v := arg(args, 1)
			switch x := v.(type) {
			case int64:
				return []Value{x}, nil
			case float64:
				if i, ok := floatToInt(x); ok {
					return []Value{i}, nil
				}
			case string:
				if i, ok := toInteger(x); ok {
					return []Value{i}, nil
				}
			}
			L.CheckAny(args, 1)
			return []Value{nil}, nil
		},
		"floor": func(L *State, args []Value) ([]Value, error) {
			v := L.CheckNumber(args, 1)
			if i, ok := v.(int64); ok {
				return []Value{i}, nil
			}
			return []Value{numInt(math.Floor(v.(float64)))}, nil
		},
		"ceil": func(L *State, args []Value) ([]Value, error) {
			v := L.CheckNumber(args, 1)
			if i, ok := v.(int64); ok {
				return []Value{i}, nil
			}
			return []Value{numInt(math.Ceil(v.(float64)))}, nil
		},
		"fmod": func(L *State, args []Value) ([]Value, error) {
			a, aok := arg(args, 1).(int64)
			b, bok := arg(args, 2).(int64)
			if aok && bok {
				if uint64(b)+1 <= 1 {
					if b == 0 {
						L.ArgError(2, "zero")
					}
					return []Value{int64(0)}, nil
				}
				return []Value{a % b}, nil
			}
			return []Value{math.Mod(L.CheckFloat(args, 1), L.CheckFloat(args, 2))}, nil
		},
		"modf": func(L *State, args []Value) ([]Value, error) {
			if i, ok := arg(args, 1).(int64); ok {
				return []Value{i, 0.0}, nil
			}
			n := L.CheckFloat(args, 1)
			var ip float64
			if n < 0 {
				ip = math.Ceil(n)
			} else {
				ip = math.Floor(n)
			}
			frac := 0.0
			if n != ip {
				frac = n - ip
			}
			return []Value{numInt(ip), frac}, nil
		},
		"ult": func(L *State, args []Value) ([]Value, error) {
			a := L.CheckInt(args, 1)
			b := L.CheckInt(args, 2)
			return []Value{uint64(a) < uint64(b)}, nil
		},
		"log": func(L *State, args []Value) ([]Value, error) {
			x := L.CheckFloat(args, 1)
			if arg(args, 2) == nil {
				return []Value{math.Log(x)}, nil
			}
			base := L.CheckFloat(args, 2)
			switch base {
			case 2:
				return []Value{math.Log2(x)}, nil
			case 10:
				return []Value{math.Log10(x)}, nil
			}
			return []Value{math.Log(x) / math.Log(base)}, nil
		},
		"deg": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.CheckFloat(args, 1) * (180.0 / math.Pi)}, nil
		},
		"rad": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.CheckFloat(args, 1) * (math.Pi / 180.0)}, nil
		},
		"frexp": func(L *State, args []Value) ([]Value, error) {
			f, e := math.Frexp(L.CheckFloat(args, 1))
			return []Value{f, int64(e)}, nil
		},
		"ldexp": func(L *State, args []Value) ([]Value, error) {
			x := L.CheckFloat(args, 1)
			e := L.CheckInt(args, 2)
			return []Value{math.Ldexp(x, int(e))}, nil
		},
		"min": func(L *State, args []Value) ([]Value, error) {
			if len(args) < 1 {
				L.ArgError(1, "value expected")
			}
			m := args[0]
			for i := 1; i < len(args); i++ {
				if L.lessThan(args[i], m, nil) {
					m = args[i]
				}
			}
			return []Value{m}, nil
		},
		"max": func(L *State, args []Value) ([]Value, error) {
			if len(args) < 1 {
				L.ArgError(1, "value expected")
			}
			m := args[0]
			for i := 1; i < len(args); i++ {
				if L.lessThan(m, args[i], nil) {
					m = args[i]
				}
			}
			return []Value{m}, nil
		},
		"type": func(L *State, args []Value) ([]Value, error) {
			switch arg(args, 1).(type) {
			case int64:
				return []Value{"integer"}, nil
			case float64:
				return []Value{"float"}, nil
			}
			L.CheckAny(args, 1)
			return []Value{nil}, nil
		},
		"random": func(L *State, args []Value) ([]Value, error) {
			rv := rs.next()
			var low, up int64
			switch len(args) {
			case 0:
				return []Value{i2d(rv)}, nil
			case 1:
				low = 1
				up = L.CheckInt(args, 1)
				if up == 0 {
					return []Value{int64(rv)}, nil
				}
			case 2:
				low = L.CheckInt(args, 1)
				up = L.CheckInt(args, 2)
			default:
				L.errorf("wrong number of arguments")
			}
			if low > up {
				L.ArgError(len(args), "interval is empty")
			}
			p := rs.project(rv, uint64(up)-uint64(low))
			return []Value{int64(p + uint64(low))}, nil
		},
		"randomseed": func(L *State, args []Value) ([]Value, error) {
			var n1, n2 uint64
			if len(args) == 0 {
				n1 = randomSeed()
				n2 = rs.next()
			} else {
				n1 = uint64(L.CheckInt(args, 1))
				n2 = uint64(L.OptInt(args, 2, 0))
			}
			rs.seed(n1, n2)
			return []Value{int64(n1), int64(n2)}, nil
		},
	})
	lib.RawSet("pi", math.Pi)
	lib.RawSet("huge", math.Inf(1))
	lib.RawSet("maxinteger", int64(math.MaxInt64))
	lib.RawSet("mininteger", int64(math.MinInt64))
	L.setLoaded("math", lib)
}

func mathF(f func(float64) float64) GoFunc {
	return func(L *State, args []Value) ([]Value, error) {
		return []Value{f(L.CheckFloat(args, 1))}, nil
	}
}

// numInt returns an integer if the float has an exact integer value that
// fits, else the float.
func numInt(f float64) Value {
	if i, ok := floatToInt(f); ok {
		return i
	}
	return f
}
