package flake

import (
	"encoding/json"
	"fmt"
	"testing"
)

func benchLock(b *testing.B) []byte {
	b.Helper()
	nodes := map[string]any{}
	rootInputs := map[string]any{}
	for i := range 60 {
		name := fmt.Sprintf("input%d", i)
		rootInputs[name] = name
		inputs := map[string]any{"nixpkgs": []string{"nixpkgs"}}
		for j := range 3 {
			dep := fmt.Sprintf("%s-dep%d", name, j)
			inputs[dep] = dep
			nodes[dep] = map[string]any{"locked": map[string]any{"rev": fmt.Sprintf("%040x", i*10+j), "lastModified": 1794000000 + i}}
		}
		nodes[name] = map[string]any{"inputs": inputs, "locked": map[string]any{"type": "github", "owner": "o", "repo": name, "rev": fmt.Sprintf("%040x", i), "narHash": "sha256-x", "lastModified": 1794000000 + i}}
	}
	rootInputs["nixpkgs"] = "nixpkgs"
	nodes["nixpkgs"] = map[string]any{"locked": map[string]any{"rev": fmt.Sprintf("%040x", 999), "lastModified": 1794000000}}
	nodes["root"] = map[string]any{"inputs": rootInputs}
	data, err := json.Marshal(map[string]any{"root": "root", "version": 7, "nodes": nodes})
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func BenchmarkParsePins(b *testing.B) {
	data := benchLock(b)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := parsePins(data); err != nil {
			b.Fatal(err)
		}
	}
}
