package luatogo

import "strings"

const (
	maxUnicode = 0x10FFFF
	maxUTF     = 0x7FFFFFFF
	msgInvalid = "invalid UTF-8 code"
)

func iscont(c byte) bool { return c&0xC0 == 0x80 }

func byteAt(s string, i int) byte {
	if i >= 0 && i < len(s) {
		return s[i]
	}
	return 0
}

// utf8Decode decodes one sequence at s[i:]; it returns the next index or
// -1 if invalid.
func utf8Decode(s string, i int, strict bool) (int, uint32) {
	limits := [...]uint32{^uint32(0), 0x80, 0x800, 0x10000, 0x200000, 0x4000000}
	c := uint32(byteAt(s, i))
	var res uint32
	if c < 0x80 {
		res = c
	} else if c >= 0xfe {
		return -1, 0
	} else {
		count := 0
		for ; c&0x40 != 0; c <<= 1 {
			count++
			cc := byteAt(s, i+count)
			if !iscont(cc) {
				return -1, 0
			}
			res = res<<6 | uint32(cc&0x3F)
		}
		res |= (c & 0x7F) << (uint(count) * 5)
		if res > maxUTF || res < limits[count] {
			return -1, 0
		}
		i += count
	}
	if strict && (res > maxUnicode || (res >= 0xD800 && res <= 0xDFFF)) {
		return -1, 0
	}
	return i + 1, res
}

func uPosRelat(pos int64, l int) int64 {
	if pos >= 0 {
		return pos
	}
	if uint64(-pos) > uint64(l) {
		return 0
	}
	return int64(l) + pos + 1
}

func (L *State) openUTF8() {
	lib := newLib(map[string]GoFunc{
		"offset": func(L *State, args []Value) ([]Value, error) {
			s := L.CheckString(args, 1)
			n := L.CheckInt(args, 2)
			def := int64(1)
			if n < 0 {
				def = int64(len(s)) + 1
			}
			posi := uPosRelat(L.OptInt(args, 3, def), len(s))
			if !(1 <= posi && posi-1 <= int64(len(s))) {
				L.ArgError(3, "position out of bounds")
			}
			p := int(posi - 1)
			if n == 0 {
				for p > 0 && iscont(byteAt(s, p)) {
					p--
				}
			} else {
				if iscont(byteAt(s, p)) {
					L.errorf("initial position is a continuation byte")
				}
				if n < 0 {
					for n < 0 && p > 0 {
						for {
							p--
							if !(p > 0 && iscont(byteAt(s, p))) {
								break
							}
						}
						n++
					}
				} else {
					n--
					for n > 0 && p < len(s) {
						for {
							p++
							if !iscont(byteAt(s, p)) {
								break
							}
						}
						n--
					}
				}
			}
			if n != 0 {
				return []Value{nil}, nil
			}
			start := int64(p + 1)
			if byteAt(s, p)&0x80 != 0 {
				if iscont(byteAt(s, p)) {
					L.errorf("initial position is a continuation byte")
				}
				for iscont(byteAt(s, p+1)) {
					p++
				}
			}
			return []Value{start, int64(p + 1)}, nil
		},
		"codepoint": func(L *State, args []Value) ([]Value, error) {
			s := L.CheckString(args, 1)
			posi := uPosRelat(L.OptInt(args, 2, 1), len(s))
			pose := uPosRelat(L.OptInt(args, 3, posi), len(s))
			lax := truthy(arg(args, 4))
			if posi < 1 {
				L.ArgError(2, "out of bounds")
			}
			if pose > int64(len(s)) {
				L.ArgError(3, "out of bounds")
			}
			if posi > pose {
				return nil, nil
			}
			var out []Value
			for i := int(posi - 1); i < int(pose); {
				next, code := utf8Decode(s, i, !lax)
				if next < 0 {
					L.errorf(msgInvalid)
				}
				out = append(out, int64(code))
				i = next
			}
			return out, nil
		},
		"char": func(L *State, args []Value) ([]Value, error) {
			var b strings.Builder
			for i := range args {
				c := L.CheckInt(args, i+1)
				if uint64(c) > maxUTF {
					L.ArgError(i+1, "value out of range")
				}
				b.WriteString(utf8Esc(uint32(c)))
			}
			return []Value{b.String()}, nil
		},
		"len": func(L *State, args []Value) ([]Value, error) {
			s := L.CheckString(args, 1)
			posi := uPosRelat(L.OptInt(args, 2, 1), len(s))
			posj := uPosRelat(L.OptInt(args, 3, -1), len(s))
			lax := truthy(arg(args, 4))
			if !(1 <= posi && posi-1 <= int64(len(s))) {
				L.ArgError(2, "initial position out of bounds")
			}
			posi--
			posj--
			if !(posj < int64(len(s))) {
				L.ArgError(3, "final position out of bounds")
			}
			n := int64(0)
			for posi <= posj {
				next, _ := utf8Decode(s, int(posi), !lax)
				if next < 0 {
					return []Value{nil, posi + 1}, nil
				}
				posi = int64(next)
				n++
			}
			return []Value{n}, nil
		},
		"codes": func(L *State, args []Value) ([]Value, error) {
			lax := truthy(arg(args, 2))
			s := L.CheckString(args, 1)
			if iscont(byteAt(s, 0)) {
				L.ArgError(1, msgInvalid)
			}
			strict := !lax
			iter := NewFunction("for iterator", func(L *State, args []Value) ([]Value, error) {
				s := L.CheckString(args, 1)
				n, _ := toInteger(arg(args, 2))
				un := uint64(n)
				if un < uint64(len(s)) {
					for iscont(byteAt(s, int(un))) {
						un++
					}
				}
				if un >= uint64(len(s)) {
					return nil, nil
				}
				next, code := utf8Decode(s, int(un), strict)
				if next < 0 || iscont(byteAt(s, next)) {
					L.errorf(msgInvalid)
				}
				return []Value{int64(un + 1), int64(code)}, nil
			})
			return []Value{iter, s, int64(0)}, nil
		},
	})
	lib.RawSet("charpattern", "[\x00-\x7F\xC2-\xFD][\x80-\xBF]*")
	L.setLoaded("utf8", lib)
}

// utf8Esc is shared with the lexer.
func utf8Esc(x uint32) string {
	if x < 0x80 {
		return string([]byte{byte(x)})
	}
	var buf [8]byte
	n := 1
	mfb := uint32(0x3f)
	for {
		buf[8-n] = byte(0x80 | (x & 0x3f))
		n++
		x >>= 6
		mfb >>= 1
		if x <= mfb {
			break
		}
	}
	buf[8-n] = byte((^mfb << 1) | x)
	return string(buf[8-n:])
}
