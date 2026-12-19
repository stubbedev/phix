package nixcmd

import (
	"slices"
	"testing"
)

func TestArgv(t *testing.T) {
	got := Argv("eval", "--json")
	want := []string{Program, experimentalFeatures, Features, "eval", "--json"}
	if !slices.Equal(got, want) {
		t.Fatalf("Argv = %q, want %q", got, want)
	}
	if cap(got) != len(got) {
		t.Fatalf("Argv allocated cap %d for len %d", cap(got), len(got))
	}
}
