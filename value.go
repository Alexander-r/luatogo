package luatogo

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Alexander-r/luatogo/syntax"
)

// Value is a Lua value. Lua types map to Go types as follows:
//
//	nil      -> nil
//	boolean  -> bool
//	integer  -> int64
//	float    -> float64
//	string   -> string
//	table    -> *Table
//	function -> *Function
//	thread   -> *Coroutine
//	userdata -> *Userdata
type Value = any

// GoFunc is the signature of Go functions callable from Lua. args holds
// the arguments; the returned values are the results. A non-nil error is
// raised as a Lua error (an *Error keeps its Lua value).
type GoFunc func(L *State, args []Value) ([]Value, error)

// Function is a Lua function: either a Lua closure or a Go function.
type Function struct {
	code   *funcCode
	upvals []*cell
	gofn   GoFunc
	name   string // for Go functions
	eph    ephemerons
}

// IsGo reports whether the function is implemented in Go.
func (f *Function) IsGo() bool { return f.gofn != nil }

// Name returns the name given to a Go function, or the name of a Lua
// function's definition.
func (f *Function) Name() string {
	if f.gofn != nil {
		return f.name
	}
	return f.code.proto.Name
}

// NewFunction wraps a Go function as a Lua function value.
func NewFunction(name string, fn GoFunc) *Function {
	return &Function{gofn: fn, name: name}
}

// cell holds a local variable captured by a closure.
type cell struct {
	v Value
}

// Userdata is a Lua full userdata. Value holds arbitrary Go data.
type Userdata struct {
	Value    any
	meta     *Table
	userVals []Value
	eph      ephemerons
}

// Metatable returns the userdata's metatable.
func (u *Userdata) Metatable() *Table { return u.meta }

// SetMetatable sets the userdata's metatable.
func (u *Userdata) SetMetatable(m *Table) { u.meta = m }

// TypeName returns the Lua type name of v.
func TypeName(v Value) string {
	switch v.(type) {
	case nil:
		return "nil"
	case bool:
		return "boolean"
	case int64, float64:
		return "number"
	case string:
		return "string"
	case *Table:
		return "table"
	case *Function:
		return "function"
	case *Coroutine:
		return "thread"
	case *Userdata, *goProxy, LightUserdata:
		return "userdata"
	}
	return "userdata"
}

func floatToInt(f float64) (int64, bool) {
	if f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
		i := int64(f)
		if float64(i) == f {
			return i, true
		}
	}
	return 0, false
}

// toNumber converts v to a number (int64 or float64), including string
// coercion.
func toNumber(v Value) (Value, bool) {
	switch x := v.(type) {
	case int64, float64:
		return x, true
	case string:
		return syntax.StrToNumber(x)
	}
	return nil, false
}

// toFloat converts v to a float, including string coercion.
func toFloat(v Value) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case string:
		n, ok := syntax.StrToNumber(x)
		if !ok {
			return 0, false
		}
		return toFloat(n)
	}
	return 0, false
}

// toInteger converts v to an integer: floats must have an exact integer
// value; strings are converted.
func toInteger(v Value) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case float64:
		return floatToInt(x)
	case string:
		n, ok := syntax.StrToNumber(x)
		if !ok {
			return 0, false
		}
		return toInteger(n)
	}
	return 0, false
}

// fmtFloat formats a float like Lua's "%.14g", adding ".0" to integral
// values.
func fmtFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case math.IsNaN(f):
		if math.Signbit(f) {
			return "-nan"
		}
		return "nan"
	}
	s := strconv.FormatFloat(f, 'g', 15, 64)
	if v, err := strconv.ParseFloat(s, 64); err != nil || v != f {
		s = strconv.FormatFloat(f, 'g', 17, 64)
	}
	if strings.ContainsAny(s, ".eEn") {
		return fixExponent(s)
	}
	return s + ".0"
}

// fixExponent makes Go's exponent format match C's (at least 2 digits).
func fixExponent(s string) string {
	i := strings.IndexAny(s, "eE")
	if i < 0 {
		return s
	}
	exp := s[i+2:]
	if len(exp) < 2 {
		return s[:i+2] + "0" + exp
	}
	return s
}

// toStringCoerce converts numbers and strings to strings (as done by
// concatenation and the string library).
func toStringCoerce(v Value) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return fmtFloat(x), true
	}
	return "", false
}

// truthy reports whether v is considered true in a condition.
func truthy(v Value) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	}
	return true
}

// rawEqual compares two values without metamethods.
func rawEqual(a, b Value) bool {
	switch x := a.(type) {
	case int64:
		switch y := b.(type) {
		case int64:
			return x == y
		case float64:
			return float64(x) == y && floatEqInt(y, x)
		}
		return false
	case float64:
		switch y := b.(type) {
		case float64:
			return x == y
		case int64:
			return float64(y) == x && floatEqInt(x, y)
		}
		return false
	}
	return a == b
}

func floatEqInt(f float64, i int64) bool {
	j, ok := floatToInt(f)
	return ok && j == i
}

func ptrString(v any) string {
	return fmt.Sprintf("%p", v)
}
