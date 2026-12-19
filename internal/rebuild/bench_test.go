package rebuild

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stubbedev/phix/internal/ui"
)

const benchGenerations = 200

func benchProfile(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	profiles := filepath.Join(dir, "profiles")
	profile := filepath.Join(profiles, "system")
	if err := os.MkdirAll(profiles, 0o755); err != nil {
		b.Fatal(err)
	}
	for id := 1; id <= benchGenerations; id++ {
		target := filepath.Join(dir, "store", "gen", generationPath("system", id))
		if err := os.MkdirAll(filepath.Join(target, "kernel-modules", "lib", "modules", "6.18.63"), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, nixosVersion), []byte("26.11\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		if err := os.Symlink(target, generationPath(profile, id)); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Base(generationPath(profile, benchGenerations)), profile); err != nil {
		b.Fatal(err)
	}
	return profile
}

func BenchmarkGenerations(b *testing.B) {
	profile := benchProfile(b)
	b.ReportAllocs()
	for b.Loop() {
		gens, err := ListGenerations(profile, "")
		if err != nil {
			b.Fatal(err)
		}
		if err := AddSystemInfo(profile, gens); err != nil {
			b.Fatal(err)
		}
		if err := WriteGenerations(io.Discard, ui.Style{}, gens); err != nil {
			b.Fatal(err)
		}
	}
}
