package proctest

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"

	"github.com/stubbedev/phix/internal/proc"
)

type ExitError int

func (e ExitError) Error() string { return "exit status " + strconv.Itoa(int(e)) }

func (e ExitError) ExitCode() int { return int(e) }

type Reply struct {
	Stdout string
	Stderr string
	Err    error
	Do     func(proc.Cmd)
}

type rule struct {
	args  []string
	reply Reply
	times int
}

type Runner struct {
	mu    sync.Mutex
	rules []*rule
	calls []proc.Cmd
}

func (r *Runner) On(reply Reply, args ...string) *Runner {
	return r.OnTimes(0, reply, args...)
}

func (r *Runner) OnTimes(times int, reply Reply, args ...string) *Runner {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules = append(r.rules, &rule{args: args, reply: reply, times: times})
	return r
}

func (r *Runner) Run(_ context.Context, c proc.Cmd) error {
	reply, err := r.match(c)
	if err != nil {
		return err
	}
	if reply.Do != nil {
		reply.Do(c)
	}
	if err := write(c.Stdout, reply.Stdout); err != nil {
		return err
	}
	if err := write(c.Stderr, reply.Stderr); err != nil {
		return err
	}
	if reply.Err != nil {
		return &proc.Error{Argv: c.Argv, Err: reply.Err}
	}
	return nil
}

func (r *Runner) match(c proc.Cmd) (Reply, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	for _, rl := range r.rules {
		if rl.times < 0 || !Contains(c.Argv, rl.args...) {
			continue
		}
		if rl.times > 0 {
			rl.times--
			if rl.times == 0 {
				rl.times = -1
			}
		}
		return rl.reply, nil
	}
	return Reply{}, fmt.Errorf("proctest: unexpected command %s", proc.Quote(c.Argv))
}

func write(w io.Writer, s string) error {
	if w == nil || s == "" {
		return nil
	}
	_, err := io.WriteString(w, s)
	return err
}

func (r *Runner) Calls() []proc.Cmd {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *Runner) Argvs() [][]string {
	calls := r.Calls()
	out := make([][]string, len(calls))
	for i, c := range calls {
		out[i] = c.Argv
	}
	return out
}

func Contains(argv []string, args ...string) bool {
	if len(args) == 0 {
		return true
	}
	for i := 0; i+len(args) <= len(argv); i++ {
		if slices.Equal(argv[i:i+len(args)], args) {
			return true
		}
	}
	return false
}
