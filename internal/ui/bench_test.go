package ui

import (
	"io"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	benchRows      = 50
	benchCellWidth = 24
)

func benchTable(st Style) Table {
	t := Table{Header: []string{"Generation", "Date", "NixOS", "Kernel", "Size"}}
	for i := range benchRows {
		t.Rows = append(t.Rows, []string{
			st.Paint(strconv.Itoa(i), Bold, Green),
			"2026-12-" + strconv.Itoa(1+i%28) + " 12:00:00",
			"26.05.20261219." + strings.Repeat("a", i%8),
			"6.18." + strconv.Itoa(i),
			Bytes(int64(i) << 26),
		})
	}
	return t
}

func BenchmarkTableRender(b *testing.B) {
	st := NewStyle(true, &Unicode)
	t := benchTable(st)
	b.ReportAllocs()
	for range b.N {
		if err := t.Render(io.Discard, st); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGutterWrite(b *testing.B) {
	chunk := []byte(strings.Repeat("building unit foo.service\nwarning: something odd\nerror: unit bar failed\n", 20))
	st := NewStyle(true, &Unicode)
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	for range b.N {
		g := Printer{W: io.Discard, Style: st}.Gutter(Notable)
		if _, err := g.Write(chunk); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPaint(b *testing.B) {
	st := NewStyle(true, &Unicode)
	b.ReportAllocs()
	for range b.N {
		st.Paint("hello-2.12.3", Bold, Cyan)
	}
}

func BenchmarkWidth(b *testing.B) {
	st := NewStyle(true, &Unicode)
	line := st.Paint("├─ ", Gray) + st.Paint("▹ ", Yellow) + "linux-6.18.63  " + st.Paint("buildPhase", Gray) + "  " + st.Paint("◔ 1m5s / 3m0s", Gray)
	b.ReportAllocs()
	for range b.N {
		Width(line)
	}
}

func BenchmarkTruncate(b *testing.B) {
	st := NewStyle(true, &Unicode)
	line := st.Paint("├─ ", Gray) + strings.Repeat(st.Paint("wörd ", Cyan), benchCellWidth)
	b.ReportAllocs()
	for range b.N {
		Truncate(line, benchCellWidth)
	}
}

func BenchmarkPadRight(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		PadRight("hello", benchCellWidth)
	}
}

func BenchmarkBytes(b *testing.B) {
	b.ReportAllocs()
	for i := range b.N {
		Bytes(int64(i) << 12)
		ByteProgress(int64(i)<<10, int64(i)<<12)
	}
}

func BenchmarkDuration(b *testing.B) {
	b.ReportAllocs()
	for i := range b.N {
		Duration(time.Duration(i%100000) * time.Second)
	}
}
