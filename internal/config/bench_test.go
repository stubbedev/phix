package config

import "testing"

func BenchmarkParse(b *testing.B) {
	data := []byte(validConfig)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(data, env(nil)); err != nil {
			b.Fatal(err)
		}
	}
}
