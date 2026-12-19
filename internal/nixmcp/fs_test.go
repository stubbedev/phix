package nixmcp

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/ui"
)

const readme = "line1\r\nline2\nline3\n"

func writeTree(t *testing.T, files map[string]string) {
	t.Helper()
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(path, "/") {
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fakeStore(t *testing.T) (*Server, *fakeRunner, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root += "/"
	pkg := root + "aaaa-pkg/"
	writeTree(t, map[string]string{
		pkg + "README":          readme,
		pkg + "blob":            "ab\x00cd",
		pkg + "big":             strings.Repeat("x", maxFileSize+1),
		pkg + "bin/":            "",
		root + "bbbb-utils/x":   "",
		root + "cccc-systems/y": "",
	})
	for link, target := range map[string]string{pkg + "link": pkg + "README", pkg + "escape": "/etc"} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	s, _, runner := newTestServer(t)
	s.storeDir = root
	return s, runner, pkg
}

func TestStore(t *testing.T) {
	s, _, pkg := fakeStore(t)
	dir := strings.TrimSuffix(pkg, "/")
	size := func(path string) string {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return ui.Bytes(info.Size())
	}
	listing := "  bin/\n  escape/\n  README (" + size(pkg+"README") + ")\n  big (" + size(pkg+"big") + ")\n  blob (" + size(pkg+"blob") + ")\n  link (" + size(pkg+"README") + ")"
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
		err  string
	}{
		{"ls", map[string]any{"type": "ls", "query": dir}, "Contents of " + dir + " (2 dirs, 4 files):\n\n" + listing, ""},
		{"ls limited", map[string]any{"type": "ls", "query": dir, "limit": 3}, "Contents of " + dir + " (2 dirs, 4 files): showing 3 of 6\n\n  bin/\n  escape/\n  README (" + size(pkg+"README") + ")", ""},
		{"ls empty", map[string]any{"type": "ls", "query": pkg + "bin"}, "Directory '" + pkg + "bin' is empty.", ""},
		{"ls a file", map[string]any{"type": "ls", "query": pkg + "README"}, "", "Error (NOT_DIRECTORY): Not a directory: " + pkg + "README"},
		{"ls missing", map[string]any{"type": "ls", "query": pkg + "nope"}, "", "Error (NOT_FOUND): Path not found: " + pkg + "nope"},
		{"read", map[string]any{"type": "read", "query": pkg + "README"}, "File: " + pkg + "README\nSize: " + size(pkg+"README") + "\n\nline1\nline2\nline3", ""},
		{"read through a symlink", map[string]any{"type": "read", "query": pkg + "link", "limit": 2}, "File: " + pkg + "link\nSize: " + size(pkg+"README") + "\n\n(Showing 2 of 3 lines)\n\nline1\nline2", ""},
		{"read binary", map[string]any{"type": "read", "query": pkg + "blob"}, "", "Error (BINARY_FILE): Binary file detected: " + pkg + "blob (" + size(pkg+"blob") + ")"},
		{"read too large", map[string]any{"type": "read", "query": pkg + "big"}, "", "Error (FILE_TOO_LARGE): File too large: " + size(pkg+"big") + " (max " + ui.Bytes(maxFileSize) + ")"},
		{"read a directory", map[string]any{"type": "read", "query": pkg + "bin"}, "", "Error (IS_DIRECTORY): '" + pkg + "bin' is a directory. Use type='ls' to list contents."},
		{"read missing", map[string]any{"type": "read", "query": pkg + "nope"}, "", "Error (NOT_FOUND): File not found: " + pkg + "nope"},
		{"read relative", map[string]any{"type": "read", "query": "aaaa-pkg/README"}, "", `Error (INVALID_PATH): Absolute store path required, got "aaaa-pkg/README"`},
		{"read blank", map[string]any{"type": "read", "query": "  "}, "", "Error (INVALID_PATH): Store path required (e.g., '" + s.storeDir + "<hash>-<name>')"},
		{"read outside the store", map[string]any{"type": "read", "query": pkg + "escape/passwd"}, "", `Error (INVALID_PATH): Invalid store path: must stay within ` + s.storeDir + `, got "` + pkg + `escape/passwd"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["action"] = "store"
			got, err := callNix(t, s, tc.args)
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if got != tc.want {
				t.Fatalf("output:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestFlakeInputs(t *testing.T) {
	s, runner, pkg := fakeStore(t)
	root := s.storeDir
	flakeDir := t.TempDir()
	writeTree(t, map[string]string{filepath.Join(flakeDir, flakeFile): "{}"})
	archive, err := json.Marshal(flakeArchive{Path: root + "src", Inputs: map[string]flakeArchive{
		"nixpkgs": {Path: strings.TrimSuffix(pkg, "/")},
		"utils":   {Path: root + "bbbb-utils", Inputs: map[string]flakeArchive{"systems": {Path: root + "cccc-systems"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ok := runResult{stdout: string(archive)}
	failed := errors.New("exit status 1")
	for _, tc := range []struct {
		name   string
		args   map[string]any
		result runResult
		want   string
		err    string
	}{
		{"list", map[string]any{}, ok, "Flake inputs (3 found):\nFlake path: " + root + "src\n\n* nixpkgs\n  " + strings.TrimSuffix(pkg, "/") +
			"\n\n* utils\n  " + root + "bbbb-utils\n\n* utils.systems\n  " + root + "cccc-systems", ""},
		{"ls a subdirectory", map[string]any{"type": "ls", "query": "nixpkgs:/bin"}, ok, "Directory 'nixpkgs:bin' is empty.", ""},
		{"ls nested input", map[string]any{"type": "ls", "query": "utils.systems"}, ok, "Contents of utils.systems (0 dirs, 1 files):\n\n  y (" + ui.Bytes(0) + ")", ""},
		{"ls unknown input", map[string]any{"type": "ls", "query": "nope"}, ok, "", "Error (NOT_FOUND): Input 'nope' not found. Available: nixpkgs, utils, utils.systems"},
		{"read", map[string]any{"type": "read", "query": "nixpkgs:README"}, ok, "File: nixpkgs:README\nSize: " + ui.Bytes(int64(len(readme))) + "\n\nline1\nline2\nline3", ""},
		{"read escaping the store", map[string]any{"type": "read", "query": "nixpkgs:escape/passwd"}, ok, "", "Error (SECURITY_ERROR): Invalid path: must stay within " + root},
		{"read without a path", map[string]any{"type": "read", "query": "nixpkgs"}, ok, "", "Error (INVALID_FORMAT): Read requires 'input:path' format (e.g., 'nixpkgs:flake.nix')"},
		{"read with an empty path", map[string]any{"type": "read", "query": "nixpkgs:/"}, ok, "", "Error (INVALID_FORMAT): File path required (e.g., 'nixpkgs:flake.nix')"},
		{"nix missing", map[string]any{}, runResult{err: &exec.Error{Name: nixcmd.Program, Err: exec.ErrNotFound}}, "", "Error (NIX_NOT_FOUND): Nix is not installed or not in PATH"},
		{"bad flake", map[string]any{}, runResult{stderr: "error: flake does not provide attribute 'x'\n", err: failed}, "", "Error (FLAKE_ERROR): Invalid flake: error: flake does not provide attribute 'x'"},
		{"other failure", map[string]any{}, runResult{err: failed}, "", "Error (FLAKE_ERROR): Failed to get flake inputs: exit status 1"},
		{"garbage output", map[string]any{}, runResult{stdout: "nope"}, "", "Error (FLAKE_ERROR): Failed to parse flake archive output: invalid character 'o' in literal null (expecting 'u')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["action"] = "flake-inputs"
			tc.args["source"] = flakeDir
			runner.result = tc.result
			got, err := callNix(t, s, tc.args)
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if got != tc.want {
				t.Fatalf("output:\n%s\nwant:\n%s", got, tc.want)
			}
			if runner.dir != flakeDir || !slices.Equal(runner.argv, nixcmd.Argv(flakeArchiveArgs...)) {
				t.Fatalf("ran %v in %s", runner.argv, runner.dir)
			}
		})
	}
}

func TestFlakeInputsDirectory(t *testing.T) {
	s, runner, _ := fakeStore(t)
	runner.result = runResult{stdout: `{"path":"/nix/store/src","inputs":{}}`}
	fromRoots := t.TempDir()
	writeTree(t, map[string]string{filepath.Join(fromRoots, flakeFile): "{}"})
	notFlake := t.TempDir()
	for _, tc := range []struct {
		name  string
		args  string
		roots staticRoots
		dir   string
		want  string
		err   string
	}{
		{"from the client's roots", `{"action":"flake-inputs"}`, staticRoots{{URI: "file://" + fromRoots}}, fromRoots, "No inputs found for this flake.", ""},
		{"not a flake", `{"action":"flake-inputs","source":"` + notFlake + `"}`, nil, "", "", "Error (FLAKE_ERROR): Not a flake directory: " + notFlake + " (no flake.nix found)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner.dir = ""
			got, err := s.call(t.Context(), parseNix, []byte(tc.args), tc.roots)
			if errText(err) != tc.err || got != tc.want || runner.dir != tc.dir {
				t.Fatalf("got %q, %q in %q", got, errText(err), runner.dir)
			}
		})
	}
}
