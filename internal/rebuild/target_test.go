package rebuild

import (
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/phix/internal/config"
	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/proc/proctest"
	"github.com/stubbedev/phix/internal/storepath"
)

func TestParseSSH(t *testing.T) {
	for _, ok := range []string{"host", "root@host.example", "user@[::1]"} {
		if _, err := ParseSSH(ok); err != nil {
			t.Errorf("ParseSSH(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-oProxyCommand=x", "host name", "ssh://host/x"} {
		if _, err := ParseSSH(bad); err == nil {
			t.Errorf("ParseSSH(%q) accepted", bad)
		}
	}
}

func TestShellQuote(t *testing.T) {
	if got, want := shellQuote([]string{"sudo", "it's", "$HOME", ""}), `'sudo' 'it'\''s' '$HOME' ''`; got != want {
		t.Fatalf("shellQuote = %s, want %s", got, want)
	}
}

func TestRunOnTargetHost(t *testing.T) {
	h := newHost(t, config.NixOS)
	next := h.toplevel("next")
	remoteCurrent := storepath.Dir + strings.Repeat("0", 32) + "-nixos-system"
	ssh := func(argv ...string) []string { return []string{sshProgram, "--", "box", shellQuote(argv)} }
	sudo := func(argv ...string) []string {
		return []string{sshProgram, sshTTY, "--", "box", shellQuote(append([]string{"sudo"}, argv...))}
	}
	h.expectBuild(next)
	h.runner.On(proctest.Reply{}, ssh("test", "-d", h.paths.Running)...)
	h.runner.On(proctest.Reply{Stdout: remoteCurrent + "\n"}, ssh("readlink", "-f", h.paths.Running)...)
	h.runner.On(proctest.Reply{Stdout: closureJSON(t, "hello-2.12")}, "--store", "ssh://box", "--recursive", remoteCurrent)
	h.runner.On(proctest.Reply{Stdout: closureJSON(t, "hello-2.13")}, "--recursive", next)
	h.runner.On(proctest.Reply{}, "copy", "--to", "ssh://box", next)
	h.runner.On(proctest.Reply{}, sudo(nixEnv, profileFlag, h.paths.Profile, "--set", next)...)
	h.runner.On(proctest.Reply{Err: proctest.ExitError(exitNotFound)}, ssh("test", "-d", h.paths.Systemd)...)
	h.runner.On(proctest.Reply{}, sudo("env", "NIXOS_INSTALL_BOOTLOADER=0", next+"/bin/switch-to-configuration", "switch")...)
	h.runner.On(proctest.Reply{Stdout: "system-7-link\n"}, ssh("readlink", h.paths.Profile)...)
	rt := h.runtime(config.NixOS)
	rt.Target = SSH{destination: "box"}
	if _, err := Run(t.Context(), rt, Switch, Options{}); err != nil {
		t.Fatalf("%v\n%s", err, h.stderr.String())
	}
	var order []string
	for _, argv := range h.runner.Argvs() {
		if probesNixVersion(argv) {
			continue
		}
		if argv[0] == sshProgram {
			order = append(order, "ssh "+argv[len(argv)-1])
			continue
		}
		order = append(order, step(argv))
	}
	want := []string{
		"build",
		"ssh 'test' '-d' '" + h.paths.Running + "'",
		"ssh 'readlink' '-f' '" + h.paths.Running + "'",
		"diff", "diff",
		proc.Quote(nixcmd.Argv("copy", "--to", "ssh://box", next)),
		"ssh 'sudo' 'nix-env' '-p' '" + h.paths.Profile + "' '--set' '" + next + "'",
		"ssh 'test' '-d' '" + h.paths.Systemd + "'",
		"ssh 'sudo' 'env' 'NIXOS_INSTALL_BOOTLOADER=0' '" + next + "/bin/switch-to-configuration' 'switch'",
		"ssh 'readlink' '" + h.paths.Profile + "'",
	}
	if !slices.Equal(order[:3], want[:3]) || !slices.Equal(order[5:], want[5:]) {
		t.Fatalf("commands:\n%q\nwant:\n%q", order, want)
	}
	for _, want := range []string{"Copying the configuration to box", "2.12", "2.13", "Switched to generation 7"} {
		if !strings.Contains(h.stderr.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, h.stderr.String())
		}
	}
}
