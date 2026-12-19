package unit

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	minYear = 1970
	maxYear = 2199
)

var calendarShorthands = map[string]string{
	"minutely":     "*-*-* *:*:00",
	"hourly":       "*-*-* *:00:00",
	"daily":        "*-*-* 00:00:00",
	"weekly":       "Mon *-*-* 00:00:00",
	"monthly":      "*-*-01 00:00:00",
	"quarterly":    "*-01,04,07,10-01 00:00:00",
	"semiannually": "*-01,07-01 00:00:00",
	"yearly":       "*-01-01 00:00:00",
	"annually":     "*-01-01 00:00:00",
}

var weekdayNames = []struct {
	short, long string
	day         time.Weekday
}{
	{"Mon", "Monday", time.Monday},
	{"Tue", "Tuesday", time.Tuesday},
	{"Wed", "Wednesday", time.Wednesday},
	{"Thu", "Thursday", time.Thursday},
	{"Fri", "Friday", time.Friday},
	{"Sat", "Saturday", time.Saturday},
	{"Sun", "Sunday", time.Sunday},
}

type field struct {
	name   string
	lo, hi int
}

var (
	yearField   = field{"year", minYear, maxYear}
	monthField  = field{"month", 1, 12}
	dayField    = field{"day", 1, 31}
	hourField   = field{"hour", 0, 23}
	minuteField = field{"minute", 0, 59}
	secondField = field{"second", 0, 59}
)

const (
	setWords        = 4
	twoDigitYearCut = 70
)

type valueSet struct {
	min  int
	bits [setWords]uint64
}

func emptySet(f field) valueSet { return valueSet{min: f.lo} }

func fullSet(f field) valueSet {
	s := emptySet(f)
	for v := f.lo; v <= f.hi; v++ {
		s.add(v)
	}
	return s
}

func singleSet(f field, v int) valueSet {
	s := emptySet(f)
	s.add(v)
	return s
}

func (s *valueSet) add(v int) {
	i := v - s.min
	s.bits[i/64] |= 1 << (i % 64)
}

func (s valueSet) has(v int) bool {
	i := v - s.min
	return i >= 0 && i < setWords*64 && s.bits[i/64]&(1<<(i%64)) != 0
}

func (s valueSet) next(v int) (int, bool) {
	i := max(v-s.min, 0)
	for w := i / 64; w < setWords; w++ {
		word := s.bits[w]
		if w == i/64 {
			word &^= 1<<(i%64) - 1
		}
		if word != 0 {
			return s.min + w*64 + bits.TrailingZeros64(word), true
		}
	}
	return 0, false
}

type Calendar struct {
	spec     string
	weekdays [7]bool
	years    valueSet
	months   valueSet
	days     valueSet
	fromEnd  bool
	hours    valueSet
	minutes  valueSet
	seconds  valueSet
	location *time.Location
}

func (c Calendar) String() string { return c.spec }

func ParseCalendar(spec string, local *time.Location) (Calendar, error) {
	c, err := parseCalendar(spec, local)
	if err != nil {
		return Calendar{}, fmt.Errorf("calendar spec %q: %w", spec, err)
	}
	if _, ok := c.Next(time.Date(minYear, 1, 1, 0, 0, 0, 0, time.UTC)); !ok {
		return Calendar{}, fmt.Errorf("calendar spec %q never elapses", spec)
	}
	return c, nil
}

func parseCalendar(spec string, local *time.Location) (Calendar, error) {
	c := Calendar{
		spec:     spec,
		years:    fullSet(yearField),
		months:   fullSet(monthField),
		days:     fullSet(dayField),
		hours:    singleSet(hourField, 0),
		minutes:  singleSet(minuteField, 0),
		seconds:  singleSet(secondField, 0),
		location: local,
	}
	for i := range c.weekdays {
		c.weekdays[i] = true
	}
	tokens := strings.Fields(spec)
	if len(tokens) == 0 {
		return Calendar{}, errors.New("empty")
	}
	if loc, ok := timezoneToken(tokens[len(tokens)-1]); ok && len(tokens) > 1 {
		c.location = loc
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 1 {
		if expanded, ok := calendarShorthands[strings.ToLower(tokens[0])]; ok {
			tokens = strings.Fields(expanded)
		}
	}
	if len(tokens) > 0 && !strings.ContainsAny(tokens[0], "-:~*0123456789") {
		weekdays, err := parseWeekdays(tokens[0])
		if err != nil {
			return Calendar{}, err
		}
		c.weekdays = weekdays
		tokens = tokens[1:]
	}
	if len(tokens) > 0 && strings.ContainsAny(tokens[0], "-~") {
		if err := c.parseDate(tokens[0]); err != nil {
			return Calendar{}, err
		}
		tokens = tokens[1:]
	}
	if len(tokens) > 0 && strings.Contains(tokens[0], ":") {
		if err := c.parseTime(tokens[0]); err != nil {
			return Calendar{}, err
		}
		tokens = tokens[1:]
	}
	if len(tokens) > 0 {
		return Calendar{}, fmt.Errorf("unexpected %q", strings.Join(tokens, " "))
	}
	return c, nil
}

func timezoneToken(tok string) (*time.Location, bool) {
	if strings.ContainsAny(tok, ":*~,") || strings.Contains(tok, "..") {
		return nil, false
	}
	if _, err := parseWeekdays(tok); err == nil {
		return nil, false
	}
	loc, err := time.LoadLocation(tok)
	if err != nil || tok == "Local" {
		return nil, false
	}
	return loc, true
}

func parseWeekdays(tok string) ([7]bool, error) {
	var out [7]bool
	for item := range strings.SplitSeq(tok, ",") {
		if item == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(item, "..")
		if !isRange {
			lo, hi, isRange = strings.Cut(item, "-")
		}
		from, err := weekdayIndex(lo)
		if err != nil {
			return out, err
		}
		to := from
		if isRange {
			if to, err = weekdayIndex(hi); err != nil {
				return out, err
			}
		}
		for i := from; ; i = (i + 1) % 7 {
			out[weekdayNames[i].day] = true
			if i == to {
				break
			}
		}
	}
	return out, nil
}

func weekdayIndex(name string) (int, error) {
	for i, w := range weekdayNames {
		if strings.EqualFold(name, w.short) || strings.EqualFold(name, w.long) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%q is not a weekday", name)
}

func (c *Calendar) parseDate(tok string) error {
	head, dayPart, fromEnd := strings.Cut(tok, "~")
	c.fromEnd = fromEnd
	parts := strings.Split(head, "-")
	if !c.fromEnd {
		dayPart = parts[len(parts)-1]
		parts = parts[:len(parts)-1]
	}
	switch len(parts) {
	case 1:
		parts = []string{"*", parts[0]}
	case 2:
	default:
		return fmt.Errorf("date %q: want [YEAR-]MONTH-DAY or [YEAR-]MONTH~DAY", tok)
	}
	dayOrder := ascending
	if c.fromEnd {
		dayOrder = descending
	}
	var err error
	if c.years, err = parseComponent(parts[0], yearField, ascending); err != nil {
		return err
	}
	if c.months, err = parseComponent(parts[1], monthField, ascending); err != nil {
		return err
	}
	c.days, err = parseComponent(dayPart, dayField, dayOrder)
	return err
}

func (c *Calendar) parseTime(tok string) error {
	parts := strings.Split(tok, ":")
	if len(parts) == 2 {
		parts = append(parts, "00")
	}
	if len(parts) != 3 {
		return fmt.Errorf("time %q: want HOUR:MINUTE[:SECOND]", tok)
	}
	if strings.Contains(parts[2], ".") {
		return fmt.Errorf("time %q: fractional seconds are not supported", tok)
	}
	var err error
	if c.hours, err = parseComponent(parts[0], hourField, ascending); err != nil {
		return err
	}
	if c.minutes, err = parseComponent(parts[1], minuteField, ascending); err != nil {
		return err
	}
	c.seconds, err = parseComponent(parts[2], secondField, ascending)
	return err
}

type stepOrder int

const (
	ascending stepOrder = iota
	descending
)

func parseComponent(s string, f field, order stepOrder) (valueSet, error) {
	set := emptySet(f)
	for item := range strings.SplitSeq(s, ",") {
		base, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n <= 0 {
				return valueSet{}, fmt.Errorf("%s %q: repetition %q is not a positive integer", f.name, item, stepText)
			}
			step = n
		}
		from, to := f.lo, f.hi
		switch fromText, toText, isRange := strings.Cut(base, ".."); {
		case base == "*":
		case isRange:
			var err error
			if from, err = componentValue(fromText, f); err != nil {
				return valueSet{}, err
			}
			if to, err = componentValue(toText, f); err != nil {
				return valueSet{}, err
			}
			if to < from {
				return valueSet{}, fmt.Errorf("%s range %q runs backwards", f.name, base)
			}
		default:
			v, err := componentValue(base, f)
			if err != nil {
				return valueSet{}, err
			}
			switch {
			case !hasStep:
				from, to = v, v
			case order == ascending:
				from = v
			default:
				to = v
			}
		}
		if order == ascending {
			for v := from; v <= to; v += step {
				set.add(v)
			}
			continue
		}
		for v := to; v >= from; v -= step {
			set.add(v)
		}
	}
	return set, nil
}

func componentValue(s string, f field) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a number", f.name, s)
	}
	if f == yearField && len(s) <= 2 {
		v += 2000
		if v >= 2000+twoDigitYearCut {
			v -= 100
		}
	}
	if v < f.lo || v > f.hi {
		return 0, fmt.Errorf("%s %d is outside %d..%d", f.name, v, f.lo, f.hi)
	}
	return v, nil
}

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

func (c Calendar) nextDay(y int, m time.Month, d int, wd time.Weekday) (int, bool) {
	last := daysIn(y, m)
	for ; d <= last; d, wd = d+1, (wd+1)%7 {
		if !c.weekdays[wd] {
			continue
		}
		key := d
		if c.fromEnd {
			key = last - d + 1
		}
		if c.days.has(key) {
			return d, true
		}
	}
	return 0, false
}

func (c Calendar) Next(after time.Time) (time.Time, bool) {
	loc := c.location
	t := after.In(loc).Truncate(time.Second).Add(time.Second)
	at := func(y int, mo time.Month, d, h, mi, s int) time.Time {
		return time.Date(y, mo, d, h, mi, s, 0, loc)
	}
	for t.Year() <= maxYear {
		prev := t
		y, mo, d := t.Date()
		h, mi, s := t.Clock()
		ny, ok := c.years.next(y)
		if !ok {
			return time.Time{}, false
		}
		nmo, monthOK := c.months.next(int(mo))
		nd, dayOK := c.nextDay(y, mo, d, t.Weekday())
		nh, hourOK := c.hours.next(h)
		nmi, minuteOK := c.minutes.next(mi)
		ns, secondOK := c.seconds.next(s)
		switch {
		case ny != y:
			t = at(ny, 1, 1, 0, 0, 0)
		case !monthOK:
			t = at(y+1, 1, 1, 0, 0, 0)
		case nmo != int(mo):
			t = at(y, time.Month(nmo), 1, 0, 0, 0)
		case !dayOK:
			t = at(y, mo+1, 1, 0, 0, 0)
		case nd != d:
			t = at(y, mo, nd, 0, 0, 0)
		case !hourOK:
			t = at(y, mo, d+1, 0, 0, 0)
		case nh != h:
			t = at(y, mo, d, nh, 0, 0)
		case !minuteOK:
			t = at(y, mo, d, h+1, 0, 0)
		case nmi != mi:
			t = at(y, mo, d, h, nmi, 0)
		case !secondOK:
			t = at(y, mo, d, h, mi+1, 0)
		case ns != s:
			t = at(y, mo, d, h, mi, ns)
		default:
			return t, true
		}
		if !t.After(prev) {
			t = prev.Add(time.Second)
		}
	}
	return time.Time{}, false
}
