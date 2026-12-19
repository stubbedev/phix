package elevate

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/proc/proctest"
	"github.com/stubbedev/phix/internal/ui"
)

func TestStartValidatesCredentials(t *testing.T) {
	runner := new(proctest.Runner).On(proctest.Reply{Stderr: "[sudo] password: "}, "sudo", "-v")
	var out bytes.Buffer
	session, err := Start(t.Context(), runner, ui.Console{Stdin: strings.NewReader("pw\n"), Stderr: &out})
	if err != nil {
		t.Fatal(err)
	}
	session.Stop()
	if got := runner.Argvs(); !slices.EqualFunc(got, [][]string{{"sudo", "-v"}}, slices.Equal) {
		t.Fatalf("commands = %q", got)
	}
	if out.String() != "[sudo] password: " {
		t.Fatalf("sudo prompt not shown: %q", out.String())
	}

	denied := new(proctest.Runner).On(proctest.Reply{Err: proctest.ExitError(1)}, "sudo")
	if _, err := Start(t.Context(), denied, ui.Console{}); err == nil || !strings.Contains(err.Error(), "validating sudo credentials") {
		t.Fatalf("Start with refused credentials = %v", err)
	}
}

func TestKeepAliveRefreshesAndWarns(t *testing.T) {
	refreshed := make(chan struct{}, 1)
	runner := new(proctest.Runner).On(proctest.Reply{Err: proctest.ExitError(1), Do: func(proc.Cmd) {
		select {
		case refreshed <- struct{}{}:
		default:
		}
	}}, "sudo", "-n", "-v")
	ctx, cancel := context.WithCancel(t.Context())
	s := &Session{runner: runner, cancel: cancel, done: make(chan struct{})}
	var out bytes.Buffer
	go s.keepAlive(ctx, ui.Printer{W: &out}, time.Millisecond)
	<-refreshed
	<-refreshed
	s.Stop()
	if !strings.Contains(out.String(), "refreshing sudo credentials failed") {
		t.Fatalf("output = %q", out.String())
	}
}
