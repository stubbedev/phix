package flake

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/ui"
)

const lockBefore = `{
  "root": "root",
  "version": 7,
  "nodes": {
    "root": {"inputs": {"nixpkgs": "nixpkgs", "lys": "lys", "old": "old", "local": "local"}},
    "nixpkgs": {"locked": {"type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "aaaaaaaaaaaa", "narHash": "sha256-x", "lastModified": 1794700000}},
    "lys": {"inputs": {"nixpkgs": ["nixpkgs"], "mesa": "mesa"}, "locked": {"rev": "1111111111", "lastModified": 1794900000}},
    "mesa": {"locked": {"rev": "cccccccccc", "lastModified": 1794900000}},
    "old": {"inputs": {"dep": "oldDep"}, "locked": {"rev": "dddddddddd", "lastModified": 1794000000}},
    "oldDep": {"locked": {"rev": "eeeeeeeeee", "lastModified": 1794000000}},
    "local": {"locked": {"type": "path", "narHash": "sha256-LocalHash123", "lastModified": 1794000000}}
  }
}`

const lockAfter = `{
  "root": "root",
  "version": 7,
  "nodes": {
    "root": {"inputs": {"nixpkgs": "nixpkgs", "lys": "lys", "new": "new", "local": "local"}},
    "nixpkgs": {"locked": {"type": "github", "rev": "aaaaaaaaaaaa", "narHash": "sha256-x", "lastModified": 1794700000}},
    "lys": {"inputs": {"nixpkgs": ["nixpkgs"], "mesa": "mesa"}, "locked": {"rev": "2222222222", "lastModified": 1795000000}},
    "mesa": {"locked": {"rev": "ffffffffff", "lastModified": 1795000000}},
    "new": {"inputs": {"dep": "newDep"}, "locked": {"rev": "9999999999", "lastModified": 1795000000}},
    "newDep": {"locked": {"rev": "8888888888", "lastModified": 1795000000}},
    "local": {"locked": {"type": "path", "narHash": "sha256-LocalHash123", "lastModified": 1794000000}}
  }
}`

func mustPins(t *testing.T, data string) map[string]pin {
	t.Helper()
	pins, err := parsePins([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestParsePinsSkipsFollowsAndNamesNestedInputs(t *testing.T) {
	pins := mustPins(t, lockBefore)
	want := []string{"local", "lys", "lys/mesa", "nixpkgs", "old", "old/dep"}
	got := make([]string, 0, len(pins))
	for path := range pins {
		got = append(got, path)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("pins = %v, want %v", got, want)
	}
	if id := pins["local"].id; id != "LocalHa" {
		t.Fatalf("path input id = %q, want the short narHash", id)
	}
	if id := pins["nixpkgs"].id; id != "aaaaaaa" {
		t.Fatalf("github input id = %q, want the short rev", id)
	}
	if r := pins["nixpkgs"].repo; r != (repo{forge: "github", owner: "NixOS", name: "nixpkgs"}) || pins["nixpkgs"].rev != "aaaaaaaaaaaa" {
		t.Fatalf("github input = %+v", pins["nixpkgs"])
	}
}

func TestParsePinsRejectsDanglingInput(t *testing.T) {
	if _, err := parsePins([]byte(`{"root":"root","nodes":{"root":{"inputs":{"x":"gone"}}}}`)); err == nil {
		t.Fatal("dangling input accepted")
	}
}

func TestDiffPins(t *testing.T) {
	changes := diffPins(mustPins(t, lockBefore), mustPins(t, lockAfter))
	type summary struct {
		path string
		kind changeKind
	}
	got := make([]summary, len(changes))
	for i, c := range changes {
		got[i] = summary{c.path, c.kind}
	}
	want := []summary{
		{"lys", changeUpdated},
		{"lys/mesa", changeUpdated},
		{"new", changeAdded},
		{"old", changeRemoved},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
}

func TestRenderChanges(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	github := repo{forge: "github", owner: "NixOS", name: "nixpkgs"}
	gitlab := repo{forge: "gitlab", host: "git.example", owner: "me", name: "lys"}
	lines := renderChanges(ui.Style{}, []inputChange{
		{path: "lys", kind: changeUpdated, old: pin{id: "a3ba1e5", rev: "a3ba1e5aa", modified: day(17), repo: gitlab}, new: pin{id: "5d3b1f7", rev: "5d3b1f7bb", modified: day(18), repo: gitlab}},
		{path: "nixpkgs", kind: changeUpdated, old: pin{id: "1111111", rev: "1111111cc", modified: day(18), repo: github}, new: pin{id: "2222222", rev: "2222222dd", modified: day(18), repo: github}},
		{path: "local", kind: changeUpdated, old: pin{id: "LocalHa", modified: day(18)}, new: pin{id: "LocalHb", modified: day(18)}},
		{path: "phix", kind: changeAdded, new: pin{id: "f327bef", modified: day(18)}},
		{path: "hix", kind: changeRemoved, old: pin{id: "4f9085f", modified: day(18)}},
	})
	want := []string{
		"↑ lys      a3ba1e5 → 5d3b1f7  2026-11-17 → 2026-11-18  https://git.example/me/lys/-/compare/a3ba1e5aa...5d3b1f7bb",
		"↑ nixpkgs  1111111 → 2222222  2026-11-18  https://github.com/NixOS/nixpkgs/compare/1111111cc...2222222dd",
		"↑ local    LocalHa → LocalHb  2026-11-18",
		"+ phix     f327bef  2026-11-18",
		"− hix      4f9085f",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("rendered:\n%q\nwant:\n%q", lines, want)
	}
}

func TestUpdateFormatHidesLockChatter(t *testing.T) {
	for _, line := range []string{
		`warning: updating lock file "/etc/nixos/dotfiles/flake.lock":`,
		`• Updated input 'lys':`,
		`    'github:stubbedev/lys/a3ba1e5?narHash=sha256-Y6%3D' (2026-11-18)`,
		`  → 'github:stubbedev/lys/5d3b1f7?narHash=sha256-ve%3D' (2026-11-18)`,
		`• Added input 'phix/nixpkgs':`,
		"\x1b[32;1m• Added input 'phix':\x1b[0m",
		`    follows 'nixpkgs'`,
		`    'github:stubbedev/failed-thing/abc?narHash=sha256-x' (2026-11-18)`,
	} {
		if out := throughGutter(t, line); out != "" {
			t.Errorf("lock chatter %q shown as %q", line, out)
		}
	}
	out := throughGutter(t, "warning: Git tree '/etc/nixos/dotfiles' is dirty")
	if want := "│ " + ui.Unicode.Warn + " Git tree '/etc/nixos/dotfiles' is dirty\n"; out != want {
		t.Fatalf("warning shown as %q; want %q", out, want)
	}
}

func throughGutter(t *testing.T, line string) string {
	t.Helper()
	var out strings.Builder
	g := ui.Printer{W: &out}.Gutter(updateFormat)
	if _, err := g.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
