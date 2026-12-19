package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestRunQuietFoldsStderrIntoTheError(t *testing.T) {
	err := Quiet(RunnerFunc(Run)).Run(context.Background(), Cmd{Argv: []string{"sh", "-c", "echo boom >&2; exit 3"}})
	if err == nil || !strings.HasSuffix(err.Error(), ": boom") {
		t.Fatalf("RunQuiet error = %v, want the stderr text appended", err)
	}
}

func TestOutputQuietKeepsStdout(t *testing.T) {
	out, err := Output(context.Background(), Quiet(RunnerFunc(Run)), Cmd{Argv: []string{"sh", "-c", "echo out; echo noise >&2"}})
	if err != nil || string(out) != "out\n" {
		t.Fatalf("OutputQuiet = %q, %v", out, err)
	}
}

func TestQuietRunnerFoldsStderrFromAnyRunner(t *testing.T) {
	r := RunnerFunc(func(_ context.Context, c Cmd) error {
		fmt.Fprint(c.Stdout, "out")
		fmt.Fprint(c.Stderr, " noise \n")
		return &Error{Argv: c.Argv, Err: errors.New("exit status 2")}
	})
	out, err := Output(context.Background(), Quiet(r), Cmd{Argv: []string{"x"}})
	if string(out) != "out" || err == nil || err.Error() != "running x: exit status 2: noise" {
		t.Fatalf("Output = %q, %v", out, err)
	}
}

type exitStatus int

func (e exitStatus) Error() string { return "exit" }

func (e exitStatus) ExitCode() int { return int(e) }

func TestExitCode(t *testing.T) {
	cases := []struct {
		err  error
		code int
		ok   bool
	}{
		{&Error{Argv: []string{"x"}, Err: exitStatus(3)}, 3, true},
		{fmt.Errorf("wrapped: %w", exitStatus(1)), 1, true},
		{errors.New("not started"), 0, false},
		{nil, 0, false},
	}
	for _, c := range cases {
		if code, ok := ExitCode(c.err); code != c.code || ok != c.ok {
			t.Errorf("ExitCode(%v) = %d, %v; want %d, %v", c.err, code, ok, c.code, c.ok)
		}
	}
	err := Run(context.Background(), Cmd{Argv: []string{"sh", "-c", "exit 5"}})
	if code, ok := ExitCode(err); !ok || code != 5 {
		t.Fatalf("ExitCode of a real exit = %d, %v", code, ok)
	}
}

func TestStream(t *testing.T) {
	failed := errors.New("exit status 1")
	bad := errors.New("bad input")
	cases := []struct {
		name    string
		output  string
		runErr  error
		consume func(io.Reader) error
		want    error
		read    string
	}{
		{"consumes all output", "abc", nil, nil, nil, "abc"},
		{"drains what the consumer leaves", "abcdef", nil, func(r io.Reader) error { _, err := r.Read(make([]byte, 2)); return err }, nil, ""},
		{"reports the consumer's error", "abc", nil, func(io.Reader) error { return bad }, bad, ""},
		{"reports the command's error over the truncated read", "ab", failed, nil, failed, "ab"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := RunnerFunc(func(_ context.Context, cmd Cmd) error {
				if _, err := io.WriteString(cmd.Stdout, c.output); err != nil {
					return err
				}
				return c.runErr
			})
			var read []byte
			consume := c.consume
			if consume == nil {
				consume = func(in io.Reader) error {
					var err error
					read, err = io.ReadAll(in)
					return err
				}
			}
			err := Stream(context.Background(), r, Cmd{Argv: []string{"x"}}, consume)
			if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if c.read != "" && string(read) != c.read {
				t.Fatalf("read %q, want %q", read, c.read)
			}
		})
	}
}
