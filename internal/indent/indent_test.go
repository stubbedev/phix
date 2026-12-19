package indent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

func TestRun(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"success hides routine output", nil, "│ ! careful\n"},
		{"failure shows it", errors.New("exit status 3"), "│ ! careful\n│ output:\n│ routine\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := proc.RunnerFunc(func(_ context.Context, cmd proc.Cmd) error {
				fmt.Fprint(cmd.Stdout, "routine\n")
				fmt.Fprint(cmd.Stderr, "warning: careful")
				return c.err
			})
			var out bytes.Buffer
			err := Run(context.Background(), r, ui.Printer{W: &out}, proc.Cmd{Argv: []string{"x"}}, ui.Notable)
			if (err != nil) != (c.err != nil) || out.String() != c.want {
				t.Fatalf("Run = %v, output %q; want %q", err, out.String(), c.want)
			}
		})
	}
}
