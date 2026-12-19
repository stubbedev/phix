package unit

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type Section string

const (
	SectionUnit    Section = "Unit"
	SectionInstall Section = "Install"
	SectionService Section = "Service"
	SectionTimer   Section = "Timer"
	SectionSocket  Section = "Socket"
	SectionManager Section = "Manager"
)

const (
	DirectiveExecCondition = "ExecCondition"
	DirectiveExecStartPre  = "ExecStartPre"
	DirectiveExecStart     = "ExecStart"
	DirectiveExecStartPost = "ExecStartPost"
	DirectiveExecReload    = "ExecReload"
	DirectiveExecStop      = "ExecStop"
	DirectiveExecStopPost  = "ExecStopPost"

	extensionPrefix  = "X-"
	conditionPrefix  = "Condition"
	assertPrefix     = "Assert"
	conditionTrigger = "|"
	conditionNegate  = "!"
	optionalPrefix   = "-"
	abstractPrefix   = "@"
	actionNone       = "none"
	stdinNull        = "null"
	homeDirectory    = "~"
)

const (
	defaultRestartDelay  = 100 * time.Millisecond
	defaultTimeout       = 90 * time.Second
	defaultSocketMode    = 0o666
	defaultDirectoryMode = 0o755
	maxFDNameLength      = 255
	maxPort              = 65535
	minNice, maxNice     = -20, 19
	maxIOPriority        = 7
)

type directive func(b *builder, value string) error

type sectionSpec struct {
	kind            Kind
	directives      map[string]directive
	ignored         []string
	ignoredPrefixes []string
}

func assign[T any](dst *T, value string, parse func(string) (T, error)) error {
	v, err := parse(value)
	if err != nil {
		return err
	}
	*dst = v
	return nil
}

func unitField[T any](field func(*Unit) *T, parse func(string) (T, error)) directive {
	return func(b *builder, value string) error { return assign(field(b.u), value, parse) }
}

func serviceField[T any](field func(*ServiceConfig) *T, parse func(string) (T, error)) directive {
	return func(b *builder, value string) error { return assign(field(b.u.Service), value, parse) }
}

func timerField[T any](field func(*TimerConfig) *T, parse func(string) (T, error)) directive {
	return func(b *builder, value string) error { return assign(field(b.u.Timer), value, parse) }
}

func socketField[T any](field func(*SocketConfig) *T, parse func(string) (T, error)) directive {
	return func(b *builder, value string) error { return assign(field(b.u.Socket), value, parse) }
}

func unitNames(field func(*Unit) *[]Name) directive {
	return func(b *builder, value string) error { return b.names(field(b.u), value) }
}

func commands(field func(*ServiceConfig) *[]Command) directive {
	return func(b *builder, value string) error { return b.commands(field(b.u.Service), value) }
}

func directories(field func(*Directories) *[]string) directive {
	return func(b *builder, value string) error { return b.directories(field(&b.u.Service.Directories), value) }
}

func timerSpans(field func(*TimerConfig) *[]time.Duration) directive {
	return func(b *builder, value string) error { return spans(field(b.u.Timer), value) }
}

func listens(family listenFamily) directive {
	return func(b *builder, value string) error { return b.listen(family, value) }
}

func oneOf[T any](names map[string]T, what string) func(string) (T, error) {
	return func(s string) (T, error) {
		if v, ok := names[s]; ok {
			return v, nil
		}
		var zero T
		return zero, fmt.Errorf("%s %q is not supported (supported: %s)", what, s, strings.Join(slices.Sorted(maps.Keys(names)), ", "))
	}
}

func inRange(lo, hi int) func(string) (*int, error) {
	return func(s string) (*int, error) { return parseRange(s, lo, hi) }
}

func noAction(_ *builder, value string) error {
	if value != "" && value != actionNone {
		return fmt.Errorf("%q: only %s is supported", value, actionNone)
	}
	return nil
}

var startLimitInterval = unitField(func(u *Unit) *time.Duration { return &u.StartLimit.Interval }, parseTimeout)

var sections = map[Section]sectionSpec{
	SectionUnit: {
		directives: map[string]directive{
			"Description":           (*builder).description,
			"Wants":                 unitNames(func(u *Unit) *[]Name { return &u.Deps.Wants }),
			"Requires":              unitNames(func(u *Unit) *[]Name { return &u.Deps.Requires }),
			"Requisite":             unitNames(func(u *Unit) *[]Name { return &u.Deps.Requisite }),
			"BindsTo":               unitNames(func(u *Unit) *[]Name { return &u.Deps.BindsTo }),
			"PartOf":                unitNames(func(u *Unit) *[]Name { return &u.Deps.PartOf }),
			"Conflicts":             unitNames(func(u *Unit) *[]Name { return &u.Deps.Conflicts }),
			"After":                 unitNames(func(u *Unit) *[]Name { return &u.Deps.After }),
			"Before":                unitNames(func(u *Unit) *[]Name { return &u.Deps.Before }),
			"OnFailure":             unitNames(func(u *Unit) *[]Name { return &u.OnFailure }),
			"OnSuccess":             unitNames(func(u *Unit) *[]Name { return &u.OnSuccess }),
			"RefuseManualStart":     unitField(func(u *Unit) *bool { return &u.RefuseManualStart }, parseBool),
			"RefuseManualStop":      unitField(func(u *Unit) *bool { return &u.RefuseManualStop }, parseBool),
			"StartLimitIntervalSec": startLimitInterval,
			"StartLimitInterval":    startLimitInterval,
			"StartLimitBurst":       unitField(func(u *Unit) *int { return &u.StartLimit.Burst }, parseNonNegative),
			"FailureAction":         noAction,
			"SuccessAction":         noAction,
			"StartLimitAction":      noAction,
			"X-SwitchMethod":        unitField(func(u *Unit) *SwitchMethod { return &u.SwitchMethod }, oneOf(switchMethodNames, "switch method")),
		},
		ignored: []string{
			"Documentation", "SourcePath", "StopWhenUnneeded", "AllowIsolate", "IgnoreOnIsolate",
			"JobTimeoutSec", "JobRunningTimeoutSec", "CollectMode", "DefaultDependencies",
		},
	},
	SectionService: {
		kind: Service,
		directives: map[string]directive{
			"Type":                     serviceField(func(s *ServiceConfig) *ServiceType { return &s.Type }, oneOf(serviceTypeNames, "service type")),
			DirectiveExecCondition:     commands(func(s *ServiceConfig) *[]Command { return &s.ExecCondition }),
			DirectiveExecStartPre:      commands(func(s *ServiceConfig) *[]Command { return &s.ExecStartPre }),
			DirectiveExecStart:         commands(func(s *ServiceConfig) *[]Command { return &s.ExecStart }),
			DirectiveExecStartPost:     commands(func(s *ServiceConfig) *[]Command { return &s.ExecStartPost }),
			DirectiveExecReload:        commands(func(s *ServiceConfig) *[]Command { return &s.ExecReload }),
			DirectiveExecStop:          commands(func(s *ServiceConfig) *[]Command { return &s.ExecStop }),
			DirectiveExecStopPost:      commands(func(s *ServiceConfig) *[]Command { return &s.ExecStopPost }),
			"RemainAfterExit":          serviceField(func(s *ServiceConfig) *bool { return &s.RemainAfterExit }, parseBool),
			"Restart":                  serviceField(func(s *ServiceConfig) *RestartPolicy { return &s.Restart }, oneOf(restartPolicyNames, "restart policy")),
			"RestartSec":               serviceField(func(s *ServiceConfig) *time.Duration { return &s.RestartDelay }, parseTimeout),
			"RestartPreventExitStatus": exitSet(func(s *ServiceConfig) *ExitSet { return &s.RestartPreventExitStatus }),
			"RestartForceExitStatus":   exitSet(func(s *ServiceConfig) *ExitSet { return &s.RestartForceExitStatus }),
			"SuccessExitStatus":        exitSet(func(s *ServiceConfig) *ExitSet { return &s.SuccessExitStatus }),
			"TimeoutStartSec":          (*builder).timeoutStart,
			"TimeoutStopSec":           serviceField(func(s *ServiceConfig) *time.Duration { return &s.TimeoutStop }, parseTimeout),
			"TimeoutSec":               (*builder).timeout,
			"KillSignal":               serviceField(func(s *ServiceConfig) *syscall.Signal { return &s.KillSignal }, parseSignal),
			"ReloadSignal":             serviceField(func(s *ServiceConfig) *syscall.Signal { return &s.ReloadSignal }, parseSignal),
			"SendSIGKILL":              serviceField(func(s *ServiceConfig) *bool { return &s.SendSIGKILL }, parseBool),
			"KillMode":                 serviceField(func(s *ServiceConfig) *KillMode { return &s.KillMode }, oneOf(killModeNames, "kill mode")),
			"Environment":              (*builder).environment,
			"EnvironmentFile":          (*builder).environmentFile,
			"UnsetEnvironment":         (*builder).unsetEnvironment,
			"PassEnvironment":          func(*builder, string) error { return nil },
			"WorkingDirectory":         (*builder).workingDirectory,
			"StandardInput":            func(_ *builder, value string) error { return standardInput(value) },
			"StandardOutput":           (*builder).standardOutput,
			"StandardError":            (*builder).standardError,
			"Nice":                     serviceField(func(s *ServiceConfig) **int { return &s.Nice }, inRange(minNice, maxNice)),
			"IOSchedulingClass":        serviceField(func(s *ServiceConfig) **IOClass { return &s.IOSchedulingClass }, parseIOClass),
			"IOSchedulingPriority":     serviceField(func(s *ServiceConfig) **int { return &s.IOSchedulingPriority }, inRange(0, maxIOPriority)),
			"UMask":                    serviceField(func(s *ServiceConfig) **UMask { return &s.UMask }, parseUMaskPointer),
			"RuntimeDirectory":         directories(func(d *Directories) *[]string { return &d.Runtime }),
			"StateDirectory":           directories(func(d *Directories) *[]string { return &d.State }),
			"CacheDirectory":           directories(func(d *Directories) *[]string { return &d.Cache }),
			"LogsDirectory":            directories(func(d *Directories) *[]string { return &d.Logs }),
			"ConfigurationDirectory":   directories(func(d *Directories) *[]string { return &d.Configuration }),
		},
		ignored: []string{
			"Slice", "Delegate", "BusName", "NotifyAccess", "WatchdogSec", "WatchdogSignal",
			"FileDescriptorStoreMax", "FileDescriptorStorePreserve", "OOMPolicy", "OOMScoreAdjust",
			"SyslogIdentifier", "SyslogFacility", "SyslogLevel", "SyslogLevelPrefix", "LogLevelMax",
			"LogExtraFields", "LogNamespace", "NoNewPrivileges", "LockPersonality",
			"MemoryDenyWriteExecute", "KeyringMode", "RemoveIPC", "DevicePolicy", "DeviceAllow",
			"ReadOnlyPaths", "ReadWritePaths", "InaccessiblePaths", "ExecPaths", "NoExecPaths",
			"TemporaryFileSystem", "BindPaths", "BindReadOnlyPaths", "AmbientCapabilities",
			"CapabilityBoundingSet", "SecureBits", "UtmpIdentifier", "UtmpMode", "TasksAccounting",
			"TasksMax", "Personality", "IgnoreSIGPIPE", "CPUSchedulingPolicy", "CPUSchedulingPriority",
			"CPUSchedulingResetOnFork", "CPUAffinity", "NUMAPolicy", "NUMAMask", "TimerSlackNSec",
			"MountFlags", "RuntimeDirectoryMode", "StateDirectoryMode", "CacheDirectoryMode",
			"LogsDirectoryMode", "ConfigurationDirectoryMode", "RuntimeDirectoryPreserve",
		},
		ignoredPrefixes: []string{
			"Protect", "Private", "Restrict", "Memory", "CPU", "IO", "Limit", "IPAddress", "IPAccounting",
			"IPIngress", "IPEgress", "ManagedOOM", "LogRateLimit", "SystemCall", "SocketBind", "Startup",
			"DefaultMemory",
		},
	},
	SectionTimer: {
		kind: Timer,
		directives: map[string]directive{
			"OnActiveSec":        timerSpans(func(t *TimerConfig) *[]time.Duration { return &t.OnActive }),
			"OnBootSec":          timerSpans(func(t *TimerConfig) *[]time.Duration { return &t.OnBoot }),
			"OnStartupSec":       timerSpans(func(t *TimerConfig) *[]time.Duration { return &t.OnStartup }),
			"OnUnitActiveSec":    timerSpans(func(t *TimerConfig) *[]time.Duration { return &t.OnUnitActive }),
			"OnUnitInactiveSec":  timerSpans(func(t *TimerConfig) *[]time.Duration { return &t.OnUnitInactive }),
			"OnCalendar":         (*builder).onCalendar,
			"Persistent":         timerField(func(t *TimerConfig) *bool { return &t.Persistent }, parseBool),
			"RandomizedDelaySec": timerField(func(t *TimerConfig) *time.Duration { return &t.RandomizedDelay }, parseTimeout),
			"FixedRandomDelay":   timerField(func(t *TimerConfig) *bool { return &t.FixedRandomDelay }, parseBool),
			"RemainAfterElapse":  timerField(func(t *TimerConfig) *bool { return &t.RemainAfterElapse }, parseBool),
			"Unit":               (*builder).timerUnit,
		},
		ignored: []string{"AccuracySec", "WakeSystem", "OnClockChange", "OnTimezoneChange"},
	},
	SectionSocket: {
		kind: Socket,
		directives: map[string]directive{
			"ListenStream":           listens(listenStream),
			"ListenDatagram":         listens(listenDatagram),
			"ListenSequentialPacket": listens(listenSeqPacket),
			"Accept":                 func(_ *builder, value string) error { return refuseAccept(value) },
			"Service":                (*builder).socketService,
			"SocketMode":             socketField(func(s *SocketConfig) *fs.FileMode { return &s.SocketMode }, parseMode),
			"DirectoryMode":          socketField(func(s *SocketConfig) *fs.FileMode { return &s.DirectoryMode }, parseMode),
			"RemoveOnStop":           socketField(func(s *SocketConfig) *bool { return &s.RemoveOnStop }, parseBool),
			"FileDescriptorName":     socketField(func(s *SocketConfig) *string { return &s.FDName }, parseFDName),
		},
		ignored: []string{
			"Backlog", "PassCredentials", "PassSecurity", "PassPacketInfo", "KeepAlive", "KeepAliveTimeSec",
			"KeepAliveIntervalSec", "KeepAliveProbes", "NoDelay", "Priority", "ReceiveBuffer", "SendBuffer",
			"IPTOS", "IPTTL", "Mark", "ReusePort", "FreeBind", "Transparent", "Broadcast", "BindIPv6Only",
			"BindToDevice", "DeferAcceptSec", "TriggerLimitIntervalSec", "TriggerLimitBurst",
			"PollLimitIntervalSec", "PollLimitBurst", "Timestamping", "SocketUser", "SocketGroup",
			"SELinuxContextFromNet", "SmackLabel", "SmackLabelIPIn", "SmackLabelIPOut", "Writable",
			"FlushPending", "MaxConnections", "MaxConnectionsPerSource", "PipeSize", "MessageQueueMaxMessages",
			"MessageQueueMessageSize", "TimeoutSec",
		},
	},
}

func (s sectionSpec) ignores(key string) bool {
	return slices.Contains(s.ignored, key) || slices.ContainsFunc(s.ignoredPrefixes, func(p string) bool { return strings.HasPrefix(key, p) })
}

type builder struct {
	u               *Unit
	spec            specifiers
	host            Host
	local           *time.Location
	timeoutStartSet bool
}

func newBuilder(name Name, host Host, local *time.Location) *builder {
	u := &Unit{Name: name, StartLimit: defaultStartLimit}
	switch name.Kind() {
	case Service:
		u.Service = &ServiceConfig{
			Type:         Simple,
			RestartDelay: defaultRestartDelay,
			TimeoutStart: defaultTimeout,
			TimeoutStop:  defaultTimeout,
			KillSignal:   syscall.SIGTERM,
			ReloadSignal: syscall.SIGHUP,
			SendSIGKILL:  true,
			Stderr:       Output{Kind: OutputInherit},
		}
	case Timer:
		u.Timer = &TimerConfig{RemainAfterElapse: true, Unit: name.WithKind(Service)}
	case Socket:
		u.Socket = &SocketConfig{Service: name.WithKind(Service), SocketMode: defaultSocketMode, DirectoryMode: defaultDirectoryMode, FDName: name.String()}
	}
	return &builder{u: u, spec: specifiers{host: host, name: name}, host: host, local: local}
}

func (b *builder) apply(section Section, key, value string) error {
	if section == SectionInstall || strings.HasPrefix(string(section), extensionPrefix) {
		return nil
	}
	spec, ok := sections[section]
	if !ok {
		return fmt.Errorf("section [%s] is not supported", section)
	}
	if spec.kind != 0 && spec.kind != b.u.Name.Kind() {
		return fmt.Errorf("[%s] section in a %s unit", section, b.u.Name.Kind())
	}
	if d, ok := spec.directives[key]; ok {
		return d(b, value)
	}
	if section == SectionUnit {
		if handled, err := b.condition(key, value); handled {
			return err
		}
	}
	if strings.HasPrefix(key, extensionPrefix) {
		return nil
	}
	if !spec.ignores(key) {
		return fmt.Errorf("%s= is not supported", key)
	}
	if id := string(section) + "." + key; !slices.Contains(b.u.Ignored, id) {
		b.u.Ignored = append(b.u.Ignored, id)
	}
	return nil
}

func (b *builder) condition(key, value string) (bool, error) {
	for _, group := range []struct {
		prefix string
		dst    *[]Condition
	}{{conditionPrefix, &b.u.Conditions}, {assertPrefix, &b.u.Asserts}} {
		kindName, ok := strings.CutPrefix(key, group.prefix)
		if !ok {
			continue
		}
		kind, ok := conditionKindNames[kindName]
		if !ok {
			return true, fmt.Errorf("%s= is not supported", key)
		}
		if value == "" {
			*group.dst = nil
			return true, nil
		}
		c := Condition{Key: key, Kind: kind}
		if rest, ok := strings.CutPrefix(value, conditionTrigger); ok {
			c.Triggered, value = true, rest
		}
		if rest, ok := strings.CutPrefix(value, conditionNegate); ok {
			c.Negate, value = true, rest
		}
		arg, err := b.spec.expand(value)
		if err != nil {
			return true, err
		}
		c.Arg = arg
		*group.dst = append(*group.dst, c)
		return true, nil
	}
	return false, nil
}

func (b *builder) description(value string) (err error) {
	b.u.Description, err = b.spec.expand(value)
	return err
}

func exitSet(field func(*ServiceConfig) *ExitSet) directive {
	return func(b *builder, value string) error { return parseExitSet(field(b.u.Service), value) }
}

func (b *builder) timeoutStart(value string) error {
	b.timeoutStartSet = true
	return assign(&b.u.Service.TimeoutStart, value, parseTimeout)
}

func (b *builder) timeout(value string) error {
	if err := b.timeoutStart(value); err != nil {
		return err
	}
	b.u.Service.TimeoutStop = b.u.Service.TimeoutStart
	return nil
}

func (b *builder) environment(value string) error {
	s := b.u.Service
	if value == "" {
		s.Environment = nil
		return nil
	}
	vars, err := parseAssignments(value, b.spec)
	if err != nil {
		return err
	}
	s.Environment = append(s.Environment, vars...)
	return nil
}

func (b *builder) unsetEnvironment(value string) error {
	s := b.u.Service
	if value == "" {
		s.UnsetEnvironment = nil
		return nil
	}
	words, err := splitWords(value)
	if err != nil {
		return err
	}
	s.UnsetEnvironment = append(s.UnsetEnvironment, words...)
	return nil
}

func standardInput(value string) error {
	if value != stdinNull {
		return fmt.Errorf("StandardInput=%s: only %s is supported", value, stdinNull)
	}
	return nil
}

func (b *builder) standardOutput(value string) error {
	return assign(&b.u.Service.Stdout, value, b.output)
}

func (b *builder) standardError(value string) error {
	return assign(&b.u.Service.Stderr, value, b.output)
}

func parseUMaskPointer(s string) (*UMask, error) {
	m, err := ParseUMask(s)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (b *builder) onCalendar(value string) error {
	t := b.u.Timer
	if value == "" {
		t.OnCalendar = nil
		return nil
	}
	c, err := ParseCalendar(value, b.local)
	if err != nil {
		return err
	}
	t.OnCalendar = append(t.OnCalendar, c)
	return nil
}

func (b *builder) unitName(value string) (Name, error) {
	expanded, err := b.spec.expand(value)
	if err != nil {
		return Name{}, err
	}
	return ParseName(expanded)
}

func (b *builder) timerUnit(value string) error { return assign(&b.u.Timer.Unit, value, b.unitName) }

func (b *builder) socketService(value string) error {
	n, err := b.unitName(value)
	if err != nil {
		return err
	}
	if n.Kind() != Service {
		return fmt.Errorf("%s is not a service unit", n)
	}
	b.u.Socket.Service = n
	return nil
}

func refuseAccept(value string) error {
	accept, err := parseBool(value)
	if err != nil {
		return err
	}
	if accept {
		return errors.New("one service instance per connection (Accept=yes) is not supported")
	}
	return nil
}

func parseFDName(value string) (string, error) {
	if value == "" || len(value) > maxFDNameLength || strings.ContainsAny(value, ": \t\n") {
		return "", fmt.Errorf("file descriptor name %q is not valid", value)
	}
	return value, nil
}

type listenFamily struct {
	unix, inet Network
}

var (
	listenStream    = listenFamily{unix: NetworkUnixStream, inet: NetworkTCP}
	listenDatagram  = listenFamily{unix: NetworkUnixDatagram, inet: NetworkUDP}
	listenSeqPacket = listenFamily{unix: NetworkUnixSeqPacket}
)

func (b *builder) listen(family listenFamily, value string) error {
	s := b.u.Socket
	if value == "" {
		s.Listen = nil
		return nil
	}
	addr, err := b.spec.expand(value)
	if err != nil {
		return err
	}
	switch {
	case filepath.IsAbs(addr):
		s.Listen = append(s.Listen, Listen{Network: family.unix, Address: filepath.Clean(addr)})
		return nil
	case strings.HasPrefix(addr, abstractPrefix):
		return fmt.Errorf("abstract socket %q is not supported", addr)
	case family.inet == 0:
		return fmt.Errorf("sequential packet socket %q must be a unix path", addr)
	}
	if port, perr := strconv.Atoi(addr); perr == nil {
		if port < 1 || port > maxPort {
			return fmt.Errorf("port %d is outside 1..%d", port, maxPort)
		}
		addr = ":" + addr
	} else if _, _, serr := net.SplitHostPort(addr); serr != nil {
		return fmt.Errorf("listen address %q is neither an absolute path, a port nor host:port: %w", addr, serr)
	}
	s.Listen = append(s.Listen, Listen{Network: family.inet, Address: addr})
	return nil
}

func parseMode(s string) (fs.FileMode, error) {
	m, err := strconv.ParseUint(s, 8, 12)
	if err != nil {
		return 0, fmt.Errorf("%q is not an octal file mode", s)
	}
	return fs.FileMode(m) & fs.ModePerm, nil
}

func (b *builder) names(dst *[]Name, value string) error {
	if value == "" {
		*dst = nil
		return nil
	}
	words, err := splitWords(value)
	if err != nil {
		return err
	}
	for _, w := range words {
		expanded, err := b.spec.expand(w)
		if err != nil {
			return err
		}
		n, err := ParseName(expanded)
		if err != nil {
			return err
		}
		if !slices.Contains(*dst, n) {
			*dst = append(*dst, n)
		}
	}
	return nil
}

func (b *builder) commands(dst *[]Command, value string) error {
	if value == "" {
		*dst = nil
		return nil
	}
	cmds, err := parseCommands(value, b.spec)
	if err != nil {
		return err
	}
	*dst = append(*dst, cmds...)
	return nil
}

func (b *builder) environmentFile(value string) error {
	s := b.u.Service
	if value == "" {
		s.EnvironmentFiles = nil
		return nil
	}
	f := EnvironmentFile{}
	value, f.Optional = strings.CutPrefix(value, optionalPrefix)
	path, err := b.spec.expand(value)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("EnvironmentFile=%s is not an absolute path", path)
	}
	f.Path = path
	s.EnvironmentFiles = append(s.EnvironmentFiles, f)
	return nil
}

func (b *builder) workingDirectory(value string) error {
	s := b.u.Service
	value, s.WorkingDirectoryOptional = strings.CutPrefix(value, optionalPrefix)
	switch value {
	case "":
		s.WorkingDirectory = ""
		return nil
	case homeDirectory:
		s.WorkingDirectory = b.host.Home
		return nil
	}
	path, err := b.spec.expand(value)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("WorkingDirectory=%s is not an absolute path", path)
	}
	s.WorkingDirectory = path
	return nil
}

var outputNames = map[string]OutputKind{
	"journal":         OutputJournal,
	"journal+console": OutputJournal,
	"syslog":          OutputJournal,
	"syslog+console":  OutputJournal,
	"inherit":         OutputInherit,
	"null":            OutputNull,
}

var outputPathPrefixes = []struct {
	prefix string
	kind   OutputKind
}{{"file:", OutputFile}, {"append:", OutputAppend}, {"truncate:", OutputTruncate}}

func (b *builder) output(value string) (Output, error) {
	if kind, ok := outputNames[value]; ok {
		return Output{Kind: kind}, nil
	}
	for _, k := range outputPathPrefixes {
		raw, ok := strings.CutPrefix(value, k.prefix)
		if !ok {
			continue
		}
		path, err := b.spec.expand(raw)
		if err != nil {
			return Output{}, err
		}
		if !filepath.IsAbs(path) {
			return Output{}, fmt.Errorf("output path %q is not absolute", path)
		}
		return Output{Kind: k.kind, Path: path}, nil
	}
	supported := slices.Sorted(maps.Keys(outputNames))
	for _, k := range outputPathPrefixes {
		supported = append(supported, k.prefix+"PATH")
	}
	return Output{}, fmt.Errorf("output %q is not supported (supported: %s)", value, strings.Join(supported, ", "))
}

func (b *builder) directories(dst *[]string, value string) error {
	if value == "" {
		*dst = nil
		return nil
	}
	words, err := splitWords(value)
	if err != nil {
		return err
	}
	for _, w := range words {
		dir, err := b.spec.expand(w)
		if err != nil {
			return err
		}
		clean := filepath.Clean(dir)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("directory %q must be a relative path inside its base", dir)
		}
		*dst = append(*dst, clean)
	}
	return nil
}

func spans(dst *[]time.Duration, value string) error {
	if value == "" {
		*dst = nil
		return nil
	}
	d, err := parseSpan(value)
	if err != nil {
		return err
	}
	*dst = append(*dst, d)
	return nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "1", "yes", "y", "true", "t", "on":
		return true, nil
	case "0", "no", "n", "false", "f", "off":
		return false, nil
	}
	return false, fmt.Errorf("%q is not a boolean", s)
}

func parseNonNegative(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q is not a non-negative integer", s)
	}
	return n, nil
}

func parseRange(s string, lo, hi int) (*int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return nil, fmt.Errorf("%q is not an integer in %d..%d", s, lo, hi)
	}
	return &n, nil
}

var ioClassNames = [...]string{
	IOClassNone:       "none",
	IOClassRealtime:   "realtime",
	IOClassBestEffort: "best-effort",
	IOClassIdle:       "idle",
}

func parseIOClass(s string) (*IOClass, error) {
	n := slices.Index(ioClassNames[:], s)
	if n < 0 {
		p, err := parseRange(s, 0, len(ioClassNames)-1)
		if err != nil {
			return nil, err
		}
		n = *p
	}
	class := IOClass(n)
	return &class, nil
}

func parseSignal(s string) (syscall.Signal, error) {
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 65 {
		return syscall.Signal(n), nil
	}
	name := strings.ToUpper(s)
	if !strings.HasPrefix(name, "SIG") {
		name = "SIG" + name
	}
	if sig := unix.SignalNum(name); sig != 0 {
		return sig, nil
	}
	return 0, fmt.Errorf("%q is not a signal", s)
}

var exitStatusNames = map[string]int{
	"SUCCESS": 0, "FAILURE": 1, "INVALIDARGUMENT": 2, "NOTIMPLEMENTED": 3, "NOPERMISSION": 4,
	"NOTINSTALLED": 5, "NOTCONFIGURED": 6, "NOTRUNNING": 7,
	"USAGE": 64, "DATAERR": 65, "NOINPUT": 66, "NOUSER": 67, "NOHOST": 68, "UNAVAILABLE": 69,
	"SOFTWARE": 70, "OSERR": 71, "OSFILE": 72, "CANTCREAT": 73, "IOERR": 74, "TEMPFAIL": 75,
	"PROTOCOL": 76, "NOPERM": 77, "CONFIG": 78,
}

func parseExitSet(dst *ExitSet, value string) error {
	if value == "" {
		*dst = ExitSet{}
		return nil
	}
	for w := range strings.FieldsSeq(value) {
		if n, ok := exitStatusNames[w]; ok {
			dst.Codes = append(dst.Codes, n)
			continue
		}
		if n, err := strconv.Atoi(w); err == nil {
			if n < 0 || n > 255 {
				return fmt.Errorf("exit status %d is outside 0..255", n)
			}
			dst.Codes = append(dst.Codes, n)
			continue
		}
		sig, err := parseSignal(w)
		if err != nil {
			return errors.New("exit status " + strconv.Quote(w) + " is neither a number, an exit status name nor a signal")
		}
		dst.Signals = append(dst.Signals, sig)
	}
	return nil
}

func (b *builder) finish() error {
	u := b.u
	if u.Name.Kind() == Target {
		for _, n := range slices.Concat(u.Deps.Wants, u.Deps.Requires) {
			if !slices.Contains(u.Deps.After, n) {
				u.Deps.After = append(u.Deps.After, n)
			}
		}
	}
	if s := u.Service; s != nil {
		switch {
		case s.Type == Oneshot && len(s.ExecStart) == 0 && len(s.ExecStop) == 0:
			return errors.New("a oneshot service needs ExecStart= or ExecStop=")
		case s.Type != Oneshot && len(s.ExecStart) != 1:
			return fmt.Errorf("a %s service needs exactly one ExecStart=, has %d", serviceTypeName(s.Type), len(s.ExecStart))
		case s.Type == Oneshot && (s.Restart == RestartAlways || s.Restart == RestartOnSuccess):
			return errors.New("oneshot services cannot use Restart=always or Restart=on-success")
		}
		if s.Type == Oneshot && !b.timeoutStartSet {
			s.TimeoutStart = 0
		}
	}
	if s := u.Socket; s != nil {
		if len(s.Listen) == 0 {
			return errors.New("a socket needs at least one Listen*= address")
		}
		if !slices.Contains(u.Deps.Before, s.Service) {
			u.Deps.Before = append(u.Deps.Before, s.Service)
		}
	}
	if t := u.Timer; t != nil {
		if len(t.OnActive)+len(t.OnBoot)+len(t.OnStartup)+len(t.OnUnitActive)+len(t.OnUnitInactive)+len(t.OnCalendar) == 0 {
			return errors.New("a timer needs at least one On*= trigger")
		}
		if t.Unit.Kind() == Timer {
			return errors.New("a timer cannot trigger another timer")
		}
	}
	return nil
}

func serviceTypeName(t ServiceType) string {
	for name, v := range serviceTypeNames {
		if v == t && name != "idle" {
			return name
		}
	}
	return fmt.Sprintf("ServiceType(%d)", int(t))
}
