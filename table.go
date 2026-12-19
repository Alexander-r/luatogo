package luatogo

import (
	"math"
)

// Table is a Lua table. It keeps keys 1..n in a slice (the array part) and
// all other keys in an insertion-ordered hash part, so that traversal with
// next/pairs is stable while existing fields are modified or cleared.
//
// The zero value is an empty table ready to use.
type Table struct {
	arr     []Value
	index   map[Value]int // key -> position in entries (only for large hash parts)
	entries []tableEntry
	deleted int // number of entries whose value is nil
	arrMax  int // largest length the array part has had (for next)
	meta    *Table
	weak    weakMode
	eph     ephemerons // values of weak-keyed tables using this table as key
}

type tableEntry struct {
	key Value
	val Value
}

// smallHash is the size up to which the hash part is searched linearly;
// larger hash parts get an index map. Small tables (objects, records) are
// much cheaper to create and access without a Go map.
const smallHash = 8

// NewTable creates an empty table with room for narr array elements and
// nhash other fields.
func NewTable(narr, nhash int) *Table {
	// small hash parts are allocated together with the table
	var t *Table
	switch {
	case nhash > 0 && nhash <= 2:
		tw := &struct {
			t Table
			e [2]tableEntry
		}{}
		t = &tw.t
		t.entries = tw.e[:0:2]
		nhash = 0
	case nhash > 2 && nhash <= 4:
		tw := &struct {
			t Table
			e [4]tableEntry
		}{}
		t = &tw.t
		t.entries = tw.e[:0:4]
		nhash = 0
	default:
		t = &Table{}
	}
	if narr > 0 {
		t.arr = make([]Value, 0, narr)
	}
	if nhash > 0 {
		if nhash > smallHash {
			t.index = make(map[Value]int, nhash)
		}
		t.entries = make([]tableEntry, 0, nhash)
	}
	return t
}

// find returns the position of key k in the hash part, or -1.
func (t *Table) find(k Value) int {
	if t.index != nil {
		if p, ok := t.index[k]; ok {
			return p
		}
		return -1
	}
	for i := range t.entries {
		if t.entries[i].key == k {
			return i
		}
	}
	return -1
}

// findStr is find for a string key.
func (t *Table) findStr(k string) int {
	if t.index != nil {
		if p, ok := t.index[k]; ok {
			return p
		}
		return -1
	}
	for i := range t.entries {
		if s, ok := t.entries[i].key.(string); ok && s == k {
			return i
		}
	}
	return -1
}

// findInt is find for an integer key.
func (t *Table) findInt(k int64) int {
	if t.index != nil {
		if p, ok := t.index[k]; ok {
			return p
		}
		return -1
	}
	for i := range t.entries {
		if n, ok := t.entries[i].key.(int64); ok && n == k {
			return i
		}
	}
	return -1
}

// buildIndex creates the index map of a hash part that outgrew smallHash.
func (t *Table) buildIndex() {
	t.index = make(map[Value]int, len(t.entries)*2)
	for i, e := range t.entries {
		t.index[e.key] = i
	}
}

// normKey converts float keys with an exact integer value to integers.
func normKey(k Value) Value {
	if f, ok := k.(float64); ok {
		if i, ok := floatToInt(f); ok {
			return i
		}
	}
	return k
}

// RawGet returns t[k] without invoking metamethods.
func (t *Table) RawGet(k Value) Value {
	switch key := k.(type) {
	case int64:
		return t.GetInt(key)
	case string:
		return t.GetStr(key)
	case nil:
		return nil
	case float64:
		if i, ok := floatToInt(key); ok {
			return t.GetInt(i)
		}
	}
	if t.weak != 0 {
		if p := t.find(t.wrapKey(k)); p >= 0 {
			e := &t.entries[p]
			if e.val == ephemMark {
				return t.ephemGet(k)
			}
			return unweak(e.val)
		}
		return nil
	}
	if p := t.find(k); p >= 0 {
		return t.entries[p].val
	}
	return nil
}

// GetInt returns t[k] for an integer key, without metamethods.
func (t *Table) GetInt(k int64) Value {
	if uint64(k-1) < uint64(len(t.arr)) {
		if t.weak != 0 {
			return unweak(t.arr[k-1])
		}
		return t.arr[k-1]
	}
	if len(t.entries) == 0 {
		return nil
	}
	if p := t.findInt(k); p >= 0 {
		if t.weak != 0 {
			return unweak(t.entries[p].val)
		}
		return t.entries[p].val
	}
	return nil
}

// GetStr returns t[k] for a string key, without metamethods.
func (t *Table) GetStr(k string) Value {
	if p := t.findStr(k); p >= 0 {
		if t.weak != 0 {
			return unweak(t.entries[p].val)
		}
		return t.entries[p].val
	}
	return nil
}

// RawSet sets t[k] = v without invoking metamethods. It panics with a Lua
// error for nil or NaN keys.
func (t *Table) RawSet(k Value, v Value) {
	switch key := k.(type) {
	case int64:
		t.SetInt(key, v)
		return
	case string:
		t.setHash(key, v)
		return
	case nil:
		panic(newErrorf("table index is nil"))
	case float64:
		if i, ok := floatToInt(key); ok {
			t.SetInt(i, v)
			return
		}
		if math.IsNaN(key) {
			panic(newErrorf("table index is NaN"))
		}
	}
	t.setHash(k, v)
}

// SetInt sets t[k] = v for an integer key, without metamethods.
func (t *Table) SetInt(k int64, v Value) {
	if t.weak&weakValues != 0 {
		v = makeWeak(v)
	}
	n := int64(len(t.arr))
	if uint64(k-1) < uint64(n) {
		t.arr[k-1] = v
		if k == n && v == nil {
			t.trimArray()
		}
		return
	}
	if k == n+1 && v != nil {
		if len(t.entries) > 0 {
			if p := t.findInt(k); p >= 0 && t.entries[p].val != nil {
				t.entries[p].val = nil
				t.deleted++
			}
		}
		t.arr = append(t.arr, v)
		t.migrate()
		if len(t.arr) > t.arrMax {
			t.arrMax = len(t.arr)
		}
		return
	}
	t.setHash(k, v)
}

// trimArray removes trailing nils from the array part.
func (t *Table) trimArray() {
	n := len(t.arr)
	for n > 0 && t.arr[n-1] == nil {
		n--
	}
	clear(t.arr[n:])
	t.arr = t.arr[:n]
}

// migrate moves keys following the array part from the hash part into the
// array part.
func (t *Table) migrate() {
	if len(t.entries) == t.deleted {
		return
	}
	for {
		k := int64(len(t.arr) + 1)
		p := t.findInt(k)
		if p < 0 || t.entries[p].val == nil {
			return
		}
		t.arr = append(t.arr, t.entries[p].val)
		t.entries[p].val = nil
		t.deleted++
		if len(t.arr) > t.arrMax {
			t.arrMax = len(t.arr)
		}
	}
}

func (t *Table) setHash(k Value, v Value) {
	if t.weak != 0 {
		if t.weak&weakKeys != 0 && isCollectable(k) {
			t.ephemSet(k, v)
			if v != nil {
				v = ephemMark
			}
		} else {
			v = t.wrapVal(v)
		}
		k = t.wrapKey(k)
	}
	if p := t.find(k); p >= 0 {
		old := t.entries[p].val
		t.entries[p].val = v
		if old == nil && v != nil {
			t.deleted--
		} else if old != nil && v == nil {
			t.deleted++
		}
		return
	}
	if v == nil {
		return
	}
	if t.deleted > 8 && t.deleted > len(t.entries)/2 {
		t.compact()
	}
	if t.index != nil {
		t.index[k] = len(t.entries)
	}
	if len(t.entries) == cap(t.entries) {
		// grow by hand, clearing the old storage: it may be the inline
		// storage of a small table, which would keep the values alive
		ne := make([]tableEntry, len(t.entries), max(4, 2*cap(t.entries)))
		copy(ne, t.entries)
		clear(t.entries)
		t.entries = ne
	}
	t.entries = append(t.entries, tableEntry{key: k, val: v})
	if t.index == nil && len(t.entries) > smallHash {
		t.buildIndex()
	}
}

// compact removes deleted entries from the hash part. It only runs when a
// new key is inserted, which Lua forbids during a traversal.
func (t *Table) compact() {
	j := 0
	for _, e := range t.entries {
		if e.val == nil || (t.weak != 0 && func() bool { k, v := t.resolve(&e); return k == nil || v == nil }()) {
			continue
		}
		t.entries[j] = e
		j++
	}
	clear(t.entries[j:])
	t.entries = t.entries[:j]
	t.deleted = 0
	t.index = nil
	if len(t.entries) > smallHash {
		t.buildIndex()
	}
}

// Len returns the length of the table as the Lua '#' operator would,
// without metamethods: a border of the table.
func (t *Table) Len() int64 {
	return int64(len(t.arr))
}

// Next returns the key-value pair following key in the traversal order. A
// nil key starts the traversal. When there are no more elements it returns
// nil, nil, true. ok is false if key is not present in the table.
func (t *Table) Next(key Value) (k, v Value, ok bool) {
	ai := 0 // next array index to examine
	hi := 0 // next entry to examine
	switch kk := normKey(key).(type) {
	case nil:
	case int64:
		if kk >= 1 && kk <= int64(len(t.arr)) {
			ai = int(kk)
			break
		}
		ai = len(t.arr)
		if p := t.findInt(kk); p >= 0 {
			hi = p + 1
			break
		}
		if kk < 1 || kk > int64(t.arrMax) {
			return nil, nil, false
		}
		// key was in the array part, which has since been shrunk
	default:
		ai = len(t.arr)
		p := t.find(t.wrapKey(kk))
		if p < 0 {
			return nil, nil, false
		}
		hi = p + 1
	}
	for ; ai < len(t.arr); ai++ {
		if v := t.arr[ai]; v != nil {
			if t.weak != 0 {
				if v = unweak(v); v == nil {
					continue
				}
			}
			return int64(ai + 1), v, true
		}
	}
	for ; hi < len(t.entries); hi++ {
		e := &t.entries[hi]
		if e.val != nil {
			if t.weak != 0 {
				k, v := t.resolve(e)
				if k == nil || v == nil {
					continue
				}
				return k, v, true
			}
			return e.key, e.val, true
		}
	}
	return nil, nil, true
}

// Metatable returns the metatable of the table (or nil).
func (t *Table) Metatable() *Table { return t.meta }

// SetMetatable sets the metatable of the table.
func (t *Table) SetMetatable(m *Table) {
	t.meta = m
	t.updateWeak()
}

// ForEach calls f for each key-value pair, in traversal order, until f
// returns false.
func (t *Table) ForEach(f func(k, v Value) bool) {
	for i, v := range t.arr {
		if t.weak != 0 {
			v = unweak(v)
		}
		if v != nil {
			if !f(int64(i+1), v) {
				return
			}
		}
	}
	for i := 0; i < len(t.entries); i++ {
		e := t.entries[i]
		k, v := e.key, e.val
		if t.weak != 0 {
			k, v = t.resolve(&e)
			if k == nil {
				continue
			}
		}
		if v != nil {
			if !f(k, v) {
				return
			}
		}
	}
}

// arrayInsert inserts v at position pos (1-based) shifting up the elements
// of the sequence 1..n. Used by table.insert for speed.
func (t *Table) fastArray(n int64) bool {
	return n == int64(len(t.arr))
}
