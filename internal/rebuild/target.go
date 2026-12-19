package rebuild

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/stubbedev/phix/internal/closure"
	"github.com/stubbedev/phix/internal/elevate"
	"github.com/stubbedev/phix/internal/indent"
	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

type Target interface {
	elevatesLocally() bool
	elevated(argv ...string) []string
	output(ctx context.Context, rt Runtime, argv ...string) (string, error)
	activationEnv() []string
	isDir(ctx context.Context, rt Runtime, path string) (bool, error)
	readLink(ctx context.Context, rt Runtime, path string) (string, error)
	source(ctx context.Context, rt Runtime, path string) (closure.Source, error)
	deliver(ctx context.Context, rt Runtime, toplevel string) error
}

type Local struct{}

var forwardedActivationEnv = []string{"LOCALE_ARCHIVE", "NIXOS_NO_CHECK"}

func (Local) elevatesLocally() bool { return true }

func (Local) elevated(argv ...string) []string { return elevate.Command(argv...) }

func (Local) output(ctx context.Context, rt Runtime, argv ...string) (string, error) {
	return runOutput(ctx, rt, argv)
}

func runOutput(ctx context.Context, rt Runtime, argv []string) (string, error) {
	out, err := proc.Output(ctx, proc.Quiet(rt.Runner), proc.Cmd{Argv: argv, Stdin: strings.NewReader("")})
	return strings.TrimSpace(string(out)), err
}

func (Local) activationEnv() []string {
	env := []string{"PATH=" + os.Getenv("PATH")}
	for _, key := range forwardedActivationEnv {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func (Local) isDir(_ context.Context, _ Runtime, path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking %s: %w", path, err)
	}
	return info.IsDir(), nil
}

func (Local) readLink(_ context.Context, _ Runtime, path string) (string, error) {
	return os.Readlink(path)
}

func (Local) source(_ context.Context, _ Runtime, path string) (closure.Source, error) {
	return closure.Source{Path: path}, nil
}

func (Local) deliver(context.Context, Runtime, string) error { return nil }

const (
	sshProgram   = "ssh"
	sshTTY       = "-t"
	sshStoreURI  = "ssh://"
	exitNotFound = 1
)

type SSH struct {
	destination string
}

func ParseSSH(destination string) (SSH, error) {
	if destination == "" || strings.HasPrefix(destination, "-") || strings.ContainsAny(destination, " \t\n/") {
		return SSH{}, fmt.Errorf("target host %q is not an ssh destination such as user@host", destination)
	}
	return SSH{destination: destination}, nil
}

func (s SSH) String() string { return s.destination }

func (SSH) elevatesLocally() bool { return false }

func (s SSH) store() string { return sshStoreURI + s.destination }

func (s SSH) remote(options []string, argv []string) []string {
	out := append([]string{sshProgram}, options...)
	return append(out, "--", s.destination, shellQuote(argv))
}

func (s SSH) elevated(argv ...string) []string {
	return s.remote([]string{sshTTY}, elevate.Command(argv...))
}

func (SSH) activationEnv() []string { return nil }

func (s SSH) output(ctx context.Context, rt Runtime, argv ...string) (string, error) {
	return runOutput(ctx, rt, s.remote(nil, argv))
}

func (s SSH) isDir(ctx context.Context, rt Runtime, path string) (bool, error) {
	_, err := s.output(ctx, rt, "test", "-d", path)
	if code, ok := proc.ExitCode(err); ok && code == exitNotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking %s on %s: %w", path, s, err)
	}
	return true, nil
}

func (s SSH) readLink(ctx context.Context, rt Runtime, path string) (string, error) {
	target, err := s.output(ctx, rt, "readlink", path)
	if err != nil {
		return "", fmt.Errorf("reading %s on %s: %w", path, s, err)
	}
	return target, nil
}

func (s SSH) source(ctx context.Context, rt Runtime, path string) (closure.Source, error) {
	resolved, err := s.output(ctx, rt, "readlink", "-f", path)
	if err != nil {
		return closure.Source{}, fmt.Errorf("resolving %s on %s: %w", path, s, err)
	}
	return closure.Source{Path: resolved, Store: s.store()}, nil
}

func (s SSH) deliver(ctx context.Context, rt Runtime, toplevel string) error {
	log := rt.Console.Log()
	log.StepWith(log.Style.Icons().Build, "Copying the configuration to %s", log.Style.Paint(s.destination, ui.Bold))
	argv := nixcmd.Argv("copy", "--to", s.store(), toplevel)
	if err := indent.Run(ctx, rt.Runner, log, proc.Cmd{Argv: argv, Stdin: rt.Console.Stdin}, ui.Notable); err != nil {
		return fmt.Errorf("copying %s to %s: %w", toplevel, s, err)
	}
	return nil
}

func shellQuote(argv []string) string {
	var b strings.Builder
	for i, arg := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('\'')
		b.WriteString(strings.ReplaceAll(arg, "'", `'\''`))
		b.WriteByte('\'')
	}
	return b.String()
}
