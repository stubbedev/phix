package supervisor

import (
	"fmt"
	"os"
	"strconv"
	"syscall"

	"github.com/stubbedev/phix/internal/unit"
)

const (
	CommandService   = "service"
	CommandSupervise = "supervise"
	CommandExec      = "exec"
	FlagReadyFD      = "ready-fd"
	FlagExecPath     = "exec-path"
	FlagListenPID    = "listen-pid"
	FlagNice         = "nice"
	FlagIOClass      = "io-class"
	FlagIOPriority   = "io-priority"
	FlagUMask        = "umask"
	argsEnd          = "--"
)

func longFlag(name string) string { return "--" + name }

type ExecSpec struct {
	Nice       *int
	IOClass    *unit.IOClass
	IOPriority *int
	UMask      *unit.UMask
	ListenPID  bool
}

func Exec(spec ExecSpec, path string, argv []string) error {
	if spec.ListenPID {
		if err := os.Setenv(envListenPID, strconv.Itoa(os.Getpid())); err != nil {
			return fmt.Errorf("setting %s: %w", envListenPID, err)
		}
	}
	if spec.UMask != nil {
		syscall.Umask(spec.UMask.Int())
	}
	if spec.Nice != nil {
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, 0, *spec.Nice); err != nil {
			return fmt.Errorf("setting nice %d: %w", *spec.Nice, err)
		}
	}
	if spec.IOClass != nil || spec.IOPriority != nil {
		class, prio := unit.IOClassBestEffort, unit.DefaultIOPriority
		if spec.IOClass != nil {
			class = *spec.IOClass
		}
		if spec.IOPriority != nil {
			prio = *spec.IOPriority
		}
		if err := setIOPriority(class, prio); err != nil {
			return err
		}
	}
	if err := syscall.Exec(path, argv, os.Environ()); err != nil { //nolint:gosec
		return fmt.Errorf("executing %s: %w", path, err)
	}
	return nil
}
