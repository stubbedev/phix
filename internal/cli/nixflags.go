package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/usage"
)

type passFlag struct {
	flag      string
	shorthand string
	usage     string
}

func (p passFlag) name() string { return strings.TrimPrefix(p.flag, "--") }

type passThrough struct {
	flags    *pflag.FlagSet
	switches []passFlag
	set      []*bool
	values   []passFlag
}

func addPassThrough(fs *pflag.FlagSet, switches, values []passFlag) passThrough {
	p := passThrough{flags: fs, switches: switches, set: make([]*bool, len(switches)), values: values}
	for i, s := range switches {
		p.set[i] = fs.BoolP(s.name(), s.shorthand, false, s.usage)
	}
	return p
}

func (p passThrough) argv() []string {
	var out []string
	for i, s := range p.switches {
		if *p.set[i] {
			out = append(out, s.flag)
		}
	}
	for _, v := range p.values {
		if p.flags.Changed(v.name()) {
			out = append(out, v.flag, p.flags.Lookup(v.name()).Value.String())
		}
	}
	return out
}

var nixSwitches = []passFlag{
	{"--show-trace", "", "show the trace of evaluation errors"},
	{nixcmd.PrintBuildLogs, strings.TrimPrefix(nixcmd.PrintBuildLogsShort, "-"), "print full build logs"},
	{"--keep-going", "k", "keep building other derivations after a failure"},
	{"--keep-failed", "K", "keep the build directory of failed builds"},
	{"--fallback", "", "build from source when substitution fails"},
	{"--offline", "", "do not use the network"},
	{"--refresh", "", "treat cached flake inputs as out of date"},
	{"--impure", "", "allow impure evaluation"},
}

var (
	nixMaxJobs  = passFlag{"--max-jobs", "j", "maximum number of parallel builds (a number or auto)"}
	nixCores    = passFlag{"--cores", "", "cores per build (0 lets nix decide)"}
	nixBuilders = passFlag{"--builders", "", "remote builders to use"}
	nixValues   = []passFlag{nixMaxJobs, nixCores, nixBuilders}
	nixPairs    = []passFlag{
		{"--option", "", "set a nix option, as name=value (repeatable)"},
		{"--override-input", "", "override a flake input, as input=flakeref (repeatable)"},
	}
)

const (
	nixVerbose      = "-v"
	nixVerboseLong  = "verbose"
	nixVerboseUsage = "increase nix verbosity (repeatable)"
)

type nixFlags struct {
	passed  passThrough
	pairs   []*[]string
	verbose int
}

func addNixFlags(cmd *cobra.Command) *nixFlags {
	fs := cmd.Flags()
	f := &nixFlags{passed: addPassThrough(fs, nixSwitches, nixValues), pairs: make([]*[]string, len(nixPairs))}
	fs.CountVarP(&f.verbose, nixVerboseLong, strings.TrimPrefix(nixVerbose, "-"), nixVerboseUsage)
	fs.StringP(nixMaxJobs.name(), nixMaxJobs.shorthand, "", nixMaxJobs.usage)
	fs.Int(nixCores.name(), 0, nixCores.usage)
	fs.String(nixBuilders.name(), "", nixBuilders.usage)
	for i, p := range nixPairs {
		f.pairs[i] = fs.StringArray(p.name(), nil, p.usage)
	}
	cmd.Args = noPositionalBeforeDash
	cmd.ValidArgsFunction = cobra.NoFileCompletions
	return f
}

func (f *nixFlags) argv(cmd *cobra.Command, args []string) ([]string, error) {
	out := f.passed.argv()
	for range f.verbose {
		out = append(out, nixVerbose)
	}
	for i, p := range nixPairs {
		for _, v := range *f.pairs[i] {
			name, value, ok := strings.Cut(v, "=")
			if !ok || name == "" {
				return nil, usage.Errorf("%s %q: want name=value", p.flag, v)
			}
			out = append(out, p.flag, name, value)
		}
	}
	return append(out, argsAfterDash(cmd, args)...), nil
}

func noPositionalBeforeDash(cmd *cobra.Command, args []string) error {
	before := len(args)
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		before = dash
	}
	if before > 0 {
		return usage.Errorf("%s: unexpected argument %q; pass raw nix arguments after --", cmd.CommandPath(), args[0])
	}
	return nil
}

func argsAfterDash(cmd *cobra.Command, args []string) []string {
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		return args[dash:]
	}
	return nil
}
