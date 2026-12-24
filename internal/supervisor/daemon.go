package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	readyOK          = "ready"
	readyRunning     = "running"
	readyErrorPrefix = "error: "
	readyTimeout     = 2 * time.Minute
	readyFD          = 3
	openDescriptors  = "/dev/fd"
	stderrMode       = 0o600
	startupLogLines  = 10
)

func (c Client) Ping(ctx context.Context) error {
	_, err := c.Call(ctx, Request{Op: OpPing})
	return err
}

func Up(ctx context.Context, layout Layout, program Program) (bool, error) {
	err := NewClient(layout).Ping(ctx)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, ErrNotRunning) {
		return false, err
	}
	return spawn(layout, program)
}

func spawn(layout Layout, program Program) (bool, error) {
	if err := os.MkdirAll(layout.State, privateDirMode); err != nil {
		return false, fmt.Errorf("creating %s: %w", layout.State, err)
	}
	stderr, err := os.OpenFile(layout.Stderr(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, stderrMode)
	if err != nil {
		return false, fmt.Errorf("opening %s: %w", layout.Stderr(), err)
	}
	defer stderr.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return false, fmt.Errorf("creating the readiness pipe: %w", err)
	}
	defer r.Close()
	args := []string{program.Executable, CommandService, CommandSupervise, longFlag(FlagReadyFD), strconv.Itoa(readyFD)}
	for _, dir := range program.ExecPath {
		args = append(args, longFlag(FlagExecPath), dir)
	}
	cmd := &exec.Cmd{
		Path:        program.Executable,
		Args:        args,
		Dir:         layout.Host.Home,
		Stderr:      stderr,
		ExtraFiles:  []*os.File{w},
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	if err := keepDescriptorsFromChildren(); err != nil {
		w.Close()
		return false, err
	}
	startErr := cmd.Start()
	w.Close()
	if startErr != nil {
		return false, fmt.Errorf("starting the supervisor: %w", startErr)
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return false, fmt.Errorf("detaching the supervisor (pid %d): %w", pid, err)
	}
	return awaitReady(r, layout, pid, readyTimeout)
}

func keepDescriptorsFromChildren() error {
	dir, err := os.Open(openDescriptors)
	if err != nil {
		return fmt.Errorf("listing the open descriptors: %w", err)
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return fmt.Errorf("listing the open descriptors: %w", err)
	}
	for _, name := range names {
		fd, err := strconv.Atoi(name)
		if err != nil {
			return fmt.Errorf("listing the open descriptors: %w", err)
		}
		if fd > syscall.Stderr {
			syscall.CloseOnExec(fd)
		}
	}
	return nil
}

func awaitReady(r *os.File, layout Layout, pid int, timeout time.Duration) (bool, error) {
	if err := r.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return false, fmt.Errorf("waiting for the supervisor: %w", err)
	}
	msg, err := io.ReadAll(r)
	if err != nil {
		return false, fmt.Errorf("waiting for the supervisor (pid %d) to become ready: %w%s", pid, err, startupLogs(layout))
	}
	switch reply := strings.TrimSpace(string(msg)); reply {
	case readyOK:
		return true, nil
	case readyRunning:
		return false, nil
	case "":
		return false, fmt.Errorf("the supervisor (pid %d) exited during startup%s", pid, startupLogs(layout))
	default:
		return false, fmt.Errorf("the supervisor failed to start: %s", strings.TrimPrefix(reply, readyErrorPrefix))
	}
}

func startupLogs(layout Layout) string {
	var b strings.Builder
	for _, path := range []string{layout.Stderr(), logPath(layout.LogDir(), SupervisorLog)} {
		lines, err := tail(path, startupLogLines)
		if err != nil {
			lines = []string{err.Error()}
		}
		fmt.Fprintf(&b, "\nlast lines of %s:", path)
		for _, l := range lines {
			b.WriteString("\n  " + l)
		}
	}
	return b.String()
}

func ReadyReporter(f *os.File) func(error) {
	syscall.CloseOnExec(int(f.Fd()))
	return func(err error) {
		reply := readyOK
		switch {
		case errors.Is(err, ErrAlreadyRunning):
			reply = readyRunning
		case err != nil:
			reply = readyErrorPrefix + strings.ReplaceAll(err.Error(), "\n", " ")
		}
		fmt.Fprintln(f, reply)
		f.Close()
	}
}
