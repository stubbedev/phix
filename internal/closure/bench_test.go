package closure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"github.com/stubbedev/phix/internal/ui"
)

const benchPaths = 4000

func benchClosure(b *testing.B, generation int) []byte {
	b.Helper()
	sizes := make(map[string]int64, benchPaths)
	var selected []string
	for i := range benchPaths {
		version := fmt.Sprintf("%d.%d.%d", i%7, i%13, generation*(i%3))
		name := fmt.Sprintf("pkg%d-%s@%d", i, version, i%10)
		sizes[name] = int64(i * 1024 * (generation + i%5))
		if i%4 == 0 {
			selected = append(selected, name)
		}
	}
	infos := map[string]pathInfo{}
	refs := make([]string, 0, len(sizes)+1)
	for name, size := range sizes {
		p := storePath(name)
		infos[p] = pathInfo{NarSize: size, References: []string{p}}
		refs = append(refs, p)
	}
	systemRefs := make([]string, len(selected))
	for i, name := range selected {
		systemRefs[i] = storePath(name)
	}
	infos[storePath("system-path")] = pathInfo{NarSize: 10, References: systemRefs}
	refs = append(refs, storePath("system-path"))
	infos[storePath(fmt.Sprintf("nixos-system-%d", generation))] = pathInfo{NarSize: 10, References: refs}
	data, err := json.Marshal(infos)
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func BenchmarkDecodeClosure(b *testing.B) {
	data := benchClosure(b, 1)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := decodeClosure(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

func benchPair(b *testing.B) (Closure, Closure) {
	b.Helper()
	oldC, err := decodeClosure(bytes.NewReader(benchClosure(b, 1)))
	if err != nil {
		b.Fatal(err)
	}
	newC, err := decodeClosure(bytes.NewReader(benchClosure(b, 2)))
	if err != nil {
		b.Fatal(err)
	}
	return oldC, newC
}

func BenchmarkDiff(b *testing.B) {
	oldC, newC := benchPair(b)
	b.ReportAllocs()
	for b.Loop() {
		Diff(oldC, newC)
	}
}

func BenchmarkRender(b *testing.B) {
	oldC, newC := benchPair(b)
	report := Diff(oldC, newC)
	st := ui.NewStyle(true, nil)
	b.ReportAllocs()
	for b.Loop() {
		if err := Render(io.Discard, st, report, RenderOptions{Full: true, FullFlag: "--full"}); err != nil {
			b.Fatal(err)
		}
	}
}
