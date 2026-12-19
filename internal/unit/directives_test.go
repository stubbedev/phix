package unit

import (
	"io/fs"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSpecifiers(t *testing.T) {
	host := testHost("/r")
	cases := []struct {
		unit, in, want string
	}{
		{"web@blog-a.service", "%n", "web@blog-a.service"},
		{"web@blog-a.service", "%N", "web@blog-a"},
		{"web@blog-a.service", "%p", "web"},
		{"web@blog-a.service", "%i", "blog-a"},
		{"web@blog-a.service", "%I", "blog/a"},
		{"web@blog-a.service", "%f", "/blog/a"},
		{"foo-bar-baz.service", "%j", "baz"},
		{`foo-bar\x2dbaz.service`, "%J", "bar-baz"},
		{"foo.service", "%j", "foo"},
		{"foo-bar.service", "%P", "foo/bar"},
		{"foo-bar.service", "%f", "/foo/bar"},
		{"a.service", "%h %u %U %G", "/r/home nix-on-droid 10123 10123"},
		{"a.service", "%H %l", "phone.lan phone"},
		{"a.service", "%t %S %C %E %L", "/r/run /r/home/.local/state /r/home/.cache /r/home/.config /r/home/.local/state/log"},
		{"a.service", "%T %V", "/r/tmp /r/tmp"},
		{"a.service", "100%% %n", "100% a.service"},
		{"a.service", "no specifiers", "no specifiers"},
	}
	for _, c := range cases {
		n, err := ParseName(c.unit)
		if err != nil {
			t.Fatal(err)
		}
		got, err := specifiers{host: host, name: n}.expand(c.in)
		if err != nil || got != c.want {
			t.Errorf("%s: expand(%q) = %q, %v; want %q", c.unit, c.in, got, err, c.want)
		}
	}
	n := name(t, "a.service")
	for _, bad := range []string{"%", "trailing %", "%z", "%!"} {
		if got, err := (specifiers{host: host, name: n}).expand(bad); err == nil {
			t.Errorf("expand(%q) = %q, want an error", bad, got)
		}
	}
}

func applyAll(t *testing.T, unitName string, directives [][3]string) (*Unit, error) {
	t.Helper()
	b := newBuilder(name(t, unitName), testHost("/r"), time.UTC)
	for _, d := range directives {
		if err := b.apply(Section(d[0]), d[1], d[2]); err != nil {
			return b.u, err
		}
	}
	return b.u, b.finish()
}

func TestDirectiveValues(t *testing.T) {
	five, idle, mask := 5, IOClassIdle, UMask(0o27)
	cases := []struct {
		name       string
		unit       string
		directives [][3]string
		field      func(*Unit) any
		want       any
	}{
		{
			"start limit", "a.service",
			[][3]string{{"Unit", "StartLimitIntervalSec", "1min"}, {"Unit", "StartLimitBurst", "2"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.StartLimit },
			StartLimit{Interval: time.Minute, Burst: 2},
		},
		{
			"legacy start limit interval", "a.service",
			[][3]string{{"Unit", "StartLimitInterval", "infinity"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.StartLimit.Interval }, time.Duration(0),
		},
		{
			"deps reset", "a.service",
			[][3]string{{"Unit", "Wants", "b.service c.service"}, {"Unit", "Wants", ""}, {"Unit", "Wants", "d.service b.service d.service"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Deps.Wants },
			[]Name{name(t, "d.service"), name(t, "b.service")},
		},
		{
			"switch method", "a.service",
			[][3]string{{"Unit", "X-SwitchMethod", "keep-old"}, {"Unit", "X-Restart-Triggers", "/nix/store/x"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.SwitchMethod }, SwitchKeepOld,
		},
		{
			"extension section", "a.service",
			[][3]string{{"X-Custom", "Anything", "goes"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Ignored }, []string(nil),
		},
		{
			"ignored once", "a.service",
			[][3]string{{"Service", "PrivateTmp", "yes"}, {"Service", "PrivateTmp", "no"}, {"Unit", "Documentation", "man:a"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Ignored },
			[]string{"Service.PrivateTmp", "Unit.Documentation"},
		},
		{
			"conditions", "a.service",
			[][3]string{{"Unit", "ConditionPathExists", "|!%h/x"}, {"Unit", "AssertUser", "%u"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []any{u.Conditions, u.Asserts} },
			[]any{[]Condition{{Key: "ConditionPathExists", Kind: CondPathExists, Negate: true, Triggered: true, Arg: "/r/home/x"}}, []Condition{{Key: "AssertUser", Kind: CondUser, Arg: "nix-on-droid"}}},
		},
		{
			"conditions reset", "a.service",
			[][3]string{{"Unit", "ConditionHost", "x"}, {"Unit", "ConditionHost", ""}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Conditions }, []Condition(nil),
		},
		{
			"oneshot without timeout", "a.service",
			[][3]string{{"Service", "Type", "oneshot"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Service.TimeoutStart }, time.Duration(0),
		},
		{
			"oneshot keeps explicit timeout", "a.service",
			[][3]string{{"Service", "Type", "oneshot"}, {"Service", "TimeoutStartSec", "5s"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Service.TimeoutStart }, 5 * time.Second,
		},
		{
			"TimeoutSec sets both", "a.service",
			[][3]string{{"Service", "TimeoutSec", "3s"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []time.Duration{u.Service.TimeoutStart, u.Service.TimeoutStop} },
			[]time.Duration{3 * time.Second, 3 * time.Second},
		},
		{
			"signals and kill mode", "a.service",
			[][3]string{{"Service", "KillSignal", "INT"}, {"Service", "ReloadSignal", strconv.Itoa(int(syscall.SIGUSR1))}, {"Service", "KillMode", "mixed"}, {"Service", "SendSIGKILL", "no"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any {
				return []any{u.Service.KillSignal, u.Service.ReloadSignal, u.Service.KillMode, u.Service.SendSIGKILL}
			},
			[]any{syscall.SIGINT, syscall.SIGUSR1, KillMixed, false},
		},
		{
			"process attributes", "a.service",
			[][3]string{{"Service", "Nice", "5"}, {"Service", "IOSchedulingClass", "3"}, {"Service", "UMask", "027"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []any{*u.Service.Nice, *u.Service.IOSchedulingClass, *u.Service.UMask} },
			[]any{five, idle, mask},
		},
		{
			"environment", "a.service",
			[][3]string{{"Service", "Environment", "A=1 \"B=two words\""}, {"Service", "Environment", "C=%u"}, {"Service", "UnsetEnvironment", "X Y"}, {"Service", "PassEnvironment", "Z"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []any{u.Service.Environment, u.Service.UnsetEnvironment} },
			[]any{[]Var{{"A", "1"}, {"B", "two words"}, {"C", "nix-on-droid"}}, []string{"X", "Y"}},
		},
		{
			"environment files", "a.service",
			[][3]string{{"Service", "EnvironmentFile", "-%h/env"}, {"Service", "EnvironmentFile", "/etc/env"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Service.EnvironmentFiles },
			[]EnvironmentFile{{Path: "/r/home/env", Optional: true}, {Path: "/etc/env"}},
		},
		{
			"working directory home", "a.service",
			[][3]string{{"Service", "WorkingDirectory", "-~"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []any{u.Service.WorkingDirectory, u.Service.WorkingDirectoryOptional} },
			[]any{"/r/home", true},
		},
		{
			"outputs", "a.service",
			[][3]string{{"Service", "StandardOutput", "append:%h/out"}, {"Service", "StandardError", "journal+console"}, {"Service", "StandardInput", "null"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return []Output{u.Service.Stdout, u.Service.Stderr} },
			[]Output{{Kind: OutputAppend, Path: "/r/home/out"}, {Kind: OutputJournal}},
		},
		{
			"directories", "a.service",
			[][3]string{{"Service", "StateDirectory", "app app/sub"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Service.Directories.State },
			[]string{"app", "app/sub"},
		},
		{
			"exit statuses", "a.service",
			[][3]string{{"Service", "SuccessExitStatus", "1 TEMPFAIL SIGHUP"}, {"Service", "SuccessExitStatus", ""}, {"Service", "SuccessExitStatus", "2"}, {"Service", "ExecStart", "/bin/a"}},
			func(u *Unit) any { return u.Service.SuccessExitStatus },
			ExitSet{Codes: []int{2}},
		},
		{
			"timer", "t.timer",
			[][3]string{{"Timer", "OnBootSec", "1min"}, {"Timer", "OnCalendar", "daily"}, {"Timer", "OnCalendar", ""}, {"Timer", "Unit", "x@%p.service"}, {"Timer", "FixedRandomDelay", "yes"}},
			func(u *Unit) any {
				return []any{u.Timer.OnBoot, len(u.Timer.OnCalendar), u.Timer.Unit, u.Timer.FixedRandomDelay}
			},
			[]any{[]time.Duration{time.Minute}, 0, name(t, "x@t.service"), true},
		},
		{
			"socket", "s.socket",
			[][3]string{{"Socket", "ListenSequentialPacket", "%t/seq"}, {"Socket", "Service", "other.service"}, {"Socket", "RemoveOnStop", "yes"}, {"Socket", "Accept", "no"}},
			func(u *Unit) any {
				return []any{u.Socket.Listen, u.Socket.Service, u.Socket.RemoveOnStop, u.Deps.Before}
			},
			[]any{[]Listen{{Network: NetworkUnixSeqPacket, Address: "/r/run/seq"}}, name(t, "other.service"), true, []Name{name(t, "other.service")}},
		},
		{
			"socket listen reset", "s.socket",
			[][3]string{{"Socket", "ListenStream", "1"}, {"Socket", "ListenStream", ""}, {"Socket", "ListenDatagram", "[::1]:53"}},
			func(u *Unit) any { return u.Socket.Listen },
			[]Listen{{Network: NetworkUDP, Address: "[::1]:53"}},
		},
		{
			"socket defaults", "s.socket",
			[][3]string{{"Socket", "ListenStream", "/run/s"}},
			func(u *Unit) any { return []any{u.Socket.SocketMode, u.Socket.DirectoryMode, u.Socket.FDName} },
			[]any{fs.FileMode(0o666), fs.FileMode(0o755), "s.socket"},
		},
		{
			"target orders after its wants", "t.target",
			[][3]string{{"Unit", "Wants", "a.service"}, {"Unit", "Requires", "b.service"}},
			func(u *Unit) any { return u.Deps.After },
			[]Name{name(t, "a.service"), name(t, "b.service")},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := applyAll(t, c.unit, c.directives)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.field(u); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestDirectiveErrors(t *testing.T) {
	cases := []struct {
		unit       string
		directives [][3]string
		want       string
	}{
		{"a.service", [][3]string{{"Path", "PathChanged", "/x"}}, "section [Path] is not supported"},
		{"a.timer", [][3]string{{"Service", "ExecStart", "/bin/a"}}, "[Service] section in a timer unit"},
		{"a.service", [][3]string{{"Timer", "OnBootSec", "1"}}, "[Timer] section in a service unit"},
		{"a.service", [][3]string{{"Socket", "ListenStream", "1"}}, "[Socket] section in a service unit"},
		{"a.service", [][3]string{{"Unit", "ConditionFrobnicate", "x"}}, "ConditionFrobnicate= is not supported"},
		{"a.service", [][3]string{{"Unit", "AssertFrobnicate", "x"}}, "AssertFrobnicate= is not supported"},
		{"a.service", [][3]string{{"Unit", "X-SwitchMethod", "sometimes"}}, `switch method "sometimes" is not supported`},
		{"a.service", [][3]string{{"Unit", "FailureAction", "reboot"}}, `"reboot": only none is supported`},
		{"a.service", [][3]string{{"Unit", "RefuseManualStart", "maybe"}}, `"maybe" is not a boolean`},
		{"a.service", [][3]string{{"Unit", "StartLimitBurst", "-1"}}, "not a non-negative integer"},
		{"a.service", [][3]string{{"Unit", "Wants", "nodot"}}, "has no type suffix"},
		{"a.service", [][3]string{{"Service", "Restart", "sometimes"}}, `restart policy "sometimes" is not supported`},
		{"a.service", [][3]string{{"Service", "KillMode", "all"}}, `kill mode "all" is not supported`},
		{"a.service", [][3]string{{"Service", "KillSignal", "SIGNOPE"}}, `"SIGNOPE" is not a signal`},
		{"a.service", [][3]string{{"Service", "RestartSec", "5 parsecs"}}, "unknown unit"},
		{"a.service", [][3]string{{"Service", "SuccessExitStatus", "300"}}, "outside 0..255"},
		{"a.service", [][3]string{{"Service", "SuccessExitStatus", "NOPE"}}, "neither a number"},
		{"a.service", [][3]string{{"Service", "Nice", "20"}}, "not an integer in -20..19"},
		{"a.service", [][3]string{{"Service", "IOSchedulingClass", "fast"}}, "not an integer in 0..3"},
		{"a.service", [][3]string{{"Service", "IOSchedulingPriority", "8"}}, "not an integer in 0..7"},
		{"a.service", [][3]string{{"Service", "StandardInput", "tty"}}, "only null is supported"},
		{"a.service", [][3]string{{"Service", "StandardOutput", "kmsg"}}, "supported: inherit, journal"},
		{"a.service", [][3]string{{"Service", "StandardOutput", "file:relative"}}, "is not absolute"},
		{"a.service", [][3]string{{"Service", "EnvironmentFile", "relative"}}, "is not an absolute path"},
		{"a.service", [][3]string{{"Service", "WorkingDirectory", "relative"}}, "is not an absolute path"},
		{"a.service", [][3]string{{"Service", "Environment", "1A=x"}}, "is not a NAME=VALUE assignment"},
		{"a.service", [][3]string{{"Service", "StateDirectory", "../escape"}}, "must be a relative path inside its base"},
		{"a.service", [][3]string{{"Service", "RuntimeDirectory", "/abs"}}, "must be a relative path inside its base"},
		{"a.service", [][3]string{{"Service", "ExecStart", "|/bin/sh"}}, "login shell"},
		{"a.service", [][3]string{{"Service", "ExecStart", "-@"}}, "no executable"},
		{"a.service", [][3]string{{"Service", "ExecStart", "@/bin/a"}}, "needs an argv[0]"},
		{"a.service", [][3]string{{"Service", "ExecStart", `/bin/a "open`}}, "unterminated"},
		{"a.service", [][3]string{{"Service", "Frobnicate", "yes"}}, "Frobnicate= is not supported"},
		{"a.service", nil, "needs exactly one ExecStart=, has 0"},
		{"a.service", [][3]string{{"Service", "ExecStart", "/bin/a"}, {"Service", "ExecStart", "/bin/b"}}, "needs exactly one ExecStart=, has 2"},
		{"a.service", [][3]string{{"Service", "Type", "oneshot"}}, "a oneshot service needs ExecStart= or ExecStop="},
		{"a.service", [][3]string{{"Service", "Type", "oneshot"}, {"Service", "ExecStart", "/bin/a"}, {"Service", "Restart", "always"}}, "cannot use Restart=always"},
		{"a.timer", nil, "needs at least one On*= trigger"},
		{"a.timer", [][3]string{{"Timer", "OnActiveSec", "1"}, {"Timer", "Unit", "b.timer"}}, "cannot trigger another timer"},
		{"a.timer", [][3]string{{"Timer", "OnCalendar", "Funday"}}, "is not a weekday"},
		{"a.socket", nil, "needs at least one Listen*= address"},
		{"a.socket", [][3]string{{"Socket", "ListenStream", "@abstract"}}, "abstract socket"},
		{"a.socket", [][3]string{{"Socket", "ListenStream", "70000"}}, "outside 1..65535"},
		{"a.socket", [][3]string{{"Socket", "ListenStream", "not an address"}}, "neither an absolute path"},
		{"a.socket", [][3]string{{"Socket", "ListenSequentialPacket", "8080"}}, "must be a unix path"},
		{"a.socket", [][3]string{{"Socket", "Service", "b.timer"}}, "is not a service unit"},
		{"a.socket", [][3]string{{"Socket", "SocketMode", "0999"}}, "is not an octal file mode"},
		{"a.socket", [][3]string{{"Socket", "FileDescriptorName", "a:b"}}, "is not valid"},
	}
	for _, c := range cases {
		_, err := applyAll(t, c.unit, c.directives)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: error %v, want one containing %q", c.unit, c.directives, err, c.want)
		}
	}
}

func TestParseNames(t *testing.T) {
	cases := []struct {
		in, want string
		arg      bool
	}{
		{"a.service", "a.service", false},
		{"a", "a.service", true},
		{"a.timer", "a.timer", true},
		{"my.app", "my.app.service", true},
		{"web@x.service", "web@x.service", false},
	}
	for _, c := range cases {
		parse := ParseName
		if c.arg {
			parse = ParseServiceArg
		}
		n, err := parse(c.in)
		if err != nil || n.String() != c.want {
			t.Errorf("parse %q = %v, %v; want %s", c.in, n, err, c.want)
		}
	}
	for _, bad := range []string{"", "a", ".service", "a.unknown", "a b.service", "@x.service", "a@b@c.service", strings.Repeat("a", 260) + ".service"} {
		if _, err := ParseName(bad); err == nil {
			t.Errorf("ParseName(%q) succeeded, want an error", bad)
		}
	}
}
