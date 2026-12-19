//go:build !linux

package supervisor

import (
	"errors"

	"github.com/stubbedev/phix/internal/unit"
)

func setIOPriority(class unit.IOClass, _ int) error {
	if class == unit.IOClassNone {
		return nil
	}
	return errors.New("IO scheduling classes are only supported on Linux")
}
