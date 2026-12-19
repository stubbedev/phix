package storepath

import "testing"

var benchPaths = []string{
	Dir + hash + "-hello-2.12.3",
	Dir + hash + "-linux-6.18.63.drv",
	Dir + hash + "-source",
	Dir + hash + "-nixos-system-host-26.05.20261219.abcdef1",
	Dir + hash + "-vim-plugin-foo-unstable-2026-01-01",
}

func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	for i := range b.N {
		p := benchPaths[i%len(benchPaths)]
		Valid(p)
		Name(p)
		Package(p)
	}
}
