package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stubbedev/phix/internal/closure"
	"github.com/stubbedev/phix/internal/config"
	"github.com/stubbedev/phix/internal/elevate"
	"github.com/stubbedev/phix/internal/flake"
	"github.com/stubbedev/phix/internal/indent"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/rebuild"
	"github.com/stubbedev/phix/internal/sops"
	"github.com/stubbedev/phix/internal/ui"
	"github.com/stubbedev/phix/internal/usage"
)

const (
	installBootloaderFlag = "install-bootloader"
	askFlag               = "ask"
	diffFlag              = "diff"
	diffFullFlag          = "diff-full"
	fullFlag              = "full"
	jsonFlag              = "json"
	targetHostFlag        = "target-host"
	inputsFlag            = "inputs"
	defaultInputsRev      = "HEAD"
	fullUsage             = "also show packages whose size changed by under 1 MiB"
)

var (
	gcSwitches = []passFlag{
		{"--delete-old", "d", "delete all old generations of all profiles"},
		{"--dry-run", "", "show what would be deleted"},
	}
	gcOlderThan = passFlag{"--delete-older-than", "", "delete generations older than a period, e.g. 14d"}
)

type rebuildFlags struct {
	nix               *nixFlags
	targetHost        string
	installBootloader bool
	ask               bool
	diff              rebuild.DiffOptions
}

type diffModeValue struct{ mode *rebuild.DiffMode }

func (v diffModeValue) String() string { return v.mode.String() }

func (v diffModeValue) Type() string { return "mode" }

func (v diffModeValue) Set(s string) error {
	m, err := rebuild.ParseDiffMode(s)
	if err != nil {
		return err
	}
	*v.mode = m
	return nil
}

func addRebuildFlags(cmd *cobra.Command, v rebuild.Verb) (*rebuildFlags, error) {
	f := &rebuildFlags{nix: addNixFlags(cmd)}
	fs := cmd.Flags()
	fs.StringVar(&f.targetHost, targetHostFlag, "", "build here, then copy, diff and activate on this ssh destination (NixOS)")
	if v.Activates() {
		fs.BoolVar(&f.installBootloader, installBootloaderFlag, false, "reinstall the bootloader")
		fs.BoolVar(&f.ask, askFlag, false, "ask for confirmation after the closure diff, before activating")
	}
	if !v.ComparesClosures() {
		return f, nil
	}
	f.diff.Render.FullFlag = "--" + diffFullFlag
	fs.Var(diffModeValue{&f.diff.Mode}, diffFlag, "closure diff: auto (warn if it fails), always (fail the rebuild if it fails) or never")
	fs.BoolVar(&f.diff.Render.Full, diffFullFlag, false, fullUsage)
	if err := cmd.RegisterFlagCompletionFunc(diffFlag, cobra.FixedCompletions(rebuild.DiffModeNames(), cobra.ShellCompDirectiveNoFileComp)); err != nil {
		return nil, fmt.Errorf("registering --%s completion: %w", diffFlag, err)
	}
	return f, nil
}

func (a *App) rebuildOptions(f *rebuildFlags, cmd *cobra.Command, args []string) (rebuild.Options, error) {
	extra, err := f.nix.argv(cmd, args)
	if err != nil {
		return rebuild.Options{}, err
	}
	opts := rebuild.Options{Extra: extra, Diff: f.diff}
	if f.installBootloader {
		opts.Bootloader = rebuild.InstallBootloader
	}
	if f.nix.verbose > 0 {
		opts.Detail = rebuild.DetailFull
	}
	if f.ask {
		if !a.terminal.StdinTTY {
			return rebuild.Options{}, usage.Errorf("%s --%s: stdin is not a terminal to answer on", cmd.CommandPath(), askFlag)
		}
		opts.Confirm = a.confirm
	}
	return opts, nil
}

func (a *App) confirm(question string) (bool, error) {
	fmt.Fprint(a.console.Stderr, a.console.Log().Mark(ui.MarkAsk)+" "+question+" [y/N] ")
	line, err := bufio.NewReader(a.console.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("reading the confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

func (a *App) rebuildCmd(v rebuild.Verb) (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:     v.String() + " [flags] [-- nix build args]",
		Short:   v.Summary(),
		GroupID: groupRebuild,
	}
	flags, err := addRebuildFlags(cmd, v)
	if err != nil {
		return nil, err
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		opts, err := a.rebuildOptions(flags, cmd, args)
		if err != nil {
			return err
		}
		rt, err := a.rebuildRuntime(flags)
		if err != nil {
			return err
		}
		return withRoot(cmd.Context(), rt, v, func() error {
			return a.rebuildAndHook(cmd.Context(), rt, v, opts)
		})
	}
	return cmd, nil
}

func (a *App) rebuildRuntime(f *rebuildFlags) (rebuild.Runtime, error) {
	rt, err := a.runtime()
	if err != nil || f.targetHost == "" {
		return rt, err
	}
	if !rt.Config.Platform.TargetHost() {
		return rebuild.Runtime{}, usage.Errorf("--%s: unavailable on %s", targetHostFlag, rt.Config.Platform.Label())
	}
	target, err := rebuild.ParseSSH(f.targetHost)
	if err != nil {
		return rebuild.Runtime{}, usage.Wrap(fmt.Errorf("--%s: %w", targetHostFlag, err))
	}
	rt.Target = target
	return rt, nil
}

func withRoot(ctx context.Context, rt rebuild.Runtime, v rebuild.Verb, fn func() error) error {
	if !rebuild.NeedsRoot(rt, v) {
		return fn()
	}
	session, err := elevate.Start(ctx, rt.Runner, rt.Console)
	if err != nil {
		return err
	}
	defer session.Stop()
	return fn()
}

const (
	preSwitchStage  = "pre-switch"
	postSwitchStage = "post-switch"
)

func (a *App) rebuildAndHook(ctx context.Context, rt rebuild.Runtime, v rebuild.Verb, opts rebuild.Options) error {
	if v != rebuild.Switch {
		_, err := rebuild.Run(ctx, rt, v, opts)
		return err
	}
	opts.PreSwitch = func(ctx context.Context, toplevel string) error {
		return a.runHooks(ctx, rt, preSwitchStage, rt.Config.PreSwitch, toplevel, opts.Detail)
	}
	path, err := rebuild.Run(ctx, rt, v, opts)
	if err != nil {
		return err
	}
	return a.postSwitch(ctx, rt, path, opts.Detail)
}

func (a *App) postSwitch(ctx context.Context, rt rebuild.Runtime, generation string, detail rebuild.Detail) error {
	self, err := selfExecutable()
	if err != nil {
		return err
	}
	activated, err := a.activated()
	if err != nil {
		return err
	}
	if activated != self {
		argv := []string{activated, postSwitchStage, generation}
		if detail == rebuild.DetailFull {
			argv = append(argv, "--"+nixVerboseLong)
		}
		err := rt.Runner.Run(ctx, rt.Console.Cmd(argv...))
		if code, ok := proc.ExitCode(err); ok && code > 0 {
			return &silentExit{code: code}
		}
		return err
	}
	cfg, err := config.Load(a.cfgPath, os.Getenv)
	if err != nil {
		return fmt.Errorf("loading the %s hooks of generation %s: %w", postSwitchStage, generation, err)
	}
	return a.runHooks(ctx, rt, postSwitchStage, cfg.PostSwitch, generation, detail)
}

func activatedExecutable() (string, error) {
	path, err := exec.LookPath(config.Name)
	if errors.Is(err, exec.ErrNotFound) {
		return selfExecutable()
	}
	if err != nil {
		return "", fmt.Errorf("looking up %s on PATH: %w", config.Name, err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolving the activated %s %s: %w", config.Name, path, err)
	}
	return resolved, nil
}

func (a *App) postSwitchCmd() *cobra.Command {
	var verbose bool
	cmd := &cobra.Command{
		Use:    postSwitchStage + " <generation>",
		Short:  "Run the post-switch hooks of an activated generation",
		Hidden: true,
		Args:   exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := a.runtime()
			if err != nil {
				return err
			}
			detail := rebuild.DetailCondensed
			if verbose {
				detail = rebuild.DetailFull
			}
			return a.runHooks(cmd.Context(), rt, postSwitchStage, rt.Config.PostSwitch, args[0], detail)
		},
	}
	cmd.Flags().BoolVar(&verbose, nixVerboseLong, false, "show the hooks' full output")
	return cmd
}

func (a *App) runHooks(ctx context.Context, rt rebuild.Runtime, stage string, hooks []config.Hook, toplevel string, detail rebuild.Detail) error {
	for _, hook := range hooks {
		if err := a.runHook(ctx, rt, hook, toplevel, detail); err != nil {
			return fmt.Errorf("%s hook %q: %w", stage, hook.Description, err)
		}
	}
	return nil
}

func (a *App) runHook(ctx context.Context, rt rebuild.Runtime, hook config.Hook, generation string, detail rebuild.Detail) error {
	log := rt.Console.Log()
	log.StepWith(log.Style.Icons().Hook, "%s", hook.Description)
	env := []string{config.EnvHookFlake + "=" + rt.Config.Flake}
	for _, v := range hook.Env {
		env = append(env, v.Name+"="+v.Value)
	}
	store := a.store(rt.Config)
	for _, v := range hook.SecretEnv {
		value, err := store.Decrypt(ctx, v.Value)
		if missing, ok := errors.AsType[*sops.MissingSecretError](err); ok {
			log.Warn("skipped: %v, run %s", missing, log.Style.Paint("phix secret set "+missing.Name, ui.Cyan))
			return nil
		}
		if err != nil {
			return err
		}
		env = append(env, v.Name+"="+string(value))
	}
	argv := append(append([]string{hook.Exec}, hook.Args...), generation)
	return indent.Run(ctx, rt.Runner, log, proc.Cmd{Argv: argv, Env: env, Stdin: rt.Console.Stdin}, detail.Format(ui.Notable))
}

func (a *App) replCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "repl [flags] [-- nix repl args]",
		Short:   "Open a nix repl on this machine's configuration",
		GroupID: groupRebuild,
	}
	flags := addNixFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		extra, err := flags.argv(cmd, args)
		if err != nil {
			return err
		}
		rt, err := a.runtime()
		if err != nil {
			return err
		}
		return rebuild.Repl(cmd.Context(), rt, extra)
	}
	return cmd
}

func (a *App) rollbackCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rollback [generation]",
		Short:             "Activate the previous generation, or the given one",
		GroupID:           groupRebuild,
		Args:              maxArgs(1),
		ValidArgsFunction: a.generationCompletions(1, func(g rebuild.Generation) bool { return g.Boot }),
		RunE: func(cmd *cobra.Command, args []string) error {
			generation := 0
			if len(args) == 1 {
				n, err := strconv.Atoi(args[0])
				if err != nil || n <= 0 {
					return usage.Errorf("rollback: %q is not a generation number", args[0])
				}
				generation = n
			}
			rt, err := a.runtime()
			if err != nil {
				return err
			}
			return rebuild.Rollback(cmd.Context(), rt, generation)
		},
	}
}

func (a *App) generationsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:               "generations",
		Short:             "List the system (or nix-on-droid) generations",
		GroupID:           groupRebuild,
		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			paths := a.paths(cfg.Platform)
			profile := paths.Profile
			gens, err := rebuild.ListGenerations(profile, paths.Running)
			if err != nil {
				return err
			}
			if cfg.Platform == config.NixOS {
				if err := rebuild.AddSystemInfo(profile, gens); err != nil {
					return err
				}
			}
			if err := rebuild.AddClosureSizes(cmd.Context(), a.nix, gens); err != nil {
				return err
			}
			if asJSON {
				return rebuild.WriteGenerationsJSON(a.console.Stdout, gens)
			}
			return rebuild.WriteGenerations(a.console.Stdout, a.console.OutStyle, gens)
		},
	}
	cmd.Flags().BoolVar(&asJSON, jsonFlag, false, "print the generations as JSON")
	return cmd
}

func (a *App) diffCmd() *cobra.Command {
	var full, inputs bool
	cmd := &cobra.Command{
		Use:   "diff [old] [new]",
		Short: "Show the package changes between two generations or store paths",
		Long: `Show the package changes between two generations or store paths.

  phix diff               the previous generation against the current one
  phix diff <old>         <old> against the current generation
  phix diff <old> <new>   <old> against <new>
  phix diff --` + inputsFlag + ` [rev]    flake input changes from ` + flake.LockFile + ` at a git
                          revision (default ` + defaultInputsRev + `) to the working tree

A number names a generation of this machine's profile; anything else is
taken as a store path or a link to one, such as ./result.`,
		GroupID:           groupRebuild,
		Args:              maxArgs(2),
		ValidArgsFunction: a.generationCompletions(2, func(rebuild.Generation) bool { return false }),
		RunE: func(cmd *cobra.Command, args []string) error {
			if inputs {
				return a.diffInputs(cmd, args)
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			oldPath, newPath, err := diffPair(a.paths(cfg.Platform).Profile, args)
			if err != nil {
				return err
			}
			opts := closure.RenderOptions{Full: full, FullFlag: "--" + fullFlag}
			closure.WriteHeader(a.console.Stdout, a.console.OutStyle, oldPath, newPath)
			return closure.Compare(cmd.Context(), a.nix, a.console.Stdout, a.console.OutStyle, closure.Source{Path: oldPath}, closure.Source{Path: newPath}, opts)
		},
	}
	cmd.Flags().BoolVar(&full, fullFlag, false, fullUsage)
	cmd.Flags().BoolVar(&inputs, inputsFlag, false, "compare "+flake.LockFile+" at a git revision with the working tree")
	return cmd
}

func (a *App) diffInputs(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return usage.Errorf("%s --%s takes at most one git revision, got %d", cmd.CommandPath(), inputsFlag, len(args))
	}
	rev := defaultInputsRev
	if len(args) == 1 {
		rev = args[0]
	}
	rt, err := a.runtime()
	if err != nil {
		return err
	}
	return flake.WriteInputChanges(cmd.Context(), repo(rt), a.console.Stdout, a.console.OutStyle, rev)
}

func diffPair(profile string, args []string) (string, string, error) {
	if len(args) == 0 {
		return rebuild.DefaultDiffPair(profile)
	}
	oldPath, err := rebuild.ResolveGeneration(profile, args[0])
	if err != nil {
		return "", "", err
	}
	if len(args) == 1 {
		return oldPath, profile, nil
	}
	newPath, err := rebuild.ResolveGeneration(profile, args[1])
	return oldPath, newPath, err
}

func (a *App) gcCmd() *cobra.Command {
	var passed passThrough
	cmd := &cobra.Command{
		Use:     "gc [flags] [-- nix-collect-garbage args]",
		Short:   "Collect garbage: nix-collect-garbage " + strings.Join(rebuild.DefaultGCArgs(), " ") + " unless other flags are given",
		GroupID: groupRebuild,
		Args:    noPositionalBeforeDash,
		RunE: func(cmd *cobra.Command, args []string) error {
			gcArgs := append(passed.argv(), argsAfterDash(cmd, args)...)
			rt, err := a.runtime()
			if err != nil {
				return err
			}
			return rebuild.GC(cmd.Context(), rt, gcArgs)
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	passed = addPassThrough(cmd.Flags(), gcSwitches, []passFlag{gcOlderThan})
	cmd.Flags().String(gcOlderThan.name(), "", gcOlderThan.usage)
	return cmd
}

func repo(rt rebuild.Runtime) flake.Repo {
	return flake.Repo{Dir: rt.Config.Flake, Ref: rt.Config.FlakeRef(), Console: rt.Console, Runner: rt.Runner}
}

func (a *App) updateCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "update",
		Short:             "Pull, update the flake inputs, commit and push " + flake.LockFile,
		GroupID:           groupMaintain,
		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rt, err := a.runtime()
			if err != nil {
				return err
			}
			return flake.Update(cmd.Context(), repo(rt))
		},
	}
}

func (a *App) upgradeCmd() (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:     "upgrade [flags] [-- nix build args]",
		Short:   "Run update, then switch",
		GroupID: groupMaintain,
	}
	flags, err := addRebuildFlags(cmd, rebuild.Switch)
	if err != nil {
		return nil, err
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		opts, err := a.rebuildOptions(flags, cmd, args)
		if err != nil {
			return err
		}
		rt, err := a.rebuildRuntime(flags)
		if err != nil {
			return err
		}
		return withRoot(cmd.Context(), rt, rebuild.Switch, func() error {
			if err := flake.Update(cmd.Context(), repo(rt)); err != nil {
				return err
			}
			return a.rebuildAndHook(cmd.Context(), rt, rebuild.Switch, opts)
		})
	}
	return cmd, nil
}
