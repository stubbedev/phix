package supervisor

import (
	"fmt"

	"golang.org/x/sys/unix"

	"github.com/stubbedev/phix/internal/unit"
)

const (
	ioprioWhoProcess = 1
	ioprioClassShift = 13
)

func setIOPriority(class unit.IOClass, prio int) error {
	if class == unit.IOClassNone {
		return nil
	}
	value := int(class)<<ioprioClassShift | prio
	if _, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, 0, uintptr(value)); errno != 0 {
		return fmt.Errorf("setting IO scheduling class %d priority %d: %w", class, prio, errno)
	}
	return nil
}
