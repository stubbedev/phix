package flake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/stubbedev/phix/internal/indent"
	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	networkTimeout = 2 * time.Minute
	LockFile       = "flake.lock"
	gitProgram     = "git"
	gitQuiet       = "--quiet"
	gitDotDir      = ".git"
	upstreamRef    = "@{u}"
	commitMessage  = "chore: update " + LockFile
	exitDiffers    = 1
	exitNoUpstream = 1
)

var (
	pullArgs = []string{"pull", "--rebase", "--autostash", gitQuiet}
	pushArgs = []string{"push", gitQuiet}
)

type Repo struct {
	Dir     string
	Ref     string
	Console ui.Console
	Runner  proc.Runner
}

func (r Repo) git(args ...string) proc.Cmd {
	argv := append([]string{
		gitProgram, "-C", r.Dir,
		"-c", "merge.flakelock.name=keep current " + LockFile + " (regenerated)",
		"-c", "merge.flakelock.driver=true",
	}, args...)
	return r.Console.Cmd(argv...)
}

func (r Repo) runGit(ctx context.Context, args ...string) error {
	return indent.Run(ctx, r.Runner, r.Console.Log(), r.git(args...), ui.Notable)
}

func (r Repo) runRemote(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	return r.runGit(ctx, args...)
}

func Update(ctx context.Context, r Repo) error {
	r.Console.Log().Step("Updating flake inputs")
	if _, err := os.Stat(filepath.Join(r.Dir, gitDotDir)); errors.Is(err, fs.ErrNotExist) {
		return r.updateLock(ctx)
	} else if err != nil {
		return fmt.Errorf("checking whether %s is a git checkout: %w", r.Dir, err)
	}

	upstream, err := r.hasUpstream(ctx)
	if err != nil {
		return err
	}
	if upstream {
		if err := r.pull(ctx); err != nil {
			r.Console.Log().Warn("pulling %s from upstream failed, updating against the local checkout: %v", r.Dir, err)
		}
	}
	if err := r.updateLock(ctx); err != nil {
		return err
	}
	committed, err := r.commitLock(ctx)
	if err != nil || !committed || !upstream {
		return err
	}
	r.push(ctx)
	return nil
}

func (r Repo) updateLock(ctx context.Context) error {
	path := filepath.Join(r.Dir, LockFile)
	before, err := readPins(path)
	if err != nil {
		return err
	}
	argv := nixcmd.Argv("flake", "update", "--flake", r.Ref)
	if err := indent.Run(ctx, r.Runner, r.Console.Log(), proc.Cmd{Argv: argv, Stdin: r.Console.Stdin}, updateFormat); err != nil {
		return fmt.Errorf("updating the inputs of %s: %w", r.Dir, err)
	}
	after, err := readPins(path)
	if err != nil {
		return err
	}
	log := r.Console.Log()
	changes := diffPins(before, after)
	if len(changes) == 0 {
		log.Detail(log.Style.Paint("all inputs up to date", ui.Faint))
		return nil
	}
	for _, line := range renderChanges(log.Style, changes) {
		log.Detail(line)
	}
	return nil
}

func (r Repo) hasUpstream(ctx context.Context) (bool, error) {
	cmd := r.git("rev-parse", "--verify", gitQuiet, upstreamRef)
	cmd.Stdout = io.Discard
	err := r.Runner.Run(ctx, cmd)
	if err == nil {
		return true, nil
	}
	if code, ok := proc.ExitCode(err); ok && code == exitNoUpstream {
		return false, nil
	}
	return false, fmt.Errorf("looking up the upstream of %s: %w", r.Dir, err)
}

func (r Repo) pull(ctx context.Context) error {
	pullErr := r.runRemote(ctx, pullArgs...)
	if pullErr == nil {
		return nil
	}
	inRebase, err := r.rebaseInProgress(ctx)
	if err != nil {
		return errors.Join(pullErr, err)
	}
	if !inRebase {
		return pullErr
	}
	if err := r.runGit(ctx, "rebase", "--abort"); err != nil {
		return errors.Join(pullErr, fmt.Errorf("aborting the failed rebase: %w", err))
	}
	return pullErr
}

func (r Repo) rebaseInProgress(ctx context.Context) (bool, error) {
	out, err := proc.Output(ctx, r.Runner, r.git("rev-parse", "--git-path", "rebase-merge", "--git-path", "rebase-apply"))
	if err != nil {
		return false, fmt.Errorf("locating rebase state in %s: %w", r.Dir, err)
	}
	for p := range strings.FieldsSeq(string(out)) {
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.Dir, p)
		}
		if _, err := os.Stat(p); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("checking rebase state %s: %w", p, err)
		}
	}
	return false, nil
}

func (r Repo) commitLock(ctx context.Context) (bool, error) {
	err := r.runGit(ctx, "diff", gitQuiet, "--", LockFile)
	if err == nil {
		return false, nil
	}
	if code, ok := proc.ExitCode(err); !ok || code != exitDiffers {
		return false, fmt.Errorf("checking %s for changes: %w", LockFile, err)
	}
	if err := r.runGit(ctx, "commit", gitQuiet, "-m", commitMessage, "--", LockFile); err != nil {
		return false, fmt.Errorf("committing %s: %w", LockFile, err)
	}
	r.Console.Log().Done("Committed the updated %s", LockFile)
	return true, nil
}

func (r Repo) push(ctx context.Context) {
	firstPush := r.git(pushArgs...)
	firstPush.Stderr = io.Discard
	pushCtx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	if r.Runner.Run(pushCtx, firstPush) == nil {
		return
	}
	if err := r.pull(ctx); err != nil {
		r.Console.Log().Warn("%s committed locally; pulling before the push retry failed, resolve manually: %v", LockFile, err)
		return
	}
	if err := r.runRemote(ctx, pushArgs...); err != nil {
		r.Console.Log().Warn("%s committed locally; push failed, resolve manually: %v", LockFile, err)
	}
}

const noInputChanges = "No input changes"

func WriteInputChanges(ctx context.Context, r Repo, w io.Writer, st ui.Style, rev string) error {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return fmt.Errorf("comparing %s: %q is not a git revision", LockFile, rev)
	}
	out, err := proc.Output(ctx, proc.Quiet(r.Runner), r.git("show", rev+":./"+LockFile))
	if err != nil {
		return fmt.Errorf("reading %s at %s: %w", LockFile, rev, err)
	}
	before, err := parsePins(out)
	if err != nil {
		return fmt.Errorf("parsing %s at %s: %w", LockFile, rev, err)
	}
	after, err := readPins(filepath.Join(r.Dir, LockFile))
	if err != nil {
		return err
	}
	changes := diffPins(before, after)
	if len(changes) == 0 {
		fmt.Fprintln(w, st.Paint(noInputChanges, ui.Faint))
		return nil
	}
	for _, line := range renderChanges(st, changes) {
		fmt.Fprintln(w, line)
	}
	return nil
}
