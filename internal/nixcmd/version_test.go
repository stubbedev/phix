package nixcmd

import (
	"errors"
	"slices"
	"testing"

	"github.com/stubbedev/phix/internal/proc/proctest"
)

func TestStoreInfoJSON(t *testing.T) {
	legacy := []string{jsonFlag}
	formatted := []string{jsonFlag, jsonFormatFlag, jsonFormatV1}
	cases := []struct {
		version string
		want    Version
		flags   []string
	}{
		{"nix (Nix) 2.35.6\n", Version{Implementation: "Nix", Major: 2, Minor: 35}, formatted},
		{"nix (Nix) 2.33.0\n", Version{Implementation: "Nix", Major: 2, Minor: 33}, formatted},
		{"nix (Nix) 2.33.0pre20251201_dirty\n", Version{Implementation: "Nix", Major: 2, Minor: 33}, formatted},
		{"nix (Nix) 3.0\n", Version{Implementation: "Nix", Major: 3, Minor: 0}, formatted},
		{"nix (Nix) 2.32.4\n", Version{Implementation: "Nix", Major: 2, Minor: 32}, legacy},
		{"nix (Nix) 2.18.1\n", Version{Implementation: "Nix", Major: 2, Minor: 18}, legacy},
		{"nix (Determinate Nix 3.11.2) 2.33.1\n", Version{Implementation: "Determinate Nix 3.11.2", Major: 2, Minor: 33}, formatted},
		{"nix (Determinate Nix 3.8.2) 2.30.1\n", Version{Implementation: "Determinate Nix 3.8.2", Major: 2, Minor: 30}, legacy},
		{"nix (Lix, like Nix) 2.93.3\nSystem type: x86_64-linux\n", Version{Implementation: "Lix, like Nix", Major: 2, Minor: 93}, legacy},
	}
	for _, c := range cases {
		t.Run(c.version, func(t *testing.T) {
			runner := new(proctest.Runner).On(proctest.Reply{Stdout: c.version}, Program, VersionFlag)
			nix := New(runner)
			for range 2 {
				v, err := nix.Version(t.Context())
				if err != nil || v != c.want {
					t.Fatalf("Version = %+v, %v; want %+v", v, err, c.want)
				}
				flags, err := nix.StoreInfoJSON(t.Context())
				if err != nil || !slices.Equal(flags, c.flags) {
					t.Fatalf("StoreInfoJSON = %q, %v; want %q", flags, err, c.flags)
				}
			}
			if calls := len(runner.Calls()); calls != 1 {
				t.Fatalf("nix --version ran %d times, want once", calls)
			}
		})
	}
}

func TestParseVersionRejects(t *testing.T) {
	for _, out := range []string{"", "2.35.6", "nix (Nix)", "nix (Nix) 2", "nix (Nix) x.35", "nix (Nix) 2.x"} {
		if v, err := ParseVersion(out); err == nil {
			t.Errorf("ParseVersion(%q) = %+v, want an error", out, v)
		}
	}
}

func TestVersionFailure(t *testing.T) {
	boom := errors.New("boom")
	nix := New(new(proctest.Runner).On(proctest.Reply{Stderr: "nix: not found\n", Err: boom}, Program, VersionFlag))
	if _, err := nix.StoreInfoJSON(t.Context()); !errors.Is(err, boom) {
		t.Fatalf("StoreInfoJSON error = %v, want %v", err, boom)
	}
}
