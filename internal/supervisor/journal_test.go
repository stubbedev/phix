package supervisor

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixedNow() time.Time {
	return time.Date(2026, 11, 21, 10, 0, 0, 123e6, time.FixedZone("CET", 3600))
}

const stamp = "2026-11-21T09:00:00.123Z "

func TestJournalPump(t *testing.T) {
	long := strings.Repeat("x", maxLineLength+10)
	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{"lines", "one\ntwo\r\n\nthree", []string{stamp + "one", stamp + "two", stamp, stamp + "three"}},
		{"long line splits", long + "\n", []string{stamp + long[:maxLineLength], stamp + long[maxLineLength:]}},
		{"nothing", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := newJournal(t.TempDir(), fixedNow)
			_, follow, cancel, err := j.Follow("u", 0)
			if err != nil {
				t.Fatal(err)
			}
			j.Pump("u", strings.NewReader(c.input), func(err error) { t.Error(err) })
			data, err := os.ReadFile(logPath(j.dir, "u"))
			if err != nil {
				t.Fatal(err)
			}
			var written []string
			if len(data) > 0 {
				written = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			}
			if !slices.Equal(written, c.want) {
				t.Errorf("log = %q, want %q", written, c.want)
			}
			cancel()
			var followed []string
			for l := range follow {
				followed = append(followed, l)
			}
			if !slices.Equal(followed, c.want) {
				t.Errorf("followed %q, want %q", followed, c.want)
			}
			if len(j.files) != 0 || len(j.subs) != 0 {
				t.Errorf("the journal keeps %d files and %d subscriber sets after the pump ended", len(j.files), len(j.subs))
			}
		})
	}
}

func TestJournalRotatesAndTails(t *testing.T) {
	j := newJournal(t.TempDir(), fixedNow)
	line := strings.Repeat("y", 1000)
	written := 0
	for written <= maxLogSize+len(stamp)+len(line) {
		if err := j.Append("u", line); err != nil {
			t.Fatal(err)
		}
		written += len(stamp) + len(line) + 1
	}
	if err := j.Append("u", "last"); err != nil {
		t.Fatal(err)
	}
	path := logPath(j.dir, "u")
	old, err := os.Stat(path + rotatedSuffix)
	if err != nil || old.Size() <= maxLogSize {
		t.Fatalf("rotated log %v, %v; want one just over %d bytes", old, err, maxLogSize)
	}
	cases := []struct {
		n    int
		want []string
	}{
		{0, nil},
		{1, []string{stamp + "last"}},
		{3, []string{stamp + line, stamp + line, stamp + "last"}},
	}
	for _, c := range cases {
		got, err := tail(path, c.n)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("tail %d = %d lines %v; want %q", c.n, len(got), err, c.want)
		}
	}
	all, err := tail(path, -1)
	if err != nil || len(all) != written/(len(stamp)+len(line)+1)+1 || all[len(all)-1] != stamp+"last" {
		t.Errorf("tail -1 = %d lines, %v", len(all), err)
	}
	if missing, err := tail(logPath(j.dir, "none"), -1); err != nil || missing != nil {
		t.Errorf("tail of a missing log = %q, %v", missing, err)
	}
}

func TestJournalDropsSlowFollowers(t *testing.T) {
	j := newJournal(t.TempDir(), fixedNow)
	_, follow, cancel, err := j.Follow("u", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	j.Pump("u", strings.NewReader(strings.Repeat("line\n", subscriberSlot+1)), func(err error) { t.Error(err) })
	n := 0
	for range follow {
		n++
	}
	if n != subscriberSlot {
		t.Errorf("a follower that never reads got %d lines before being dropped, want %d", n, subscriberSlot)
	}
}
