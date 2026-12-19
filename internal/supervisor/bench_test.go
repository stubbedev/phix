package supervisor

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/unit"
)

func BenchmarkJournalPump(b *testing.B) {
	const lines = 1000
	var input strings.Builder
	for i := range lines {
		fmt.Fprintf(&input, "2026-11-21 request %d served in 3ms from 192.0.2.%d\n", i, i%255)
	}
	data := []byte(input.String())
	j := newJournal(b.TempDir(), time.Now)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		j.Pump("chatty.service", bytes.NewReader(data), func(err error) { b.Fatal(err) })
	}
}

func benchManager(b *testing.B, units int) *Manager {
	b.Helper()
	h := newHarness(b)
	m := newManager(h.layout, Program{}, nil, systemEffects())
	set := &unit.Set{Units: map[unit.Name]*unit.Unit{}, Errors: map[unit.Name]error{}}
	for i := range units {
		n, err := unit.ParseName(fmt.Sprintf("svc-%03d.service", i))
		if err != nil {
			b.Fatal(err)
		}
		set.Units[n] = &unit.Unit{Name: n, Description: "Service", Service: &unit.ServiceConfig{}}
	}
	m.adopt(set)
	return m
}

func BenchmarkStatus(b *testing.B) {
	m := benchManager(b, 300)
	b.ReportAllocs()
	for b.Loop() {
		if r := m.status(nil); len(r.Status) != 300 {
			b.Fatalf("status has %d units", len(r.Status))
		}
	}
}
