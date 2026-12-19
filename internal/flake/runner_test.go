package flake

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/proc/proctest"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	oldLock = `{"root":"root","nodes":{"root":{"inputs":{"nixpkgs":"nixpkgs"}},"nixpkgs":{"locked":{"rev":"aaaaaaaaaaaa","lastModified":1700000000}}}}`
	newLock = `{"root":"root","nodes":{"root":{"inputs":{"nixpkgs":"nixpkgs"}},"nixpkgs":{"locked":{"rev":"bbbbbbbbbbbb","lastModified":1800000000}}}}`
)

type fakeRepo struct {
	repo   Repo
	runner *proctest.Runner
	out    *bytes.Buffer
}

func newFakeRepo(t *testing.T, git bool) fakeRepo {
	t.Helper()
	dir := t.TempDir()
	if git {
		if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, LockFile), []byte(oldLock), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	runner := new(proctest.Runner)
	runner.On(proctest.Reply{Do: func(proc.Cmd) {
		if err := os.WriteFile(filepath.Join(dir, LockFile), []byte(newLock), 0o644); err != nil {
			t.Error(err)
		}
	}}, "flake", "update")
	console := ui.Console{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out}
	return fakeRepo{repo: Repo{Dir: dir, Ref: "path:" + dir, Console: console, Runner: runner}, runner: runner, out: &out}
}

func gitStep(argv []string) string {
	if argv[0] != "git" {
		return strings.Join(argv[3:5], " ")
	}
	i := slices.Index(argv, "merge.flakelock.driver=true")
	return strings.Join(argv[i+1:], " ")
}

func (f fakeRepo) steps() []string {
	var out []string
	for _, argv := range f.runner.Argvs() {
		out = append(out, gitStep(argv))
	}
	return out
}

func TestUpdate(t *testing.T) {
	fail := proctest.Reply{Err: proctest.ExitError(1)}
	ok := proctest.Reply{}
	cases := []struct {
		name  string
		git   bool
		rules func(r *proctest.Runner, dir string)
		steps []string
		warn  string
	}{
		{
			name:  "not a git checkout",
			steps: []string{"flake update"},
		},
		{
			name: "without an upstream",
			git:  true,
			rules: func(r *proctest.Runner, _ string) {
				r.On(fail, "@{u}")
				r.On(fail, "diff", "--quiet")
				r.On(ok, "commit")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"flake update",
				"diff --quiet -- flake.lock",
				"commit --quiet -m chore: update flake.lock -- flake.lock",
			},
		},
		{
			name: "pushes to the upstream",
			git:  true,
			rules: func(r *proctest.Runner, _ string) {
				r.On(ok, "@{u}")
				r.On(ok, "pull")
				r.On(fail, "diff", "--quiet")
				r.On(ok, "commit")
				r.On(ok, "push")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"pull --rebase --autostash --quiet",
				"flake update",
				"diff --quiet -- flake.lock",
				"commit --quiet -m chore: update flake.lock -- flake.lock",
				"push --quiet",
			},
		},
		{
			name: "unchanged lock is not committed",
			git:  true,
			rules: func(r *proctest.Runner, _ string) {
				r.On(ok, "@{u}")
				r.On(ok, "pull")
				r.On(ok, "diff", "--quiet")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"pull --rebase --autostash --quiet",
				"flake update",
				"diff --quiet -- flake.lock",
			},
		},
		{
			name: "aborts a failed rebase and updates locally",
			git:  true,
			rules: func(r *proctest.Runner, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "rebase-merge"), 0o755); err != nil {
					t.Fatal(err)
				}
				r.On(ok, "@{u}")
				r.OnTimes(1, proctest.Reply{Stdout: "conflict\n", Err: proctest.ExitError(1)}, "pull")
				r.On(proctest.Reply{Stdout: "rebase-merge\n" + filepath.Join(dir, "rebase-apply") + "\n"}, "--git-path")
				r.On(ok, "rebase", "--abort")
				r.On(fail, "diff", "--quiet")
				r.On(ok, "commit")
				r.On(ok, "push")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"pull --rebase --autostash --quiet",
				"rev-parse --git-path rebase-merge --git-path rebase-apply",
				"rebase --abort",
				"flake update",
				"diff --quiet -- flake.lock",
				"commit --quiet -m chore: update flake.lock -- flake.lock",
				"push --quiet",
			},
			warn: "updating against the local checkout",
		},
		{
			name: "retries a rejected push after pulling",
			git:  true,
			rules: func(r *proctest.Runner, _ string) {
				r.On(ok, "@{u}")
				r.On(ok, "pull")
				r.On(fail, "diff", "--quiet")
				r.On(ok, "commit")
				r.OnTimes(1, fail, "push")
				r.On(ok, "push")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"pull --rebase --autostash --quiet",
				"flake update",
				"diff --quiet -- flake.lock",
				"commit --quiet -m chore: update flake.lock -- flake.lock",
				"push --quiet",
				"pull --rebase --autostash --quiet",
				"push --quiet",
			},
		},
		{
			name: "warns when the retried push fails",
			git:  true,
			rules: func(r *proctest.Runner, _ string) {
				r.On(ok, "@{u}")
				r.On(ok, "pull")
				r.On(fail, "diff", "--quiet")
				r.On(ok, "commit")
				r.On(fail, "push")
			},
			steps: []string{
				"rev-parse --verify --quiet @{u}",
				"pull --rebase --autostash --quiet",
				"flake update",
				"diff --quiet -- flake.lock",
				"commit --quiet -m chore: update flake.lock -- flake.lock",
				"push --quiet",
				"pull --rebase --autostash --quiet",
				"push --quiet",
			},
			warn: "push failed, resolve manually",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeRepo(t, c.git)
			if c.rules != nil {
				c.rules(f.runner, f.repo.Dir)
			}
			if err := Update(t.Context(), f.repo); err != nil {
				t.Fatalf("%v\n%s", err, f.out)
			}
			if got := f.steps(); !slices.Equal(got, c.steps) {
				t.Fatalf("steps:\n%q\nwant:\n%q", got, c.steps)
			}
			if !strings.Contains(f.out.String(), "nixpkgs  aaaaaaa → bbbbbbb") {
				t.Errorf("output lacks the input change:\n%s", f.out)
			}
			if c.warn != "" && !strings.Contains(f.out.String(), c.warn) {
				t.Errorf("output lacks %q:\n%s", c.warn, f.out)
			}
		})
	}
}

func TestUpdateFails(t *testing.T) {
	cases := []struct {
		name  string
		rules func(r *proctest.Runner)
		want  string
	}{
		{"upstream lookup", func(r *proctest.Runner) { r.On(proctest.Reply{Err: proctest.ExitError(128)}, "@{u}") }, "looking up the upstream"},
		{"lock diff", func(r *proctest.Runner) {
			r.On(proctest.Reply{Err: proctest.ExitError(1)}, "@{u}")
			r.On(proctest.Reply{Err: proctest.ExitError(128)}, "diff", "--quiet")
		}, "checking flake.lock for changes"},
		{"commit", func(r *proctest.Runner) {
			r.On(proctest.Reply{Err: proctest.ExitError(1)}, "@{u}")
			r.On(proctest.Reply{Err: proctest.ExitError(1)}, "diff", "--quiet")
			r.On(proctest.Reply{Err: proctest.ExitError(1)}, "commit")
		}, "committing flake.lock"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeRepo(t, true)
			c.rules(f.runner)
			if err := Update(t.Context(), f.repo); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}

	f := newFakeRepo(t, false)
	f.runner = new(proctest.Runner).On(proctest.Reply{Err: proctest.ExitError(1)}, "flake", "update")
	f.repo.Runner = f.runner
	if err := Update(t.Context(), f.repo); err == nil || !strings.Contains(err.Error(), "updating the inputs") {
		t.Fatalf("failed nix flake update = %v", err)
	}
}

func TestWriteInputChanges(t *testing.T) {
	cases := []struct {
		name  string
		rev   string
		reply proctest.Reply
		want  string
		err   string
	}{
		{"changed", "HEAD", proctest.Reply{Stdout: newLock}, "↑ nixpkgs  bbbbbbb → aaaaaaa", ""},
		{"unchanged", "HEAD~2", proctest.Reply{Stdout: oldLock}, noInputChanges + "\n", ""},
		{"option-like revision", "--output=x", proctest.Reply{}, "", "is not a git revision"},
		{"missing at revision", "v1", proctest.Reply{Stderr: "fatal: path 'flake.lock' does not exist in 'v1'", Err: proctest.ExitError(128)}, "", "does not exist"},
		{"corrupt at revision", "HEAD", proctest.Reply{Stdout: "{"}, "", "parsing flake.lock at HEAD"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeRepo(t, true)
			f.runner.On(c.reply, "show", c.rev+":./"+LockFile)
			var out bytes.Buffer
			err := WriteInputChanges(t.Context(), f.repo, &out, ui.Style{}, c.rev)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil || !strings.Contains(out.String(), c.want) {
				t.Fatalf("WriteInputChanges = %v, output %q, want %q", err, out.String(), c.want)
			}
		})
	}
}
