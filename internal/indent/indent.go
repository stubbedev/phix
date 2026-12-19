package indent

import (
	"context"
	"errors"

	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

func Run(ctx context.Context, r proc.Runner, log ui.Printer, cmd proc.Cmd, format ui.LineFormat) error {
	g := log.Gutter(format)
	cmd.Stdout, cmd.Stderr = g, g
	runErr := r.Run(ctx, cmd)
	closeErr := g.Close()
	if runErr != nil {
		closeErr = errors.Join(closeErr, g.ShowHidden())
	}
	return errors.Join(runErr, closeErr)
}
