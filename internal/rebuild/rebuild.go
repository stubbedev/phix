package rebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stubbedev/phix/internal/closure"
	"github.com/stubbedev/phix/internal/config"
	"github.com/stubbedev/phix/internal/elevate"
	"github.com/stubbedev/phix/internal/indent"
	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/nixlog"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	androidQuestion = "Activate this configuration?"
	androidOutput   = "activationPackage"
	activateScript  = "activate"
	nixEnv          = "nix-env"
	collectGarbage  = "nix-collect-garbage"
	profileFlag     = "-p"
	nixosVersion    = "nixos-version"
)

var defaultGCArgs = []string{"--delete-old"}

func DefaultGCArgs() []string { return slices.Clone(defaultGCArgs) }

type Runtime struct {
	Config   config.Config
	Console  ui.Console
	Runner   proc.Runner
	Nix      closure.Nix
	Paths    Paths
	CacheDir string
	Target   Target
	Now      func() time.Time
	Screen   ui.Size
	Resize   <-chan ui.Size
}

type Paths struct {
	Profile string
	Running string
	Systemd string
}

func DefaultPaths(p config.Platform) Paths {
	return Paths{Profile: p.Profile(), Running: p.RunningLink(), Systemd: systemdRuntimeDir}
}

type DiffMode int

const (
	DiffAuto DiffMode = iota
	DiffAlways
	DiffNever
)

var diffModeNames = []string{"auto", "always", "never"}

func DiffModeNames() []string { return slices.Clone(diffModeNames) }

func ParseDiffMode(s string) (DiffMode, error) {
	i := slices.Index(diffModeNames, s)
	if i < 0 {
		return 0, fmt.Errorf("diff mode %q: want one of %s", s, strings.Join(diffModeNames, ", "))
	}
	return DiffMode(i), nil
}

func (m DiffMode) String() string { return diffModeNames[m] }

type DiffOptions struct {
	Mode   DiffMode
	Render closure.RenderOptions
}

var ErrDeclined = errors.New("declined to activate the new configuration")

type Options struct {
	Bootloader Bootloader
	Extra      []string
	Diff       DiffOptions
	Confirm    func(question string) (bool, error)
	PreSwitch  func(ctx context.Context, toplevel string) error
	Detail     Detail
}

func NeedsRoot(rt Runtime, v Verb) bool {
	return rt.Target.elevatesLocally() && rt.Config.Platform.RootProfile() && v.Activates()
}

type platformFlow struct {
	run      func(context.Context, Runtime, Verb, Options) (string, error)
	rollback func(context.Context, Runtime, int) error
}

var platformFlows = [...]platformFlow{
	config.NixOS:   {run: runNixOS, rollback: rollbackNixOS},
	config.Android: {run: runAndroid, rollback: rollbackAndroid},
}

func buildStep(rt Runtime) {
	st := rt.Console.ErrStyle
	rt.Console.Log().StepWith(st.Icons().Build, "Building %s configuration %s", rt.Config.Platform.Label(), st.Paint(rt.Config.Attr, ui.Bold))
}

func Run(ctx context.Context, rt Runtime, v Verb, opts Options) (string, error) {
	if opts.Bootloader == InstallBootloader && !v.Activates() {
		return "", fmt.Errorf("%s: installing the bootloader only applies to verbs that activate", v)
	}
	return platformFlows[rt.Config.Platform].run(ctx, rt, v, opts)
}

func runNixOS(ctx context.Context, rt Runtime, v Verb, opts Options) (string, error) {
	spec := v.spec()
	buildStep(rt)
	path, err := nixBuild(ctx, rt, buildSpec{
		installable: rt.Config.Installable(v.nixosAttr()),
		linkResult:  spec.linksResult,
		dryRun:      spec.dryRun,
		extra:       opts.Extra,
	})
	if err != nil || spec.dryRun {
		return "", err
	}
	if v.buildsVM() {
		vm, err := findVM(path)
		if err != nil {
			return "", err
		}
		printResult(rt.Console, "The virtual machine can be started by running", vm)
		return path, nil
	}
	if v.ComparesClosures() {
		if err := diffClosures(ctx, rt, rt.Paths.Running, path, opts.Diff); err != nil {
			return "", err
		}
	}
	if spec.activates {
		if err := approve(ctx, opts, spec.question, path); err != nil {
			return "", err
		}
		if err := rt.Target.deliver(ctx, rt, path); err != nil {
			return "", err
		}
	}
	if spec.setsProfile {
		if err := setProfile(ctx, rt, path); err != nil {
			return "", err
		}
	}
	if !spec.activates {
		printResult(rt.Console, "The new configuration is", path)
		return path, nil
	}
	rt.Console.Log().StepWith(rt.Console.ErrStyle.Icons().Activate, "%s", spec.step)
	if err := switchToConfiguration(ctx, rt, path, v, activation{bootloader: opts.Bootloader, detail: opts.Detail}); err != nil {
		return "", err
	}
	return path, printActivated(ctx, rt, v)
}

func runAndroid(ctx context.Context, rt Runtime, v Verb, opts Options) (string, error) {
	spec := v.spec()
	if !spec.android {
		return "", fmt.Errorf("%s: unavailable on Android; supported rebuild verbs: %s", v, strings.Join(androidVerbs(), ", "))
	}
	buildStep(rt)
	path, err := nixBuild(ctx, rt, buildSpec{
		installable: rt.Config.Installable(androidOutput),
		linkResult:  spec.linksResult,
		impure:      true,
		extra:       opts.Extra,
	})
	if err != nil {
		return "", err
	}
	if spec.activates {
		if err := diffClosures(ctx, rt, rt.Paths.Profile, path, opts.Diff); err != nil {
			return "", err
		}
		if err := approve(ctx, opts, androidQuestion, path); err != nil {
			return "", err
		}
		rt.Console.Log().StepWith(rt.Console.ErrStyle.Icons().Activate, "%s", spec.step)
		activate := proc.Cmd{Argv: []string{filepath.Join(path, activateScript)}, Stdin: rt.Console.Stdin}
		if err := indent.Run(ctx, rt.Runner, rt.Console.Log(), activate, opts.Detail.Format(activationFormat())); err != nil {
			return "", err
		}
		return path, printActivated(ctx, rt, v)
	}
	printResult(rt.Console, "The new configuration is", path)
	return path, nil
}

func printActivated(ctx context.Context, rt Runtime, v Verb) error {
	spec := v.spec()
	log := rt.Console.Log()
	if !spec.setsProfile {
		log.Done("%s", spec.done(0))
		return nil
	}
	profile := rt.Paths.Profile
	target, err := rt.Target.readLink(ctx, rt, profile)
	if err != nil {
		return fmt.Errorf("reading the current generation of %s: %w", profile, err)
	}
	id, err := linkedGeneration(profile, target)
	if err != nil {
		return err
	}
	log.Done("%s", spec.done(id))
	return nil
}

func approve(ctx context.Context, opts Options, question, toplevel string) error {
	if err := confirm(opts, question); err != nil {
		return err
	}
	if opts.PreSwitch == nil {
		return nil
	}
	return opts.PreSwitch(ctx, toplevel)
}

func confirm(opts Options, question string) error {
	if opts.Confirm == nil {
		return nil
	}
	ok, err := opts.Confirm(question)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDeclined
	}
	return nil
}

func printResult(c ui.Console, label, path string) {
	log := c.Log()
	fmt.Fprint(c.Stderr, log.Mark(ui.MarkDone)+" "+label+" ")
	fmt.Fprintln(c.Stdout, c.OutStyle.Paint(path, ui.Bold))
}

type buildSpec struct {
	installable string
	linkResult  bool
	dryRun      bool
	impure      bool
	extra       []string
}

func (b buildSpec) argv() []string {
	argv := nixcmd.Argv("build", "--log-format", "internal-json", "--print-out-paths")
	if !b.linkResult {
		argv = append(argv, "--no-link")
	}
	if b.dryRun {
		argv = append(argv, "--dry-run")
	}
	if b.impure {
		argv = append(argv, "--impure")
	}
	argv = append(argv, b.installable)
	return append(argv, b.extra...)
}

func (b buildSpec) buildLogs() bool {
	return slices.Contains(b.extra, nixcmd.PrintBuildLogsShort) || slices.Contains(b.extra, nixcmd.PrintBuildLogs)
}

func nixBuild(ctx context.Context, rt Runtime, spec buildSpec) (string, error) {
	cache := filepath.Join(rt.CacheDir, buildTimesFile)
	known := loadEstimates(rt.Console.Log(), cache)
	logs, logWriter := io.Pipe()
	renderer := nixlog.NewRenderer(rt.Console.Stderr, nixlog.Config{
		Style:     rt.Console.ErrStyle,
		Width:     rt.Screen.Width,
		Height:    rt.Screen.Height,
		Resize:    rt.Resize,
		BuildLogs: spec.buildLogs(),
		Inputs:    nixlog.ReadInputDrvs,
		Estimates: known,
		Now:       rt.Now,
	})
	rendered := make(chan error, 1)
	go func() {
		rendered <- renderer.Consume(logs)
	}()
	out, err := proc.Output(ctx, rt.Runner, proc.Cmd{Argv: spec.argv(), Stdin: rt.Console.Stdin, Stderr: logWriter})
	logWriter.Close()
	renderErr := <-rendered
	saveEstimates(rt.Console.Log(), cache, known, renderer.Measured())
	if _, ok := proc.ExitCode(err); ok {
		return "", fmt.Errorf("nix build failed: %w", err)
	}
	if err != nil {
		return "", err
	}
	if renderErr != nil {
		return "", renderErr
	}
	if spec.dryRun {
		return "", nil
	}
	return parseOutPath(out)
}

func loadEstimates(log ui.Printer, path string) map[string]time.Duration {
	known, err := loadBuildTimes(path)
	if err != nil {
		log.Warn("ignoring the build time cache, it will be rewritten: %v", err)
		return map[string]time.Duration{}
	}
	return known
}

func saveEstimates(log ui.Printer, path string, known, measured map[string]time.Duration) {
	if len(measured) == 0 {
		return
	}
	if err := saveBuildTimes(path, mergeBuildTimes(known, measured)); err != nil {
		log.Warn("saving build time estimates: %v", err)
	}
}

func parseOutPath(out []byte) (string, error) {
	path := strings.TrimSpace(string(out))
	if path == "" || strings.ContainsAny(path, "\n ") || !filepath.IsAbs(path) {
		return "", fmt.Errorf("nix build printed %q, want exactly one store path", out)
	}
	return path, nil
}

func diffClosures(ctx context.Context, rt Runtime, current, next string, opts DiffOptions) error {
	c := rt.Console
	if opts.Mode == DiffNever {
		return nil
	}
	exists, err := rt.Target.isDir(ctx, rt, current)
	if err != nil || !exists {
		return err
	}
	c.Log().StepWith(c.ErrStyle.Icons().Diff, "Comparing changes")
	err = compareWithCurrent(ctx, rt, current, next, opts)
	if err != nil && opts.Mode == DiffAuto {
		c.Log().Warn("skipping the closure diff (--diff always makes this fatal): %v", err)
		return nil
	}
	return err
}

func compareWithCurrent(ctx context.Context, rt Runtime, current, next string, opts DiffOptions) error {
	old, err := rt.Target.source(ctx, rt, current)
	if err != nil {
		return err
	}
	c := rt.Console
	return closure.Compare(ctx, rt.Nix, c.Stderr, c.ErrStyle, old, closure.Source{Path: next}, opts.Render)
}

func setProfile(ctx context.Context, rt Runtime, toplevel string) error {
	if _, err := os.Stat(filepath.Join(toplevel, nixosVersion)); err != nil {
		return fmt.Errorf("refusing to activate %s, it does not look like a NixOS system: %w", toplevel, err)
	}
	argv := rt.Target.elevated(nixEnv, profileFlag, rt.Paths.Profile, "--set", toplevel)
	return indent.Run(ctx, rt.Runner, rt.Console.Log(), proc.Cmd{Argv: argv, Stdin: rt.Console.Stdin}, ui.Notable)
}

func findVM(path string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(path, "bin", "run-*-vm"))
	if err != nil {
		return "", fmt.Errorf("locating the VM runner in %s: %w", path, err)
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("locating the VM runner in %s: found %d bin/run-*-vm scripts, want 1", path, len(matches))
	}
	return matches[0], nil
}

func Rollback(ctx context.Context, rt Runtime, generation int) error {
	if generation < 0 {
		return fmt.Errorf("rollback: generation %d is not a generation number", generation)
	}
	return platformFlows[rt.Config.Platform].rollback(ctx, rt, generation)
}

func rollbackNixOS(ctx context.Context, rt Runtime, generation int) error {
	profile := rt.Paths.Profile
	argv := rt.Target.elevated(nixEnv, "--rollback", profileFlag, profile)
	if generation > 0 {
		argv = rt.Target.elevated(nixEnv, "--switch-generation", strconv.Itoa(generation), profileFlag, profile)
	}
	rt.Console.Log().Step("Rolling back the system profile")
	if err := indent.Run(ctx, rt.Runner, rt.Console.Log(), proc.Cmd{Argv: argv, Stdin: rt.Console.Stdin}, ui.Notable); err != nil {
		return err
	}
	rt.Console.Log().StepWith(rt.Console.ErrStyle.Icons().Activate, "%s", Switch.spec().step)
	if err := switchToConfiguration(ctx, rt, profile, Switch, activation{}); err != nil {
		return err
	}
	return printActivated(ctx, rt, Switch)
}

func rollbackAndroid(ctx context.Context, rt Runtime, generation int) error {
	c, profile := rt.Console, rt.Paths.Profile
	target := generationPath(profile, generation)
	if generation == 0 {
		previous, err := previousGeneration(profile)
		if err != nil {
			return err
		}
		target = previous
	}
	activate := filepath.Join(target, activateScript)
	info, err := os.Stat(activate)
	if err != nil || info.Mode()&0o111 == 0 {
		return fmt.Errorf("rolling back to %s: no executable activate script, the generation is broken or garbage collected", target)
	}
	c.Log().StepWith(c.ErrStyle.Icons().Activate, "Activating %s", target)
	return indent.Run(ctx, rt.Runner, c.Log(), proc.Cmd{Argv: []string{activate}, Stdin: c.Stdin}, activationFormat())
}

func HostAttrs(ctx context.Context, r proc.Runner, cfg config.Config) ([]string, error) {
	set := cfg.Platform.Configurations()
	argv := nixcmd.Argv("eval", "--json", cfg.Configurations(), "--apply", "builtins.attrNames")
	out, err := proc.Output(ctx, proc.Quiet(r), proc.Cmd{Argv: argv, Stdin: strings.NewReader("")})
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", set, err)
	}
	var attrs []string
	if err := json.Unmarshal(out, &attrs); err != nil {
		return nil, fmt.Errorf("listing %s: decoding %q: %w", set, out, err)
	}
	return attrs, nil
}

func Repl(ctx context.Context, rt Runtime, extra []string) error {
	argv := nixcmd.Argv("repl", rt.Config.Installable())
	return rt.Runner.Run(ctx, rt.Console.Cmd(append(argv, extra...)...))
}

func GC(ctx context.Context, rt Runtime, args []string) error {
	if len(args) == 0 {
		args = defaultGCArgs
	}
	argv := append([]string{collectGarbage}, args...)
	if rt.Config.Platform.RootProfile() {
		argv = elevate.Command(argv...)
	}
	rt.Console.Log().Step("Collecting garbage")
	return indent.Run(ctx, rt.Runner, rt.Console.Log(), proc.Cmd{Argv: argv, Stdin: rt.Console.Stdin}, gcFormat)
}
