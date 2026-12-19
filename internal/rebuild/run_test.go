package rebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/config"
	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/proc/proctest"
	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/ui"
)

const buildLog = `@nix {"action":"msg","level":1,"msg":"warning: Git tree is dirty"}` + "\n"

type host struct {
	t       *testing.T
	dir     string
	paths   Paths
	runner  *proctest.Runner
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	current string
}

const nixVersion = "nix (Nix) 2.35.6\n"

func newHost(t *testing.T, platform config.Platform) *host {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(platform.Profile())
	runner := new(proctest.Runner).On(proctest.Reply{Stdout: nixVersion}, nixcmd.Program, nixcmd.VersionFlag)
	h := &host{t: t, dir: dir, runner: runner, paths: Paths{
		Profile: filepath.Join(dir, "profiles", name),
		Systemd: filepath.Join(dir, "run", "systemd", "system"),
	}}
	h.current = h.toplevel("current")
	h.link(1, h.current)
	if platform == config.NixOS {
		h.paths.Running = filepath.Join(dir, "current-system")
		if err := os.Symlink(h.current, h.paths.Running); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *host) toplevel(name string) string {
	h.t.Helper()
	path := filepath.Join(h.dir, "store", name)
	if err := os.MkdirAll(filepath.Join(path, "bin"), 0o755); err != nil {
		h.t.Fatal(err)
	}
	for file, body := range map[string]string{nixosVersion: "26.11\n", activateScript: "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(path, file), []byte(body), 0o755); err != nil {
			h.t.Fatal(err)
		}
	}
	return path
}

func (h *host) link(id int, target string) {
	h.t.Helper()
	link := generationPath(h.paths.Profile, id)
	if err := os.Symlink(target, link); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Remove(h.paths.Profile); err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(link), h.paths.Profile); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) runtime(platform config.Platform) Runtime {
	return Runtime{
		Config:   config.Config{Flake: "/flake", Platform: platform, Attr: "desktop"},
		Console:  ui.Console{Stdin: strings.NewReader(""), Stdout: &h.stdout, Stderr: &h.stderr},
		Runner:   h.runner,
		Nix:      nixcmd.New(h.runner),
		Paths:    h.paths,
		CacheDir: filepath.Join(h.dir, "cache"),
		Target:   Local{},
		Now:      time.Now,
	}
}

func closureJSON(t *testing.T, packages ...string) string {
	t.Helper()
	path := func(name string) string { return storepath.Dir + strings.Repeat("0", 32) + "-" + name }
	infos := map[string]map[string]any{}
	refs := make([]string, len(packages))
	for i, p := range packages {
		refs[i] = path(p)
		infos[path(p)] = map[string]any{"narSize": 1 << 20}
	}
	infos[path("nixos-system")] = map[string]any{"narSize": 1, "references": refs}
	data, err := json.Marshal(infos)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (h *host) expectBuild(next string) {
	h.runner.On(proctest.Reply{Stdout: next + "\n", Stderr: buildLog}, "build")
}

func (h *host) expectDiff(next string) {
	h.runner.On(proctest.Reply{Stdout: closureJSON(h.t, "hello-2.12")}, "--recursive", h.paths.Running)
	h.runner.On(proctest.Reply{Stdout: closureJSON(h.t, "hello-2.13")}, "--recursive", next)
}

func (h *host) expectSetProfile(next string) {
	h.runner.On(proctest.Reply{Do: func(proc.Cmd) { h.link(2, next) }}, "nix-env", "-p", h.paths.Profile, "--set", next)
}

func probesNixVersion(argv []string) bool {
	return proctest.Contains(argv, nixcmd.Program, nixcmd.VersionFlag)
}

func step(argv []string) string {
	switch {
	case proctest.Contains(argv, "build"):
		return "build"
	case proctest.Contains(argv, "path-info"):
		return "diff"
	case proctest.Contains(argv, "nix-env"):
		return "profile"
	case strings.HasSuffix(argv[0], "/activate"):
		return "activate"
	case strings.HasSuffix(argv[len(argv)-2], "/bin/switch-to-configuration"):
		return "activate " + argv[len(argv)-1]
	}
	return proc.Quote(argv)
}

func (h *host) steps() []string {
	var out []string
	for _, argv := range h.runner.Argvs() {
		if probesNixVersion(argv) {
			continue
		}
		out = append(out, step(argv))
	}
	return out
}

func TestRunNixOSVerbs(t *testing.T) {
	cases := []struct {
		verb  Verb
		steps []string
		done  string
	}{
		{Switch, []string{"build", "diff", "diff", "profile", "activate switch"}, "Switched to generation 2"},
		{Boot, []string{"build", "diff", "diff", "profile", "activate boot"}, "Generation 2 boots next"},
		{Test, []string{"build", "diff", "diff", "activate test"}, "Activated until the next reboot"},
		{DryActivate, []string{"build", "diff", "diff", "activate dry-activate"}, "Dry activation finished"},
		{Build, []string{"build", "diff", "diff"}, "The new configuration is"},
	}
	for _, c := range cases {
		t.Run(c.verb.String(), func(t *testing.T) {
			h := newHost(t, config.NixOS)
			next := h.toplevel("next")
			h.expectBuild(next)
			h.expectDiff(next)
			h.expectSetProfile(next)
			h.runner.On(proctest.Reply{Stdout: "restarting the following units: sshd.service\n"}, next+"/bin/switch-to-configuration")
			var asked []string
			opts := Options{Confirm: func(q string) (bool, error) { asked = append(asked, q); return true, nil }}
			path, err := Run(t.Context(), h.runtime(config.NixOS), c.verb, opts)
			if err != nil {
				t.Fatalf("%v\n%s", err, h.stderr.String())
			}
			if path != next {
				t.Fatalf("path = %q, want %q", path, next)
			}
			if got := h.steps(); !slices.Equal(got, c.steps) {
				t.Fatalf("steps = %q, want %q", got, c.steps)
			}
			if c.verb.Activates() != (len(asked) == 1) {
				t.Fatalf("asked %q", asked)
			}
			for _, want := range []string{c.done, "hello", "2.12", "2.13"} {
				if !strings.Contains(h.stderr.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, h.stderr.String())
				}
			}
			if c.verb.Activates() && !strings.Contains(h.stderr.String(), "restart sshd") {
				t.Errorf("activation output lacks the unit change:\n%s", h.stderr.String())
			}
			build := h.runner.Argvs()[0]
			if want := "path:/flake#nixosConfigurations.desktop.config.system.build.toplevel"; !slices.Contains(build, want) {
				t.Errorf("build argv %q lacks %q", build, want)
			}
			if slices.Contains(build, "--no-link") == c.verb.spec().linksResult {
				t.Errorf("build argv %q links the result: %v", build, !c.verb.spec().linksResult)
			}
		})
	}
}

func TestRunNixOSActivatesThroughSudo(t *testing.T) {
	h := newHost(t, config.NixOS)
	next := h.toplevel("next")
	h.expectBuild(next)
	h.expectSetProfile(next)
	h.runner.On(proctest.Reply{}, next+"/bin/switch-to-configuration")
	if _, err := Run(t.Context(), h.runtime(config.NixOS), Switch, Options{Bootloader: InstallBootloader, Diff: DiffOptions{Mode: DiffNever}}); err != nil {
		t.Fatal(err)
	}
	argvs := h.runner.Argvs()
	profile, activate := argvs[1], argvs[2]
	if want := []string{"sudo", "nix-env", "-p", h.paths.Profile, "--set", next}; !slices.Equal(profile, want) {
		t.Errorf("profile argv = %q, want %q", profile, want)
	}
	if activate[0] != "sudo" || activate[1] != "env" || !slices.Contains(activate, "NIXOS_INSTALL_BOOTLOADER=1") || slices.Contains(activate, "systemd-run") {
		t.Errorf("activation argv = %q", activate)
	}
}

func TestRunNixOSWrapsActivationInSystemdRun(t *testing.T) {
	for version, want := range map[int]string{systemdOutputCatSince: "--wait", systemdOutputCatSince - 1: "--pipe"} {
		h := newHost(t, config.NixOS)
		if err := os.MkdirAll(h.paths.Systemd, 0o755); err != nil {
			t.Fatal(err)
		}
		next := h.toplevel("next")
		h.expectBuild(next)
		h.expectSetProfile(next)
		h.runner.On(proctest.Reply{Stdout: "systemd " + strconv.Itoa(version) + " (" + strconv.Itoa(version) + ".1)\n"}, "systemd-run", "--version")
		h.runner.On(proctest.Reply{}, next+"/bin/switch-to-configuration")
		if _, err := Run(t.Context(), h.runtime(config.NixOS), Switch, Options{Diff: DiffOptions{Mode: DiffNever}}); err != nil {
			t.Fatal(err)
		}
		activate := h.runner.Argvs()[3]
		if !slices.Contains(activate, "--unit="+switchUnit) || !slices.Contains(activate, want) || !slices.Contains(activate, "NIXOS_INSTALL_BOOTLOADER=0") {
			t.Errorf("systemd %d: activation argv = %q, want %s", version, activate, want)
		}
	}
}

func TestRunNixOSStops(t *testing.T) {
	boom := proctest.ExitError(1)
	cases := []struct {
		name    string
		setup   func(h *host, next string)
		opts    Options
		steps   []string
		wantErr string
	}{
		{
			name: "build fails",
			setup: func(h *host, _ string) {
				h.runner.On(proctest.Reply{Stderr: `@nix {"action":"msg","level":0,"msg":"error: boom"}` + "\n", Err: boom}, "build")
			},
			steps:   []string{"build"},
			wantErr: "nix build failed",
		},
		{
			name: "confirmation declined",
			setup: func(h *host, next string) {
				h.expectBuild(next)
				h.expectDiff(next)
			},
			opts:    Options{Confirm: func(string) (bool, error) { return false, nil }},
			steps:   []string{"build", "diff", "diff"},
			wantErr: ErrDeclined.Error(),
		},
		{
			name: "diff fails with --diff always",
			setup: func(h *host, next string) {
				h.expectBuild(next)
				h.runner.On(proctest.Reply{Stderr: "error: path is not valid\n", Err: boom}, "path-info")
			},
			opts:    Options{Diff: DiffOptions{Mode: DiffAlways}},
			steps:   []string{"build", "diff", "diff"},
			wantErr: "path is not valid",
		},
		{
			name: "activation fails",
			setup: func(h *host, next string) {
				h.expectBuild(next)
				h.expectSetProfile(next)
				h.runner.On(proctest.Reply{Stdout: "setting up /etc...\nerror: unit failed\n", Err: boom}, next+"/bin/switch-to-configuration")
			},
			opts:    Options{Diff: DiffOptions{Mode: DiffNever}},
			steps:   []string{"build", "profile", "activate switch"},
			wantErr: "exit status 1",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost(t, config.NixOS)
			next := h.toplevel("next")
			c.setup(h, next)
			_, err := Run(t.Context(), h.runtime(config.NixOS), Switch, c.opts)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if got := h.steps(); !slices.Equal(got, c.steps) {
				t.Fatalf("steps = %q, want %q", got, c.steps)
			}
		})
	}
}

func TestRunNixOSShowsHiddenOutputOnFailure(t *testing.T) {
	h := newHost(t, config.NixOS)
	next := h.toplevel("next")
	h.expectBuild(next)
	h.expectSetProfile(next)
	h.runner.On(proctest.Reply{Stdout: "setting up /etc...\n", Err: proctest.ExitError(4)}, next+"/bin/switch-to-configuration")
	_, err := Run(t.Context(), h.runtime(config.NixOS), Switch, Options{Diff: DiffOptions{Mode: DiffNever}})
	if code, ok := proc.ExitCode(err); !ok || code != 4 {
		t.Fatalf("err = %v, want exit status 4", err)
	}
	if !strings.Contains(h.stderr.String(), "setting up /etc...") {
		t.Fatalf("hidden output not shown on failure:\n%s", h.stderr.String())
	}
}

func TestRunNixOSWithoutBuildOutput(t *testing.T) {
	h := newHost(t, config.NixOS)
	h.runner.On(proctest.Reply{Stderr: buildLog}, "--dry-run")
	if path, err := Run(t.Context(), h.runtime(config.NixOS), DryBuild, Options{}); err != nil || path != "" {
		t.Fatalf("dry-build = %q, %v", path, err)
	}

	h = newHost(t, config.NixOS)
	vm := h.toplevel("vm")
	runner := filepath.Join(vm, "bin", "run-desktop-vm")
	if err := os.WriteFile(runner, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	h.expectBuild(vm)
	if path, err := Run(t.Context(), h.runtime(config.NixOS), BuildVM, Options{}); err != nil || path != vm {
		t.Fatalf("build-vm = %q, %v", path, err)
	}
	if !strings.Contains(h.stdout.String(), runner) || !slices.Contains(h.runner.Argvs()[0], "path:/flake#nixosConfigurations.desktop.config.system.build.vm") {
		t.Fatalf("build-vm printed %q after %q", h.stdout.String(), h.runner.Argvs())
	}
}

func TestRunNixOSRefusesANonSystem(t *testing.T) {
	h := newHost(t, config.NixOS)
	next := filepath.Join(h.dir, "store", "not-a-system")
	if err := os.MkdirAll(next, 0o755); err != nil {
		t.Fatal(err)
	}
	h.expectBuild(next)
	_, err := Run(t.Context(), h.runtime(config.NixOS), Switch, Options{Diff: DiffOptions{Mode: DiffNever}})
	if err == nil || !strings.Contains(err.Error(), "does not look like a NixOS system") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunAndroid(t *testing.T) {
	h := newHost(t, config.Android)
	next := h.toplevel("next")
	h.expectBuild(next)
	h.runner.On(proctest.Reply{Stdout: closureJSON(t, "hello-2.12")}, "--recursive", h.paths.Profile)
	h.runner.On(proctest.Reply{Stdout: closureJSON(t, "hello-2.13")}, "--recursive", next)
	h.runner.On(proctest.Reply{Stdout: "Activating home-manager\n", Do: func(proc.Cmd) { h.link(2, next) }}, filepath.Join(next, activateScript))
	var asked string
	path, err := Run(t.Context(), h.runtime(config.Android), Switch, Options{Confirm: func(q string) (bool, error) { asked = q; return true, nil }})
	if err != nil || path != next || asked != androidQuestion {
		t.Fatalf("Run = %q, %v\n%s", path, err, h.stderr.String())
	}
	if got, want := h.steps(), []string{"build", "diff", "diff", "activate"}; !slices.Equal(got, want) {
		t.Fatalf("steps = %q, want %q", got, want)
	}
	build := h.runner.Argvs()[0]
	if !slices.Contains(build, "--impure") || !slices.Contains(build, "path:/flake#nixOnDroidConfigurations.desktop.activationPackage") {
		t.Fatalf("build argv = %q", build)
	}
	if !strings.Contains(h.stderr.String(), "Switched to generation 2") {
		t.Fatalf("output:\n%s", h.stderr.String())
	}

	h = newHost(t, config.Android)
	h.expectBuild(next)
	if path, err := Run(t.Context(), h.runtime(config.Android), Build, Options{}); err != nil || path != next || h.stdout.String() != next+"\n" {
		t.Fatalf("build = %q, %v, printed %q", path, err, h.stdout.String())
	}
	if slices.Contains(h.runner.Argvs()[0], "--no-link") {
		t.Fatalf("android build does not link ./result: %q", h.runner.Argvs()[0])
	}
}

func TestRollbackNixOS(t *testing.T) {
	cases := []struct {
		generation int
		profile    []string
	}{
		{0, []string{"sudo", "nix-env", "--rollback", "-p"}},
		{1, []string{"sudo", "nix-env", "--switch-generation", "1", "-p"}},
	}
	for _, c := range cases {
		h := newHost(t, config.NixOS)
		h.link(2, h.toplevel("next"))
		h.runner.On(proctest.Reply{Do: func(proc.Cmd) { h.link(3, h.current) }}, "nix-env")
		h.runner.On(proctest.Reply{}, h.paths.Profile+"/bin/switch-to-configuration", "switch")
		if err := Rollback(t.Context(), h.runtime(config.NixOS), c.generation); err != nil {
			t.Fatal(err)
		}
		argvs := h.runner.Argvs()
		if want := append(c.profile, h.paths.Profile); !slices.Equal(argvs[0], want) {
			t.Errorf("rollback %d: profile argv = %q, want %q", c.generation, argvs[0], want)
		}
		if len(argvs) != 2 || step(argvs[1]) != "activate switch" {
			t.Errorf("rollback %d: commands = %q", c.generation, argvs)
		}
		if !strings.Contains(h.stderr.String(), "Switched to generation 3") {
			t.Errorf("rollback %d: output:\n%s", c.generation, h.stderr.String())
		}
	}
	if err := Rollback(t.Context(), Runtime{}, -1); err == nil {
		t.Fatal("Rollback accepted generation -1")
	}
}

func TestRollbackAndroid(t *testing.T) {
	h := newHost(t, config.Android)
	h.link(2, h.toplevel("next"))
	previous := filepath.Join(generationPath(h.paths.Profile, 1), activateScript)
	explicit := filepath.Join(generationPath(h.paths.Profile, 2), activateScript)
	h.runner.On(proctest.Reply{}, previous)
	h.runner.On(proctest.Reply{}, explicit)
	if err := Rollback(t.Context(), h.runtime(config.Android), 0); err != nil {
		t.Fatal(err)
	}
	if err := Rollback(t.Context(), h.runtime(config.Android), 2); err != nil {
		t.Fatal(err)
	}
	if got, want := h.runner.Argvs(), [][]string{{previous}, {explicit}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	err := Rollback(t.Context(), h.runtime(config.Android), 7)
	if err == nil || !strings.Contains(err.Error(), "garbage collected") {
		t.Fatalf("rollback to a missing generation = %v", err)
	}
}

func TestGC(t *testing.T) {
	for platform, prefix := range map[config.Platform][]string{config.NixOS: {"sudo", "nix-collect-garbage"}, config.Android: {"nix-collect-garbage"}} {
		h := newHost(t, platform)
		h.runner.On(proctest.Reply{Stdout: "deleting '/nix/store/x'\n3 store paths deleted, 1.00 MiB freed\n"}, "nix-collect-garbage")
		if err := GC(t.Context(), h.runtime(platform), nil); err != nil {
			t.Fatal(err)
		}
		if err := GC(t.Context(), h.runtime(platform), []string{"--delete-older-than", "14d"}); err != nil {
			t.Fatal(err)
		}
		want := [][]string{append(slices.Clone(prefix), defaultGCArgs...), append(slices.Clone(prefix), "--delete-older-than", "14d")}
		if got := h.runner.Argvs(); !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s: commands = %q, want %q", platform, got, want)
		}
		if !strings.Contains(h.stderr.String(), "3 store paths deleted") || strings.Contains(h.stderr.String(), "deleting '") {
			t.Errorf("%s: output:\n%s", platform, h.stderr.String())
		}
	}
}

func TestHostAttrsAndRepl(t *testing.T) {
	for platform, set := range map[config.Platform]string{config.NixOS: "nixosConfigurations", config.Android: "nixOnDroidConfigurations"} {
		h := newHost(t, platform)
		h.runner.On(proctest.Reply{Stdout: `["desktop","laptop"]`}, "eval")
		h.runner.On(proctest.Reply{}, "repl")
		rt := h.runtime(platform)
		attrs, err := HostAttrs(t.Context(), h.runner, rt.Config)
		if err != nil || !slices.Equal(attrs, []string{"desktop", "laptop"}) {
			t.Fatalf("HostAttrs = %q, %v", attrs, err)
		}
		if err := Repl(t.Context(), rt, []string{"--show-trace"}); err != nil {
			t.Fatal(err)
		}
		argvs := h.runner.Argvs()
		if !slices.Contains(argvs[0], "path:/flake#"+set) {
			t.Errorf("eval argv = %q", argvs[0])
		}
		if want := []string{"path:/flake#" + set + ".desktop", "--show-trace"}; !slices.Equal(argvs[1][len(argvs[1])-2:], want) {
			t.Errorf("repl argv = %q", argvs[1])
		}
	}
	h := newHost(t, config.NixOS)
	h.runner.On(proctest.Reply{Stdout: "not json"}, "eval")
	if _, err := HostAttrs(t.Context(), h.runner, config.Config{Platform: config.NixOS}); err == nil {
		t.Fatal("HostAttrs accepted malformed output")
	}
}

func TestAddClosureSizes(t *testing.T) {
	runner := new(proctest.Runner).
		On(proctest.Reply{Stdout: nixVersion}, nixcmd.Program, nixcmd.VersionFlag).
		On(proctest.Reply{Stdout: `{"/nix/store/a":{"closureSize":5},"/nix/store/b":{"closureSize":7}}`}, "--closure-size")
	nix := nixcmd.New(runner)
	gens := []Generation{{Path: "/nix/store/a"}, {Path: "/nix/store/b"}}
	if err := AddClosureSizes(t.Context(), nix, gens); err != nil {
		t.Fatal(err)
	}
	if gens[0].ClosureSize != 5 || gens[1].ClosureSize != 7 {
		t.Fatalf("sizes = %+v", gens)
	}
	jsonFlags, err := nix.StoreInfoJSON(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if argvs := runner.Argvs(); !proctest.Contains(argvs[len(argvs)-1], append([]string{"path-info"}, jsonFlags...)...) {
		t.Fatalf("path-info argv %q lacks %q", argvs[len(argvs)-1], jsonFlags)
	}
	if err := AddClosureSizes(t.Context(), nix, []Generation{{Path: "/nix/store/c"}}); err == nil {
		t.Fatal("AddClosureSizes accepted a missing path")
	}
}

func TestPreSwitchRunsBetweenConfirmationAndActivation(t *testing.T) {
	hookErr := errors.New("hook failed")
	for _, platform := range []config.Platform{config.NixOS, config.Android} {
		for _, fail := range []bool{false, true} {
			h := newHost(t, platform)
			next := h.toplevel("next")
			h.expectBuild(next)
			h.expectSetProfile(next)
			h.runner.On(proctest.Reply{}, next+"/bin/switch-to-configuration")
			h.runner.On(proctest.Reply{Do: func(proc.Cmd) { h.link(2, next) }}, filepath.Join(next, activateScript))
			var events []string
			opts := Options{
				Diff:    DiffOptions{Mode: DiffNever},
				Confirm: func(string) (bool, error) { events = append(events, "confirm"); return true, nil },
				PreSwitch: func(_ context.Context, toplevel string) error {
					events = append(events, "hook "+toplevel+" after "+strings.Join(h.steps(), ","))
					if fail {
						return hookErr
					}
					return nil
				},
			}
			_, err := Run(t.Context(), h.runtime(platform), Switch, opts)
			if want := []string{"confirm", "hook " + next + " after build"}; !slices.Equal(events, want) {
				t.Errorf("%s: events = %q, want %q", platform, events, want)
			}
			if fail != errors.Is(err, hookErr) {
				t.Errorf("%s: err = %v", platform, err)
			}
			if fail && len(h.runner.Calls()) != 1 {
				t.Errorf("%s: a failed hook still activated: %q", platform, h.steps())
			}
		}
	}
}
