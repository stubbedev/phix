package unit

import (
	"testing"
	"time"
)

func TestCalendarMatchesSystemdNormalization(t *testing.T) {
	cases := []struct{ in, normalized string }{
		{"Sat,Thu,Mon..Wed,Sat..Sun", "Mon..Thu,Sat,Sun *-*-* 00:00:00"},
		{"Mon,Sun 12-*-* 2,1:23", "Mon,Sun 2012-*-* 01,02:23:00"},
		{"Wed *-1", "Wed *-*-01 00:00:00"},
		{"Wed..Wed,Wed *-1", "Wed *-*-01 00:00:00"},
		{"Wed, 17:48", "Wed *-*-* 17:48:00"},
		{"Wed..Sat,Tue 12-10-17 1:2:3", "Tue..Sat 2012-10-17 01:02:03"},
		{"*-*-7 0:0:0", "*-*-07 00:00:00"},
		{"10-15", "*-10-15 00:00:00"},
		{"monday *-12-* 17:00", "Mon *-12-* 17:00:00"},
		{"Mon,Fri *-*-3,1,2 *:30:45", "Mon,Fri *-*-01,02,03 *:30:45"},
		{"12,14,13,12:20,10,30", "*-*-* 12,13,14:10,20,30:00"},
		{"12..14:10,20,30", "*-*-* 12..14:10,20,30:00"},
		{"03-05 08:05:40", "*-03-05 08:05:40"},
		{"08:05:40", "*-*-* 08:05:40"},
		{"05:40", "*-*-* 05:40:00"},
		{"Sat,Sun 12-05 08:05:40", "Sat,Sun *-12-05 08:05:40"},
		{"Sat,Sun 08:05:40", "Sat,Sun *-*-* 08:05:40"},
		{"2003-03-05 05:40", "2003-03-05 05:40:00"},
		{"2003-02..04-05", "2003-02..04-05 00:00:00"},
		{"2003-03-05 05:40 UTC", "2003-03-05 05:40:00 UTC"},
		{"2003-03-05", "2003-03-05 00:00:00"},
		{"03-05", "*-03-05 00:00:00"},
		{"minutely", "*-*-* *:*:00"},
		{"hourly", "*-*-* *:00:00"},
		{"daily", "*-*-* 00:00:00"},
		{"daily UTC", "*-*-* 00:00:00 UTC"},
		{"monthly", "*-*-01 00:00:00"},
		{"weekly", "Mon *-*-* 00:00:00"},
		{"weekly Pacific/Auckland", "Mon *-*-* 00:00:00 Pacific/Auckland"},
		{"quarterly", "*-01,04,07,10-01 00:00:00"},
		{"semiannually", "*-01,07-01 00:00:00"},
		{"yearly", "*-01-01 00:00:00"},
		{"annually", "*-01-01 00:00:00"},
		{"*:2/3", "*-*-* *:02/3:00"},
		{"Mon *-05~07/1", "Mon *-05-25..31 00:00:00"},
	}
	starts := []time.Time{
		time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(2002, 6, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 21, 10, 30, 15, 0, time.UTC),
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := ParseCalendar(c.in, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			want, err := ParseCalendar(c.normalized, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			for _, from := range starts {
				at := from
				for range 5 {
					g, gok := got.Next(at)
					w, wok := want.Next(at)
					if gok != wok || !g.Equal(w) {
						t.Fatalf("after %v: %q elapses at %v (%v), %q at %v (%v)", at, c.in, g, gok, c.normalized, w, wok)
					}
					if !gok {
						break
					}
					at = g
				}
			}
		})
	}
}

func TestCalendarNextElapses(t *testing.T) {
	from := time.Date(2026, 11, 21, 10, 30, 15, 0, time.UTC)
	day := func(y int, m time.Month, d, h, mi, s int) time.Time { return time.Date(y, m, d, h, mi, s, 0, time.UTC) }
	cases := []struct {
		spec string
		want []time.Time
	}{
		{"weekly", []time.Time{day(2026, 11, 23, 0, 0, 0), day(2026, 11, 30, 0, 0, 0)}},
		{"daily", []time.Time{day(2026, 11, 22, 0, 0, 0)}},
		{"hourly", []time.Time{day(2026, 11, 21, 11, 0, 0)}},
		{"minutely", []time.Time{day(2026, 11, 21, 10, 31, 0), day(2026, 11, 21, 10, 32, 0)}},
		{"monthly", []time.Time{day(2026, 12, 1, 0, 0, 0), day(2027, 1, 1, 0, 0, 0)}},
		{"yearly", []time.Time{day(2027, 1, 1, 0, 0, 0)}},
		{"quarterly", []time.Time{day(2027, 1, 1, 0, 0, 0), day(2027, 4, 1, 0, 0, 0)}},
		{"semiannually", []time.Time{day(2027, 1, 1, 0, 0, 0), day(2027, 7, 1, 0, 0, 0)}},
		{"*:0/15", []time.Time{day(2026, 11, 21, 10, 45, 0), day(2026, 11, 21, 11, 0, 0)}},
		{"*:*:0/20", []time.Time{day(2026, 11, 21, 10, 30, 20), day(2026, 11, 21, 10, 30, 40), day(2026, 11, 21, 10, 31, 0)}},
		{"Mon..Fri 09:00", []time.Time{day(2026, 11, 23, 9, 0, 0), day(2026, 11, 24, 9, 0, 0)}},
		{"Fri..Mon 09:00", []time.Time{day(2026, 11, 22, 9, 0, 0), day(2026, 11, 23, 9, 0, 0), day(2026, 11, 27, 9, 0, 0)}},
		{"Sat,Sun *-*-* 12:00:00", []time.Time{day(2026, 11, 21, 12, 0, 0), day(2026, 11, 22, 12, 0, 0)}},
		{"*-02~01 03:00", []time.Time{day(2027, 2, 28, 3, 0, 0), day(2028, 2, 29, 3, 0, 0)}},
		{"*-02~03", []time.Time{day(2027, 2, 26, 0, 0, 0), day(2028, 2, 27, 0, 0, 0)}},
		{"*-02~1..3", []time.Time{day(2027, 2, 26, 0, 0, 0), day(2027, 2, 27, 0, 0, 0), day(2027, 2, 28, 0, 0, 0), day(2028, 2, 27, 0, 0, 0)}},
		{"*-*~01", []time.Time{day(2026, 11, 30, 0, 0, 0), day(2026, 12, 31, 0, 0, 0), day(2027, 1, 31, 0, 0, 0)}},
		{"Mon *-05~07/1", []time.Time{day(2027, 5, 31, 0, 0, 0), day(2028, 5, 29, 0, 0, 0)}},
		{"*-*~07/2", []time.Time{day(2026, 11, 24, 0, 0, 0), day(2026, 11, 26, 0, 0, 0), day(2026, 11, 28, 0, 0, 0), day(2026, 11, 30, 0, 0, 0), day(2026, 12, 25, 0, 0, 0)}},
		{"*-*-29 12:00", []time.Time{day(2026, 11, 29, 12, 0, 0), day(2026, 12, 29, 12, 0, 0), day(2027, 1, 29, 12, 0, 0), day(2027, 3, 29, 12, 0, 0)}},
		{"*-*-31", []time.Time{day(2026, 12, 31, 0, 0, 0), day(2027, 1, 31, 0, 0, 0), day(2027, 3, 31, 0, 0, 0)}},
		{"*-*-01 00:00:00", []time.Time{day(2026, 12, 1, 0, 0, 0)}},
		{"2027-01-01 00:00 UTC", []time.Time{day(2027, 1, 1, 0, 0, 0)}},
		{"27-01-01", []time.Time{day(2027, 1, 1, 0, 0, 0)}},
		{"2026..2028-02-29", []time.Time{day(2028, 2, 29, 0, 0, 0)}},
		{"Fri *-*-13", []time.Time{day(2027, 8, 13, 0, 0, 0)}},
	}
	for _, c := range cases {
		t.Run(c.spec, func(t *testing.T) {
			cal, err := ParseCalendar(c.spec, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			if cal.String() != c.spec {
				t.Errorf("String() = %q", cal.String())
			}
			at := from
			for i, want := range c.want {
				got, ok := cal.Next(at)
				if !ok || !got.Equal(want) {
					t.Fatalf("elapse %d after %v = %v (ok %v), want %v", i, at, got, ok, want)
				}
				at = got
			}
		})
	}
}

func TestCalendarLastElapse(t *testing.T) {
	cal, err := ParseCalendar("2030-01-01", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := cal.Next(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Errorf("a calendar past its only elapse = %v, want none", got)
	}
}

func TestCalendarTimezones(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		spec  string
		local *time.Location
		want  time.Time
	}{
		{"*-*-* 12:00", berlin, time.Date(2026, 11, 21, 11, 0, 0, 0, time.UTC)},
		{"*-*-* 12:00 UTC", berlin, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)},
		{"*-*-* 12:00 Europe/Berlin", time.UTC, time.Date(2026, 11, 21, 11, 0, 0, 0, time.UTC)},
		{"daily Asia/Tokyo", time.UTC, time.Date(2026, 11, 21, 15, 0, 0, 0, time.UTC)},
	}
	from := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	for _, c := range cases {
		cal, err := ParseCalendar(c.spec, c.local)
		if err != nil {
			t.Fatalf("ParseCalendar(%q): %v", c.spec, err)
		}
		if got, ok := cal.Next(from); !ok || !got.Equal(c.want) {
			t.Errorf("%q in %s after %v = %v, %v; want %v", c.spec, c.local, from, got, ok, c.want)
		}
	}
}

func TestParseCalendarErrors(t *testing.T) {
	for _, bad := range []string{
		"", "*-02-30", "Funday", "25:00", "*-*-* 00:00:00.5", "*-13-01", "*-*-* 00:60", "*:0/0", "*:5..1",
		"1969-01-01", "2200-01-01", "Wed..Sat,Tue 12-10-15 1:2:3", "*-*-* 1:2:3:4", "1-2-3-4", "Mon Tue", "daily extra", "*-*-x", "Mon..Funday",
	} {
		if _, err := ParseCalendar(bad, time.UTC); err == nil {
			t.Errorf("ParseCalendar(%q) succeeded, want an error", bad)
		}
	}
}
