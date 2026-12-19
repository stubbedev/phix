package ui

import (
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

type Attr string

const (
	Bold       Attr = "1"
	Faint      Attr = "2"
	Italic     Attr = "3"
	Red        Attr = "31"
	Green      Attr = "32"
	Yellow     Attr = "33"
	Blue       Attr = "34"
	Magenta    Attr = "35"
	Cyan       Attr = "36"
	Gray       Attr = "90"
	BrightCyan Attr = "96"
)

const (
	escape     = '\x1b'
	CSI        = string(escape) + "["
	sgrEnd     = 'm'
	reset      = CSI + "0" + string(sgrEnd)
	HideCursor = CSI + "?25l"
	ShowCursor = CSI + "?25h"
	ClearToEnd = CSI + "J"
	ClearLine  = CSI + "K"
	SyncStart  = CSI + "?2026h"
	SyncEnd    = CSI + "?2026l"
)

const (
	EnvNoColor       = "NO_COLOR"
	EnvForceColor    = "FORCE_COLOR"
	EnvCliColorForce = "CLICOLOR_FORCE"
	EnvTerm          = "TERM"
	TermDumb         = "dumb"
)

type Style struct {
	color bool
	icons *Icons
}

func NewStyle(color bool, icons *Icons) Style {
	return Style{color: color, icons: icons}
}

func (s Style) Color() bool { return s.color }

func (s Style) Icons() *Icons {
	if s.icons == nil {
		return &Unicode
	}
	return s.icons
}

func (s Style) Paint(text string, attrs ...Attr) string {
	if !s.color || len(attrs) == 0 || text == "" {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + len(CSI) + 3*len(attrs) + len(reset))
	b.WriteString(CSI)
	for i, a := range attrs {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(string(a))
	}
	b.WriteByte(sgrEnd)
	b.WriteString(text)
	b.WriteString(reset)
	return b.String()
}

func DetectColor(f *os.File, getenv func(string) string) bool {
	if getenv(EnvNoColor) != "" {
		return false
	}
	if getenv(EnvForceColor) != "" || getenv(EnvCliColorForce) != "" {
		return true
	}
	if getenv(EnvTerm) == TermDumb {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

func Strip(s string) string {
	if strings.IndexByte(s, escape) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if n := escapeLen(s[i:]); n > 0 {
			i += n
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func Width(s string) int {
	n := 0
	for {
		i := strings.IndexByte(s, escape)
		if i < 0 {
			return n + utf8.RuneCountInString(s)
		}
		n += utf8.RuneCountInString(s[:i])
		if e := escapeLen(s[i:]); e > 0 {
			s = s[i+e:]
			continue
		}
		n++
		s = s[i+1:]
	}
}

func Truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if Width(s) <= width {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	visible := 0
	styled := false
	for i := 0; i < len(s); {
		if n := escapeLen(s[i:]); n > 0 {
			b.WriteString(s[i : i+n])
			styled = true
			i += n
			continue
		}
		if visible == width-1 {
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteRune(r)
		visible++
		i += size
	}
	b.WriteString(Ellipsis)
	if styled {
		b.WriteString(reset)
	}
	return b.String()
}

func PadRight(s string, width int) string {
	gap := width - Width(s)
	if gap <= 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + gap)
	b.WriteString(s)
	for range gap {
		b.WriteByte(' ')
	}
	return b.String()
}

func escapeLen(s string) int {
	if !strings.HasPrefix(s, CSI) {
		return 0
	}
	for i := len(CSI); i < len(s); i++ {
		if c := s[i]; c >= 0x40 && c <= 0x7e {
			return i + 1
		}
	}
	return len(s)
}

const (
	Ellipsis    = "…"
	byteUnit    = 1024
	byteSymbol  = " B"
	unitPrefix  = "KMGTP"
	unitSuffix  = "iB"
	unitSep     = " / "
	maxExponent = len(unitPrefix) - 1
	numberBuf   = 48
)

func Bytes(n int64) string {
	var buf [numberBuf]byte
	b := buf[:0]
	if n < 0 {
		b = append(b, '-')
		n = -n
	}
	if n < byteUnit {
		return string(append(strconv.AppendInt(b, n, 10), byteSymbol...))
	}
	exp := byteExponent(n)
	b = strconv.AppendFloat(b, scaleBytes(n, exp), 'f', 2, 64)
	return string(appendUnit(b, exp))
}

func ByteProgress(done, total int64) string {
	var buf [numberBuf]byte
	if total < byteUnit {
		b := strconv.AppendInt(buf[:0], done, 10)
		b = append(b, unitSep...)
		b = strconv.AppendInt(b, total, 10)
		return string(append(b, byteSymbol...))
	}
	exp := byteExponent(total)
	b := strconv.AppendFloat(buf[:0], scaleBytes(done, exp), 'f', 1, 64)
	b = append(b, unitSep...)
	b = strconv.AppendFloat(b, scaleBytes(total, exp), 'f', 1, 64)
	return string(appendUnit(b, exp))
}

func appendUnit(b []byte, exp int) []byte {
	return append(append(append(b, ' '), unitPrefix[exp]), unitSuffix...)
}

func byteExponent(n int64) int {
	exp := 0
	for value := float64(n) / byteUnit; value >= byteUnit && exp < maxExponent; value /= byteUnit {
		exp++
	}
	return exp
}

func scaleBytes(n int64, exp int) float64 {
	value := float64(n) / byteUnit
	for range exp {
		value /= byteUnit
	}
	return value
}

var durationUnits = [...]struct {
	size  int64
	label byte
}{
	{86400, 'd'},
	{3600, 'h'},
	{60, 'm'},
	{1, 's'},
}

func Duration(d time.Duration) string {
	secs := int64(max(d, 0) / time.Second)
	var buf [numberBuf]byte
	for i, u := range durationUnits[:len(durationUnits)-1] {
		if secs >= u.size {
			next := durationUnits[i+1]
			b := append(strconv.AppendInt(buf[:0], secs/u.size, 10), u.label)
			return string(append(strconv.AppendInt(b, secs%u.size/next.size, 10), next.label))
		}
	}
	return string(append(strconv.AppendInt(buf[:0], secs, 10), durationUnits[len(durationUnits)-1].label))
}
