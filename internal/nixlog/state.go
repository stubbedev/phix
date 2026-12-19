package nixlog

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/ui"
)

type Progress struct {
	Done     int64
	Expected int64
	Running  int64
	Failed   int64
}

func (p Progress) Waiting() int64 {
	return max(p.Expected-p.Done-p.Running-p.Failed, 0)
}

type Status int

const (
	Planned Status = iota + 1
	Running
	Done
	Failed
	Cancelled
	statusCount
)

type Derivation struct {
	Path     string
	Name     string
	Status   Status
	Phase    string
	Start    time.Time
	Estimate time.Duration
	Failure  Failure
}

type Failure struct {
	Reason string
	Log    []string
}

type BuildCounts struct {
	Running int64
	Done    int64
	Failed  int64
	Planned int64
}

func (c BuildCounts) Any() bool {
	return c.Running+c.Done+c.Failed+c.Planned > 0
}

type ByteCount struct {
	Done     int64
	Expected int64
}

type Transfer struct {
	Name        string
	Substituter string
	Start       time.Time
	Download    ByteCount
	Unpack      ByteCount
	downloading int
}

func (t *Transfer) Unpacking() bool {
	return t.downloading == 0 && t.Unpack.Expected > 0
}

func (t *Transfer) Downloaded() int64 {
	d, u := t.Download, t.Unpack
	if t.downloading == 0 || d.Expected <= 0 || u.Expected <= 0 {
		return d.Done
	}
	streamed := int64(float64(min(u.Done, u.Expected)) / float64(u.Expected) * float64(d.Expected))
	return max(d.Done, streamed)
}

type Downloads struct {
	Done     int64
	Expected int64
	Unpacked int64
}

type SubstituterBytes struct {
	Substituter string
	Bytes       int64
}

type Phase int

const (
	PhaseNone Phase = iota
	PhaseQuerying
	PhaseEvaluating
	phaseCount
)

func (p Phase) String() string {
	switch p {
	case PhaseEvaluating:
		return "evaluating"
	case PhaseQuerying:
		return "querying caches"
	}
	return ""
}

var phasePrefixes = []struct {
	prefix string
	phase  Phase
}{
	{"evaluating ", PhaseEvaluating},
	{"querying info about missing paths", PhaseQuerying},
}

func phaseOf(text []byte) Phase {
	for _, p := range phasePrefixes {
		if hasPrefix(text, p.prefix) {
			return p.phase
		}
	}
	return PhaseNone
}

func hasPrefix(b []byte, prefix string) bool {
	return len(b) >= len(prefix) && string(b[:len(prefix)]) == prefix
}

type Line struct {
	Prefix string
	Text   string
}

const linePrefixMark = ">"

func (l Line) String() string {
	if l.Prefix == "" {
		return l.Text
	}
	return l.Prefix + linePrefixMark + " " + l.Text
}

type activity struct {
	typ    ActivityType
	parent uint64
	name   string
	drv    string
	phase  Phase
}

type expectation struct {
	activity uint64
	typ      ActivityType
}

type nar struct {
	transfer    uint64
	substituter string
	bytes       int64
}

type planKind int

const (
	planNone planKind = iota
	planBuild
	planFetch
)

const (
	planItemPrefix  = "  " + storepath.Dir
	planCountPrefix = "these "
	buildPlanOne    = "this derivation will be built:"
	buildPlanMany   = " derivations will be built:"
	fetchPlanOne    = "this path will be fetched"
	fetchPlanMany   = " paths will be fetched"
	uriSchemeSep    = "://"
)

func planOf(text string) planKind {
	switch {
	case text == buildPlanOne:
		return planBuild
	case strings.HasPrefix(text, fetchPlanOne):
		return planFetch
	}
	rest, ok := strings.CutPrefix(text, planCountPrefix)
	if !ok {
		return planNone
	}
	digits := 0
	for digits < len(rest) && storepath.IsDigit(rest[digits]) {
		digits++
	}
	switch rest = rest[digits:]; {
	case digits == 0:
		return planNone
	case rest == buildPlanMany:
		return planBuild
	case strings.HasPrefix(rest, fetchPlanMany):
		return planFetch
	}
	return planNone
}

var failureMarkers = [...]string{"Cannot build '", "builder for '"}

func failedDrv(text string) (string, bool) {
	first, drv := len(text), ""
	for _, marker := range failureMarkers {
		for offset := 0; offset < first; {
			i := strings.Index(text[offset:], marker)
			if i < 0 || offset+i >= first {
				break
			}
			rest := text[offset+i+len(marker):]
			if end := strings.IndexByte(rest, '\''); end >= 0 && storepath.IsDrv(rest[:end]) {
				first, drv = offset+i, rest[:end]
				break
			}
			offset += i + len(marker)
		}
	}
	return drv, drv != ""
}

var (
	failureReason   = regexp.MustCompile(`(?m)^\s*Reason: (.*?)\.?$`)
	dependencyCause = regexp.MustCompile(`^\d+ dependenc(?:y|ies) failed$`)
	failureLogLine  = regexp.MustCompile(`(?m)^\s*> ?(.*)$`)
)

type Options struct {
	BuildLogs bool
	Live      bool
	Inputs    func(drvPath string) ([]string, error)
	Estimates map[string]time.Duration
}

type State struct {
	opts             Options
	started          time.Time
	activities       map[uint64]activity
	drvs             map[string]*Derivation
	live             map[*Derivation]struct{}
	consumers        map[string][]string
	transfers        map[uint64]*Transfer
	measured         map[string]time.Duration
	expected         map[expectation]int64
	nars             map[uint64]*nar
	fetched          map[string]int64
	interned         map[string]string
	statuses         [statusCount]int64
	phases           [phaseCount]int
	fetchedBytes     int64
	expectedDownload int64
	expectedUnpack   int64
	version          uint64
	forest           forest
	rate             throughput
	plan             planKind
	Copies           Progress
}

func NewState(opts Options, started time.Time) *State {
	return &State{
		opts:       opts,
		started:    started,
		activities: make(map[uint64]activity),
		drvs:       make(map[string]*Derivation),
		live:       make(map[*Derivation]struct{}),
		consumers:  make(map[string][]string),
		transfers:  make(map[uint64]*Transfer),
		measured:   make(map[string]time.Duration),
		expected:   make(map[expectation]int64),
		nars:       make(map[uint64]*nar),
		fetched:    make(map[string]int64),
		interned:   make(map[string]string),
	}
}

func (s *State) Apply(e Event, now time.Time, out []Line) ([]Line, error) {
	switch e.Action {
	case ActionStart:
		return s.start(e, now, out)
	case ActionStop:
		s.stop(e.ID, now)
	case ActionResult:
		return s.result(e, now, out), nil
	case ActionMsg:
		return s.msg(e, out)
	}
	return out, nil
}

func intern[T string | []byte](interned map[string]string, v T) string {
	if s, ok := interned[string(v)]; ok {
		return s
	}
	s := string(v)
	interned[s] = s
	return s
}

func (s *State) setStatus(d *Derivation, status Status) {
	s.version++
	s.statuses[d.Status]--
	s.statuses[status]++
	d.Status = status
	if status == Running || status == Failed {
		s.live[d] = struct{}{}
		return
	}
	delete(s.live, d)
}

func (s *State) msg(e Event, out []Line) ([]Line, error) {
	raw := string(e.Msg)
	text := ui.Strip(raw)
	if drvPath, ok := failedDrv(text); ok {
		if d, ok := s.drvs[drvPath]; ok {
			s.recordFailure(d, text)
			if s.opts.Live {
				return out, nil
			}
		}
	}
	line := Line{Text: raw}
	if e.Level > LevelInfo {
		return append(out, line), nil
	}
	if plan := planOf(text); plan != planNone {
		s.plan = plan
	} else if s.plan != planNone && strings.HasPrefix(text, planItemPrefix) {
		if s.plan == planBuild {
			if _, err := s.derivation(strings.TrimSpace(text)); err != nil {
				return out, err
			}
		}
	} else {
		s.plan = planNone
		return append(out, line), nil
	}
	if s.opts.Live {
		return out, nil
	}
	return append(out, line), nil
}

func (s *State) recordFailure(d *Derivation, text string) {
	reason := ""
	if m := failureReason.FindStringSubmatch(text); m != nil {
		reason = m[1]
	}
	if dependencyCause.MatchString(reason) {
		s.setStatus(d, Cancelled)
		return
	}
	s.setStatus(d, Failed)
	d.Failure = Failure{Reason: reason}
	for _, m := range failureLogLine.FindAllStringSubmatch(text, -1) {
		d.Failure.Log = append(d.Failure.Log, m[1])
	}
}

func (s *State) derivationOf(drvPath []byte) (*Derivation, error) {
	if d, ok := s.drvs[string(drvPath)]; ok {
		return d, nil
	}
	return s.derivation(string(drvPath))
}

func (s *State) derivation(drvPath string) (*Derivation, error) {
	if d, ok := s.drvs[drvPath]; ok {
		return d, nil
	}
	var inputs []string
	if s.opts.Inputs != nil {
		var err error
		if inputs, err = s.opts.Inputs(drvPath); err != nil {
			return nil, err
		}
	}
	drvPath = intern(s.interned, drvPath)
	d := &Derivation{
		Path:     drvPath,
		Name:     storepath.Name(drvPath),
		Estimate: s.opts.Estimates[storepath.Package(drvPath)],
	}
	s.setStatus(d, Planned)
	s.drvs[drvPath] = d
	for _, in := range inputs {
		in = intern(s.interned, in)
		s.consumers[in] = append(s.consumers[in], drvPath)
	}
	return d, nil
}

func (s *State) start(e Event, now time.Time, out []Line) ([]Line, error) {
	typ := ActivityType(e.Type)
	a := activity{typ: typ, parent: e.Parent, phase: phaseOf(e.Text)}
	s.phases[a.phase]++
	switch typ {
	case ActivityBuild:
		drvPath, _ := e.StringField(0)
		d, err := s.derivationOf(drvPath)
		if err != nil {
			return out, err
		}
		a.drv, a.name = d.Path, d.Name
		s.setStatus(d, Running)
		d.Start, d.Phase = now, ""
	case ActivityPostBuildHook:
		a.name = activityName(e)
	case ActivityCopyPath:
		a.name = activityName(e)
		from, _ := e.StringField(1)
		s.transfers[e.ID] = &Transfer{Name: a.name, Substituter: intern(s.interned, substituterName(from)), Start: now}
	case ActivityFileTransfer:
		if t, id := s.transferOf(a); t != nil {
			t.downloading++
			s.nars[e.ID] = &nar{transfer: id, substituter: t.Substituter}
		}
	}
	s.activities[e.ID] = a
	if s.opts.Live || len(e.Text) == 0 || e.Level > LevelInfo {
		return out, nil
	}
	return append(out, Line{Text: string(e.Text)}), nil
}

func (s *State) stop(id uint64, now time.Time) {
	a, ok := s.activities[id]
	if !ok {
		return
	}
	delete(s.activities, id)
	delete(s.transfers, id)
	s.phases[a.phase]--
	if n, ok := s.nars[id]; ok {
		s.fetched[n.substituter] += n.bytes
		s.fetchedBytes += n.bytes
		delete(s.nars, id)
		if t, ok := s.transfers[n.transfer]; ok {
			t.downloading--
		}
	}
	if a.drv == "" {
		return
	}
	if d := s.drvs[a.drv]; d.Status == Running {
		s.setStatus(d, Done)
		s.measured[storepath.Package(d.Path)] = now.Sub(d.Start)
	}
}

func (s *State) result(e Event, now time.Time, out []Line) []Line {
	a, ok := s.activities[e.ID]
	if !ok {
		return out
	}
	switch ResultType(e.Type) {
	case ResultProgress:
		s.progress(e, a, now)
	case ResultSetExpected:
		typ, okType := e.IntField(0)
		n, okN := e.IntField(1)
		if okType && okN {
			s.expect(expectation{activity: e.ID, typ: ActivityType(typ)}, n)
		}
	case ResultSetPhase:
		if phase, ok := e.StringField(0); ok && a.drv != "" {
			s.drvs[a.drv].Phase = intern(s.interned, phase)
		}
	case ResultBuildLogLine, ResultPostBuildLogLine:
		line, ok := e.StringField(0)
		if !ok || !s.opts.BuildLogs {
			return out
		}
		return append(out, Line{Prefix: a.name, Text: string(line)})
	}
	return out
}

func (s *State) expect(k expectation, n int64) {
	delta := n - s.expected[k]
	s.expected[k] = n
	switch k.typ {
	case ActivityFileTransfer:
		s.expectedDownload += delta
	case ActivityCopyPath:
		s.expectedUnpack += delta
	}
}

func (s *State) progress(e Event, a activity, now time.Time) {
	p := Progress{}
	p.Done, _ = e.IntField(0)
	p.Expected, _ = e.IntField(1)
	p.Running, _ = e.IntField(2)
	p.Failed, _ = e.IntField(3)
	bytes := ByteCount{Done: p.Done, Expected: p.Expected}
	switch a.typ {
	case ActivityCopyPaths:
		s.Copies = p
	case ActivityCopyPath:
		t, ok := s.transfers[e.ID]
		if !ok {
			return
		}
		t.Unpack = bytes
		s.rate.record(now, s.Downloads().Done)
	case ActivityFileTransfer:
		n, ok := s.nars[e.ID]
		if !ok {
			return
		}
		n.bytes = p.Done
		if t, ok := s.transfers[n.transfer]; ok {
			t.Download = bytes
		}
		s.rate.record(now, s.Downloads().Done)
	}
}

func (s *State) transferOf(a activity) (*Transfer, uint64) {
	for id := a.parent; id != 0; {
		if t, ok := s.transfers[id]; ok {
			return t, id
		}
		parent, ok := s.activities[id]
		if !ok {
			return nil, 0
		}
		id = parent.parent
	}
	return nil, 0
}

func (s *State) Measured() map[string]time.Duration { return s.measured }

func (s *State) Builds() BuildCounts {
	return BuildCounts{
		Running: s.statuses[Running],
		Done:    s.statuses[Done],
		Failed:  s.statuses[Failed],
		Planned: s.statuses[Planned],
	}
}

func (s *State) Downloads() Downloads {
	d := Downloads{Done: s.fetchedBytes, Expected: s.expectedDownload, Unpacked: s.expectedUnpack}
	for _, t := range s.transfers {
		if t.downloading > 0 {
			d.Done += t.Downloaded()
		}
	}
	return d
}

func (s *State) Fetched() []SubstituterBytes {
	totals := make(map[string]int64, len(s.fetched))
	for name, n := range s.fetched {
		totals[name] += n
	}
	for _, t := range s.transfers {
		if t.downloading > 0 {
			totals[t.Substituter] += t.Downloaded()
		}
	}
	out := make([]SubstituterBytes, 0, len(totals))
	for name, n := range totals {
		if n > 0 {
			out = append(out, SubstituterBytes{Substituter: name, Bytes: n})
		}
	}
	slices.SortFunc(out, func(a, b SubstituterBytes) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Substituter, b.Substituter))
	})
	return out
}

func (s *State) Phase() Phase {
	for p := phaseCount - 1; p > PhaseNone; p-- {
		if s.phases[p] > 0 {
			return p
		}
	}
	return PhaseNone
}

func substituterName(uri []byte) []byte {
	if _, rest, ok := bytes.Cut(uri, []byte(uriSchemeSep)); ok {
		uri = rest
	}
	return bytes.TrimSuffix(uri, []byte("/"))
}

func activityName(e Event) string {
	p, ok := e.StringField(0)
	if !ok {
		return ""
	}
	return storepath.Name(string(p))
}
