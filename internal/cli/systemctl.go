package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stubbedev/phix/internal/supervisor"
	"github.com/stubbedev/phix/internal/usage"
)

const (
	flagUser          = "--user"
	systemctlSystem   = "--system"
	systemctlNoBlock  = "--no-block"
	defaultSystemctl  = "list-units"
	unitEnabled       = "enabled"
	unitStatic        = "static"
	unitNotFound      = "not-found"
	journalFlagPrefix = "--"
)

var (
	quietFlags            = []string{"-q", "--quiet"}
	systemctlIgnoredFlags = []string{"--no-pager", "--no-legend", "--full", "-l", "--all", "-a", "--no-ask-password", "--plain", "--now"}
	journalIgnoredFlags   = slices.Concat([]string{flagUser, "--no-pager", "-e", "--pager-end", "-b", "--boot"}, quietFlags)
	journalBareOutputs    = map[string]bool{"cat": true, "short": false, "short-iso": false, "short-precise": false}
)

type systemctlArgs struct {
	verb  systemctlVerb
	units []string
	quiet bool
}

type systemctlCall struct {
	app    *App
	client supervisor.Client
	args   systemctlArgs
}

type systemctlVerb struct {
	names      []string
	needsUnits bool
	help       string
	run        func(c systemctlCall, ctx context.Context) error
}

func (v systemctlVerb) name() string { return v.names[0] }

func controlVerb(op supervisor.Op, help string) systemctlVerb {
	return systemctlVerb{
		names:      []string{string(op)},
		needsUnits: true,
		help:       help,
		run:        func(c systemctlCall, ctx context.Context) error { return c.control(ctx, op, c.args.units) },
	}
}

func queryVerb(name, help, missing string, answer func(supervisor.UnitStatus) (string, bool)) systemctlVerb {
	return systemctlVerb{
		names:      []string{name},
		needsUnits: true,
		help:       help,
		run:        func(c systemctlCall, ctx context.Context) error { return c.query(ctx, missing, answer) },
	}
}

var systemctlVerbs = []systemctlVerb{
	controlVerb(supervisor.OpStart, "start units and what they require"),
	controlVerb(supervisor.OpStop, "stop units and the units bound to them"),
	controlVerb(supervisor.OpRestart, "restart units"),
	controlVerb(supervisor.OpReload, "reload units with ExecReload= or Type=notify-reload"),
	{
		names:      []string{"try-restart", "condrestart", "try-reload-or-restart"},
		needsUnits: true,
		help:       "restart the units that are active",
		run:        systemctlCall.tryRestart,
	},
	{
		names:      []string{"reload-or-restart"},
		needsUnits: true,
		help:       "restart units",
		run: func(c systemctlCall, ctx context.Context) error {
			return c.control(ctx, supervisor.OpRestart, c.args.units)
		},
	},
	{
		names: []string{"status"},
		help:  "show units in detail, or every unit",
		run: func(c systemctlCall, ctx context.Context) error {
			return c.app.serviceStatus(ctx, c.args.units, false)
		},
	},
	{
		names: []string{defaultSystemctl, "list-timers", "list-sockets"},
		help:  "show every unit",
		run: func(c systemctlCall, ctx context.Context) error {
			return c.app.serviceStatus(ctx, nil, false)
		},
	},
	queryVerb("is-active", "print whether units are active", string(supervisor.StateInactive), func(s supervisor.UnitStatus) (string, bool) {
		return string(s.Active), s.Active.Up()
	}),
	queryVerb("is-failed", "print whether units failed", string(supervisor.StateInactive), func(s supervisor.UnitStatus) (string, bool) {
		return string(s.Active), s.Active == supervisor.StateFailed
	}),
	queryVerb("is-enabled", "print whether default.target wants units", unitNotFound, func(s supervisor.UnitStatus) (string, bool) {
		if s.Wanted {
			return unitEnabled, true
		}
		return unitStatic, true
	}),
	{
		names: []string{"is-system-running"},
		help:  "print whether every unit is fine",
		run:   systemctlCall.systemRunning,
	},
	{
		names: []string{string(supervisor.OpDaemonReload)},
		help:  "re-read the unit files",
		run: func(c systemctlCall, ctx context.Context) error {
			_, err := c.client.Call(ctx, supervisor.Request{Op: supervisor.OpDaemonReload})
			return err
		},
	},
	{
		names: []string{string(supervisor.OpResetFailed)},
		help:  "forget failed states and start limits",
		run: func(c systemctlCall, ctx context.Context) error {
			_, err := c.client.Call(ctx, supervisor.Request{Op: supervisor.OpResetFailed, Units: c.args.units})
			return err
		},
	},
	{
		names:      []string{"cat"},
		needsUnits: true,
		help:       "print unit files",
		run:        systemctlCall.cat,
	},
	{
		names: []string{"enable", "disable", "mask", "unmask", "link", "reenable", "preset"},
		help:  "refused: units are enabled through home-manager",
		run: func(c systemctlCall, _ context.Context) error {
			return fmt.Errorf("systemctl %s: units are enabled through home-manager (Install.WantedBy); use start or stop to change what runs now", c.args.verb.name())
		},
	},
}

func lookupSystemctlVerb(name string) (systemctlVerb, bool) {
	i := slices.IndexFunc(systemctlVerbs, func(v systemctlVerb) bool { return slices.Contains(v.names, name) })
	if i < 0 {
		return systemctlVerb{}, false
	}
	v := systemctlVerbs[i]
	v.names = []string{name}
	return v, true
}

func systemctlHelp() string {
	var b strings.Builder
	b.WriteString("systemctl --user for scripts, answered by the phix supervisor.\n\nCommands:\n")
	for _, v := range systemctlVerbs {
		use := strings.Join(v.names, ", ")
		if v.needsUnits {
			use += " <unit>..."
		}
		fmt.Fprintf(&b, "  %-58s %s\n", use, v.help)
	}
	return b.String()
}

func parseSystemctl(args []string) (systemctlArgs, error) {
	var (
		out  systemctlArgs
		verb string
		user bool
	)
	for _, a := range args {
		switch {
		case a == flagUser:
			user = true
		case a == systemctlSystem:
			return out, usage.Errorf("systemctl %s: there is no system manager on Android, only %s units", systemctlSystem, flagUser)
		case slices.Contains(quietFlags, a):
			out.quiet = true
		case a == systemctlNoBlock:
			return out, usage.Errorf("systemctl %s is not supported: phix waits for every job", systemctlNoBlock)
		case slices.Contains(systemctlIgnoredFlags, a):
		case strings.HasPrefix(a, "-"):
			return out, usage.Errorf("systemctl: option %s is not supported", a)
		case verb == "":
			verb = a
		default:
			out.units = append(out.units, a)
		}
	}
	if !user {
		return out, usage.Errorf("systemctl: pass %s; Android has no system manager, phix runs the user units", flagUser)
	}
	if verb == "" {
		verb = defaultSystemctl
	}
	v, ok := lookupSystemctlVerb(verb)
	if !ok {
		return out, usage.Errorf("systemctl %s is not supported", verb)
	}
	if v.needsUnits && len(out.units) == 0 {
		return out, usage.Errorf("systemctl %s needs at least one unit", verb)
	}
	out.verb = v
	return out, nil
}

func (a *App) systemctlCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "systemctl " + flagUser + " <command> [unit...]",
		Short:              "systemctl --user for scripts, answered by the phix supervisor",
		Long:               systemctlHelp(),
		Hidden:             true,
		DisableFlagParsing: true,
		ValidArgsFunction:  a.completeSystemctl,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := parseSystemctl(args)
			if err != nil {
				return err
			}
			client, err := a.serviceClient()
			if err != nil {
				return err
			}
			return p.verb.run(systemctlCall{app: a, client: client, args: p}, cmd.Context())
		},
	}
}

func (a *App) completeSystemctl(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	verb := slices.IndexFunc(args, func(s string) bool { return !strings.HasPrefix(s, "-") })
	if verb >= 0 {
		if v, ok := lookupSystemctlVerb(args[verb]); ok && v.needsUnits {
			return a.completeUnits(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []cobra.Completion
	if !slices.Contains(args, flagUser) {
		out = append(out, flagUser)
	}
	for _, v := range systemctlVerbs {
		for _, n := range v.names {
			out = append(out, cobra.CompletionWithDesc(n, v.help))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func (c systemctlCall) control(ctx context.Context, op supervisor.Op, units []string) error {
	resp, err := c.client.Call(ctx, supervisor.Request{Op: op, Units: units})
	if err != nil {
		return err
	}
	return failuresError(op, resp.Failures)
}

func (c systemctlCall) statuses(ctx context.Context, units []string) ([]supervisor.UnitStatus, error) {
	resp, err := c.client.Call(ctx, supervisor.Request{Op: supervisor.OpStatus, Units: units})
	if err != nil {
		return nil, err
	}
	return resp.Status, nil
}

func (c systemctlCall) tryRestart(ctx context.Context) error {
	statuses, err := c.statuses(ctx, c.args.units)
	if err != nil {
		return err
	}
	var active []string
	for _, s := range statuses {
		if s.Active == supervisor.StateActive {
			active = append(active, s.Name)
		}
	}
	if len(active) == 0 {
		return nil
	}
	return c.control(ctx, supervisor.OpRestart, active)
}

func (c systemctlCall) query(ctx context.Context, missing string, answer func(supervisor.UnitStatus) (string, bool)) error {
	all := true
	for _, u := range c.args.units {
		reply, ok := missing, false
		if statuses, err := c.statuses(ctx, []string{u}); err == nil {
			reply, ok = answer(statuses[0])
		}
		all = all && ok
		if !c.args.quiet {
			fmt.Fprintln(c.app.console.Stdout, reply)
		}
	}
	if !all {
		return &silentExit{code: 1}
	}
	return nil
}

func (c systemctlCall) systemRunning(ctx context.Context) error {
	statuses, err := c.statuses(ctx, nil)
	var state supervisor.SystemState
	switch {
	case errors.Is(err, supervisor.ErrNotRunning):
		state = supervisor.SystemOffline
	case err != nil:
		return err
	default:
		state = supervisor.SystemStateOf(statuses)
	}
	if !c.args.quiet {
		fmt.Fprintln(c.app.console.Stdout, state)
	}
	if state != supervisor.SystemRunning {
		return &silentExit{code: 1}
	}
	return nil
}

func (c systemctlCall) cat(ctx context.Context) error {
	statuses, err := c.statuses(ctx, c.args.units)
	if err != nil {
		return err
	}
	out := c.app.console.Stdout
	for i, s := range statuses {
		if i > 0 {
			fmt.Fprintln(out)
		}
		if s.Fragment == "" {
			fmt.Fprintf(out, "# %s is built in\n", s.Name)
			continue
		}
		data, err := os.ReadFile(s.Fragment)
		if err != nil {
			return fmt.Errorf("reading %s: %w", s.Fragment, err)
		}
		fmt.Fprintf(out, "# %s\n%s", s.Fragment, data)
	}
	return nil
}

type journalctlArgs struct {
	unit   string
	lines  int
	follow bool
	bare   bool
}

func parseJournalctl(args []string) (journalctlArgs, error) {
	out := journalctlArgs{lines: -1}
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func() (string, error) {
			if name, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(name, journalFlagPrefix) {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", usage.Errorf("journalctl %s needs a value", a)
			}
			i++
			return args[i], nil
		}
		flag, _, _ := strings.Cut(a, "=")
		switch flag {
		case "-f", "--follow":
			out.follow = true
		case "-u", "--unit", "--user-unit":
			v, err := value()
			if err != nil {
				return out, err
			}
			if out.unit != "" {
				return out, usage.Errorf("journalctl: only one unit at a time is supported")
			}
			out.unit = v
		case "-n", "--lines":
			v, err := value()
			if err != nil {
				return out, err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return out, usage.Errorf("journalctl --lines %q is not a non-negative number", v)
			}
			out.lines = n
		case "-o", "--output":
			v, err := value()
			if err != nil {
				return out, err
			}
			bare, ok := journalBareOutputs[v]
			if !ok {
				return out, usage.Errorf("journalctl --output %s is not supported (supported: %s)", v, strings.Join(slices.Sorted(maps.Keys(journalBareOutputs)), ", "))
			}
			out.bare = bare
		default:
			if !slices.Contains(journalIgnoredFlags, flag) {
				return out, usage.Errorf("journalctl: option %s is not supported", a)
			}
		}
	}
	return out, nil
}

func (a *App) journalctlCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "journalctl " + flagUser + " [-u unit] [-f] [-n N] [-o cat]",
		Short:              "journalctl --user for scripts, reading the phix service logs",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := parseJournalctl(args)
			if err != nil {
				return err
			}
			layout, err := a.serviceLayout()
			if err != nil {
				return err
			}
			var units []string
			if j.unit != "" {
				units = []string{j.unit}
			}
			emit := func(line string) {
				if j.bare {
					if _, rest, ok := strings.Cut(line, " "); ok {
						line = rest
					}
				}
				fmt.Fprintln(a.console.Stdout, line)
			}
			if !j.follow {
				name, err := supervisor.LogName(units)
				if err != nil {
					return err
				}
				lines, err := supervisor.ReadLog(layout, name, j.lines)
				if err != nil {
					return err
				}
				for _, l := range lines {
					emit(l)
				}
				return nil
			}
			n := j.lines
			if n < 0 {
				n = defaultLogLines
			}
			err = supervisor.NewClient(layout).Stream(cmd.Context(), supervisor.Request{Op: supervisor.OpFollow, Units: units, Lines: n}, func(r supervisor.Response) error {
				if r.Line != "" {
					emit(r.Line)
				}
				return nil
			})
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
}
