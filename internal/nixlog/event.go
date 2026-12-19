package nixlog

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/stubbedev/phix/internal/storepath"
)

const linePrefix = "@nix "

type Action int

const (
	ActionStart Action = iota + 1
	ActionStop
	ActionResult
	ActionMsg
)

var actionNames = [...]string{
	ActionStart:  "start",
	ActionStop:   "stop",
	ActionResult: "result",
	ActionMsg:    "msg",
}

func (a Action) String() string { return actionNames[a] }

func parseAction(name []byte) (Action, bool) {
	for a := ActionStart; a <= ActionMsg; a++ {
		if string(name) == actionNames[a] {
			return a, true
		}
	}
	return 0, false
}

type ActivityType int

const (
	ActivityCopyPath      ActivityType = 100
	ActivityFileTransfer  ActivityType = 101
	ActivityRealise       ActivityType = 102
	ActivityCopyPaths     ActivityType = 103
	ActivityBuilds        ActivityType = 104
	ActivityBuild         ActivityType = 105
	ActivitySubstitute    ActivityType = 108
	ActivityPostBuildHook ActivityType = 110
)

type ResultType int

const (
	ResultBuildLogLine     ResultType = 101
	ResultSetPhase         ResultType = 104
	ResultProgress         ResultType = 105
	ResultSetExpected      ResultType = 106
	ResultPostBuildLogLine ResultType = 107
)

type Level int

const LevelInfo Level = 3

const (
	keyAction = "action"
	keyID     = "id"
	keyParent = "parent"
	keyLevel  = "level"
	keyType   = "type"
	keyText   = "text"
	keyMsg    = "msg"
	keyFields = "fields"
)

type Event struct {
	Action Action
	ID     uint64
	Parent uint64
	Level  Level
	Type   int
	Text   []byte
	Msg    []byte
	fields []field
}

type fieldKind uint8

const (
	fieldOther fieldKind = iota
	fieldString
	fieldInt
)

type field struct {
	kind fieldKind
	str  []byte
	num  int64
}

func (e Event) StringField(i int) ([]byte, bool) {
	if i >= len(e.fields) || e.fields[i].kind != fieldString {
		return nil, false
	}
	return e.fields[i].str, true
}

func (e Event) IntField(i int) (int64, bool) {
	if i >= len(e.fields) || e.fields[i].kind != fieldInt {
		return 0, false
	}
	return e.fields[i].num, true
}

type decoder struct {
	fields  []field
	scratch []byte
}

func (d *decoder) decode(line []byte) (Event, bool, error) {
	payload, ok := bytes.CutPrefix(line, []byte(linePrefix))
	if !ok {
		return Event{}, false, nil
	}
	d.fields, d.scratch = d.fields[:0], d.scratch[:0]
	s := scanner{data: payload, scratch: d.scratch}
	ev, err := s.event(d.fields)
	d.scratch = s.scratch
	d.fields = ev.fields
	if err != nil {
		return Event{}, true, fmt.Errorf("decoding nix log event %q: %w", payload, err)
	}
	return ev, true, nil
}

type scanner struct {
	data    []byte
	pos     int
	scratch []byte
}

var (
	errUnexpectedEnd = errors.New("unexpected end of input")
	errOverflow      = errors.New("number out of range")
)

func (s *scanner) errorf(format string, args ...any) error {
	return fmt.Errorf("offset %d: "+format, append([]any{s.pos}, args...)...)
}

var jsonSpace = [256]bool{' ': true, '\t': true, '\n': true, '\r': true}

func (s *scanner) skipSpace() {
	for s.pos < len(s.data) && jsonSpace[s.data[s.pos]] {
		s.pos++
	}
}

func (s *scanner) peek() (byte, error) {
	s.skipSpace()
	if s.pos >= len(s.data) {
		return 0, errUnexpectedEnd
	}
	return s.data[s.pos], nil
}

func (s *scanner) expect(want byte) error {
	c, err := s.peek()
	if err != nil {
		return err
	}
	if c != want {
		return s.errorf("got %q, want %q", c, want)
	}
	s.pos++
	return nil
}

func (s *scanner) event(fields []field) (Event, error) {
	ev := Event{fields: fields}
	if err := s.expect('{'); err != nil {
		return ev, err
	}
	var action []byte
	for first := true; ; first = false {
		c, err := s.peek()
		if err != nil {
			return ev, err
		}
		if c == '}' {
			s.pos++
			break
		}
		if !first {
			if err := s.expect(','); err != nil {
				return ev, err
			}
		}
		key, err := s.str()
		if err != nil {
			return ev, err
		}
		if err := s.expect(':'); err != nil {
			return ev, err
		}
		if err := s.member(&ev, &action, key); err != nil {
			return ev, fmt.Errorf("%s: %w", key, err)
		}
	}
	if s.skipSpace(); s.pos != len(s.data) {
		return ev, s.errorf("trailing data after the event")
	}
	a, ok := parseAction(action)
	if !ok {
		return ev, fmt.Errorf("unknown action %q", action)
	}
	ev.Action = a
	return ev, nil
}

func (s *scanner) member(ev *Event, action *[]byte, key []byte) error {
	if s.null() {
		return nil
	}
	var err error
	switch string(key) {
	case keyAction:
		*action, err = s.str()
	case keyID:
		ev.ID, err = s.uint()
	case keyParent:
		ev.Parent, err = s.uint()
	case keyLevel:
		var n int64
		n, err = s.integer()
		ev.Level = Level(n)
	case keyType:
		var n int64
		n, err = s.integer()
		ev.Type = int(n)
	case keyText:
		ev.Text, err = s.str()
	case keyMsg:
		ev.Msg, err = s.str()
	case keyFields:
		ev.fields, err = s.fieldList(ev.fields[:0])
	default:
		err = s.skipValue()
	}
	return err
}

func (s *scanner) null() bool {
	s.skipSpace()
	return s.literal(literalNull)
}

func (s *scanner) literal(lit string) bool {
	if end := s.pos + len(lit); end > len(s.data) || string(s.data[s.pos:end]) != lit {
		return false
	}
	s.pos += len(lit)
	return true
}

func (s *scanner) fieldList(out []field) ([]field, error) {
	if err := s.expect('['); err != nil {
		return out, err
	}
	for first := true; ; first = false {
		c, err := s.peek()
		if err != nil {
			return out, err
		}
		if c == ']' {
			s.pos++
			return out, nil
		}
		if !first {
			if err := s.expect(','); err != nil {
				return out, err
			}
			if c, err = s.peek(); err != nil {
				return out, err
			}
		}
		f, err := s.field(c)
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
}

func (s *scanner) field(c byte) (field, error) {
	switch {
	case c == '"':
		str, err := s.str()
		return field{kind: fieldString, str: str}, err
	case c == '-' || storepath.IsDigit(c):
		n, isInt, err := s.number()
		if !isInt {
			return field{}, err
		}
		return field{kind: fieldInt, num: n}, err
	}
	return field{}, s.skipValue()
}

func (s *scanner) str() ([]byte, error) {
	if err := s.expect('"'); err != nil {
		return nil, err
	}
	rest := s.data[s.pos:]
	end := bytes.IndexByte(rest, '"')
	if end < 0 {
		return nil, errUnexpectedEnd
	}
	if esc := bytes.IndexByte(rest[:end], '\\'); esc >= 0 {
		start := s.pos
		s.pos += esc
		return s.unescape(start)
	}
	s.pos += end + 1
	return rest[:end:end], nil
}

func (s *scanner) unescape(start int) ([]byte, error) {
	from := len(s.scratch)
	s.scratch = append(s.scratch, s.data[start:s.pos]...)
	for s.pos < len(s.data) {
		c := s.data[s.pos]
		switch c {
		case '"':
			s.pos++
			return s.scratch[from:len(s.scratch):len(s.scratch)], nil
		case '\\':
			if err := s.escape(); err != nil {
				return nil, err
			}
			continue
		}
		s.scratch = append(s.scratch, c)
		s.pos++
	}
	return nil, errUnexpectedEnd
}

var simpleEscapes = [256]byte{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

func (s *scanner) escape() error {
	if s.pos+1 >= len(s.data) {
		return errUnexpectedEnd
	}
	c := s.data[s.pos+1]
	if r := simpleEscapes[c]; r != 0 {
		s.scratch = append(s.scratch, r)
		s.pos += 2
		return nil
	}
	if c != 'u' {
		return s.errorf("invalid escape %q", c)
	}
	r, err := s.hex4(s.pos + 2)
	if err != nil {
		return err
	}
	s.pos += 6
	if utf16.IsSurrogate(r) {
		r = s.lowSurrogate(r)
	}
	s.scratch = utf8.AppendRune(s.scratch, r)
	return nil
}

func (s *scanner) lowSurrogate(high rune) rune {
	if !s.literal(`\u`) {
		return utf8.RuneError
	}
	low, err := s.hex4(s.pos)
	if pair := utf16.DecodeRune(high, low); err == nil && pair != utf8.RuneError {
		s.pos += 4
		return pair
	}
	s.pos -= 2
	return utf8.RuneError
}

func (s *scanner) hex4(at int) (rune, error) {
	if at+4 > len(s.data) {
		return 0, errUnexpectedEnd
	}
	var r rune
	for _, c := range s.data[at : at+4] {
		var v byte
		switch {
		case storepath.IsDigit(c):
			v = c - '0'
		case c >= 'a' && c <= 'f':
			v = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			v = c - 'A' + 10
		default:
			return 0, s.errorf("invalid \\u escape")
		}
		r = r<<4 | rune(v)
	}
	return r, nil
}

const maxIntDigits = 19

func (s *scanner) number() (int64, bool, error) {
	s.skipSpace()
	start := s.pos
	negative := s.pos < len(s.data) && s.data[s.pos] == '-'
	if negative {
		s.pos++
	}
	intStart := s.pos
	if !s.digits() || (s.data[intStart] == '0' && s.pos-intStart > 1) {
		return 0, false, s.errorf("malformed number %q", s.data[start:s.pos])
	}
	intPart := s.data[intStart:s.pos]
	isInt := true
	if s.pos < len(s.data) && s.data[s.pos] == '.' {
		isInt = false
		if s.pos++; !s.digits() {
			return 0, false, s.errorf("malformed number %q", s.data[start:s.pos])
		}
	}
	if s.pos < len(s.data) && (s.data[s.pos] == 'e' || s.data[s.pos] == 'E') {
		isInt = false
		if s.pos++; s.pos < len(s.data) && (s.data[s.pos] == '+' || s.data[s.pos] == '-') {
			s.pos++
		}
		if !s.digits() {
			return 0, false, s.errorf("malformed number %q", s.data[start:s.pos])
		}
	}
	if !isInt || len(intPart) > maxIntDigits {
		return 0, false, nil
	}
	var n uint64
	for _, c := range intPart {
		n = n*10 + uint64(c-'0')
	}
	switch {
	case negative && n <= math.MaxInt64+1:
		return -int64(n-1) - 1, true, nil //nolint:gosec
	case !negative && n <= math.MaxInt64:
		return int64(n), true, nil
	}
	return 0, false, nil
}

func (s *scanner) digits() bool {
	start := s.pos
	for s.pos < len(s.data) && storepath.IsDigit(s.data[s.pos]) {
		s.pos++
	}
	return s.pos > start
}

func (s *scanner) integer() (int64, error) {
	n, isInt, err := s.number()
	if err == nil && !isInt {
		err = errOverflow
	}
	return n, err
}

func (s *scanner) uint() (uint64, error) {
	n, err := s.integer()
	if err == nil && n < 0 {
		err = errOverflow
	}
	return uint64(n), err //nolint:gosec
}

const (
	literalNull  = "null"
	literalTrue  = "true"
	literalFalse = "false"
)

func (s *scanner) skipValue() error {
	c, err := s.peek()
	if err != nil {
		return err
	}
	switch {
	case c == '"':
		_, err := s.str()
		return err
	case c == '-' || storepath.IsDigit(c):
		_, _, err := s.number()
		return err
	case c == '[':
		return s.skipContainer(']', func() error { return s.skipValue() })
	case c == '{':
		return s.skipContainer('}', func() error {
			if _, err := s.str(); err != nil {
				return err
			}
			if err := s.expect(':'); err != nil {
				return err
			}
			return s.skipValue()
		})
	}
	if s.literal(literalNull) || s.literal(literalTrue) || s.literal(literalFalse) {
		return nil
	}
	return s.errorf("unexpected %q", c)
}

func (s *scanner) skipContainer(closing byte, element func() error) error {
	s.pos++
	for first := true; ; first = false {
		c, err := s.peek()
		if err != nil {
			return err
		}
		if c == closing {
			s.pos++
			return nil
		}
		if !first {
			if err := s.expect(','); err != nil {
				return err
			}
		}
		if err := element(); err != nil {
			return err
		}
	}
}
