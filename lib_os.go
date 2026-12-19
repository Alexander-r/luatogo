package luatogo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var processStart = time.Now()

// errnoOf extracts a C errno number and message from a Go error.
func errnoOf(err error) (int64, string) {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return int64(errno), strerror(errno)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return 2, "No such file or directory"
	case errors.Is(err, fs.ErrPermission):
		return 13, "Permission denied"
	case errors.Is(err, fs.ErrExist):
		return 17, "File exists"
	}
	return 0, err.Error()
}

func strerror(e syscall.Errno) string {
	switch e {
	case syscall.ENOENT:
		return "No such file or directory"
	case syscall.EACCES:
		return "Permission denied"
	case syscall.EEXIST:
		return "File exists"
	case syscall.EISDIR:
		return "Is a directory"
	case syscall.ENOTDIR:
		return "Not a directory"
	case syscall.EBADF:
		return "Bad file descriptor"
	case syscall.EINVAL:
		return "Invalid argument"
	case syscall.ENOTEMPTY:
		return "Directory not empty"
	case syscall.ESPIPE:
		return "Illegal seek"
	case syscall.EPERM:
		return "Operation not permitted"
	case syscall.EXDEV:
		return "Invalid cross-device link"
	case syscall.EBUSY:
		return "Device or resource busy"
	case syscall.ENOSPC:
		return "No space left on device"
	case syscall.EROFS:
		return "Read-only file system"
	}
	s := e.Error()
	if s != "" {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

// fileResult returns the conventional (true) or (nil, msg, errno) results.
func fileResult(ok bool, err error, fname string) []Value {
	if ok {
		return []Value{true}
	}
	code, msg := errnoOf(err)
	if fname != "" {
		msg = fname + ": " + msg
	}
	return []Value{nil, msg, code}
}

func (L *State) openOS() {
	lib := newLib(map[string]GoFunc{
		"clock": func(L *State, args []Value) ([]Value, error) {
			return []Value{cpuTime()}, nil
		},
		"date": osDate,
		"time": osTime,
		"difftime": func(L *State, args []Value) ([]Value, error) {
			t1 := L.CheckInt(args, 1)
			t2 := L.OptInt(args, 2, 0)
			return []Value{float64(t1) - float64(t2)}, nil
		},
		"getenv": func(L *State, args []Value) ([]Value, error) {
			v, ok := os.LookupEnv(L.CheckString(args, 1))
			if !ok {
				return []Value{nil}, nil
			}
			return []Value{v}, nil
		},
		"remove": func(L *State, args []Value) ([]Value, error) {
			name := L.CheckString(args, 1)
			err := trimPathError(L.fsRemove(name))
			return fileResult(err == nil, err, name), nil
		},
		"rename": func(L *State, args []Value) ([]Value, error) {
			from := L.CheckString(args, 1)
			to := L.CheckString(args, 2)
			err := trimPathError(L.fsRename(from, to))
			return fileResult(err == nil, err, ""), nil
		},
		"tmpname": func(L *State, args []Value) ([]Value, error) {
			f, err := os.CreateTemp("", "lua_")
			if err != nil {
				L.errorf("unable to generate a unique filename")
			}
			name := f.Name()
			f.Close()
			return []Value{name}, nil
		},
		"exit": func(L *State, args []Value) ([]Value, error) {
			code := 0
			switch v := arg(args, 1).(type) {
			case nil:
			case bool:
				if !v {
					code = 1
				}
			default:
				code = int(L.OptInt(args, 1, 0))
			}
			close := truthy(arg(args, 2))
			if L.ExitProcess {
				if close && L.closing {
					L.Close() // already closing (os.exit from a finalizer)
				}
				if !close || L.closing {
					L.flushStdio()
					os.Exit(code)
				}
			}
			// unwind the stack (closing pending to-be-closed variables)
			// up to the host, which closes the state if asked and exits
			// or reports the exit (see State.ExitProcess)
			panic(&coKill{exit: true, close: close, code: code})
		},
		"execute": func(L *State, args []Value) ([]Value, error) {
			if arg(args, 1) == nil {
				_, err := exec.LookPath("sh")
				return []Value{err == nil}, nil
			}
			L.flushStdio()
			cmd := exec.Command("/bin/sh", "-c", L.CheckString(args, 1))
			cmd.Args[0] = "sh"
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, L.Stdout, L.Stderr
			err := cmd.Run()
			return execResult(err), nil
		},
		"setlocale": func(L *State, args []Value) ([]Value, error) {
			loc := L.OptString(args, 1, "")
			L.checkOption(args, 2, "all", []string{"all", "collate", "ctype", "monetary", "numeric", "time"})
			if arg(args, 1) == nil || loc == "" || loc == "C" || loc == "POSIX" {
				return []Value{"C"}, nil
			}
			return []Value{nil}, nil
		},
	})
	L.setLoaded("os", lib)
}

func execResult(err error) []Value {
	if err == nil {
		return []Value{true, "exit", int64(0)}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return []Value{nil, "signal", int64(ws.Signal())}
		}
		return []Value{nil, "exit", int64(ee.ExitCode())}
	}
	code, msg := errnoOf(err)
	return []Value{nil, msg, code}
}

func cpuTime() float64 {
	var ru syscall.Rusage
	if runtime.GOOS != "windows" {
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err == nil {
			return float64(ru.Utime.Sec+ru.Stime.Sec) + float64(ru.Utime.Usec+ru.Stime.Usec)/1e6
		}
	}
	return time.Since(processStart).Seconds()
}

// ---------------------------------------------------------------------
// os.time / os.date

func getDateField(L *State, t *Table, key string, def int64, delta int64) int64 {
	v := L.index(t, key, nil)
	if v == nil {
		if def < 0 {
			L.errorf("field '%s' missing in date table", key)
		}
		return def
	}
	n, ok := v.(int64)
	if !ok {
		if f, isf := v.(float64); isf {
			if i, ok2 := floatToInt(f); ok2 {
				n, ok = i, true
			}
		} else if s, iss := v.(string); iss {
			if i, ok2 := toInteger(s); ok2 {
				n, ok = i, true
			}
		}
		if !ok {
			if _, isnum := toNumber(v); isnum {
				L.errorf("field '%s' is not an integer", key)
			}
			L.errorf("field '%s' is not an integer", key)
		}
	}
	if n >= 0 {
		if n-delta > 2147483647 {
			L.errorf("field '%s' is out-of-bound", key)
		}
	} else if n < -2147483648+delta {
		L.errorf("field '%s' is out-of-bound", key)
	}
	return n - delta
}

func osTime(L *State, args []Value) ([]Value, error) {
	if arg(args, 1) == nil {
		return []Value{time.Now().Unix()}, nil
	}
	t := L.CheckTable(args, 1)
	year := getDateField(L, t, "year", -1, 1900)
	mon := getDateField(L, t, "month", -1, 1)
	day := getDateField(L, t, "day", -1, 0)
	hour := getDateField(L, t, "hour", 12, 0)
	min := getDateField(L, t, "min", 0, 0)
	sec := getDateField(L, t, "sec", 0, 0)
	isdst := L.index(t, "isdst", nil)
	_ = isdst
	tm := time.Date(int(year+1900), time.Month(mon+1), int(day), int(hour), int(min), int(sec), 0, time.Local)
	// normalize fields back into the table
	setDateFields(t, tm)
	r := tm.Unix()
	if y := int64(tm.Year()) - 1900; y > 2147483647 || y < -2147483648 {
		L.errorf("time result cannot be represented in this installation")
	}
	return []Value{r}, nil
}

func setDateFields(t *Table, tm time.Time) {
	t.RawSet("year", int64(tm.Year()))
	t.RawSet("month", int64(tm.Month()))
	t.RawSet("day", int64(tm.Day()))
	t.RawSet("hour", int64(tm.Hour()))
	t.RawSet("min", int64(tm.Minute()))
	t.RawSet("sec", int64(tm.Second()))
	t.RawSet("yday", int64(tm.YearDay()))
	t.RawSet("wday", int64(tm.Weekday())+1)
	t.RawSet("isdst", tm.IsDST())
}

const strftimeOptions = "aAbBcCdDeFgGhHIjmMnprRStTuUVwWxXyYzZ%" +
	"||" + "EcECExEXEyEY" + "OdOeOHOIOmOMOSOuOUOVOwOWOy"

func osDate(L *State, args []Value) ([]Value, error) {
	format := L.OptString(args, 1, "%c")
	var tm time.Time
	if arg(args, 2) == nil {
		tm = time.Now()
	} else {
		tm = time.Unix(L.CheckInt(args, 2), 0)
	}
	utc := false
	if strings.HasPrefix(format, "!") {
		utc = true
		format = format[1:]
	}
	if utc {
		tm = tm.UTC()
	} else {
		tm = tm.Local()
	}
	if y := int64(tm.Year()) - 1900; y > 2147483647 || y < -2147483648 {
		L.errorf("date result cannot be represented in this installation")
	}
	if strings.HasPrefix(format, "*t") {
		t := NewTable(0, 9)
		setDateFields(t, tm)
		return []Value{t}, nil
	}
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		// check the conversion against the valid options (as in the
		// reference implementation: '|' starts options one char longer)
		rest := format[i+1:]
		ok := false
		oplen := 1
		for j := 0; j < len(strftimeOptions) && oplen <= len(rest); j += oplen {
			if strftimeOptions[j] == '|' {
				oplen++
			} else if j+oplen <= len(strftimeOptions) && rest[:oplen] == strftimeOptions[j:j+oplen] {
				ok = true
				break
			}
		}
		if !ok {
			L.ArgError(1, fmt.Sprintf("invalid conversion specifier '%%%s'", rest[:min(len(rest), 2)]))
		}
		conv := rest[0]
		if conv == 'E' || conv == 'O' {
			conv = rest[1]
			i++
		}
		i++
		b.WriteString(strftime(conv, tm))
	}
	return []Value{b.String()}, nil
}

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
var months = []string{"January", "February", "March", "April", "May", "June", "July",
	"August", "September", "October", "November", "December"}

func isoWeek(tm time.Time) (int, int) { return tm.ISOWeek() }

func strftime(c byte, tm time.Time) string {
	switch c {
	case 'a':
		return weekdays[tm.Weekday()][:3]
	case 'A':
		return weekdays[tm.Weekday()]
	case 'b', 'h':
		return months[tm.Month()-1][:3]
	case 'B':
		return months[tm.Month()-1]
	case 'c':
		return fmt.Sprintf("%s %s %2d %02d:%02d:%02d %d", weekdays[tm.Weekday()][:3],
			months[tm.Month()-1][:3], tm.Day(), tm.Hour(), tm.Minute(), tm.Second(), tm.Year())
	case 'C':
		return fmt.Sprintf("%02d", tm.Year()/100)
	case 'd':
		return fmt.Sprintf("%02d", tm.Day())
	case 'D':
		return fmt.Sprintf("%02d/%02d/%02d", tm.Month(), tm.Day(), tm.Year()%100)
	case 'e':
		return fmt.Sprintf("%2d", tm.Day())
	case 'F':
		return fmt.Sprintf("%d-%02d-%02d", tm.Year(), tm.Month(), tm.Day())
	case 'g':
		y, _ := isoWeek(tm)
		return fmt.Sprintf("%02d", y%100)
	case 'G':
		y, _ := isoWeek(tm)
		return fmt.Sprintf("%d", y)
	case 'H':
		return fmt.Sprintf("%02d", tm.Hour())
	case 'I':
		h := tm.Hour() % 12
		if h == 0 {
			h = 12
		}
		return fmt.Sprintf("%02d", h)
	case 'j':
		return fmt.Sprintf("%03d", tm.YearDay())
	case 'm':
		return fmt.Sprintf("%02d", tm.Month())
	case 'M':
		return fmt.Sprintf("%02d", tm.Minute())
	case 'n':
		return "\n"
	case 'p':
		if tm.Hour() < 12 {
			return "AM"
		}
		return "PM"
	case 'r':
		return strftime('I', tm) + ":" + strftime('M', tm) + ":" + strftime('S', tm) + " " + strftime('p', tm)
	case 'R':
		return fmt.Sprintf("%02d:%02d", tm.Hour(), tm.Minute())
	case 'S':
		return fmt.Sprintf("%02d", tm.Second())
	case 't':
		return "\t"
	case 'T':
		return fmt.Sprintf("%02d:%02d:%02d", tm.Hour(), tm.Minute(), tm.Second())
	case 'u':
		wd := int(tm.Weekday())
		if wd == 0 {
			wd = 7
		}
		return fmt.Sprintf("%d", wd)
	case 'U':
		return fmt.Sprintf("%02d", (tm.YearDay()+6-int(tm.Weekday()))/7)
	case 'V':
		_, w := isoWeek(tm)
		return fmt.Sprintf("%02d", w)
	case 'w':
		return fmt.Sprintf("%d", tm.Weekday())
	case 'W':
		wd := (int(tm.Weekday()) + 6) % 7
		return fmt.Sprintf("%02d", (tm.YearDay()+6-wd)/7)
	case 'x':
		return fmt.Sprintf("%02d/%02d/%02d", tm.Month(), tm.Day(), tm.Year()%100)
	case 'X':
		return fmt.Sprintf("%02d:%02d:%02d", tm.Hour(), tm.Minute(), tm.Second())
	case 'y':
		return fmt.Sprintf("%02d", tm.Year()%100)
	case 'Y':
		return fmt.Sprintf("%d", tm.Year())
	case 'z':
		_, off := tm.Zone()
		sign := '+'
		if off < 0 {
			sign = '-'
			off = -off
		}
		return fmt.Sprintf("%c%02d%02d", sign, off/3600, (off%3600)/60)
	case 'Z':
		name, _ := tm.Zone()
		return name
	case '%':
		return "%"
	}
	return ""
}
