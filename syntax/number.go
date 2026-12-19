package syntax

import (
	"math"
	"strconv"
)

// IsSpace reports whether c is a space character as defined by C's isspace.
func IsSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexValue(c byte) int {
	switch {
	case isDigit(c):
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isAlnum(c byte) bool { return isAlpha(c) || isDigit(c) }

// StrToInt converts a string to an integer following Lua rules: optional
// surrounding spaces, optional minus sign, decimal or hexadecimal digits.
// Hexadecimal numerals wrap around on overflow; decimal numerals that
// overflow are rejected (so they can be read as floats).
func StrToInt(s string) (int64, bool) {
	i := 0
	for i < len(s) && IsSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	var a uint64
	empty := true
	if i+1 < len(s) && s[i] == '0' && (s[i+1] == 'x' || s[i+1] == 'X') {
		i += 2
		for i < len(s) && isHex(s[i]) {
			a = a*16 + uint64(hexValue(s[i]))
			empty = false
			i++
		}
	} else {
		const maxBy10 = uint64(math.MaxInt64 / 10)
		const maxLast = uint64(math.MaxInt64 % 10)
		for i < len(s) && isDigit(s[i]) {
			d := uint64(s[i] - '0')
			if a >= maxBy10 && (a > maxBy10 || d > maxLast+boolToU(neg)) {
				return 0, false // overflow
			}
			a = a*10 + d
			empty = false
			i++
		}
	}
	for i < len(s) && IsSpace(s[i]) {
		i++
	}
	if empty || i != len(s) {
		return 0, false
	}
	if neg {
		return int64(0 - a), true
	}
	return int64(a), true
}

func boolToU(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// StrToFloat converts a string to a float following Lua rules (decimal or
// hexadecimal, with optional exponent). "inf" and "nan" are rejected.
func StrToFloat(s string) (float64, bool) {
	i, j := 0, len(s)
	for i < j && IsSpace(s[i]) {
		i++
	}
	for j > i && IsSpace(s[j-1]) {
		j--
	}
	s = s[i:j]
	if s == "" {
		return 0, false
	}
	neg := false
	body := s
	if body[0] == '-' || body[0] == '+' {
		neg = body[0] == '-'
		body = body[1:]
	}
	if len(body) > 1 && body[0] == '0' && (body[1] == 'x' || body[1] == 'X') {
		f, ok := hexFloat(body[2:])
		if !ok {
			return 0, false
		}
		if neg {
			f = -f
		}
		return f, true
	}
	// validate decimal syntax: digits [. digits] [(e|E) [+-] digits]
	k := 0
	nd := 0
	for k < len(body) && isDigit(body[k]) {
		k++
		nd++
	}
	if k < len(body) && body[k] == '.' {
		k++
		for k < len(body) && isDigit(body[k]) {
			k++
			nd++
		}
	}
	if nd == 0 {
		return 0, false
	}
	if k < len(body) && (body[k] == 'e' || body[k] == 'E') {
		k++
		if k < len(body) && (body[k] == '+' || body[k] == '-') {
			k++
		}
		ne := 0
		for k < len(body) && isDigit(body[k]) {
			k++
			ne++
		}
		if ne == 0 {
			return 0, false
		}
	}
	if k != len(body) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f, true
		}
		return 0, false
	}
	return f, true
}

// hexFloat parses the part of a hexadecimal numeral after "0x".
func hexFloat(s string) (float64, bool) {
	var mant uint64
	exp := 0 // binary exponent adjustment
	any := false
	sigdig := 0
	i := 0
	seenDot := false
	for ; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if seenDot {
				return 0, false
			}
			seenDot = true
			continue
		}
		if !isHex(c) {
			break
		}
		any = true
		if sigdig == 0 && c == '0' {
			if seenDot {
				exp -= 4
			}
			continue
		}
		if sigdig < 15 {
			mant = mant*16 + uint64(hexValue(c))
			sigdig++
			if seenDot {
				exp -= 4
			}
		} else if !seenDot {
			exp += 4 // too many digits; ignore but count
		}
	}
	if !any {
		return 0, false
	}
	if i < len(s) && (s[i] == 'p' || s[i] == 'P') {
		i++
		eneg := false
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			eneg = s[i] == '-'
			i++
		}
		if i >= len(s) || !isDigit(s[i]) {
			return 0, false
		}
		e := 0
		for i < len(s) && isDigit(s[i]) {
			if e < 100000 {
				e = e*10 + int(s[i]-'0')
			}
			i++
		}
		if eneg {
			e = -e
		}
		exp += e
	}
	if i != len(s) {
		return 0, false
	}
	return math.Ldexp(float64(mant), exp), true
}

// StrToNumber converts a string to a Lua number. It returns either an int64
// or a float64 in the interface, and false if the string is not a numeral.
func StrToNumber(s string) (any, bool) {
	if i, ok := StrToInt(s); ok {
		return i, true
	}
	if f, ok := StrToFloat(s); ok {
		return f, true
	}
	return nil, false
}
