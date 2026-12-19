package elevate

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	refreshInterval = 50 * time.Second
	program         = "sudo"
	validateFlag    = "-v"
	nonInteractive  = "-n"
)

func Command(argv ...string) []string {
	return append([]string{program}, argv...)
}

type Session struct {
	runner proc.Runner
	cancel context.CancelFunc
	done   chan struct{}
}

func Start(ctx context.Context, r proc.Runner, c ui.Console) (*Session, error) {
	validate := proc.Cmd{Argv: Command(validateFlag), Stdin: c.Stdin, Stdout: c.Stderr, Stderr: c.Stderr}
	if err := r.Run(ctx, validate); err != nil {
		return nil, fmt.Errorf("validating sudo credentials: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	session := &Session{runner: r, cancel: cancel, done: make(chan struct{})}
	go session.keepAlive(ctx, c.Log(), refreshInterval)
	return session, nil
}

func (s *Session) keepAlive(ctx context.Context, log ui.Printer, interval time.Duration) {
	defer close(s.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh := proc.Cmd{Argv: Command(nonInteractive, validateFlag), Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard}
			if err := s.runner.Run(ctx, refresh); err != nil && ctx.Err() == nil {
				log.Warn("refreshing sudo credentials failed, sudo may prompt again: %v", err)
			}
		}
	}
}

func (s *Session) Stop() {
	s.cancel()
	<-s.done
}
