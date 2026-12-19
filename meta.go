package luatogo

import (
	"fmt"
	"math"
	"strings"
)

// opInfo carries compile-time information used in runtime error messages.
type opInfo struct {
	line int
	d1   string // description of first operand, e.g. "local 'x'"
	d2   string // description of second operand
}

const maxTagLoop = 2000

// runError raises a runtime error. If info is given, the position of the
// current Lua function is set to info.line. The message gets position
// information only when the current function is a Lua function.
func (L *State) runError(info *opInfo, format string, args ...any) {
	ci := L.cur.ci
	if info != nil && ci != nil {
		ci.line = info.line
	}
	msg := fmt.Sprintf(format, args...)
	panic(&Error{Value: L.where(0) + msg})
}

func varInfo(d string) string {
	if d == "" {
		return ""
	}
	return " (" + d + ")"
}

func (L *State) typeError(v Value, op string, desc string, info *opInfo) {
	L.runError(info, "attempt to %s a %s value%s", op, L.typeNameMeta(v), varInfo(desc))
}

// getMeta returns the metatable of any value.
func (L *State) getMeta(v Value) *Table {
	switch x := v.(type) {
	case *Table:
		return x.meta
	case *Userdata:
		return x.meta
	case string:
		return L.stringMeta
	case *goProxy:
		return L.proxyMeta(x)
	case nil:
		return L.typeMeta["nil"]
	case bool:
		return L.typeMeta["boolean"]
	case int64, float64:
		return L.typeMeta["number"]
	case *Function:
		return L.typeMeta["function"]
	case *Coroutine:
		return L.typeMeta["thread"]
	}
	return nil
}

// metafield returns the metamethod event of v, or nil.
func (L *State) metafield(v Value, event string) Value {
	mt := L.getMeta(v)
	if mt == nil {
		return nil
	}
	return mt.GetStr(event)
}

// call1 calls f and returns its first result.
var metaSites = map[string]*callSite{}

func metaSite(ev string) *callSite {
	if s, ok := metaSites[ev]; ok {
		return s
	}
	return &callSite{name: strings.TrimPrefix(ev, "__"), namewhat: "metamethod"}
}

func init() {
	for _, ev := range []string{"__index", "__newindex", "__add", "__sub", "__mul", "__mod",
		"__pow", "__div", "__idiv", "__band", "__bor", "__bxor", "__shl", "__shr",
		"__concat", "__unm", "__bnot", "__eq", "__lt", "__le", "__len", "__call", "__close"} {
		metaSites[ev] = &callSite{name: ev[2:], namewhat: "metamethod"}
	}
}

// callMeta calls metamethod tm (for event ev) and returns its first result.
func (L *State) callMeta(tm Value, ev string, args ...Value) Value {
	th := L.cur
	th.cdepth++
	if th.cdepth >= maxCCalls {
		th.cStackOverflow()
	}
	r := th.call(tm, args, metaSite(ev))
	th.cdepth--
	if len(r) == 0 {
		return nil
	}
	return r[0]
}

func (L *State) call1(f Value, args ...Value) Value {
	th := L.cur
	th.cdepth++
	if th.cdepth >= maxCCalls {
		th.cStackOverflow()
	}
	r := th.call(f, args, nil)
	th.cdepth--
	if len(r) == 0 {
		return nil
	}
	return r[0]
}

// getStrChain looks up a string key in t following __index tables (the
// usual way objects find their methods). ok is false when an __index
// function is reached; the caller then uses the general index.
func getStrChain(t *Table, k string) (Value, bool) {
	for i := 0; i < maxTagLoop; i++ {
		if v := t.GetStr(k); v != nil {
			return v, true
		}
		mt := t.meta
		if mt == nil {
			return nil, true
		}
		h := mt.GetStr("__index")
		if h == nil {
			return nil, true
		}
		ht, ok := h.(*Table)
		if !ok {
			return nil, false
		}
		t = ht
	}
	return nil, false
}

// indexStr is index for a string key, with the fast path for chains of
// __index tables (including methods of strings). kv is k as a Value
// (prepared by the caller, as converting a string to a Value allocates).
func (L *State) indexStr(o Value, k string, kv Value, info *opInfo) Value {
	switch x := o.(type) {
	case *Table:
		if v, ok := getStrChain(x, k); ok {
			return v
		}
	case string:
		if mt := L.stringMeta; mt != nil {
			if ht, ok := mt.GetStr("__index").(*Table); ok {
				if v, ok := getStrChain(ht, k); ok {
					return v
				}
			}
		}
	}
	return L.index(o, kv, info)
}

// Index returns o[k], invoking metamethods.
//
// Index, SetIndex, Arith, Equal, LessThan, Len, ToString and CallValue are
// meant for Go functions called by Lua: they raise Lua errors as panics,
// which the calling script receives. Go code outside such a function should
// use calls that return an error (PCall, Set...) instead.
func (L *State) Index(o, k Value) Value { return L.index(o, k, nil) }

func (L *State) index(o, k Value, info *opInfo) Value {
	if p, ok := o.(*goProxy); ok {
		return L.proxyIndex(p, k)
	}
	for loop := 0; loop < maxTagLoop; loop++ {
		var tm Value
		if t, ok := o.(*Table); ok {
			v := t.RawGet(k)
			if v != nil || t.meta == nil {
				return v
			}
			tm = t.meta.GetStr("__index")
			if tm == nil {
				return nil
			}
		} else {
			tm = L.metafield(o, "__index")
			if tm == nil {
				d := ""
				if info != nil && loop == 0 {
					d = info.d1
				}
				if info != nil && loop == 0 && d == "" && info.d2 != "" {
					L.typeError(o, "index", info.d2, info)
				}
				L.typeError(o, "index", d, info)
			}
		}
		if f, ok := tm.(*Function); ok {
			return L.callMeta(f, "__index", o, k)
		}
		o = tm
	}
	L.runError(info, "'__index' chain too long; possible loop")
	return nil
}

// SetIndex performs o[k] = v, invoking metamethods. Like Index, it raises
// Lua errors as panics.
func (L *State) SetIndex(o, k, v Value) { L.setIndex(o, k, v, nil) }

func (L *State) setIndex(o, k, v Value, info *opInfo) {
	if p, ok := o.(*goProxy); ok {
		L.proxySetIndex(p, k, v)
		return
	}
	for loop := 0; loop < maxTagLoop; loop++ {
		var tm Value
		if t, ok := o.(*Table); ok {
			if t.meta == nil {
				L.rawSetChecked(t, k, v, info)
				return
			}
			old := t.RawGet(k)
			if old != nil {
				L.rawSetChecked(t, k, v, info)
				return
			}
			tm = t.meta.GetStr("__newindex")
			if tm == nil {
				L.rawSetChecked(t, k, v, info)
				return
			}
		} else {
			tm = L.metafield(o, "__newindex")
			if tm == nil {
				d := ""
				if info != nil && loop == 0 {
					d = info.d1
				}
				L.typeError(o, "index", d, info)
			}
		}
		if f, ok := tm.(*Function); ok {
			th := L.cur
			th.cdepth++
			if th.cdepth >= maxCCalls {
				th.cStackOverflow()
			}
			th.call(f, []Value{o, k, v}, metaSite("__newindex"))
			th.cdepth--
			return
		}
		o = tm
	}
	L.runError(info, "'__newindex' chain too long; possible loop")
}

// Stores for compiled assignments: t[k] = v with Lua's rules, but writing
// directly when __newindex cannot apply. That is when the table has no
// metatable, when the key is already present (__newindex is only consulted
// for absent keys), or when the metatable has no __newindex: the usual case
// for objects whose metatable is their class.

// storeStr is t[str] = v for a constant string key; kv is str as a Value.
func (L *State) storeStr(o Value, str string, kv Value, v Value, info *opInfo) {
	if t, ok := o.(*Table); ok {
		if t.meta == nil {
			t.setHash(kv, v)
			return
		}
		if t.weak == 0 && v != nil {
			if p := t.findStr(str); p >= 0 && t.entries[p].val != nil {
				t.entries[p].val = v
				return
			}
		}
		if t.meta.GetStr("__newindex") == nil {
			t.setHash(kv, v)
			return
		}
	}
	L.setIndex(o, kv, v, info)
}

// storeInt is t[i] = v for an integer key.
func (L *State) storeInt(o Value, i int64, v Value, info *opInfo) {
	if t, ok := o.(*Table); ok {
		if t.meta == nil || t.GetInt(i) != nil || t.meta.GetStr("__newindex") == nil {
			t.SetInt(i, v)
			return
		}
	}
	L.setIndex(o, boxInt(i), v, info)
}

// store is t[k] = v for any key.
func (L *State) store(o, k, v Value, info *opInfo) {
	switch key := k.(type) {
	case int64:
		L.storeInt(o, key, v, info)
		return
	case string:
		L.storeStr(o, key, k, v, info)
		return
	}
	L.setIndex(o, k, v, info)
}

func (L *State) rawSetChecked(t *Table, k, v Value, info *opInfo) {
	switch key := k.(type) {
	case nil:
		L.runError(info, "table index is nil")
	case float64:
		if math.IsNaN(key) {
			L.runError(info, "table index is NaN")
		}
	}
	t.RawSet(k, v)
}

// ---------------------------------------------------------------------
// Arithmetic

var arithEvents = [...]string{
	"__add", "__sub", "__mul", "__mod", "__pow", "__div", "__idiv",
	"__band", "__bor", "__bxor", "__shl", "__shr", "__concat",
}

const (
	opAdd = iota
	opSub
	opMul
	opMod
	opPow
	opDiv
	opIDiv
	opBAnd
	opBOr
	opBXor
	opShl
	opShr
	opConcat
	opUnm  = 100
	opBNot = 101
)

func isBitOp(op int) bool { return op >= opBAnd && op <= opShr || op == opBNot }

// Arith performs a binary arithmetic operation, as the Lua operators do.
// op is one of "+", "-", "*", "%", "^", "/", "//", "&", "|", "~", "<<", ">>".
// Like Index, it raises Lua errors as panics.
func (L *State) Arith(op string, a, b Value) Value {
	ops := map[string]int{"+": opAdd, "-": opSub, "*": opMul, "%": opMod, "^": opPow,
		"/": opDiv, "//": opIDiv, "&": opBAnd, "|": opBOr, "~": opBXor, "<<": opShl, ">>": opShr}
	o, ok := ops[op]
	if !ok {
		panic("luatogo: unknown operator " + op)
	}
	return L.arith(o, a, b, nil)
}

func shiftLeft(x, y int64) int64 {
	if y <= -64 || y >= 64 {
		return 0
	}
	if y >= 0 {
		return int64(uint64(x) << uint(y))
	}
	return int64(uint64(x) >> uint(-y))
}

func intMod(a, b int64) int64 {
	m := a % b
	if m != 0 && (m^b) < 0 {
		m += b
	}
	return m
}

func intIDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a ^ b) < 0) {
		q--
	}
	return q
}

func floatMod(a, b float64) float64 {
	var m float64
	if math.IsInf(b, 0) && !math.IsInf(a, 0) && !math.IsNaN(a) {
		m = a
	} else {
		m = math.Mod(a, b)
	}
	if (m > 0 && b < 0) || (m < 0 && b > 0) {
		m += b
	}
	return m
}

// arithInt computes integer operations (both operands int64).
func (L *State) arithInt(op int, x, y int64, info *opInfo) Value {
	switch op {
	case opAdd:
		return x + y
	case opSub:
		return x - y
	case opMul:
		return x * y
	case opMod:
		if y == 0 {
			L.runError(info, "attempt to perform 'n%%0'")
		}
		return intMod(x, y)
	case opIDiv:
		if y == 0 {
			L.runError(info, "attempt to divide by zero")
		}
		return intIDiv(x, y)
	case opPow:
		return math.Pow(float64(x), float64(y))
	case opDiv:
		return float64(x) / float64(y)
	case opBAnd:
		return x & y
	case opBOr:
		return x | y
	case opBXor:
		return x ^ y
	case opShl:
		return shiftLeft(x, y)
	case opShr:
		if y == math.MinInt64 {
			return int64(0)
		}
		return shiftLeft(x, -y)
	}
	return nil
}

func arithFloat(op int, x, y float64) Value {
	switch op {
	case opAdd:
		return x + y
	case opSub:
		return x - y
	case opMul:
		return x * y
	case opMod:
		return floatMod(x, y)
	case opIDiv:
		return math.Floor(x / y)
	case opPow:
		if y == 2 {
			return x * x
		}
		if y == 0.5 {
			return math.Sqrt(x)
		}
		return math.Pow(x, y)
	case opDiv:
		return x / y
	}
	return nil
}

// rawArith performs arithmetic on numbers (no strings, no metamethods).
// ok is false if the operands are not suitable.
func (L *State) rawArith(op int, a, b Value, info *opInfo) (Value, bool) {
	if isBitOp(op) {
		x, ok1 := toIntStrict(a)
		y, ok2 := toIntStrict(b)
		if ok1 && ok2 {
			return L.arithInt(op, x, y, info), true
		}
		return nil, false
	}
	switch x := a.(type) {
	case int64:
		switch y := b.(type) {
		case int64:
			return L.arithInt(op, x, y, info), true
		case float64:
			return arithFloat(op, float64(x), y), true
		}
	case float64:
		switch y := b.(type) {
		case int64:
			return arithFloat(op, x, float64(y)), true
		case float64:
			return arithFloat(op, x, y), true
		}
	}
	return nil, false
}

// toIntStrict converts numbers (not strings) to integers.
func toIntStrict(v Value) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case float64:
		return floatToInt(x)
	}
	return 0, false
}

func isNumber(v Value) bool {
	switch v.(type) {
	case int64, float64:
		return true
	}
	return false
}

func (L *State) arith(op int, a, b Value, info *opInfo) Value {
	if r, ok := L.rawArith(op, a, b, info); ok {
		return r
	}
	return L.arithMeta(op, a, b, info)
}

func (L *State) arithMeta(op int, a, b Value, info *opInfo) Value {
	var ev string
	switch op {
	case opUnm:
		ev = "__unm"
	case opBNot:
		ev = "__bnot"
	default:
		ev = arithEvents[op]
	}
	tm := L.metafield(a, ev)
	if tm == nil {
		tm = L.metafield(b, ev)
	}
	if tm != nil {
		return L.callMeta(tm, ev, a, b)
	}
	d1, d2 := "", ""
	if info != nil {
		d1, d2 = info.d1, info.d2
	}
	if op == opUnm || op == opBNot {
		d2 = d1
	}
	if isBitOp(op) {
		if isNumber(a) && isNumber(b) {
			if _, ok := toIntStrict(a); !ok {
				L.runError(info, "number has no integer representation%s", varInfo(d1))
			}
			L.runError(info, "number has no integer representation%s", varInfo(d2))
		}
		if !isNumber(a) {
			L.typeError(a, "perform bitwise operation on", d1, info)
		}
		L.typeError(b, "perform bitwise operation on", d2, info)
	}
	if !isNumber(a) {
		L.typeError(a, "perform arithmetic on", d1, info)
	}
	L.typeError(b, "perform arithmetic on", d2, info)
	return nil
}

func (L *State) unm(a Value, info *opInfo) Value {
	switch x := a.(type) {
	case int64:
		return -x
	case float64:
		return -x
	}
	return L.arithMeta(opUnm, a, a, info)
}

func (L *State) bnot(a Value, info *opInfo) Value {
	if x, ok := toIntStrict(a); ok {
		return ^x
	}
	return L.arithMeta(opBNot, a, a, info)
}

// ---------------------------------------------------------------------
// Comparison

// Equal compares two values with the == operator (using __eq). Like
// Index, it raises Lua errors as panics.
func (L *State) Equal(a, b Value) bool { return L.equals(a, b) }

func (L *State) equals(a, b Value) bool {
	if rawEqual(a, b) {
		return true
	}
	var tm Value
	switch x := a.(type) {
	case *Table:
		y, ok := b.(*Table)
		if !ok {
			return false
		}
		if x.meta != nil {
			tm = x.meta.GetStr("__eq")
		}
		if tm == nil && y.meta != nil {
			tm = y.meta.GetStr("__eq")
		}
	case *Userdata:
		y, ok := b.(*Userdata)
		if !ok {
			return false
		}
		if x.meta != nil {
			tm = x.meta.GetStr("__eq")
		}
		if tm == nil && y.meta != nil {
			tm = y.meta.GetStr("__eq")
		}
	case *goProxy:
		y, ok := b.(*goProxy)
		if !ok {
			return false
		}
		return x.equal(y)
	default:
		return false
	}
	if tm == nil {
		return false
	}
	return truthy(L.callMeta(tm, "__eq", a, b))
}

func ltIntFloat(i int64, f float64) bool {
	if i >= -(1<<53) && i <= 1<<53 {
		return float64(i) < f
	}
	if math.IsNaN(f) {
		return false
	}
	if f >= 9223372036854775808.0 {
		return true
	}
	if f > -9223372036854775808.0 {
		return i < int64(math.Ceil(f))
	}
	return false
}

func leIntFloat(i int64, f float64) bool {
	if i >= -(1<<53) && i <= 1<<53 {
		return float64(i) <= f
	}
	if math.IsNaN(f) {
		return false
	}
	if f >= 9223372036854775808.0 {
		return true
	}
	if f >= -9223372036854775808.0 {
		return i <= int64(math.Floor(f))
	}
	return false
}

func ltFloatInt(f float64, i int64) bool {
	if i >= -(1<<53) && i <= 1<<53 {
		return f < float64(i)
	}
	if math.IsNaN(f) {
		return false
	}
	if f >= 9223372036854775808.0 {
		return false
	}
	if f >= -9223372036854775808.0 {
		return int64(math.Floor(f)) < i
	}
	return true
}

func leFloatInt(f float64, i int64) bool {
	if i >= -(1<<53) && i <= 1<<53 {
		return f <= float64(i)
	}
	if math.IsNaN(f) {
		return false
	}
	if f >= 9223372036854775808.0 {
		return false
	}
	if f > -9223372036854775808.0 {
		return int64(math.Ceil(f)) <= i
	}
	return true
}

// numLess compares numbers; ok is false if a or b is not a number.
func numLess(a, b Value) (res bool, ok bool) {
	switch x := a.(type) {
	case int64:
		switch y := b.(type) {
		case int64:
			return x < y, true
		case float64:
			return ltIntFloat(x, y), true
		}
	case float64:
		switch y := b.(type) {
		case int64:
			return ltFloatInt(x, y), true
		case float64:
			return x < y, true
		}
	}
	return false, false
}

func numLessEq(a, b Value) (res bool, ok bool) {
	switch x := a.(type) {
	case int64:
		switch y := b.(type) {
		case int64:
			return x <= y, true
		case float64:
			return leIntFloat(x, y), true
		}
	case float64:
		switch y := b.(type) {
		case int64:
			return leFloatInt(x, y), true
		case float64:
			return x <= y, true
		}
	}
	return false, false
}

// LessThan compares two values with the < operator. Like Index, it
// raises Lua errors as panics.
func (L *State) LessThan(a, b Value) bool { return L.lessThan(a, b, nil) }

func (L *State) lessThan(a, b Value, info *opInfo) bool {
	if r, ok := numLess(a, b); ok {
		return r
	}
	if x, ok := a.(string); ok {
		if y, ok := b.(string); ok {
			return x < y
		}
	}
	return L.orderMeta(a, b, "__lt", info)
}

func (L *State) lessEqual(a, b Value, info *opInfo) bool {
	if r, ok := numLessEq(a, b); ok {
		return r
	}
	if x, ok := a.(string); ok {
		if y, ok := b.(string); ok {
			return x <= y
		}
	}
	return L.orderMeta(a, b, "__le", info)
}

func (L *State) orderMeta(a, b Value, ev string, info *opInfo) bool {
	tm := L.metafield(a, ev)
	if tm == nil {
		tm = L.metafield(b, ev)
	}
	if tm != nil {
		return truthy(L.callMeta(tm, ev, a, b))
	}
	t1, t2 := L.typeNameMeta(a), L.typeNameMeta(b)
	if t1 == t2 {
		L.runError(info, "attempt to compare two %s values", t1)
	}
	L.runError(info, "attempt to compare %s with %s", t1, t2)
	return false
}

// ---------------------------------------------------------------------
// Length and concatenation

// Len returns the length of v as the # operator does. Like Index, it raises
// Lua errors as panics.
func (L *State) Len(v Value) Value { return L.length(v, nil) }

func (L *State) length(v Value, info *opInfo) Value {
	switch x := v.(type) {
	case string:
		return int64(len(x))
	case *Table:
		if x.meta != nil {
			if tm := x.meta.GetStr("__len"); tm != nil {
				return L.callMeta(tm, "__len", v, v)
			}
		}
		return x.Len()
	}
	if tm := L.metafield(v, "__len"); tm != nil {
		return L.callMeta(tm, "__len", v, v)
	}
	d := ""
	if info != nil {
		d = info.d1
	}
	L.typeError(v, "get length of", d, info)
	return nil
}

// lenInt returns the length of v as an integer (luaL_len).
func (L *State) lenInt(v Value) int64 {
	n := L.length(v, nil)
	i, ok := n.(int64)
	if !ok {
		if f, isf := n.(float64); isf {
			if j, ok2 := floatToInt(f); ok2 {
				return j
			}
		}
		L.errorf("object length is not an integer")
	}
	return i
}

// concat concatenates values as the .. operator does (right associative).
func (L *State) concat(vals []Value, infos []*opInfo) Value {
	// fast path: all strings or numbers
	all := true
	n := 0
	for _, v := range vals {
		switch x := v.(type) {
		case string:
			n += len(x)
		case int64, float64:
			n += 8
		default:
			all = false
		}
		if !all {
			break
		}
	}
	if all {
		var sb strings.Builder
		sb.Grow(n)
		for _, v := range vals {
			s, _ := toStringCoerce(v)
			sb.WriteString(s)
		}
		return sb.String()
	}
	// general case: from right to left
	top := len(vals) - 1
	acc := vals[top]
	for i := top - 1; i >= 0; i-- {
		a := vals[i]
		sa, oka := toStringCoerce(a)
		sb, okb := toStringCoerce(acc)
		if oka && okb {
			// join as many string-convertible values as possible
			j := i
			parts := []string{sb, sa}
			for j > 0 {
				s, ok := toStringCoerce(vals[j-1])
				if !ok {
					break
				}
				parts = append(parts, s)
				j--
			}
			var b strings.Builder
			for k := len(parts) - 1; k >= 0; k-- {
				b.WriteString(parts[k])
			}
			acc = b.String()
			i = j
			continue
		}
		tm := L.metafield(a, "__concat")
		if tm == nil {
			tm = L.metafield(acc, "__concat")
		}
		if tm == nil {
			var info *opInfo
			if infos != nil {
				info = infos[i]
			}
			d1, d2 := "", ""
			if info != nil {
				d1, d2 = info.d1, info.d2
			}
			if oka {
				L.typeError(acc, "concatenate", d2, info)
			}
			L.typeError(a, "concatenate", d1, info)
		}
		acc = L.callMeta(tm, "__concat", a, acc)
	}
	return acc
}
