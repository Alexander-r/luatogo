package syntax

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// TokenKind identifies a lexical token.
type TokenKind int

const (
	TokEOF TokenKind = iota
	// reserved words
	TokAnd
	TokBreak
	TokDo
	TokElse
	TokElseif
	TokEnd
	TokFalse
	TokFor
	TokFunction
	TokGoto
	TokIf
	TokIn
	TokLocal
	TokNil
	TokNot
	TokOr
	TokRepeat
	TokReturn
	TokThen
	TokTrue
	TokUntil
	TokWhile
	// multi-char symbols
	TokIDiv   // //
	TokConcat // ..
	TokDots   // ...
	TokEq     // ==
	TokGe     // >=
	TokLe     // <=
	TokNe     // ~=
	TokShl    // <<
	TokShr    // >>
	TokDbColon
	// literals
	TokFloat
	TokInt
	TokName
	TokString
	// single-char symbols use TokChar with the char in Char
	TokChar
)

var reserved = map[string]TokenKind{
	"and": TokAnd, "break": TokBreak, "do": TokDo, "else": TokElse,
	"elseif": TokElseif, "end": TokEnd, "false": TokFalse, "for": TokFor,
	"function": TokFunction, "goto": TokGoto, "if": TokIf, "in": TokIn,
	"local": TokLocal, "nil": TokNil, "not": TokNot, "or": TokOr,
	"repeat": TokRepeat, "return": TokReturn, "then": TokThen,
	"true": TokTrue, "until": TokUntil, "while": TokWhile,
}

var tokenNames = map[TokenKind]string{
	TokEOF: "<eof>", TokAnd: "and", TokBreak: "break", TokDo: "do",
	TokElse: "else", TokElseif: "elseif", TokEnd: "end", TokFalse: "false",
	TokFor: "for", TokFunction: "function", TokGoto: "goto", TokIf: "if",
	TokIn: "in", TokLocal: "local", TokNil: "nil", TokNot: "not",
	TokOr: "or", TokRepeat: "repeat", TokReturn: "return", TokThen: "then",
	TokTrue: "true", TokUntil: "until", TokWhile: "while",
	TokIDiv: "//", TokConcat: "..", TokDots: "...", TokEq: "==",
	TokGe: ">=", TokLe: "<=", TokNe: "~=", TokShl: "<<", TokShr: ">>",
	TokDbColon: "::", TokFloat: "<number>", TokInt: "<integer>",
	TokName: "<name>", TokString: "<string>",
}

// Token is a lexical token.
type Token struct {
	Kind  TokenKind
	Char  byte    // for TokChar
	Str   string  // name or string value
	Int   int64   // integer value
	Float float64 // float value
	Raw   string  // raw text, used in error messages
	Line  int
}

// Error is a syntax error. Its message is already formatted Lua-style:
// "chunkname:line: message near 'token'".
type Error struct {
	Msg        string
	Line       int
	Incomplete bool // error at <eof>, useful for REPLs
}

func (e *Error) Error() string { return e.Msg }

type lexer struct {
	src      string
	pos      int
	line     int
	chunk    string // chunk id used in messages
	buf      strings.Builder
	lastLine int
	strs     map[string]string // interned strings of the chunk
}

// intern returns a canonical copy of s, so equal constants of a chunk
// share their storage (as Lua does).
func (l *lexer) intern(s string) string {
	if l.strs == nil {
		l.strs = map[string]string{}
	}
	if c, ok := l.strs[s]; ok {
		return c
	}
	l.strs[s] = s
	return s
}

const eoz = -1

func (l *lexer) cur() int {
	if l.pos < len(l.src) {
		return int(l.src[l.pos])
	}
	return eoz
}

func (l *lexer) next() { l.pos++ }

func (l *lexer) save(c int) { l.buf.WriteByte(byte(c)) }

func (l *lexer) saveNext() {
	l.save(l.cur())
	l.next()
}

func (l *lexer) isNewline() bool {
	c := l.cur()
	return c == '\n' || c == '\r'
}

func (l *lexer) incLine() {
	old := l.cur()
	l.next()
	if l.isNewline() && l.cur() != old {
		l.next() // \n\r or \r\n
	}
	l.line++
}

func tokenText(kind TokenKind, ch byte) string {
	if kind == TokChar {
		if ch >= 32 && ch < 127 {
			return fmt.Sprintf("'%c'", ch)
		}
		return fmt.Sprintf("'<\\%d>'", ch)
	}
	if kind == TokEOF || kind >= TokFloat {
		return tokenNames[kind]
	}
	return "'" + tokenNames[kind] + "'"
}

func (l *lexer) errorf(near string, format string, args ...any) {
	msg := fmt.Sprintf("%s:%d: %s", l.chunk, l.line, fmt.Sprintf(format, args...))
	if near != "" {
		msg += " near " + near
	}
	panic(&Error{Msg: msg, Line: l.line, Incomplete: near == "<eof>"})
}

// lexError reports an error near the text currently in the buffer.
func (l *lexer) lexError(msg string, kind TokenKind) {
	switch kind {
	case -1:
		l.errorf("", "%s", msg)
	case TokEOF:
		l.errorf("<eof>", "%s", msg)
	default:
		l.errorf("'"+l.buf.String()+"'", "%s", msg)
	}
}

func (l *lexer) skipSep() int {
	count := 0
	s := l.cur()
	l.saveNext()
	for l.cur() == '=' {
		l.saveNext()
		count++
	}
	if l.cur() == s {
		return count + 2
	}
	if count == 0 {
		return 1
	}
	return 0
}

func (l *lexer) readLongString(tok *Token, sep int, isString bool) {
	line := l.line
	l.saveNext() // skip 2nd '['
	if l.isNewline() {
		l.incLine()
	}
	for {
		switch l.cur() {
		case eoz:
			what := "comment"
			if isString {
				what = "string"
			}
			l.lexError(fmt.Sprintf("unfinished long %s (starting at line %d)", what, line), TokEOF)
		case ']':
			if l.skipSep() == sep {
				l.saveNext()
				if isString {
					s := l.buf.String()
					tok.Str = s[sep : len(s)-sep]
				}
				return
			}
		case '\n', '\r':
			l.save('\n')
			l.incLine()
			if !isString {
				l.buf.Reset()
			}
		default:
			if isString {
				l.saveNext()
			} else {
				l.next()
			}
		}
	}
}

func (l *lexer) escCheck(cond bool, msg string) {
	if !cond {
		if l.cur() != eoz {
			l.saveNext()
		}
		l.lexError(msg, TokString)
	}
}

func (l *lexer) getHexa() int {
	l.saveNext()
	l.escCheck(l.cur() != eoz && isHex(byte(l.cur())), "hexadecimal digit expected")
	return hexValue(byte(l.cur()))
}

// readString reads a short string literal. 'val' accumulates the decoded
// value while l.buf keeps the raw text for error messages.
func (l *lexer) readString(tok *Token, del int) {
	var val strings.Builder
	l.saveNext()
	for l.cur() != del {
		switch l.cur() {
		case eoz:
			l.lexError("unfinished string", TokEOF)
		case '\n', '\r':
			l.lexError("unfinished string", TokString)
		case '\\':
			l.saveNext() // keep '\\' for error messages
			switch c := l.cur(); c {
			case 'a', 'b', 'f', 'n', 'r', 't', 'v':
				val.WriteByte(map[int]byte{'a': '\a', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t', 'v': '\v'}[c])
				l.saveNext()
			case 'x':
				r := l.getHexa()
				r = r<<4 + l.getHexa()
				l.saveNext()
				val.WriteByte(byte(r))
			case 'u':
				l.saveNext()
				l.escCheck(l.cur() == '{', "missing '{'")
				r := uint32(l.getHexa())
				for {
					l.saveNext()
					if l.cur() == eoz || !isHex(byte(l.cur())) {
						break
					}
					l.escCheck(r <= 0x7FFFFFFF>>4, "UTF-8 value too large")
					r = r<<4 + uint32(hexValue(byte(l.cur())))
				}
				l.escCheck(l.cur() == '}', "missing '}'")
				l.saveNext()
				val.WriteString(utf8Esc(r))
			case '\n', '\r':
				l.incLine()
				l.save('\n')
				val.WriteByte('\n')
			case '\\', '"', '\'':
				val.WriteByte(byte(c))
				l.saveNext()
			case eoz:
				// error raised in next iteration
			case 'z':
				l.next()
				for l.cur() != eoz && IsSpace(byte(l.cur())) {
					if l.isNewline() {
						l.incLine()
					} else {
						l.next()
					}
				}
			default:
				l.escCheck(isDigit(byte(c)), "invalid escape sequence")
				r := 0
				for i := 0; i < 3 && l.cur() != eoz && isDigit(byte(l.cur())); i++ {
					r = 10*r + l.cur() - '0'
					l.saveNext()
				}
				l.escCheck(r <= 255, "decimal escape too large")
				val.WriteByte(byte(r))
			}
		default:
			val.WriteByte(byte(l.cur()))
			l.saveNext()
		}
	}
	l.saveNext()
	tok.Str = val.String()
}

// utf8Esc encodes x as (extended, up to 6 bytes) UTF-8, as Lua does.
func utf8Esc(x uint32) string {
	if x < 0x80 {
		return string([]byte{byte(x)})
	}
	if x <= utf8.MaxRune && (x < 0xD800 || x > 0xDFFF) {
		return string(rune(x))
	}
	// Lua accepts surrogates and values up to 2^31; encode manually.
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

func (l *lexer) readNumeral(tok *Token) {
	expo := "Ee"
	first := l.cur()
	l.saveNext()
	if first == '0' && (l.cur() == 'x' || l.cur() == 'X') {
		l.saveNext()
		expo = "Pp"
	}
	for {
		c := l.cur()
		if c != eoz && strings.IndexByte(expo, byte(c)) >= 0 {
			l.saveNext()
			if l.cur() == '+' || l.cur() == '-' {
				l.saveNext()
			}
		} else if c != eoz && (isHex(byte(c)) || c == '.') {
			l.saveNext()
		} else {
			break
		}
	}
	if c := l.cur(); c != eoz && isAlpha(byte(c)) {
		l.saveNext()
	}
	s := l.buf.String()
	tok.Raw = s
	if i, ok := StrToInt(s); ok {
		tok.Kind = TokInt
		tok.Int = i
		return
	}
	if f, ok := StrToFloat(s); ok {
		tok.Kind = TokFloat
		tok.Float = f
		return
	}
	l.lexError("malformed number", TokFloat)
}

// scan reads the next token.
func (l *lexer) scan(tok *Token) {
	l.buf.Reset()
	*tok = Token{}
	for {
		tok.Line = l.line
		c := l.cur()
		switch c {
		case '\n', '\r':
			l.incLine()
			continue
		case ' ', '\f', '\t', '\v':
			l.next()
			continue
		case '-':
			l.next()
			if l.cur() != '-' {
				tok.Kind, tok.Char = TokChar, '-'
				return
			}
			l.next()
			if l.cur() == '[' {
				sep := l.skipSep()
				l.buf.Reset()
				if sep >= 2 {
					l.readLongString(tok, sep, false)
					l.buf.Reset()
					continue
				}
			}
			for !l.isNewline() && l.cur() != eoz {
				l.next()
			}
			continue
		case '[':
			sep := l.skipSep()
			if sep >= 2 {
				l.readLongString(tok, sep, true)
				tok.Str = l.intern(tok.Str)
				tok.Kind = TokString
				tok.Raw = l.buf.String()
				return
			} else if sep == 0 {
				l.lexError("invalid long string delimiter", TokString)
			}
			tok.Kind, tok.Char = TokChar, '['
			return
		case '=':
			l.next()
			if l.cur() == '=' {
				l.next()
				tok.Kind = TokEq
			} else {
				tok.Kind, tok.Char = TokChar, '='
			}
			return
		case '<':
			l.next()
			switch l.cur() {
			case '=':
				l.next()
				tok.Kind = TokLe
			case '<':
				l.next()
				tok.Kind = TokShl
			default:
				tok.Kind, tok.Char = TokChar, '<'
			}
			return
		case '>':
			l.next()
			switch l.cur() {
			case '=':
				l.next()
				tok.Kind = TokGe
			case '>':
				l.next()
				tok.Kind = TokShr
			default:
				tok.Kind, tok.Char = TokChar, '>'
			}
			return
		case '/':
			l.next()
			if l.cur() == '/' {
				l.next()
				tok.Kind = TokIDiv
			} else {
				tok.Kind, tok.Char = TokChar, '/'
			}
			return
		case '~':
			l.next()
			if l.cur() == '=' {
				l.next()
				tok.Kind = TokNe
			} else {
				tok.Kind, tok.Char = TokChar, '~'
			}
			return
		case ':':
			l.next()
			if l.cur() == ':' {
				l.next()
				tok.Kind = TokDbColon
			} else {
				tok.Kind, tok.Char = TokChar, ':'
			}
			return
		case '"', '\'':
			l.readString(tok, c)
			tok.Str = l.intern(tok.Str)
			tok.Kind = TokString
			tok.Raw = l.buf.String()
			return
		case '.':
			l.saveNext()
			if l.cur() == '.' {
				l.next()
				if l.cur() == '.' {
					l.next()
					tok.Kind = TokDots
				} else {
					tok.Kind = TokConcat
				}
				return
			}
			if l.cur() == eoz || !isDigit(byte(l.cur())) {
				tok.Kind, tok.Char = TokChar, '.'
				return
			}
			l.readNumeralAfterDot(tok)
			return
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			l.readNumeral(tok)
			return
		case eoz:
			tok.Kind = TokEOF
			return
		default:
			if isAlpha(byte(c)) {
				start := l.pos
				for l.cur() != eoz && isAlnum(byte(l.cur())) {
					l.next()
				}
				word := l.src[start:l.pos]
				l.buf.WriteString(word)
				tok.Raw = word
				if k, ok := reserved[word]; ok {
					tok.Kind = k
					return
				}
				tok.Kind = TokName
				tok.Str = l.intern(word)
				return
			}
			l.next()
			tok.Kind, tok.Char = TokChar, byte(c)
			return
		}
	}
}

// readNumeralAfterDot handles numerals starting with '.', where the dot
// is already in the buffer.
func (l *lexer) readNumeralAfterDot(tok *Token) {
	for {
		c := l.cur()
		if c == 'e' || c == 'E' {
			l.saveNext()
			if l.cur() == '+' || l.cur() == '-' {
				l.saveNext()
			}
		} else if c != eoz && (isHex(byte(c)) || c == '.') {
			l.saveNext()
		} else {
			break
		}
	}
	if c := l.cur(); c != eoz && isAlpha(byte(c)) {
		l.saveNext()
	}
	s := l.buf.String()
	tok.Raw = s
	if f, ok := StrToFloat(s); ok {
		tok.Kind = TokFloat
		tok.Float = f
		return
	}
	l.lexError("malformed number", TokFloat)
}

// ChunkID builds the chunk identifier used in messages from a chunk name,
// following Lua's luaO_chunkid.
func ChunkID(source string) string {
	const idsize = 60
	if strings.HasPrefix(source, "=") {
		s := source[1:]
		if len(s) <= idsize-1 {
			return s
		}
		return s[:idsize-1]
	}
	if strings.HasPrefix(source, "@") {
		s := source[1:]
		if len(s) <= idsize-1 {
			return s
		}
		return "..." + s[len(s)-(idsize-1-3):]
	}
	// string source
	const pre, pos, ret = "[string \"", "\"]", "..."
	avail := idsize - len(pre) - len(ret) - len(pos) - 1
	nl := strings.IndexByte(source, '\n')
	if len(source) < avail && nl < 0 {
		return pre + source + pos
	}
	l := len(source)
	if nl >= 0 {
		l = nl
	}
	if l > avail {
		l = avail
	}
	return pre + source[:l] + ret + pos
}
